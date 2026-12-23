package opsinspect

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func boolPtr(v bool) *bool { return &v }

func TestResolvePolicyPresetsAndOverrides(t *testing.T) {
	off := ResolvePolicy("", nil)
	if off.Enabled {
		t.Fatalf("expected empty ops_mode to be disabled")
	}

	qa := ResolvePolicy(OpsModeQAOnly, nil)
	if !qa.Enabled || qa.BlockIMDM || !qa.GroupSharedSession || qa.BlockDirectKBWrite ||
		qa.RequireONESProject || qa.RequireONESTicket || qa.RequireNPCEndpoint ||
		qa.EnableReadonlySSH || qa.EnableKBConflictReport || !qa.RelaxQAGuard ||
		qa.TicketSwitchMode != TicketSwitchAuto || qa.PersistWorkspace || qa.NeedsOpsContext() {
		t.Fatalf("unexpected decoupled qa_only preset: %+v", qa)
	}

	rd := ResolvePolicy(OpsModeRemoteDebug, nil)
	if !rd.Enabled || !rd.BlockIMDM || !rd.BlockDirectKBWrite || !rd.RequireONESProject || !rd.RequireONESTicket ||
		!rd.RequireNPCEndpoint || !rd.EnableReadonlySSH || !rd.EnableKBConflictReport || rd.RelaxQAGuard ||
		!rd.PersistWorkspace || rd.TicketSwitchMode != TicketSwitchManualReset || !rd.NeedsOpsContext() {
		t.Fatalf("unexpected remote_debug preset: %+v", rd)
	}

	custom := ResolvePolicy(OpsModeCustom, &types.OpsPolicy{
		BlockIMDM:          boolPtr(false),
		RequireNPCEndpoint: boolPtr(false),
		EnableReadonlySSH:  boolPtr(true),
		TicketSwitchMode:   TicketSwitchAuto,
		PersistWorkspace:   boolPtr(false),
		DMBlockedMessage:   "自定义私聊拦截提示",
	})
	if !custom.Enabled || custom.BlockIMDM || custom.RequireNPCEndpoint || !custom.EnableReadonlySSH ||
		custom.TicketSwitchMode != TicketSwitchAuto || custom.PersistWorkspace || !custom.NeedsOpsContext() ||
		custom.EffectiveBotRole() != OpsModeRemoteDebug {
		t.Fatalf("unexpected custom policy resolution: %+v", custom)
	}
}

func TestApplyPromptWithOpsContext(t *testing.T) {
	tc := &TurnContext{
		OpsMode: OpsModeRemoteDebug,
		Context: &OpsIncidentContext{
			ProjectName:      "XBROTHER-项目A",
			TicketNo:         "ONES-9001",
			Endpoint:         "192.168.20.157:20010",
			DeployMode:       "single",
			WorkspaceRelPath: "XBROTHER-项目A/ONES-9001",
		},
	}

	// 1. Placeholder substitution
	rendered := ApplyPromptWithOpsContext("自定义规则\n{{ops_context}}\n结束", tc)
	if strings.Contains(rendered, OpsContextPlaceholder) {
		t.Fatalf("expected placeholder to be substituted: %s", rendered)
	}
	if !strings.Contains(rendered, "XBROTHER-项目A") || !strings.Contains(rendered, "192.168.20.157:20010") {
		t.Fatalf("expected live context in rendered prompt: %s", rendered)
	}

	// 2. Non-empty prompt without placeholder appends factual runtime block only (no hardcoded duplicate instructions)
	noPlaceholder := ApplyPromptWithOpsContext("你是一个极简排查助手。", tc)
	if !strings.Contains(noPlaceholder, "XBROTHER-项目A") || strings.Contains(noPlaceholder, "两段式 Markdown") {
		t.Fatalf("expected factual context only without hardcoded rules: %s", noPlaceholder)
	}

	// 3. Nil TurnContext cleans up placeholder cleanly
	standalone := ApplyPromptWithOpsContext("规则\n{{ops_context}}", nil)
	if strings.Contains(standalone, OpsContextPlaceholder) || !strings.Contains(standalone, "未绑定群工单上下文") {
		t.Fatalf("expected clean fallback for nil TurnContext: %s", standalone)
	}
}

func TestPrepareIMTurnHonorsCustomPolicyOverrides(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", "12345678901234567890123456789012")
	db := openTestOpsDB(t)
	svc, err := NewServiceWithRoot(db, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	ctx := context.Background()

	// Custom DM blocked message
	res, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "dm-1",
		ChatType: "direct",
		UserID:   "u1",
		OpsMode:  OpsModeQAOnly,
		OpsPolicy: &types.OpsPolicy{
			BlockIMDM:        boolPtr(true),
			DMBlockedMessage: "禁止私聊，请移步项目群！",
		},
		Content: "你好",
	})
	if err != nil {
		t.Fatalf("PrepareIMTurn DM error: %v", err)
	}
	if !res.Handled || res.Reply != "禁止私聊，请移步项目群！" {
		t.Fatalf("expected custom DM blocked message, got: %+v", res)
	}

	// Auto ticket switch + optional NPC in custom policy with ONES tracking enabled
	polAuto := &types.OpsPolicy{
		RequireONESProject: boolPtr(true),
		RequireONESTicket:  boolPtr(true),
		PersistWorkspace:   boolPtr(true),
		TicketSwitchMode:   TicketSwitchAuto,
		RequireNPCEndpoint: boolPtr(false),
	}
	res1, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID:  1,
		ChatID:    "grp-auto",
		ChatType:  "group",
		UserID:    "u1",
		OpsMode:   OpsModeCustom,
		OpsPolicy: polAuto,
		Content:   "项目：测试项目\n编号：T-100\n问题：第一次排查",
	})
	if err != nil || res1.Handled {
		t.Fatalf("expected first ticket to proceed, err=%v res=%+v", err, res1)
	}

	res2, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID:  1,
		ChatID:    "grp-auto",
		ChatType:  "group",
		UserID:    "u1",
		OpsMode:   OpsModeCustom,
		OpsPolicy: polAuto,
		Content:   "项目：测试项目\n编号：T-200\n问题：自动切换新工单",
	})
	if err != nil || res2.Handled {
		t.Fatalf("expected auto ticket switch to proceed without blocking, err=%v res=%+v", err, res2)
	}
	if res2.TurnCtx == nil || res2.TurnCtx.Context == nil || res2.TurnCtx.Context.TicketNo != "T-200" {
		t.Fatalf("expected active ticket switched to T-200, got: %+v", res2.TurnCtx)
	}

	// Independent qa_only default allows both DM and direct group Q&A without ONES/NPC requirements
	qaDM, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "dm-qa-free",
		ChatType: "direct",
		UserID:   "u1",
		OpsMode:  OpsModeQAOnly,
		Content:  "门禁模块日志路径在哪？",
	})
	if err != nil || qaDM.Handled || qaDM.TurnCtx != nil {
		t.Fatalf("expected independent qa_only DM to pass straight through without ops context, got %+v err=%v", qaDM, err)
	}
	qaGrp, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "grp-qa-free",
		ChatType: "group",
		UserID:   "u1",
		OpsMode:  OpsModeQAOnly,
		Content:  "门禁模块启动失败怎么查？",
	})
	if err != nil || qaGrp.Handled || qaGrp.TurnCtx != nil {
		t.Fatalf("expected independent qa_only group question to pass without requiring ONES/NPC, got %+v err=%v", qaGrp, err)
	}
}
