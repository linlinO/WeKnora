package types

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	RetrievalStrategyChunkRAG      = "chunk_rag"
	RetrievalStrategyWiki          = "wiki"
	RetrievalStrategyHybridRAGWiki = "hybrid_rag_wiki"
)

// ValidateRetrievalStrategy verifies that s is a supported RetrievalProfile strategy.
func ValidateRetrievalStrategy(s string) error {
	switch strings.TrimSpace(s) {
	case "", RetrievalStrategyChunkRAG, RetrievalStrategyWiki, RetrievalStrategyHybridRAGWiki:
		return nil
	default:
		return fmt.Errorf("invalid retrieval strategy %q: must be one of chunk_rag, wiki, hybrid_rag_wiki", s)
	}
}

// ModelRoutingPolicy reserves the structured routing policy schema on ModelProfileRevision.
// Per D3, only the schema is stored in Phase 3; runtime escalation triggers are deferred
// until Stage B Pareto benchmark data is collected.
type ModelRoutingPolicy struct {
	Enabled           bool     `json:"enabled"`
	EscalationModelID string   `json:"escalation_model_id,omitempty"`
	EscalationEffort  string   `json:"escalation_effort,omitempty"`
	TriggerConditions []string `json:"trigger_conditions,omitempty"`
}

// ModelProfile is the mutable pointer row in model_profiles; immutable settings live in
// model_profile_revisions (append-only, never updated in place).
type ModelProfile struct {
	ID              string         `gorm:"column:id;type:varchar(64);primaryKey" json:"id"`
	TenantID        uint64         `gorm:"column:tenant_id;not null;default:0;index" json:"tenant_id"`
	Name            string         `gorm:"column:name;type:varchar(255);not null" json:"name"`
	Description     string         `gorm:"column:description;type:text;not null;default:''" json:"description"`
	CurrentRevision int            `gorm:"column:current_revision;not null;default:1" json:"current_revision"`
	CreatedBy       string         `gorm:"column:created_by;type:varchar(64);not null;default:''" json:"created_by,omitempty"`
	CreatedAt       time.Time      `gorm:"column:created_at" json:"created_at"`
	UpdatedAt       time.Time      `gorm:"column:updated_at" json:"updated_at"`
	DeletedAt       gorm.DeletedAt `gorm:"column:deleted_at;index" json:"deleted_at,omitempty"`
}

func (ModelProfile) TableName() string { return "model_profiles" }

// ModelProfileRevision is an immutable append-only revision row in model_profile_revisions.
type ModelProfileRevision struct {
	ProfileID           string    `gorm:"column:profile_id;type:varchar(64);primaryKey" json:"profile_id"`
	Revision            int       `gorm:"column:revision;primaryKey" json:"revision"`
	ContentSHA256       string    `gorm:"column:content_sha256;type:varchar(64);not null;default:'';index" json:"content_sha256"`
	PrimaryModelID      string    `gorm:"column:primary_model_id;type:varchar(128);not null;default:''" json:"primary_model_id"`
	QueryModelID        string    `gorm:"column:query_model_id;type:varchar(128);not null;default:''" json:"query_model_id,omitempty"`
	Temperature         float64   `gorm:"column:temperature;not null;default:0.7" json:"temperature"`
	MaxCompletionTokens int       `gorm:"column:max_completion_tokens;not null;default:0" json:"max_completion_tokens"`
	ReasoningEffort     string    `gorm:"column:reasoning_effort;type:varchar(32);not null;default:''" json:"reasoning_effort,omitempty"`
	LLMCallTimeoutSec   int       `gorm:"column:llm_call_timeout_sec;not null;default:0" json:"llm_call_timeout_sec,omitempty"`
	RoutingPolicyJSON   string    `gorm:"column:routing_policy;type:text;not null;default:'{}'" json:"-"`
	CreatedBy           string    `gorm:"column:created_by;type:varchar(64);not null;default:''" json:"created_by,omitempty"`
	CreatedAt           time.Time `gorm:"column:created_at" json:"created_at"`

	// Decoded convenience field for HTTP JSON responses.
	RoutingPolicy *ModelRoutingPolicy `gorm:"-" json:"routing_policy,omitempty"`
}

