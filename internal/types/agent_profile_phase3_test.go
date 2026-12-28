package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDualReadProfileAndPointerZeroOverrides(t *testing.T) {
	modelRev := &ModelProfileRevision{
		ProfileID:           "mp-ops",
		Revision:            3,
		PrimaryModelID:      "model-flagship",
		QueryModelID:        "model-query",
		Temperature:         0.7,
		MaxCompletionTokens: 4096,
		ReasoningEffort:     "high",
		LLMCallTimeoutSec:   120,
	}
	retrievalRev := &RetrievalProfileRevision{
		ProfileID:                "rp-hybrid",
		Revision:                 2,
		Strategy:                 RetrievalStrategyHybridRAGWiki,
		RerankModelID:            "rerank-v2",
		AllowSearchWithoutRerank: true,
		EmbeddingTopK:            20,
		KeywordThreshold:         0.4,
		VectorThreshold:          0.6,
		RerankTopK:               8,
		RerankThreshold:          0.5,
		FAQPriorityEnabled:       true,
		FAQDirectAnswerThreshold: 0.9,
		FAQScoreBoost:            1.3,
		EnableQueryExpansion:     true,
		EnableRewrite:            true,
		BoundaryStrategy:         BoundaryStrategyHelpfulClues,
		FallbackStrategy:         "model",
		CitationEnabled:          true,
	}

	// Explicit zero-value overrides MUST override non-zero profile values (§3.1).
	zeroTemp := 0.0
	zeroTokens := 0
	effortOff := "off"
	falseVal := false
	zeroThreshold := 0.0
	emptyBoundary := ""

	agent := &CustomAgent{
		ID: "agent-phase3",
		Config: CustomAgentConfig{
			AgentMode:          AgentModeSmartReasoning,
			ModelProfileID:     "mp-ops",
			RetrievalProfileID: "rp-hybrid",
			CapabilityPackIDs:  []string{CapabilityPackOpsReadonlySSH, CapabilityPackKBConflictFeedback},
			// Legacy inline values should be ignored when profiles are bound.
			ModelID:         "legacy-inline-model",
			RerankModelID:   "legacy-inline-rerank",
			Temperature:     0.9,
			EmbeddingTopK:   5,
			KBSelectionMode: "selected",
			KnowledgeBases:  []string{"kb-1"},
			ModelOverride: &ModelOverride{
				Temperature:         &zeroTemp,
				MaxCompletionTokens: &zeroTokens,
				ReasoningEffort:     &effortOff,
			},
			RetrievalOverride: &RetrievalOverride{
				AllowSearchWithoutRerank: &falseVal,
				FAQPriorityEnabled:       &falseVal,
				EnableQueryExpansion:     &falseVal,
				CitationEnabled:          &falseVal,
				VectorThreshold:          &zeroThreshold,
				BoundaryStrategy:         &emptyBoundary,
			},
		},
	}

	snap := ResolveEffectiveConfigWithProfiles(EffectiveConfigInput{
		Agent:           agent,
		KBIDs:           []string{"kb-1"},
		Tools:           []string{"ops_readonly_ssh", "ops_preflight_triage"},
		AssembledPrompt: "system prompt",
		AccessLevel:     AssistantAccessReadOnly,
	}, modelRev, retrievalRev)

	// Immutable refs recorded as "<id>@<rev>".
	require.Equal(t, "mp-ops@3", snap.Refs.ModelProfile)
	require.Equal(t, "rp-hybrid@2", snap.Refs.RetrievalProfile)
	require.Equal(t, []string{CapabilityPackKBConflictFeedback, CapabilityPackOpsReadonlySSH}, snap.Refs.CapabilityPacks)

	// Model: inherited from profile where nil, explicitly overridden to zero where non-nil.
	require.Equal(t, "model-flagship", snap.Effective.Model.ModelID)
	require.Equal(t, "model-query", snap.Effective.Model.QueryUnderstandModelID)
	require.Equal(t, 0.0, snap.Effective.Model.Temperature)
	require.Equal(t, 0, snap.Effective.Model.MaxCompletionTokens)
	require.Equal(t, "off", snap.Effective.Model.ReasoningEffort)
	require.NotNil(t, snap.Effective.Model.Thinking)
	require.False(t, *snap.Effective.Model.Thinking)
	require.Equal(t, 120, snap.Effective.Model.LLMCallTimeout)

	// Retrieval: inherited from profile where nil, explicitly overridden to false/0/"" where non-nil.
	require.Equal(t, RetrievalStrategyHybridRAGWiki, snap.Effective.Retrieval.Strategy)
	require.Equal(t, "rerank-v2", snap.Effective.Retrieval.RerankModelID)
	require.False(t, snap.Effective.Retrieval.AllowSearchWithoutRerank)
	require.Equal(t, 20, snap.Effective.Retrieval.EmbeddingTopK)
	require.Equal(t, 0.0, snap.Effective.Retrieval.VectorThreshold)
	require.False(t, snap.Effective.Retrieval.FAQPriorityEnabled)
	require.False(t, snap.Effective.Retrieval.EnableQueryExpansion)
	require.True(t, snap.Effective.Retrieval.EnableRewrite)
	require.Equal(t, "", snap.Effective.Retrieval.BoundaryStrategy)
	require.False(t, snap.Effective.Retrieval.CitationEnabled)

	// Canonical JSON round-trip restores full snapshot + config_sha256.
	raw, err := snap.CanonicalJSON()
	require.NoError(t, err)
	var restored EffectiveConfigSnapshot
	require.NoError(t, json.Unmarshal([]byte(raw), &restored))
	require.Equal(t, snap.ConfigSHA256, restored.ConfigSHA256)
	require.Equal(t, "mp-ops@3", restored.Refs.ModelProfile)
	require.Equal(t, "rp-hybrid@2", restored.Refs.RetrievalProfile)
}

