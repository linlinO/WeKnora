package types

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// EffectiveConfigRefs records logical references (profiles/packs/templates) that
// contributed to an EffectiveConfigSnapshot.
type EffectiveConfigRefs struct {
	ModelProfile     string   `json:"model_profile,omitempty"`
	RetrievalProfile string   `json:"retrieval_profile,omitempty"`
	CapabilityPacks  []string `json:"capability_packs,omitempty"`
	SystemPromptID   string   `json:"system_prompt_id,omitempty"`
	OpsMode          string   `json:"ops_mode,omitempty"`
}

// EffectiveModelConfig captures the effective LLM settings used for a turn.
type EffectiveModelConfig struct {
	ModelID                string  `json:"model_id,omitempty"`
	QueryUnderstandModelID string  `json:"query_understand_model_id,omitempty"`
	Temperature            float64 `json:"temperature"`
	MaxCompletionTokens    int     `json:"max_completion_tokens,omitempty"`
	Thinking               *bool   `json:"thinking,omitempty"`
	ReasoningEffort        string  `json:"reasoning_effort,omitempty"`
	LLMCallTimeout         int     `json:"llm_call_timeout,omitempty"`
}

// EffectiveRetrievalConfig captures the effective retrieval & boundary settings used for a turn.
type EffectiveRetrievalConfig struct {
	Strategy                 string  `json:"strategy,omitempty"`
	RerankModelID            string  `json:"rerank_model_id,omitempty"`
	AllowSearchWithoutRerank bool    `json:"allow_search_without_rerank"`
	EmbeddingTopK            int     `json:"embedding_top_k,omitempty"`
	KeywordThreshold         float64 `json:"keyword_threshold,omitempty"`
	VectorThreshold          float64 `json:"vector_threshold,omitempty"`
	RerankTopK               int     `json:"rerank_top_k,omitempty"`
	RerankThreshold          float64 `json:"rerank_threshold,omitempty"`
	FAQPriorityEnabled       bool    `json:"faq_priority_enabled,omitempty"`
	FAQDirectAnswerThreshold float64 `json:"faq_direct_answer_threshold,omitempty"`
	FAQScoreBoost            float64 `json:"faq_score_boost,omitempty"`
	EnableQueryExpansion     bool    `json:"enable_query_expansion,omitempty"`
	EnableRewrite            bool    `json:"enable_rewrite,omitempty"`
	KnowledgeOnly            bool    `json:"knowledge_only,omitempty"`
	BoundaryStrategy         string  `json:"boundary_strategy,omitempty"`
	FallbackStrategy         string  `json:"fallback_strategy,omitempty"`
	CitationEnabled          bool    `json:"citation_enabled"`
	OracleContextMode        bool    `json:"oracle_context_mode,omitempty"`
}

// EffectiveConfigPayload holds the full normalized effective configuration for content-addressed hashing.
type EffectiveConfigPayload struct {
	AgentMode        string                   `json:"agent_mode"`
	AccessLevel      AssistantAccessLevel     `json:"access_level"`
	Model            EffectiveModelConfig     `json:"model"`
	Retrieval        EffectiveRetrievalConfig `json:"retrieval"`
	Tools            []string                 `json:"tools"`
	KBIDs            []string                 `json:"kb_ids"`
	SystemPromptID   string                   `json:"system_prompt_id,omitempty"`
	PromptSHA256     string                   `json:"prompt_sha256"`
	MaxIterations    int                      `json:"max_iterations,omitempty"`
	MultiTurnEnabled bool                     `json:"multi_turn_enabled,omitempty"`
	WebSearchEnabled bool                     `json:"web_search_enabled,omitempty"`
}

// EffectiveConfigSnapshot is the immutable, content-addressed snapshot of an agent's
// resolved runtime configuration for a single turn.
type EffectiveConfigSnapshot struct {
	AgentID      string                 `json:"agent_id"`
	ConfigSHA256 string                 `json:"config_sha256"`
	PromptSHA256 string                 `json:"prompt_sha256"`
	Refs         EffectiveConfigRefs    `json:"refs"`
	Effective    EffectiveConfigPayload `json:"effective"`
}

