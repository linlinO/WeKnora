package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

func TestOpsInspectToolsBehavior(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&opsinspect.OpsTenantSettings{}, &opsinspect.OpsIncidentContext{}, &types.AnswerFeedback{}, &types.AuditLog{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	svc, err := opsinspect.NewServiceWithRoot(db, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}

	// 1. Without TurnContext (e.g. Web UI), SSH tools return friendly guidance instead of panicking
	sshTool := NewOpsReadonlySSHTool(svc)
	res, err := sshTool.Execute(context.Background(), json.RawMessage(`{"command":"ps -ef"}`))
	if err != nil || res.Success || !strings.Contains(res.Error, "NPC") {
		t.Fatalf("expected friendly NPC missing error, got res=%+v err=%v", res, err)
	}

	// 2. ReportKBConflict works both with and without TurnContext
	conflictTool := NewOpsReportKBConflictTool(svc)
	ctx := opsinspect.WithTurnContext(context.Background(), &opsinspect.TurnContext{
		TenantID:        1,
		ChatID:          "grp-1",
		SessionID:       "sess-1",
		UserID:          "u-1",
		AgentID:         "agent-rd",
		OpsMode:         opsinspect.OpsModeRemoteDebug,
		TraceID:         "trace-1",
		KnowledgeBaseID: "kb-1",
		Context: &opsinspect.OpsIncidentContext{
			ProjectName: "测试项目",
			TicketNo:    "T-100",
			ONES:        opsinspect.ONESInfo{Project: "测试项目", TicketNo: "T-100"},
		},
	})
	res, err = conflictTool.Execute(ctx, json.RawMessage(`{
		"conflict_summary": "重启方式描述过时",
		"kb_claim": "使用 service xanole status",
		"live_evidence": "容器化环境通过 docker ps 查看 xanole 容器",
		"suggested_fix": "补充容器化部署的检查命令"
	}`))
	if err != nil || !res.Success || !strings.Contains(res.Output, "回答反馈") {
		t.Fatalf("expected conflict report success, got res=%+v err=%v", res, err)
	}
}
