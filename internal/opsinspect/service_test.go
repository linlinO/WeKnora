package opsinspect

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

func openTestOpsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&OpsTenantSettings{}, &OpsIncidentContext{}, &types.AnswerFeedback{}, &types.AuditLog{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	return db
}

func TestServiceDMInterceptSharedContextManualSwitchAndConflict(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", "12345678901234567890123456789012")

	db := openTestOpsDB(t)
	root := t.TempDir()
	svc, err := NewServiceWithRoot(db, root)
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	ctx := context.Background()

	// 1. Settings save encrypts password & never returns plaintext
	sum, err := svc.SaveSettings(ctx, 1, "admin-1", OpsSettingsUpdateRequest{
		DefaultSSHUser:     "opsuser",
		DefaultSSHPassword: "MySSHPassword!",
		DefaultSSHPort:     2222,
		AllowedCIDRs:       "192.168.20.0/24",
		MaxSSHCallsSingle:  12,
		MaxSSHCallsMulti:   20,
	})
	if err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	if !sum.PasswordConfigured || sum.DefaultSSHUser != "opsuser" || sum.DefaultSSHPort != 2222 {
		t.Fatalf("unexpected settings summary: %+v", sum)
	}
	rawSettings, err := svc.GetSettings(ctx, 1)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if !strings.HasPrefix(rawSettings.DefaultSSHPasswordEnc, "enc:v1:") {
		t.Fatalf("expected encrypted password in DB, got %q", rawSettings.DefaultSSHPasswordEnc)
	}

	// 2. WeCom DM is intercepted
	dmRes, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "dm-user-1",
		ChatType: "direct",
		OpsMode:  OpsModeQAOnly,
		Content:  "告警怎么排查？",
	})
	if err != nil || !dmRes.Handled || !strings.Contains(dmRes.Reply, "私聊") {
		t.Fatalf("expected DM intercept, got %+v err=%v", dmRes, err)
	}

	// 3. QA bot in group receives ONES info (via URL ticket fallback) -> creates shared context + dir
	qaRes, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID:   1,
		ChatID:     "group-alpha",
		ChatType:   "group",
		SessionID:  "sess-qa-1",
		UserID:     "u-alice",
		SenderName: "Alice",
		OpsMode:    OpsModeQAOnly,
		Content:    "项目：华南项目\n工单链接：https://ones.example.com/project/#/team/t1/task/T-9001\n这个模块报错怎么看？",
	})
	if err != nil {
		t.Fatalf("PrepareIMTurn qa: %v", err)
	}
	if qaRes.Handled || qaRes.TurnCtx == nil || qaRes.TurnCtx.Context.TicketNo != "T-9001" {
		t.Fatalf("expected qa turn ready with T-9001, got %+v", qaRes)
	}
	if err := svc.RecordAssistantTurn(ctx, qaRes.TurnCtx, "根据知识库，可检查 /opt/log/xanole.log。"); err != nil {
		t.Fatalf("RecordAssistantTurn qa: %v", err)
	}

	// 4. Remote Debug bot in SAME group immediately sees ONES context, only asks for NPC!
	rdMissing, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "group-alpha",
		ChatType: "group",
		UserID:   "u-bob",
		OpsMode:  OpsModeRemoteDebug,
		Content:  "帮我连上去查下日志",
	})
	if err != nil || !rdMissing.Handled || !strings.Contains(rdMissing.Reply, "NPC") || !strings.Contains(rdMissing.Reply, "T-9001") {
		t.Fatalf("expected remote_debug missing NPC prompt referencing shared T-9001, got %+v err=%v", rdMissing, err)
	}

	// 5. User provides ONLY NPC address -> remote_debug now ready and shares the SAME directory!
	rdReady, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID:        1,
		ChatID:          "group-alpha",
		ChatType:        "group",
		SessionID:       "sess-rd-1",
		UserID:          "u-bob",
		SenderName:      "Bob",
		AgentID:         "agent-rd",
		KnowledgeBaseID: "kb-ops-1",
		OpsMode:         OpsModeRemoteDebug,
		Content:         "NPC：192.168.20.157:20010",
	})
	if err != nil || rdReady.Handled || rdReady.TurnCtx == nil {
		t.Fatalf("expected remote_debug ready, got %+v err=%v", rdReady, err)
	}
	if rdReady.TurnCtx.Context.WorkspaceRelPath != "华南项目/T-9001" {
		t.Fatalf("expected shared workspace 华南项目/T-9001, got %q", rdReady.TurnCtx.Context.WorkspaceRelPath)
	}

	// 6. Remote Debug bot reports KB conflict -> creates answer_feedback + kb_conflicts.jsonl
	fbID, err := svc.ReportKBConflict(ctx, rdReady.TurnCtx, KBConflictInput{
		ConflictSummary: "日志路径与知识库不符",
		KBClaim:         "知识库写日志位于 /var/log/xanole.log",
		LiveEvidence:    "ls /opt/log/xanole.log 存在且持续写入，/var/log/xanole.log 不存在",
		SuggestedFix:    "将知识库文档中的日志路径修正为 /opt/log/xanole.log",
	})
	if err != nil || fbID == "" {
		t.Fatalf("ReportKBConflict failed: fbID=%q err=%v", fbID, err)
	}
	var fb types.AnswerFeedback
	if err := db.First(&fb, "id = ?", fbID).Error; err != nil {
		t.Fatalf("expected answer_feedback row: %v", err)
	}
	if fb.Source != "ops_conflict" || fb.Status != types.AnswerFeedbackPending || fb.Rating != types.AnswerFeedbackNotUseful {
		t.Fatalf("unexpected feedback record: %+v", fb)
	}
	if _, err := os.Stat(filepath.Join(root, "华南项目", "T-9001", "kb_conflicts.jsonl")); err != nil {
		t.Fatalf("expected kb_conflicts.jsonl: %v", err)
	}

	// 7. New ticket in same group without manual reset is BLOCKED
	blocked, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "group-alpha",
		ChatType: "group",
		OpsMode:  OpsModeQAOnly,
		Content:  "项目：华南项目\n编号：T-9002\n新问题",
	})
	if err != nil || !blocked.Handled || !strings.Contains(blocked.Reply, "/ops reset") {
		t.Fatalf("expected manual switch block, got %+v err=%v", blocked, err)
	}

	// 8. Manual /ops reset switches cleanly while preserving old directory
	switched, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID: 1,
		ChatID:   "group-alpha",
		ChatType: "group",
		OpsMode:  OpsModeQAOnly,
		Content:  "/ops reset 项目：华南项目\n编号：T-9002\n新问题排查",
	})
	if err != nil || switched.Handled || switched.TurnCtx == nil || switched.TurnCtx.Context.TicketNo != "T-9002" {
		t.Fatalf("expected reset+bind T-9002, got %+v err=%v", switched, err)
	}
	if _, err := os.Stat(filepath.Join(root, "华南项目", "T-9001", "messages.jsonl")); err != nil {
		t.Fatalf("old ticket directory must be preserved after reset: %v", err)
	}
}