// EffectiveConfigSnapshotRecord is the content-addressed DB row storing deduplicated snapshots.
type EffectiveConfigSnapshotRecord struct {
	ConfigSHA256 string    `gorm:"column:config_sha256;type:varchar(64);primaryKey" json:"config_sha256"`
	PromptSHA256 string    `gorm:"column:prompt_sha256;type:varchar(64);not null;default:''" json:"prompt_sha256"`
	AgentID      string    `gorm:"column:agent_id;type:varchar(36);not null;default:'';index" json:"agent_id"`
	TenantID     uint64    `gorm:"column:tenant_id;not null;default:0;index" json:"tenant_id"`
	SnapshotJSON string    `gorm:"column:snapshot_json;type:text;not null" json:"snapshot_json"`
	CreatedAt    time.Time `gorm:"column:created_at" json:"created_at"`
}

func (EffectiveConfigSnapshotRecord) TableName() string {
	return "effective_config_snapshots"
}

// EffectiveConfigInput captures all inputs required to build a deterministic EffectiveConfigSnapshot.
type EffectiveConfigInput struct {
	Agent            *CustomAgent
	EffectiveModelID string
	RerankModelID    string
	KBIDs            []string
	Tools            []string
	AssembledPrompt  string
	AccessLevel      AssistantAccessLevel
	CapabilityPacks  []string
	// Resolved overrides (computed from OpsPolicy/CustomAgentConfig by caller)
	AllowSearchWithoutRerank bool
	BoundaryStrategy         string
	OracleContextMode        bool
	// Phase 3 optional versioned profiles (Dual-Read)
	ModelProfileRevision     *ModelProfileRevision
	RetrievalProfileRevision *RetrievalProfileRevision
}