func (ModelProfileRevision) TableName() string { return "model_profile_revisions" }

// EncodeFields serializes RoutingPolicy into RoutingPolicyJSON and refreshes ContentSHA256.
func (r *ModelProfileRevision) EncodeFields() {
	if r == nil {
		return
	}
	if r.RoutingPolicy != nil {
		if b, err := json.Marshal(r.RoutingPolicy); err == nil {
			r.RoutingPolicyJSON = string(b)
		}
	}
	if strings.TrimSpace(r.RoutingPolicyJSON) == "" {
		r.RoutingPolicyJSON = "{}"
	}
	r.ContentSHA256 = r.ComputeContentSHA256()
}

// DecodeFields hydrates RoutingPolicy from RoutingPolicyJSON.
func (r *ModelProfileRevision) DecodeFields() {
	if r == nil {
		return
	}
	raw := strings.TrimSpace(r.RoutingPolicyJSON)
	if raw == "" || raw == "{}" || raw == "null" {
		r.RoutingPolicy = nil
		return
	}
	var rp ModelRoutingPolicy
	if err := json.Unmarshal([]byte(raw), &rp); err == nil {
		if rp.Enabled || rp.EscalationModelID != "" || rp.EscalationEffort != "" || len(rp.TriggerConditions) > 0 {
			r.RoutingPolicy = &rp
		}
	}
}

// ComputeContentSHA256 returns the deterministic SHA-256 digest of the revision payload.
func (r *ModelProfileRevision) ComputeContentSHA256() string {
	if r == nil {
		return ""
	}
	canonical := struct {
		PrimaryModelID      string              `json:"primary_model_id"`
		QueryModelID        string              `json:"query_model_id,omitempty"`
		Temperature         float64             `json:"temperature"`
		MaxCompletionTokens int                 `json:"max_completion_tokens"`
		ReasoningEffort     string              `json:"reasoning_effort,omitempty"`
		LLMCallTimeoutSec   int                 `json:"llm_call_timeout_sec,omitempty"`
		RoutingPolicy       *ModelRoutingPolicy `json:"routing_policy,omitempty"`
	}{
		PrimaryModelID:      strings.TrimSpace(r.PrimaryModelID),
		QueryModelID:        strings.TrimSpace(r.QueryModelID),
		Temperature:         r.Temperature,
		MaxCompletionTokens: r.MaxCompletionTokens,
		ReasoningEffort:     strings.TrimSpace(r.ReasoningEffort),
		LLMCallTimeoutSec:   r.LLMCallTimeoutSec,
		RoutingPolicy:       r.RoutingPolicy,
	}
	raw, _ := json.Marshal(canonical)
	return SHA256Hex(string(raw))
}

// ModelProfileDetail combines a ModelProfile pointer with its current revision for API responses.
type ModelProfileDetail struct {
	ModelProfile
	Current *ModelProfileRevision `json:"current,omitempty"`
}

// ModelProfilePayload carries the versioned fields for creating or updating a ModelProfile.
type ModelProfilePayload struct {
	Name                string              `json:"name"`
	Description         string              `json:"description,omitempty"`
	PrimaryModelID      string              `json:"primary_model_id"`
	QueryModelID        string              `json:"query_model_id,omitempty"`
	Temperature         *float64            `json:"temperature,omitempty"`
	MaxCompletionTokens int                 `json:"max_completion_tokens"`
	ReasoningEffort     string              `json:"reasoning_effort,omitempty"`
	LLMCallTimeoutSec   int                 `json:"llm_call_timeout_sec,omitempty"`
	RoutingPolicy       *ModelRoutingPolicy `json:"routing_policy,omitempty"`
}

