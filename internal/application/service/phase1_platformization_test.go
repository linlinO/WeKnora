package service

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestOpsToolsNotRegisteredInUngatedWebSession(t *testing.T) {
	opsSvc, err := opsinspect.NewServiceWithRoot(nil, t.TempDir())
	require.NoError(t, err)
	svc := &agentService{opsInspectService: opsSvc}

	cfg := &types.AgentConfig{
		OpsMode:                  opsinspect.OpsModeRemoteDebug,
		KBSelectionMode:          "selected",
		ConfiguredKnowledgeBases: []string{"kb-single"},
		KnowledgeBases:           []string{"kb-single"},
		AssistantAccess:          types.AssistantAccessReadOnly,
	}

	// 1. Completely nil TurnContext (standard Web session) -> 0 ops tools registered
	reg1 := tools.NewToolRegistry()
	svc.registerOpsInspectTools(context.Background(), reg1, cfg)
	require.Empty(t, reg1.ListTools(), "Web session without TurnContext must not register ops_* tools")

	// 2. Web TurnContext with empty ONES and empty Endpoint (un-gated) -> 0 ops tools registered
	ungatedCtx := opsinspect.WithTurnContext(context.Background(), &opsinspect.TurnContext{
		TenantID: 1,
		OpsMode:  opsinspect.OpsModeRemoteDebug,
		Context:  &opsinspect.OpsIncidentContext{ChatType: "web"},
	})
	reg2 := tools.NewToolRegistry()
	svc.registerOpsInspectTools(ungatedCtx, reg2, cfg)
	require.Empty(t, reg2.ListTools(), "Web session without bound ONES/NPC gate must not register ops_* tools")
}

func TestOpsToolsRegisteredInReadOnlyWhenGatedAndSingleKB(t *testing.T) {
	opsSvc, err := opsinspect.NewServiceWithRoot(nil, t.TempDir())
	require.NoError(t, err)
	svc := &agentService{opsInspectService: opsSvc}

	gatedCtx := opsinspect.WithTurnContext(context.Background(), &opsinspect.TurnContext{
		TenantID:        1,
		OpsMode:         opsinspect.OpsModeRemoteDebug,
		KnowledgeBaseID: "kb-single",
		Context: &opsinspect.OpsIncidentContext{
			ProjectName: "ProjA",
			TicketNo:    "ONES-100",
			Endpoint:    "10.1.2.3:2200",
		},
	})

	// Valid single-KB agent in read_only mode -> all 3 ops tools registered
	cfgValid := &types.AgentConfig{
		OpsMode:                  opsinspect.OpsModeRemoteDebug,
		KBSelectionMode:          "selected",
		ConfiguredKnowledgeBases: []string{"kb-single"},
		KnowledgeBases:           []string{"kb-single"},
		AssistantAccess:          types.AssistantAccessReadOnly,
	}
	regValid := tools.NewToolRegistry()
	svc.registerOpsInspectTools(gatedCtx, regValid, cfgValid)
	require.ElementsMatch(t, []string{
		tools.ToolOpsPreflightTriage,
		tools.ToolOpsReadonlySSH,
		tools.ToolOpsReportKBConflict,
	}, regValid.ListTools())

	// Legacy agent violating D2 (2 KBs) -> SSH tools registered, ops_report_kb_conflict withheld
	cfgMultiKB := &types.AgentConfig{
		OpsMode:                  opsinspect.OpsModeRemoteDebug,
		KBSelectionMode:          "selected",
		ConfiguredKnowledgeBases: []string{"kb-1", "kb-2"},
		KnowledgeBases:           []string{"kb-1", "kb-2"},
		AssistantAccess:          types.AssistantAccessReadOnly,
	}
	regMulti := tools.NewToolRegistry()
	svc.registerOpsInspectTools(gatedCtx, regMulti, cfgMultiKB)
	require.ElementsMatch(t, []string{
		tools.ToolOpsPreflightTriage,
		tools.ToolOpsReadonlySSH,
	}, regMulti.ListTools())

	// Legacy agent violating D2 (0 KBs) -> ops_report_kb_conflict withheld
	cfgZeroKB := &types.AgentConfig{
		OpsMode:         opsinspect.OpsModeRemoteDebug,
		KBSelectionMode: "none",
		AssistantAccess: types.AssistantAccessReadOnly,
	}
	regZero := tools.NewToolRegistry()
	svc.registerOpsInspectTools(gatedCtx, regZero, cfgZeroKB)
	require.ElementsMatch(t, []string{
		tools.ToolOpsPreflightTriage,
		tools.ToolOpsReadonlySSH,
	}, regZero.ListTools())
}

func TestPlainQAAgentConfiguresBoundaryStrategyWithoutOpsMode(t *testing.T) {
	svc := &sessionService{}

	// 1. Ordinary agent with KnowledgeOnly + BoundaryStrategy=helpful_clues (no ops_mode) relaxes strict guard
	helpfulAgent := &types.CustomAgent{
		ID: "plain-helpful",
		Config: types.CustomAgentConfig{
			AgentMode:                types.AgentModeQuickAnswer,
			KnowledgeOnly:            true,
			AllowSearchWithoutRerank: true,
			BoundaryStrategy:         types.BoundaryStrategyHelpfulClues,
			FallbackStrategy:         string(types.FallbackStrategyModel),
			SystemPrompt:             "你是客服助手",
		},
	}
	cmHelpful := &types.ChatManage{}
	svc.applyAgentOverridesToChatManage(context.Background(), helpfulAgent, cmHelpful)
	require.Equal(t, types.BoundaryStrategyHelpfulClues, cmHelpful.BoundaryStrategy)
	require.True(t, cmHelpful.RelaxQAGuard)
	require.Equal(t, types.FallbackStrategyModel, cmHelpful.FallbackStrategy)
	require.NotContains(t, cmHelpful.SummaryConfig.Prompt, "仅依据本轮检索到的知识库内容")
	require.True(t, helpfulAgent.Config.EffectiveAllowSearchWithoutRerank(false))

	// 2. Ordinary agent with BoundaryStrategy=strict_refuse (no ops_mode) enforces strict grounding
	strictAgent := &types.CustomAgent{
		ID: "plain-strict",
		Config: types.CustomAgentConfig{
			AgentMode:        types.AgentModeQuickAnswer,
			BoundaryStrategy: types.BoundaryStrategyStrictRefuse,
			FallbackStrategy: string(types.FallbackStrategyModel),
			SystemPrompt:     "你是严格助手",
		},
	}
	cmStrict := &types.ChatManage{PipelineRequest: types.PipelineRequest{WebSearchEnabled: true}}
	svc.applyAgentOverridesToChatManage(context.Background(), strictAgent, cmStrict)
	require.Equal(t, types.BoundaryStrategyStrictRefuse, cmStrict.BoundaryStrategy)
	require.False(t, cmStrict.RelaxQAGuard)
	require.Equal(t, types.FallbackStrategyFixed, cmStrict.FallbackStrategy)
	require.False(t, cmStrict.WebSearchEnabled)
	require.Contains(t, cmStrict.SummaryConfig.Prompt, "仅依据本轮检索到的知识库内容")
}