// SHA256Hex returns the lowercase hex SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// MergeAgentConfigWithProfiles is the single Dual-Read merger (§3.1):
//   - If modelRev is non-nil (ModelProfile bound), model fields start from modelRev and are
//     selectively overridden by non-nil pointer fields in cfg.ModelOverride (allowing explicit
//     zero values such as 0 / 0.0 / false / "").
//   - If retrievalRev is non-nil (RetrievalProfile bound), retrieval fields start from
//     retrievalRev and are selectively overridden by non-nil pointer fields in cfg.RetrievalOverride.
//   - When a profile revision is nil, legacy inline fields on cfg remain 100% intact (with any
//     explicit pointer overrides still honored if present).
//
// Callers MUST NOT re-implement Profile+Override merging elsewhere.
func MergeAgentConfigWithProfiles(
	cfg CustomAgentConfig,
	modelRev *ModelProfileRevision,
	retrievalRev *RetrievalProfileRevision,
) CustomAgentConfig {
	out := cfg

	// 1. ModelProfile + ModelOverride
	if modelRev != nil {
		out.ModelID = strings.TrimSpace(modelRev.PrimaryModelID)
		out.QueryUnderstandModelID = strings.TrimSpace(modelRev.QueryModelID)
		out.Temperature = modelRev.Temperature
		out.MaxCompletionTokens = modelRev.MaxCompletionTokens
		out.ReasoningEffort = strings.TrimSpace(modelRev.ReasoningEffort)
		out.LLMCallTimeout = modelRev.LLMCallTimeoutSec
		if out.ReasoningEffort != "" {
			if enabled, known := reasoningEffortEnablesThinking(out.ReasoningEffort); known {
				v := enabled
				out.Thinking = &v
			}
		} else {
			v := false
			out.Thinking = &v
		}
	}
	if ov := cfg.ModelOverride; ov != nil {
		if ov.PrimaryModelID != nil {
			out.ModelID = strings.TrimSpace(*ov.PrimaryModelID)
		}
		if ov.QueryModelID != nil {
			out.QueryUnderstandModelID = strings.TrimSpace(*ov.QueryModelID)
		}
		if ov.Temperature != nil {
			out.Temperature = *ov.Temperature
		}
		if ov.MaxCompletionTokens != nil {
			out.MaxCompletionTokens = *ov.MaxCompletionTokens
		}
		if ov.ReasoningEffort != nil {
			out.ReasoningEffort = strings.TrimSpace(*ov.ReasoningEffort)
			if ov.Thinking == nil {
				if out.ReasoningEffort == "" {
					v := false
					out.Thinking = &v
				} else if enabled, known := reasoningEffortEnablesThinking(out.ReasoningEffort); known {
					v := enabled
					out.Thinking = &v
				}
			}
		}
		if ov.Thinking != nil {
			v := *ov.Thinking
			out.Thinking = &v
		}
		if ov.LLMCallTimeoutSec != nil {
			out.LLMCallTimeout = *ov.LLMCallTimeoutSec
		}
	}

	// 2. RetrievalProfile + RetrievalOverride
	if retrievalRev != nil {
		out.RerankModelID = strings.TrimSpace(retrievalRev.RerankModelID)
		out.AllowSearchWithoutRerank = retrievalRev.AllowSearchWithoutRerank
		out.EmbeddingTopK = retrievalRev.EmbeddingTopK
		out.KeywordThreshold = retrievalRev.KeywordThreshold
		out.VectorThreshold = retrievalRev.VectorThreshold
		out.RerankTopK = retrievalRev.RerankTopK
		out.RerankThreshold = retrievalRev.RerankThreshold
		out.FAQPriorityEnabled = retrievalRev.FAQPriorityEnabled
		out.FAQDirectAnswerThreshold = retrievalRev.FAQDirectAnswerThreshold
		out.FAQScoreBoost = retrievalRev.FAQScoreBoost
		out.EnableQueryExpansion = retrievalRev.EnableQueryExpansion
		out.EnableRewrite = retrievalRev.EnableRewrite
		out.BoundaryStrategy = strings.TrimSpace(retrievalRev.BoundaryStrategy)
		out.FallbackStrategy = strings.TrimSpace(retrievalRev.FallbackStrategy)
		out.FallbackResponse = retrievalRev.FallbackResponse
		c := retrievalRev.CitationEnabled
		out.CitationEnabled = &c
	}
	if ov := cfg.RetrievalOverride; ov != nil {
		if ov.RerankModelID != nil {
			out.RerankModelID = strings.TrimSpace(*ov.RerankModelID)
		}
		if ov.AllowSearchWithoutRerank != nil {
			out.AllowSearchWithoutRerank = *ov.AllowSearchWithoutRerank
		}
		if ov.EmbeddingTopK != nil {
			out.EmbeddingTopK = *ov.EmbeddingTopK
		}
		if ov.KeywordThreshold != nil {
			out.KeywordThreshold = *ov.KeywordThreshold
		}
		if ov.VectorThreshold != nil {
			out.VectorThreshold = *ov.VectorThreshold
		}
		if ov.RerankTopK != nil {
			out.RerankTopK = *ov.RerankTopK
		}
		if ov.RerankThreshold != nil {
			out.RerankThreshold = *ov.RerankThreshold
		}
		if ov.FAQPriorityEnabled != nil {
			out.FAQPriorityEnabled = *ov.FAQPriorityEnabled
		}
		if ov.FAQDirectAnswerThreshold != nil {
			out.FAQDirectAnswerThreshold = *ov.FAQDirectAnswerThreshold
		}
		if ov.FAQScoreBoost != nil {
			out.FAQScoreBoost = *ov.FAQScoreBoost
		}
		if ov.EnableQueryExpansion != nil {
			out.EnableQueryExpansion = *ov.EnableQueryExpansion
		}
		if ov.EnableRewrite != nil {
			out.EnableRewrite = *ov.EnableRewrite
		}
		if ov.BoundaryStrategy != nil {
			out.BoundaryStrategy = strings.TrimSpace(*ov.BoundaryStrategy)
		}
		if ov.FallbackStrategy != nil {
			out.FallbackStrategy = strings.TrimSpace(*ov.FallbackStrategy)
		}
		if ov.FallbackResponse != nil {
			out.FallbackResponse = *ov.FallbackResponse
		}
		if ov.CitationEnabled != nil {
			c := *ov.CitationEnabled
			out.CitationEnabled = &c
		}
	}

	return out
}

// ResolveEffectiveConfig produces a canonical, content-addressed EffectiveConfigSnapshot
// from the agent's configuration (inline or profile-backed via Dual-Read).
func ResolveEffectiveConfig(in EffectiveConfigInput) *EffectiveConfigSnapshot {
	return ResolveEffectiveConfigWithProfiles(in, in.ModelProfileRevision, in.RetrievalProfileRevision)
}