// RetrievalProfile is the mutable pointer row in retrieval_profiles; immutable settings live in
// retrieval_profile_revisions (append-only, never updated in place).
type RetrievalProfile struct {
	ID              string         `gorm:"column:id;type:varchar(64);primaryKey" json:"id"`
	TenantID        uint64         `gorm:"column:tenant_id;not null;default:0;index" json:"tenant_id"`
	Name            string         `gorm:"column:name;type:varchar(255);not null" json:"name"`
	Description     string         `gorm:"column:description;type:text;not null;default:''" json:"description"`
	CurrentRevision int            `gorm:"column:current_revision;not null;default:1" json:"current_revision"`
	CreatedBy       string         `gorm:"column:created_by;type:varchar(64);not null;default:''" json:"created_by,omitempty"`
	CreatedAt       time.Time      `gorm:"column:created_at" json:"created_at"`
	UpdatedAt       time.Time      `gorm:"column:updated_at" json:"updated_at"`
	DeletedAt       gorm.DeletedAt `gorm:"column:deleted_at;index" json:"deleted_at,omitempty"`
}

func (RetrievalProfile) TableName() string { return "retrieval_profiles" }

// RetrievalProfileRevision is an immutable append-only revision row in retrieval_profile_revisions.
type RetrievalProfileRevision struct {
	ProfileID                string    `gorm:"column:profile_id;type:varchar(64);primaryKey" json:"profile_id"`
	Revision                 int       `gorm:"column:revision;primaryKey" json:"revision"`
	ContentSHA256            string    `gorm:"column:content_sha256;type:varchar(64);not null;default:'';index" json:"content_sha256"`
	Strategy                 string    `gorm:"column:strategy;type:varchar(32);not null;default:'chunk_rag'" json:"strategy"`
	RerankModelID            string    `gorm:"column:rerank_model_id;type:varchar(128);not null;default:''" json:"rerank_model_id,omitempty"`
	AllowSearchWithoutRerank bool      `gorm:"column:allow_search_without_rerank;not null;default:false" json:"allow_search_without_rerank"`
	EmbeddingTopK            int       `gorm:"column:embedding_top_k;not null;default:10" json:"embedding_top_k"`
	KeywordThreshold         float64   `gorm:"column:keyword_threshold;not null;default:0.3" json:"keyword_threshold"`
	VectorThreshold          float64   `gorm:"column:vector_threshold;not null;default:0.5" json:"vector_threshold"`
	RerankTopK               int       `gorm:"column:rerank_top_k;not null;default:5" json:"rerank_top_k"`
	RerankThreshold          float64   `gorm:"column:rerank_threshold;not null;default:0.5" json:"rerank_threshold"`
	FAQPriorityEnabled       bool      `gorm:"column:faq_priority_enabled;not null;default:true" json:"faq_priority_enabled"`
	FAQDirectAnswerThreshold float64   `gorm:"column:faq_direct_answer_threshold;not null;default:0.9" json:"faq_direct_answer_threshold"`
	FAQScoreBoost            float64   `gorm:"column:faq_score_boost;not null;default:1.2" json:"faq_score_boost"`
	EnableQueryExpansion     bool      `gorm:"column:enable_query_expansion;not null;default:true" json:"enable_query_expansion"`
	EnableRewrite            bool      `gorm:"column:enable_rewrite;not null;default:true" json:"enable_rewrite"`
	BoundaryStrategy         string    `gorm:"column:boundary_strategy;type:varchar(32);not null;default:''" json:"boundary_strategy,omitempty"`
	FallbackStrategy         string    `gorm:"column:fallback_strategy;type:varchar(32);not null;default:'model'" json:"fallback_strategy"`
	FallbackResponse         string    `gorm:"column:fallback_response;type:text;not null;default:''" json:"fallback_response,omitempty"`
	CitationEnabled          bool      `gorm:"column:citation_enabled;not null;default:true" json:"citation_enabled"`
	CreatedBy                string    `gorm:"column:created_by;type:varchar(64);not null;default:''" json:"created_by,omitempty"`
	CreatedAt                time.Time `gorm:"column:created_at" json:"created_at"`
}

