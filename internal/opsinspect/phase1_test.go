package opsinspect

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

func TestPromptTemplatesLoadedFromYAMLAndAPIUnchanged(t *testing.T) {
	payload := GetPromptTemplates()
	if payload.ContextPlaceholder != OpsContextPlaceholder {
		t.Fatalf("unexpected placeholder: %q", payload.ContextPlaceholder)
	}
	qa := payload.Templates[OpsModeQAOnly]
	rd := payload.Templates[OpsModeRemoteDebug]
	if !strings.Contains(qa, "知识库问答助手") {
		t.Fatalf("expected qa_only template loaded from ops_prompts.yaml, got: %q", qa)
	}
	if !strings.Contains(rd, "ops_preflight_triage") || !strings.Contains(rd, "{{ops_context}}") {
		t.Fatalf("expected remote_debug template loaded from ops_prompts.yaml, got: %q", rd)
	}
	if len(payload.PresetPolicies) != 3 || len(payload.ImmutableRedlines) == 0 {
		t.Fatalf("unexpected payload metadata: %+v", payload)
	}
}

func TestAssemblePromptUnifiedAcrossReActAndQuickAnswer(t *testing.T) {
	tc := &TurnContext{
		OpsMode: OpsModeRemoteDebug,
		Context: &OpsIncidentContext{
			ProjectName: "ProjA",
			TicketNo:    "T-42",
			Endpoint:    "10.0.0.1:2200",
			DeployMode:  "single",
		},
	}

	// Supports both {{ops_context}} and forward-compatible {{context.ops}} alias.
	res1 := AssemblePrompt(PromptAssembleRequest{
		BasePrompt:  "角色说明\n{{ops_context}}",
		TurnContext: tc,
	})
	res2 := AssemblePrompt(PromptAssembleRequest{
		BasePrompt:  "角色说明\n{{context.ops}}",
		TurnContext: tc,
	})
	if res1.Prompt != res2.Prompt || res1.PromptSHA256 != res2.PromptSHA256 {
		t.Fatalf("expected {{ops_context}} and {{context.ops}} to assemble identically")
	}
	if !strings.Contains(res1.Prompt, "ProjA") || !strings.Contains(res1.Prompt, "10.0.0.1:2200") {
		t.Fatalf("expected live runtime context in assembled prompt: %s", res1.Prompt)
	}

	// AppendStrictGrounding appends strict knowledge-only clause and changes PromptSHA256.
	strictRes := AssemblePrompt(PromptAssembleRequest{
		BasePrompt:            "普通问答提示词",
		AppendStrictGrounding: true,
	})
	relaxedRes := AssemblePrompt(PromptAssembleRequest{
		BasePrompt:            "普通问答提示词",
		AppendStrictGrounding: false,
	})
	if !strings.Contains(strictRes.Prompt, "仅依据本轮检索到的知识库内容") {
		t.Fatalf("expected strict grounding clause: %s", strictRes.Prompt)
	}
	if strictRes.PromptSHA256 == relaxedRes.PromptSHA256 {
		t.Fatalf("expected different prompt_sha256 for strict vs relaxed prompt")
	}
}