// ResolveEffectiveConfigWithProfiles is the unified Dual-Read snapshot resolver (Phase 3):
// it merges optional versioned ModelProfileRevision / RetrievalProfileRevision with pointer
// overrides on the agent (falling back seamlessly to inline fields when nil) and records
// immutable "<profile_id>@<revision>" refs alongside the content-addressed config_sha256.
func ResolveEffectiveConfigWithProfiles(
	in EffectiveConfigInput,
	modelRev *ModelProfileRevision,
	retrievalRev *RetrievalProfileRevision,
) *EffectiveConfigSnapshot {
	if modelRev == nil {
		modelRev = in.ModelProfileRevision
	}
	if retrievalRev == nil {
		retrievalRev = in.RetrievalProfileRevision
	}

	snap := &EffectiveConfigSnapshot{}
	promptSHA := SHA256Hex(in.AssembledPrompt)
	snap.PromptSHA256 = promptSHA

	toolsCopy := sortedUniqueStrings(in.Tools)
	kbCopy := sortedUniqueStrings(in.KBIDs)

	accessLevel := in.AccessLevel
	if !accessLevel.Valid() {
		accessLevel = AssistantAccessAutoWrite
	}

	var rawCfg CustomAgentConfig
	if in.Agent != nil {
		snap.AgentID = in.Agent.ID
		rawCfg = in.Agent.Config
	}
	cfg := MergeAgentConfigWithProfiles(rawCfg, modelRev, retrievalRev)

	// Combine explicit CapabilityPackIDs on the agent with caller-provided packs (e.g. legacy OpsPolicy packs).
	allPacks := make([]string, 0, len(in.CapabilityPacks)+len(rawCfg.CapabilityPackIDs))
	allPacks = append(allPacks, in.CapabilityPacks...)
	allPacks = append(allPacks, rawCfg.CapabilityPackIDs...)
	packsCopy := sortedUniqueStrings(allPacks)

	modelID := strings.TrimSpace(in.EffectiveModelID)
	if modelID == "" {
		modelID = strings.TrimSpace(cfg.ModelID)
	}
	rerankID := strings.TrimSpace(in.RerankModelID)
	if rerankID == "" {
		rerankID = strings.TrimSpace(cfg.RerankModelID)
	}
	citationEnabled := cfg.CitationEnabled == nil || *cfg.CitationEnabled

	// Retrieval strategy is populated only when a RetrievalProfile or RetrievalOverride sets it
	// (keeping Phase 1/2 inline snapshot config_sha256 identical via omitempty).
	retrievalStrategy := ""
	if retrievalRev != nil {
		retrievalStrategy = strings.TrimSpace(retrievalRev.Strategy)
	}
	if rawCfg.RetrievalOverride != nil && rawCfg.RetrievalOverride.Strategy != nil {
		retrievalStrategy = strings.TrimSpace(*rawCfg.RetrievalOverride.Strategy)
	}

	allowSearchWithoutRerank := in.AllowSearchWithoutRerank
	if retrievalRev != nil || (rawCfg.RetrievalOverride != nil && rawCfg.RetrievalOverride.AllowSearchWithoutRerank != nil) {
		allowSearchWithoutRerank = cfg.AllowSearchWithoutRerank
	}

	boundaryStrategy := strings.TrimSpace(in.BoundaryStrategy)
	if rawCfg.RetrievalOverride != nil && rawCfg.RetrievalOverride.BoundaryStrategy != nil {
		boundaryStrategy = strings.TrimSpace(*rawCfg.RetrievalOverride.BoundaryStrategy)
	} else if retrievalRev != nil && boundaryStrategy == "" {
		boundaryStrategy = strings.TrimSpace(cfg.BoundaryStrategy)
	}

	refs := EffectiveConfigRefs{
		CapabilityPacks: packsCopy,
		SystemPromptID:  strings.TrimSpace(cfg.SystemPromptID),
		OpsMode:         strings.TrimSpace(cfg.OpsMode),
	}
	if modelRev != nil && strings.TrimSpace(modelRev.ProfileID) != "" {
		refs.ModelProfile = fmt.Sprintf("%s@%d", strings.TrimSpace(modelRev.ProfileID), modelRev.Revision)
	}
	if retrievalRev != nil && strings.TrimSpace(retrievalRev.ProfileID) != "" {
		refs.RetrievalProfile = fmt.Sprintf("%s@%d", strings.TrimSpace(retrievalRev.ProfileID), retrievalRev.Revision)
	}
	snap.Refs = refs

	snap.Effective = EffectiveConfigPayload{
		AgentMode:   strings.TrimSpace(cfg.AgentMode),
		AccessLevel: accessLevel,
		Model: EffectiveModelConfig{
			ModelID:                modelID,
			QueryUnderstandModelID: strings.TrimSpace(cfg.QueryUnderstandModelID),
			Temperature:            cfg.Temperature,
			MaxCompletionTokens:    cfg.MaxCompletionTokens,
			Thinking:               cfg.Thinking,
			ReasoningEffort:        strings.TrimSpace(cfg.ReasoningEffort),
			LLMCallTimeout:         cfg.LLMCallTimeout,
		},
		Retrieval: EffectiveRetrievalConfig{
			Strategy:                 retrievalStrategy,
			RerankModelID:            rerankID,
			AllowSearchWithoutRerank: allowSearchWithoutRerank,
			EmbeddingTopK:            cfg.EmbeddingTopK,
			KeywordThreshold:         cfg.KeywordThreshold,
			VectorThreshold:          cfg.VectorThreshold,
			RerankTopK:               cfg.RerankTopK,
			RerankThreshold:          cfg.RerankThreshold,
			FAQPriorityEnabled:       cfg.FAQPriorityEnabled,
			FAQDirectAnswerThreshold: cfg.FAQDirectAnswerThreshold,
			FAQScoreBoost:            cfg.FAQScoreBoost,
			EnableQueryExpansion:     cfg.EnableQueryExpansion,
			EnableRewrite:            cfg.EnableRewrite,
			KnowledgeOnly:            cfg.KnowledgeOnly,
			BoundaryStrategy:         boundaryStrategy,
			FallbackStrategy:         strings.TrimSpace(cfg.FallbackStrategy),
			CitationEnabled:          citationEnabled,
			OracleContextMode:        in.OracleContextMode,
		},
		Tools:            toolsCopy,
		KBIDs:            kbCopy,
		SystemPromptID:   strings.TrimSpace(cfg.SystemPromptID),
		PromptSHA256:     promptSHA,
		MaxIterations:    cfg.MaxIterations,
		MultiTurnEnabled: cfg.MultiTurnEnabled,
		WebSearchEnabled: cfg.WebSearchEnabled,
	}

	canonical := struct {
		AgentID   string                 `json:"agent_id"`
		Refs      EffectiveConfigRefs    `json:"refs"`
		Effective EffectiveConfigPayload `json:"effective"`
	}{
		AgentID:   snap.AgentID,
		Refs:      snap.Refs,
		Effective: snap.Effective,
	}
	raw, _ := json.Marshal(canonical)
	snap.ConfigSHA256 = SHA256Hex(string(raw))
	return snap
}