func (RetrievalProfileRevision) TableName() string { return "retrieval_profile_revisions" }

// ComputeContentSHA256 returns the deterministic SHA-256 digest of the retrieval revision payload.
func (r *RetrievalProfileRevision) ComputeContentSHA256() string {
	if r == nil {
		return ""
	}
	canonical := struct {
		Strategy                 string  `json:"strategy"`
		RerankModelID            string  `json:"rerank_model_id,omitempty"`
		AllowSearchWithoutRerank bool    `json:"allow_search_without_rerank"`
		EmbeddingTopK            int     `json:"embedding_top_k"`
		KeywordThreshold         float64 `json:"keyword_threshold"`
		VectorThreshold          float64 `json:"vector_threshold"`
		RerankTopK               int     `json:"rerank_top_k"`
		RerankThreshold          float64 `json:"rerank_threshold"`
		FAQPriorityEnabled       bool    `json:"faq_priority_enabled"`
		FAQDirectAnswerThreshold float64 `json:"faq_direct_answer_threshold"`
		FAQScoreBoost            float64 `json:"faq_score_boost"`
		EnableQueryExpansion     bool    `json:"enable_query_expansion"`
		EnableRewrite            bool    `json:"enable_rewrite"`
		BoundaryStrategy         string  `json:"boundary_strategy,omitempty"`
		FallbackStrategy         string  `json:"fallback_strategy"`
		FallbackResponse         string  `json:"fallback_response,omitempty"`
		CitationEnabled          bool    `json:"citation_enabled"`
	}{
		Strategy:                 strings.TrimSpace(r.Strategy),
		RerankModelID:            strings.TrimSpace(r.RerankModelID),
		AllowSearchWithoutRerank: r.AllowSearchWithoutRerank,
		EmbeddingTopK:            r.EmbeddingTopK,
		KeywordThreshold:         r.KeywordThreshold,
		VectorThreshold:          r.VectorThreshold,
		RerankTopK:               r.RerankTopK,
		RerankThreshold:          r.RerankThreshold,
		FAQPriorityEnabled:       r.FAQPriorityEnabled,
		FAQDirectAnswerThreshold: r.FAQDirectAnswerThreshold,
		FAQScoreBoost:            r.FAQScoreBoost,
		EnableQueryExpansion:     r.EnableQueryExpansion,
		EnableRewrite:            r.EnableRewrite,
		BoundaryStrategy:         strings.TrimSpace(r.BoundaryStrategy),
		FallbackStrategy:         strings.TrimSpace(r.FallbackStrategy),
		FallbackResponse:         r.FallbackResponse,
		CitationEnabled:          r.CitationEnabled,
	}
	raw, _ := json.Marshal(canonical)
	return SHA256Hex(string(raw))
}

// RetrievalProfileDetail combines a RetrievalProfile pointer with its current revision for API responses.
type RetrievalProfileDetail struct {
	RetrievalProfile
	Current *RetrievalProfileRevision `json:"current,omitempty"`
}

// RetrievalProfilePayload carries the versioned fields for creating or updating a RetrievalProfile.
type RetrievalProfilePayload struct {
	Name                     string   `json:"name"`
	Description              string   `json:"description,omitempty"`
	Strategy                 string   `json:"strategy,omitempty"`
	RerankModelID            string   `json:"rerank_model_id,omitempty"`
	AllowSearchWithoutRerank bool     `json:"allow_search_without_rerank"`
	EmbeddingTopK            *int     `json:"embedding_top_k,omitempty"`
	KeywordThreshold         *float64 `json:"keyword_threshold,omitempty"`
	VectorThreshold          *float64 `json:"vector_threshold,omitempty"`
	RerankTopK               *int     `json:"rerank_top_k,omitempty"`
	RerankThreshold          *float64 `json:"rerank_threshold,omitempty"`
	FAQPriorityEnabled       *bool    `json:"faq_priority_enabled,omitempty"`
	FAQDirectAnswerThreshold *float64 `json:"faq_direct_answer_threshold,omitempty"`
	FAQScoreBoost            *float64 `json:"faq_score_boost,omitempty"`
	EnableQueryExpansion     *bool    `json:"enable_query_expansion,omitempty"`
	EnableRewrite            *bool    `json:"enable_rewrite,omitempty"`
	BoundaryStrategy         string   `json:"boundary_strategy,omitempty"`
	FallbackStrategy         string   `json:"fallback_strategy,omitempty"`
	FallbackResponse         string   `json:"fallback_response,omitempty"`
	CitationEnabled          *bool    `json:"citation_enabled,omitempty"`
}

