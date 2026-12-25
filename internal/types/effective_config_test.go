package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsAgentModeSingleSourceOfTruth(t *testing.T) {
	yes := true

	// Quick-answer with remote_debug or ops tools is NO LONGER silently rewritten to ReAct.
	qaWithRemote := &CustomAgent{
		Config: CustomAgentConfig{
			AgentMode: AgentModeQuickAnswer,
			OpsMode:   "remote_debug",
			OpsPolicy: &OpsPolicy{
				EnableReadonlySSH:      &yes,
				EnableKBConflictReport: &yes,
			},
		},
	}
	require.False(t, qaWithRemote.IsAgentMode())

	// Only explicit smart-reasoning returns true.
	reactAgent := &CustomAgent{
		Config: CustomAgentConfig{
			AgentMode: AgentModeSmartReasoning,
		},
	}
	require.True(t, reactAgent.IsAgentMode())

	var nilAgent *CustomAgent
	require.False(t, nilAgent.IsAgentMode())
}

func TestGenericRetrievalAndBoundaryFields(t *testing.T) {
	// Ordinary non-ops agent can enable AllowSearchWithoutRerank and BoundaryStrategy directly.
	cfg := CustomAgentConfig{
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         BoundaryStrategyHelpfulClues,
	}
	require.NoError(t, cfg.ValidateBoundaryStrategy())
	require.True(t, cfg.EffectiveAllowSearchWithoutRerank(false))
	require.Equal(t, BoundaryStrategyHelpfulClues, cfg.EffectiveBoundaryStrategy(false))

	// Invalid boundary strategy is rejected.
	bad := CustomAgentConfig{BoundaryStrategy: "unknown_mode"}
	require.Error(t, bad.ValidateBoundaryStrategy())

	// Legacy ops compatibility: empty generic fields inherit ops flags.
	legacyOps := CustomAgentConfig{}
	require.True(t, legacyOps.EffectiveAllowSearchWithoutRerank(true))
	require.Equal(t, BoundaryStrategyHelpfulClues, legacyOps.EffectiveBoundaryStrategy(true))

	// Explicit BoundaryStrategy wins over legacy ops RelaxQAGuard.
	explicitStrict := CustomAgentConfig{BoundaryStrategy: BoundaryStrategyStrictRefuse}
	require.Equal(t, BoundaryStrategyStrictRefuse, explicitStrict.EffectiveBoundaryStrategy(true))
}

func TestResolveEffectiveConfigDeterministicAndCanonical(t *testing.T) {
	agent := &CustomAgent{
		ID: "agent-1",
		Config: CustomAgentConfig{
			AgentMode:       AgentModeSmartReasoning,
			ModelID:         "model-a",
			Temperature:     0.2,
			EmbeddingTopK:   10,
			SystemPromptID:  "ops_remote_debug",
			OpsMode:         "remote_debug",
			AccessLevel:     AssistantAccessReadOnly,
			KBSelectionMode: "selected",
			KnowledgeBases:  []string{"kb-1"},
		},
	}

	snap1 := ResolveEffectiveConfig(EffectiveConfigInput{
		Agent:                    agent,
		EffectiveModelID:         "model-a",
		KBIDs:                    []string{"kb-2", "kb-1"},
		Tools:                    []string{"ops_readonly_ssh", "search_knowledge", "ops_readonly_ssh"},
		AssembledPrompt:          "hello prompt",
		AccessLevel:              AssistantAccessReadOnly,
		CapabilityPacks:          []string{"kb-conflict-feedback", "ops-readonly-ssh"},
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         BoundaryStrategyStrictRefuse,
	})
	snap2 := ResolveEffectiveConfig(EffectiveConfigInput{
		Agent:                    agent,
		EffectiveModelID:         "model-a",
		KBIDs:                    []string{"kb-1", "kb-2"},
		Tools:                    []string{"search_knowledge", "ops_readonly_ssh"},
		AssembledPrompt:          "hello prompt",
		AccessLevel:              AssistantAccessReadOnly,
		CapabilityPacks:          []string{"ops-readonly-ssh", "kb-conflict-feedback"},
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         BoundaryStrategyStrictRefuse,
	})

	require.NotEmpty(t, snap1.ConfigSHA256)
	require.NotEmpty(t, snap1.PromptSHA256)
	require.Equal(t, snap1.ConfigSHA256, snap2.ConfigSHA256, "slice ordering must not change config_sha256")
	require.Equal(t, snap1.PromptSHA256, snap2.PromptSHA256)
	require.Equal(t, []string{"kb-1", "kb-2"}, snap1.Effective.KBIDs)
	require.Equal(t, []string{"ops_readonly_ssh", "search_knowledge"}, snap1.Effective.Tools)

	// Changing prompt changes both prompt_sha256 and config_sha256.
	snap3 := ResolveEffectiveConfig(EffectiveConfigInput{
		Agent:                    agent,
		EffectiveModelID:         "model-a",
		KBIDs:                    []string{"kb-1", "kb-2"},
		Tools:                    []string{"search_knowledge", "ops_readonly_ssh"},
		AssembledPrompt:          "modified prompt",
		AccessLevel:              AssistantAccessReadOnly,
		CapabilityPacks:          []string{"ops-readonly-ssh", "kb-conflict-feedback"},
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         BoundaryStrategyStrictRefuse,
	})
	require.NotEqual(t, snap1.PromptSHA256, snap3.PromptSHA256)
	require.NotEqual(t, snap1.ConfigSHA256, snap3.ConfigSHA256)

	meta := snap1.MetadataMap()
	require.Equal(t, "agent-1", meta["agent_id"])
	require.Equal(t, snap1.ConfigSHA256, meta["config_sha256"])
	require.Equal(t, snap1.PromptSHA256, meta["prompt_sha256"])
	require.NotNil(t, meta["config_refs"])
}