func TestValidateAgentConfigSingleKBAndAgentMode(t *testing.T) {
	yes := true

	// 1. remote_debug with 0 KBs -> rejected
	err := ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:       types.AgentModeSmartReasoning,
		OpsMode:         OpsModeRemoteDebug,
		KBSelectionMode: "selected",
		KnowledgeBases:  nil,
	})
	if err == nil {
		t.Fatalf("expected error for conflict-reporting agent with 0 KBs")
	}

	// 2. remote_debug with 2 KBs -> rejected
	err = ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:       types.AgentModeSmartReasoning,
		OpsMode:         OpsModeRemoteDebug,
		KBSelectionMode: "selected",
		KnowledgeBases:  []string{"kb-1", "kb-2"},
	})
	if err == nil {
		t.Fatalf("expected error for conflict-reporting agent with 2 KBs")
	}

	// 3. remote_debug with kb_selection_mode="all" -> rejected
	err = ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:       types.AgentModeSmartReasoning,
		OpsMode:         OpsModeRemoteDebug,
		KBSelectionMode: "all",
		KnowledgeBases:  []string{"kb-1"},
	})
	if err == nil {
		t.Fatalf("expected error for conflict-reporting agent with kb_selection_mode=all")
	}

	// 4. remote_debug with quick-answer -> rejected (AgentMode is single source of truth)
	err = ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:       types.AgentModeQuickAnswer,
		OpsMode:         OpsModeRemoteDebug,
		KBSelectionMode: "selected",
		KnowledgeBases:  []string{"kb-1"},
	})
	if err == nil {
		t.Fatalf("expected error for remote_debug agent in quick-answer mode")
	}

	// 5. custom agent enabling conflict report with exactly 1 selected KB and smart-reasoning -> allowed
	err = ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:       types.AgentModeSmartReasoning,
		OpsMode:         OpsModeCustom,
		OpsPolicy:       &types.OpsPolicy{EnableKBConflictReport: &yes},
		KBSelectionMode: "selected",
		KnowledgeBases:  []string{"kb-only"},
	})
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}

	// 6. ordinary non-ops agent with valid BoundaryStrategy -> allowed
	err = ValidateAgentConfig(types.CustomAgentConfig{
		AgentMode:                types.AgentModeQuickAnswer,
		AllowSearchWithoutRerank: true,
		BoundaryStrategy:         types.BoundaryStrategyHelpfulClues,
	})
	if err != nil {
		t.Fatalf("expected valid non-ops agent config, got: %v", err)
	}
}

func TestIncidentSnapshotRecordsConfigSHA256(t *testing.T) {
	store, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}
	inc := &OpsIncidentContext{
		TenantID:    1,
		ChatID:      "grp-snap",
		ProjectName: "ProjSnap",
		TicketNo:    "T-777",
	}
	refs := &types.EffectiveConfigRefs{
		CapabilityPacks: []string{"kb-conflict-feedback", "ops-readonly-ssh"},
		OpsMode:         OpsModeRemoteDebug,
	}
	absDir, _, err := store.EnsureTicketDirWithSnapshot(inc, "cfg-sha-1234", "prompt-sha-5678", refs)
	if err != nil {
		t.Fatalf("EnsureTicketDirWithSnapshot: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(absDir, "incident.json"))
	if err != nil {
		t.Fatalf("read incident.json: %v", err)
	}
	var snap IncidentFileSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal incident.json: %v", err)
	}
	if snap.LastConfigSHA256 != "cfg-sha-1234" || snap.LastPromptSHA256 != "prompt-sha-5678" || snap.LastConfigRefs == nil {
		t.Fatalf("unexpected incident snapshot metadata: %+v", snap)
	}
}