// ModelOverride holds pointer-typed per-agent overrides on top of a ModelProfile (§3.1).
// A nil pointer inherits the profile value; a non-nil pointer (including 0 / false / "")
// explicitly overrides it.
type ModelOverride struct {
	PrimaryModelID      *string  `yaml:"primary_model_id,omitempty" json:"primary_model_id,omitempty"`
	QueryModelID        *string  `yaml:"query_model_id,omitempty" json:"query_model_id,omitempty"`
	Temperature         *float64 `yaml:"temperature,omitempty" json:"temperature,omitempty"`
	MaxCompletionTokens *int     `yaml:"max_completion_tokens,omitempty" json:"max_completion_tokens,omitempty"`
	Thinking            *bool    `yaml:"thinking,omitempty" json:"thinking,omitempty"`
	ReasoningEffort     *string  `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
	LLMCallTimeoutSec   *int     `yaml:"llm_call_timeout_sec,omitempty" json:"llm_call_timeout_sec,omitempty"`
}

// RetrievalOverride holds pointer-typed per-agent overrides on top of a RetrievalProfile (§3.1).
// A nil pointer inherits the profile value; a non-nil pointer (including 0 / false / "")
// explicitly overrides it.
type RetrievalOverride struct {
	Strategy                 *string  `yaml:"strategy,omitempty" json:"strategy,omitempty"`
	RerankModelID            *string  `yaml:"rerank_model_id,omitempty" json:"rerank_model_id,omitempty"`
	AllowSearchWithoutRerank *bool    `yaml:"allow_search_without_rerank,omitempty" json:"allow_search_without_rerank,omitempty"`
	EmbeddingTopK            *int     `yaml:"embedding_top_k,omitempty" json:"embedding_top_k,omitempty"`
	KeywordThreshold         *float64 `yaml:"keyword_threshold,omitempty" json:"keyword_threshold,omitempty"`
	VectorThreshold          *float64 `yaml:"vector_threshold,omitempty" json:"vector_threshold,omitempty"`
	RerankTopK               *int     `yaml:"rerank_top_k,omitempty" json:"rerank_top_k,omitempty"`
	RerankThreshold          *float64 `yaml:"rerank_threshold,omitempty" json:"rerank_threshold,omitempty"`
	FAQPriorityEnabled       *bool    `yaml:"faq_priority_enabled,omitempty" json:"faq_priority_enabled,omitempty"`
	FAQDirectAnswerThreshold *float64 `yaml:"faq_direct_answer_threshold,omitempty" json:"faq_direct_answer_threshold,omitempty"`
	FAQScoreBoost            *float64 `yaml:"faq_score_boost,omitempty" json:"faq_score_boost,omitempty"`
	EnableQueryExpansion     *bool    `yaml:"enable_query_expansion,omitempty" json:"enable_query_expansion,omitempty"`
	EnableRewrite            *bool    `yaml:"enable_rewrite,omitempty" json:"enable_rewrite,omitempty"`
	BoundaryStrategy         *string  `yaml:"boundary_strategy,omitempty" json:"boundary_strategy,omitempty"`
	FallbackStrategy         *string  `yaml:"fallback_strategy,omitempty" json:"fallback_strategy,omitempty"`
	FallbackResponse         *string  `yaml:"fallback_response,omitempty" json:"fallback_response,omitempty"`
	CitationEnabled          *bool    `yaml:"citation_enabled,omitempty" json:"citation_enabled,omitempty"`
}