func TestDualReadFallbackToLegacyInlineConfig(t *testing.T) {
	legacyAgent := &CustomAgent{
		ID: "agent-legacy-inline",
		Config: CustomAgentConfig{
			AgentMode:       AgentModeQuickAnswer,
			ModelID:         "inline-model",
			RerankModelID:   "inline-rerank",
			Temperature:     0.3,
			EmbeddingTopK:   12,
			KBSelectionMode: "selected",
			KnowledgeBases:  []string{"kb-a"},
		},
	}
	snap1 := ResolveEffectiveConfig(EffectiveConfigInput{
		Agent:                    legacyAgent,
		KBIDs:                    []string{"kb-a"},
		AssembledPrompt:          "hello",
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         BoundaryStrategyHelpfulClues,
	})
	snap2 := ResolveEffectiveConfigWithProfiles(EffectiveConfigInput{
		Agent:                    legacyAgent,
		KBIDs:                    []string{"kb-a"},
		AssembledPrompt:          "hello",
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         BoundaryStrategyHelpfulClues,
	}, nil, nil)

	require.Equal(t, snap1.ConfigSHA256, snap2.ConfigSHA256)
	require.Empty(t, snap2.Refs.ModelProfile)
	require.Empty(t, snap2.Refs.RetrievalProfile)
	require.Equal(t, "inline-model", snap2.Effective.Model.ModelID)
	require.Equal(t, "inline-rerank", snap2.Effective.Retrieval.RerankModelID)
	require.Equal(t, 0.3, snap2.Effective.Model.Temperature)
	require.Equal(t, 12, snap2.Effective.Retrieval.EmbeddingTopK)
	require.True(t, snap2.Effective.Retrieval.AllowSearchWithoutRerank)
	require.Equal(t, BoundaryStrategyHelpfulClues, snap2.Effective.Retrieval.BoundaryStrategy)
}

func TestCapabilityPackRegistryAndValidation(t *testing.T) {
	packs := ListCapabilityPacks()
	require.GreaterOrEqual(t, len(packs), 3)

	sshPack, ok := GetCapabilityPack(CapabilityPackOpsReadonlySSH)
	require.True(t, ok)
	require.True(t, sshPack.ForcesReAct)
	require.True(t, sshPack.RequiresContext)
	require.True(t, sshPack.WorkspacePersist)
	require.Equal(t, []string{"ops_preflight_triage", "ops_readonly_ssh"}, sshPack.Tools)
	require.NotNil(t, sshPack.ContextGate)
	require.Equal(t, "ones_npc_parser", sshPack.ContextGate.ExtractorID)

	daPack, ok := GetCapabilityPack(CapabilityPackDataAnalysis)
	require.True(t, ok)
	require.True(t, daPack.ForcesReAct)
	require.Equal(t, []string{"data_schema", "data_analysis"}, daPack.Tools)

	// ForcesReAct rejects quick-answer.
	err := ValidateCapabilityPacks(CustomAgentConfig{
		AgentMode:         AgentModeQuickAnswer,
		CapabilityPackIDs: []string{CapabilityPackDataAnalysis},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "smart-reasoning")

	// ForcesReAct accepts smart-reasoning.
	require.NoError(t, ValidateCapabilityPacks(CustomAgentConfig{
		AgentMode:         AgentModeSmartReasoning,
		CapabilityPackIDs: []string{CapabilityPackDataAnalysis},
	}))

	// kb-conflict-feedback enforces D2 single-KB constraint.
	err = ValidateCapabilityPacks(CustomAgentConfig{
		AgentMode:         AgentModeSmartReasoning,
		CapabilityPackIDs: []string{CapabilityPackKBConflictFeedback},
		KBSelectionMode:   "selected",
		KnowledgeBases:    []string{"kb-1", "kb-2"},
	})
	require.Error(t, err)

	require.NoError(t, ValidateCapabilityPacks(CustomAgentConfig{
		AgentMode:         AgentModeSmartReasoning,
		CapabilityPackIDs: []string{CapabilityPackKBConflictFeedback},
		KBSelectionMode:   "selected",
		KnowledgeBases:    []string{"kb-1"},
	}))

	// Unknown pack ID is rejected.
	err = ValidateCapabilityPacks(CustomAgentConfig{
		AgentMode:         AgentModeSmartReasoning,
		CapabilityPackIDs: []string{"non-existent-pack"},
	})
	require.Error(t, err)
}
