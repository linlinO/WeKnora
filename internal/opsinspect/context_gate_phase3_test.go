package opsinspect

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/types"
)

// mockOrderExtractor demonstrates adding a 3rd tool-bot type ("order-lookup")
// with zero changes to CustomAgentConfig or im/ops_inspect.go routing.
type mockOrderExtractor struct{}

var (
	mockOrderIDRe = regexp.MustCompile(`(?i)ORD-\d{4,10}`)
	mockTierRe    = regexp.MustCompile(`(?i)tier\s*[:=]\s*(vip|standard|enterprise)`)
)

func (e *mockOrderExtractor) ID() string { return "order_parser" }

func (e *mockOrderExtractor) Extract(input SlotExtractInput) (map[string]any, string) {
	slots := make(map[string]any)
	text := input.Content + "\n" + input.QuoteContent
	if m := mockOrderIDRe.FindString(text); m != "" {
		slots["order_id"] = strings.ToUpper(m)
	}
	if m := mockTierRe.FindStringSubmatch(text); len(m) == 2 {
		slots["customer_tier"] = strings.ToLower(m[1])
	}
	return slots, input.Content
}

func (e *mockOrderExtractor) FormatSlot(slot string, val any) string {
	switch slot {
	case "order_id":
		return "- **订单号**：" + formatSlotScalar(val)
	case "customer_tier":
		return "- **客户等级**：" + formatSlotScalar(val)
	default:
		return ""
	}
}

func TestThirdPartyCapabilityPackSlotExtractionAndPromptRendering(t *testing.T) {
	const packID = "order-lookup-test"
	const extractorID = "order_parser"

	types.RegisterCapabilityPack(&types.CapabilityPack{
		ID:              packID,
		Name:            "售后查单能力包",
		Tools:           []string{"order_query", "refund_status"},
		RequiresContext: true,
		ForcesReAct:     true,
		ContextGate: &types.ContextGateSpec{
			ExtractorID:          extractorID,
			RequiredSlots:        []string{"order_id", "customer_tier"},
			RenderSlots:          []string{"order_id", "customer_tier"},
			PrimarySlot:          "order_id",
			SwitchMode:           types.ContextSwitchModeManualReset,
			MissingSlotsTemplate: "请补充以下查单信息：{{missing}}",
			SwitchNoticeTemplate: "当前订单为 {{current}}，切换到 {{new}} 请先重置。",
		},
	})
	defer types.UnregisterCapabilityPack(packID)

	RegisterSlotExtractor(&mockOrderExtractor{})
	defer UnregisterSlotExtractor(extractorID)

	// 1. ValidateAgentConfig enforces ForcesReAct for the dynamically registered 3rd pack
	// without any changes to CustomAgentConfig!
	err := ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:         types.AgentModeQuickAnswer,
		CapabilityPackIDs: []string{packID},
	})
	require.Error(t, err)

	require.NoError(t, ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:         types.AgentModeSmartReasoning,
		CapabilityPackIDs: []string{packID},
	}))

	// 2. Missing slot is intercepted with rendered MissingSlotsTemplate.
	res1, err := EvaluateContextGate(context.Background(), nil, ContextGateEvalRequest{
		TenantID:          1,
		ChannelID:         "ch-1",
		ChatID:            "chat-1",
		AgentID:           "agent-order",
		CapabilityPackIDs: []string{packID},
		Content:           "帮我查下订单 ORD-20261234 的物流",
	})
	require.NoError(t, err)
	require.True(t, res1.Handled)
	require.Equal(t, []string{"customer_tier"}, res1.MissingSlots)
	require.Equal(t, "请补充以下查单信息：customer_tier", res1.Reply)

	// 3. Complete slots pass the gate and populate TurnContext for {{context.*}} rendering.
	res2, err := EvaluateContextGate(context.Background(), nil, ContextGateEvalRequest{
		TenantID:          1,
		ChannelID:         "ch-1",
		ChatID:            "chat-1",
		AgentID:           "agent-order",
		CapabilityPackIDs: []string{packID},
		Content:           "帮我查订单 ORD-20261234，tier=vip",
	})
	require.NoError(t, err)
	require.False(t, res2.Handled)
	require.NotNil(t, res2.TurnCtx)
	require.Equal(t, "ORD-20261234", res2.TurnCtx.Slots["order_id"])
	require.Equal(t, "vip", res2.TurnCtx.Slots["customer_tier"])

	// Inject a secret-like slot defensively to verify prompt rendering never leaks it.
	res2.TurnCtx.Slots["api_secret"] = "TOP_SECRET_VALUE"

	assembled := AssemblePrompt(PromptAssembleRequest{
		BasePrompt:  "当前订单={{context.order_id}}，客户等级={{context.customer_tier}}\n完整上下文：\n{{context.all}}\n兼容别名：\n{{ops_context}}",
		TurnContext: res2.TurnCtx,
	})
	require.Contains(t, assembled.Prompt, "当前订单=ORD-20261234，客户等级=vip")
	require.Contains(t, assembled.Prompt, "- **订单号**：ORD-20261234")
	require.Contains(t, assembled.Prompt, "- **客户等级**：vip")
	require.NotContains(t, assembled.Prompt, "TOP_SECRET_VALUE")
	require.NotEmpty(t, assembled.PromptSHA256)
}

func TestLegacyOpsContextAliasAndSlotPlaceholders(t *testing.T) {
	tc := &TurnContext{
		OpsMode: OpsModeRemoteDebug,
		Context: &OpsIncidentContext{
			ProjectName: "Z22018443",
			TicketNo:    "YF-15687",
			Endpoint:    "10.0.0.8:2222",
			LastCommands: []string{
				"df -h",
			},
		},
	}

	// Both {{ops_context}} and {{context.<slot>}} work seamlessly on legacy OpsIncidentContext.
	res := AssemblePrompt(PromptAssembleRequest{
		BasePrompt:  "项目={{context.project}} 单号={{context.ticket_no}} 入口={{context.npc_endpoint}}\n{{ops_context}}",
		TurnContext: tc,
	})
	require.Contains(t, res.Prompt, "项目=Z22018443 单号=YF-15687 入口=10.0.0.8:2222")
	require.Contains(t, res.Prompt, "10.0.0.8:2222")
	require.Contains(t, res.Prompt, "df -h")

	// RenderSlots selectively limits BuildRuntimeContextBlock output.
	tc.ExtractorID = ExtractorIDONESNPCParser
	tc.RenderSlots = []string{"project", "ticket_no"}
	block := BuildRuntimeContextBlock(tc)
	require.Contains(t, block, "Z22018443")
	require.Contains(t, block, "YF-15687")
	require.NotContains(t, block, "10.0.0.8:2222")
}