func TestBackfillPhase1DryRunAndIdempotency(t *testing.T) {
	db := openTestOpsDB(t)
	if err := db.AutoMigrate(&types.CustomAgent{}); err != nil {
		t.Fatalf("automigrate custom_agents: %v", err)
	}
	if err := db.Exec(`CREATE TABLE im_channels (
		id TEXT PRIMARY KEY,
		tenant_id INTEGER NOT NULL,
		agent_id TEXT NOT NULL,
		platform TEXT NOT NULL,
		session_mode TEXT NOT NULL DEFAULT 'user',
		allow_dm INTEGER,
		dm_blocked_message TEXT NOT NULL DEFAULT '',
		auto_ingest_files INTEGER,
		blocked_slash_commands TEXT,
		blocked_command_reply TEXT NOT NULL DEFAULT '',
		deleted_at DATETIME
	)`).Error; err != nil {
		t.Fatalf("create im_channels: %v", err)
	}

	// Seed:
	// 1. qa_only agent + wecom user channel
	// 2. remote_debug agent (empty AccessLevel, quick-answer AgentMode, 2 KBs -> invalid D2) + wecom user channel + feishu user channel
	// 3. remote_debug agent with explicit AccessLevel=confirm (must NOT be overwritten, must warn)
	agents := []types.CustomAgent{
		{
			ID: "ag-qa", TenantID: 1, Name: "QA",
			Config: types.CustomAgentConfig{AgentMode: types.AgentModeQuickAnswer, OpsMode: OpsModeQAOnly},
		},
		{
			ID: "ag-rd", TenantID: 1, Name: "RD",
			Config: types.CustomAgentConfig{
				AgentMode:       types.AgentModeQuickAnswer,
				OpsMode:         OpsModeRemoteDebug,
				KBSelectionMode: "selected",
				KnowledgeBases:  []string{"kb-1", "kb-2"},
				OpsPolicy:       &types.OpsPolicy{DMBlockedMessage: "禁止私聊RD"},
			},
		},
		{
			ID: "ag-rd-explicit", TenantID: 1, Name: "RD-Confirm",
			Config: types.CustomAgentConfig{
				AgentMode:       types.AgentModeSmartReasoning,
				OpsMode:         OpsModeRemoteDebug,
				AccessLevel:     types.AssistantAccessConfirm,
				KBSelectionMode: "selected",
				KnowledgeBases:  []string{"kb-1"},
			},
		},
	}
	for i := range agents {
		if err := db.Create(&agents[i]).Error; err != nil {
			t.Fatalf("seed agent %s: %v", agents[i].ID, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO im_channels (id, tenant_id, agent_id, platform, session_mode) VALUES ('ch-qa', 1, 'ag-qa', 'wecom', 'user')`,
		`INSERT INTO im_channels (id, tenant_id, agent_id, platform, session_mode) VALUES ('ch-rd-wecom', 1, 'ag-rd', 'wecom', 'user')`,
		`INSERT INTO im_channels (id, tenant_id, agent_id, platform, session_mode) VALUES ('ch-rd-feishu', 1, 'ag-rd', 'feishu', 'thread')`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatalf("seed channel: %v", err)
		}
	}

	ctx := context.Background()
	// 1. Dry-run must report changes & warnings without mutating DB
	dryReport, err := BackfillPhase1(ctx, db, BackfillPhase1Options{DryRun: true})
	if err != nil {
		t.Fatalf("BackfillPhase1 dry-run: %v", err)
	}
	if len(dryReport.ChannelChanges) != 3 || len(dryReport.AgentChanges) != 1 || len(dryReport.InvalidConflictAgents) != 1 {
		t.Fatalf("unexpected dry-run report: %+v", dryReport)
	}
	if len(dryReport.Warnings) < 3 {
		t.Fatalf("expected warnings for invalid KB count, explicit access_level, and non-wecom/thread channel; got %v", dryReport.Warnings)
	}

	// Verify dry-run did not mutate DB
	var sessionMode string
	db.Raw("SELECT session_mode FROM im_channels WHERE id = 'ch-qa'").Scan(&sessionMode)
	if sessionMode != "user" {
		t.Fatalf("dry-run mutated ch-qa session_mode to %q", sessionMode)
	}

	// 2. Real run applies changes
	realReport, err := BackfillPhase1(ctx, db, BackfillPhase1Options{DryRun: false})
	if err != nil {
		t.Fatalf("BackfillPhase1 real run: %v", err)
	}
	if len(realReport.ChannelChanges) != 3 || len(realReport.AgentChanges) != 1 {
		t.Fatalf("unexpected real report: %+v", realReport)
	}

	// Verify DB state after backfill
	var chQA, chRDWecom, chRDFeishu backfillChannelRow
	db.Table("im_channels").Where("id = 'ch-qa'").First(&chQA)
	db.Table("im_channels").Where("id = 'ch-rd-wecom'").First(&chRDWecom)
	db.Table("im_channels").Where("id = 'ch-rd-feishu'").First(&chRDFeishu)

	if chQA.SessionMode != "group" || chQA.AllowDM == nil || !*chQA.AllowDM || chQA.AutoIngestFiles == nil || !*chQA.AutoIngestFiles {
		t.Fatalf("unexpected ch-qa after backfill: %+v", chQA)
	}
	if chRDWecom.SessionMode != "group" || chRDWecom.AllowDM == nil || *chRDWecom.AllowDM || chRDWecom.AutoIngestFiles == nil || *chRDWecom.AutoIngestFiles || chRDWecom.DMBlockedMessage != "禁止私聊RD" {
		t.Fatalf("unexpected ch-rd-wecom after backfill: %+v", chRDWecom)
	}
	if chRDFeishu.SessionMode != "thread" {
		t.Fatalf("non-wecom thread channel session_mode must NOT be modified, got %q", chRDFeishu.SessionMode)
	}

	var rdAfter, rdExplicitAfter types.CustomAgent
	db.Where("id = 'ag-rd'").First(&rdAfter)
	db.Where("id = 'ag-rd-explicit'").First(&rdExplicitAfter)
	if rdAfter.Config.AccessLevel != types.AssistantAccessReadOnly || rdAfter.Config.AgentMode != types.AgentModeSmartReasoning {
		t.Fatalf("unexpected ag-rd after backfill: %+v", rdAfter.Config)
	}
	if rdExplicitAfter.Config.AccessLevel != types.AssistantAccessConfirm {
		t.Fatalf("explicit access_level must not be overwritten, got %q", rdExplicitAfter.Config.AccessLevel)
	}

	// 3. Idempotency: second run produces 0 mutations
	secondReport, err := BackfillPhase1(ctx, db, BackfillPhase1Options{DryRun: false})
	if err != nil {
		t.Fatalf("BackfillPhase1 second run: %v", err)
	}
	if len(secondReport.ChannelChanges) != 0 || len(secondReport.AgentChanges) != 0 {
		t.Fatalf("expected 0 changes on idempotent second run, got %+v", secondReport)
	}
}

func TestReportKBConflictDoesNotWriteKnowledgeOrChunksAndFixesTargetKB(t *testing.T) {
	db := openTestOpsDB(t)
	// Create knowledges and chunks tables to assert ReportKBConflict NEVER writes to them.
	if err := db.Exec(`CREATE TABLE knowledges (id TEXT PRIMARY KEY, title TEXT)`).Error; err != nil {
		t.Fatalf("create knowledges: %v", err)
	}
	if err := db.Exec(`CREATE TABLE chunks (id TEXT PRIMARY KEY, content TEXT)`).Error; err != nil {
		t.Fatalf("create chunks: %v", err)
	}

	svc, err := NewServiceWithRoot(db, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}

	tc := &TurnContext{
		TenantID:        1,
		SessionID:       "sess-1",
		UserID:          "u-1",
		AgentID:         "ag-rd",
		KnowledgeBaseID: "kb-agent-single",
		ConfigSHA256:    "sha256-config-v1",
		Context:         &OpsIncidentContext{ProjectName: "Proj", TicketNo: "T-1"},
	}
	fbID, err := svc.ReportKBConflict(context.Background(), tc, KBConflictInput{
		ConflictSummary: "日志路径变更",
		KBClaim:         "/old/path.log",
		LiveEvidence:    "/opt/log/new.log",
		SuggestedFix:    "更新文档为 /opt/log/new.log",
		KnowledgeBaseID: "kb-model-override-attempt",
	})
	if err != nil {
		t.Fatalf("ReportKBConflict: %v", err)
	}
	if fbID == "" {
		t.Fatalf("expected non-empty feedback id")
	}

	var fb types.AnswerFeedback
	if err := db.Where("id = ?", fbID).First(&fb).Error; err != nil {
		t.Fatalf("load answer_feedback: %v", err)
	}
	if fb.Source != types.AnswerFeedbackSourceOpsConflict {
		t.Fatalf("expected source ops_conflict, got %q", fb.Source)
	}
	if fb.KnowledgeBaseID != "kb-agent-single" {
		t.Fatalf("expected fixed agent KB kb-agent-single (ignoring model input), got %q", fb.KnowledgeBaseID)
	}
	if fb.ConfigSHA256 != "sha256-config-v1" {
		t.Fatalf("expected config_sha256 recorded, got %q", fb.ConfigSHA256)
	}

	assertZeroRows(t, db, "knowledges")
	assertZeroRows(t, db, "chunks")
}

func assertZeroRows(t *testing.T, db *gorm.DB, table string) {
	t.Helper()
	var cnt int64
	if err := db.Table(table).Count(&cnt).Error; err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 rows in %s, got %d", table, cnt)
	}
}