// CanonicalJSON serializes the full snapshot to deterministic JSON.
func (s *EffectiveConfigSnapshot) CanonicalJSON() (string, error) {
	if s == nil {
		return "{}", nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// MetadataMap returns the compact trace/incident metadata representation (hashes + refs, no full payload).
func (s *EffectiveConfigSnapshot) MetadataMap() map[string]interface{} {
	if s == nil {
		return nil
	}
	m := map[string]interface{}{
		"agent_id":      s.AgentID,
		"config_sha256": s.ConfigSHA256,
		"prompt_sha256": s.PromptSHA256,
	}
	if s.Refs.ModelProfile != "" || s.Refs.RetrievalProfile != "" || len(s.Refs.CapabilityPacks) > 0 || s.Refs.SystemPromptID != "" || s.Refs.OpsMode != "" {
		m["config_refs"] = s.Refs
	}
	return m
}

func sortedUniqueStrings(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

type effectiveConfigSnapshotCtxKey struct{}

// WithEffectiveConfigSnapshot attaches the turn's EffectiveConfigSnapshot to ctx.
func WithEffectiveConfigSnapshot(ctx context.Context, snap *EffectiveConfigSnapshot) context.Context {
	if ctx == nil || snap == nil {
		return ctx
	}
	return context.WithValue(ctx, effectiveConfigSnapshotCtxKey{}, snap)
}

// EffectiveConfigSnapshotFromContext retrieves the turn's EffectiveConfigSnapshot from ctx, if present.
func EffectiveConfigSnapshotFromContext(ctx context.Context) *EffectiveConfigSnapshot {
	if ctx == nil {
		return nil
	}
	snap, _ := ctx.Value(effectiveConfigSnapshotCtxKey{}).(*EffectiveConfigSnapshot)
	return snap
}
