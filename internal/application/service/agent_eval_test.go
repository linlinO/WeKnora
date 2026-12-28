package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type stubCustomAgentService struct {
	interfaces.CustomAgentService
	agents map[string]*types.CustomAgent
}

func (s *stubCustomAgentService) GetAgentByID(_ context.Context, id string) (*types.CustomAgent, error) {
	a, ok := s.agents[id]
	if !ok {
		return nil, fmt.Errorf("agent %q not found", id)
	}
	return a, nil
}

func openAgentEvalTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&types.EffectiveConfigSnapshotRecord{},
		&types.AgentEvalRun{},
		&types.AgentEvalCaseResult{},
	); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	return db
}

func TestApplyAgentEvalOverrides_PureGo(t *testing.T) {
	orig := &types.CustomAgent{
		ID:       "agent-qa-1",
		TenantID: 7,
		Name:     "QA Bot",
		Config: types.CustomAgentConfig{
			AgentMode:        types.AgentModeQuickAnswer,
			ModelID:          "model-base",
			RerankModelID:    "rerank-base",
			Temperature:      0.3,
			KBSelectionMode:  "selected",
			KnowledgeBases:   []string{"kb-a"},
			BoundaryStrategy: types.BoundaryStrategyHelpfulClues,
		},
	}
	clone, err := cloneCustomAgent(orig)
	if err != nil {
		t.Fatalf("cloneCustomAgent: %v", err)
	}
	newModel := "model-flagship"
	newTemp := 0.0
	newBoundary := types.BoundaryStrategyStrictRefuse
	allowNoRerank := true
	ApplyAgentEvalOverrides(clone, &types.AgentEvalOverrides{
		OverrideKBIDs: []string{"kb-b", "kb-c"},
		OverrideModel: &types.AgentEvalModelOverride{
			ModelID:     &newModel,
			Temperature: &newTemp,
		},
		OverrideRetrieval: &types.AgentEvalRetrievalOverride{
			BoundaryStrategy:         &newBoundary,
			AllowSearchWithoutRerank: &allowNoRerank,
		},
	})

	// Clone has overridden values (including explicit zero Temperature=0.0!)
	if clone.Config.ModelID != "model-flagship" || clone.Config.Temperature != 0.0 {
		t.Fatalf("unexpected model override: %+v", clone.Config)
	}
	if !slices.Equal(clone.Config.KnowledgeBases, []string{"kb-b", "kb-c"}) {
		t.Fatalf("unexpected KB override: %v", clone.Config.KnowledgeBases)
	}
	if clone.Config.BoundaryStrategy != types.BoundaryStrategyStrictRefuse || !clone.Config.AllowSearchWithoutRerank {
		t.Fatalf("unexpected retrieval override: %+v", clone.Config)
	}

	// Original agent MUST remain untouched
	if orig.Config.ModelID != "model-base" || orig.Config.Temperature != 0.3 || !slices.Equal(orig.Config.KnowledgeBases, []string{"kb-a"}) {
		t.Fatalf("original agent was mutated: %+v", orig.Config)
	}
}

func TestAgentEvalRunner_StageA_StageB_Phase0_AndParetoCompare(t *testing.T) {
	db := openAgentEvalTestDB(t)
	baseAgent := &types.CustomAgent{
		ID:       "agent-qa-only",
		TenantID: 42,
		Name:     "QA Only Bot",
		Config: types.CustomAgentConfig{
			AgentMode:        types.AgentModeQuickAnswer,
			OpsMode:          opsinspect.OpsModeQAOnly,
			ModelID:          "model-small",
			RerankModelID:    "rerank-v1",
			Temperature:      0.2,
			KBSelectionMode:  "selected",
			KnowledgeBases:   []string{"kb-chunk-v1"},
			BoundaryStrategy: types.BoundaryStrategyHelpfulClues,
			SystemPrompt:     "你是团队知识库问答助手。",
		},
	}
	origSnapshotJSON, _ := json.Marshal(baseAgent)

	agentSvc := &stubCustomAgentService{agents: map[string]*types.CustomAgent{baseAgent.ID: baseAgent}}
	runner := NewAgentEvalRunner(db, nil, agentSvc, nil, nil)
	runner.SetTurnExecutor(func(_ context.Context, in AgentEvalTurnInput) (AgentEvalTurnOutput, error) {
		// Deterministic synthetic behavior differentiating Stage A (KB), Stage B (Model), Phase 0 (Oracle)
		if len(in.OracleContexts) > 0 {
			return AgentEvalTurnOutput{
				Answer:       "依据标准上下文：日志位于 /opt/log/xanole.log，磁盘满需清理调试日志。",
				LatencyMs:    80,
				PromptTokens: 120, CompletionTokens: 30, TotalTokens: 150,
			}, nil
		}
		if slices.Contains(in.Agent.Config.KnowledgeBases, "kb-wiki-v2") {
			return AgentEvalTurnOutput{
				Answer:       "日志位于 /opt/log/xanole.log，请检查 /opt 磁盘占用。",
				LatencyMs:    140,
				PromptTokens: 200, CompletionTokens: 40, TotalTokens: 240,
			}, nil
		}
		if in.Agent.Config.ModelID == "model-flagship" {
			return AgentEvalTurnOutput{
				Answer:       "日志位于 /opt/log/xanole.log，建议先排查 /opt 空间。",
				LatencyMs:    320,
				PromptTokens: 250, CompletionTokens: 60, TotalTokens: 310,
			}, nil
		}
		// Baseline: misses expected substring
		return AgentEvalTurnOutput{
			Answer:       "请检查 /var/log 目录。",
			LatencyMs:    220,
			PromptTokens: 200, CompletionTokens: 50, TotalTokens: 250,
		}, nil
	})

	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(42))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-1")

	cases := []types.AgentEvalCaseInput{
		{
			CaseID:           "c1",
			Query:            "xanole 日志路径在哪里？",
			ExpectSubstrings: []string{"/opt/log/xanole.log"},
		},
	}

	// 1. Baseline run (no overrides)
	baseRun, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID: baseAgent.ID,
		Cases:   cases,
	})
	if err != nil {
		t.Fatalf("baseline RunSync: %v", err)
	}

	// 2. Stage A: swap KB via override_kb_ids (model stays fixed)
	stageARun, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID: baseAgent.ID,
		Cases:   cases,
		Overrides: &types.AgentEvalOverrides{
			OverrideKBIDs: []string{"kb-wiki-v2"},
		},
	})
	if err != nil {
		t.Fatalf("Stage A RunSync: %v", err)
	}

	// 3. Stage B: swap model via override_model (KB stays fixed)
	flagshipModel := "model-flagship"
	stageBRun, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID: baseAgent.ID,
		Cases:   cases,
		Overrides: &types.AgentEvalOverrides{
			OverrideModel: &types.AgentEvalModelOverride{ModelID: &flagshipModel},
		},
	})
	if err != nil {
		t.Fatalf("Stage B RunSync: %v", err)
	}

	// 4. Phase 0: skip retrieval with override_oracle_contexts
	phase0Run, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID: baseAgent.ID,
		Cases:   cases,
		Overrides: &types.AgentEvalOverrides{
			OverrideOracleContexts: []string{"xanole 日志默认写入 /opt/log/xanole.log"},
		},
	})
	if err != nil {
		t.Fatalf("Phase 0 RunSync: %v", err)
	}

	// Verify DB / source agent was NEVER mutated
	afterSnapshotJSON, _ := json.Marshal(baseAgent)
	if string(origSnapshotJSON) != string(afterSnapshotJSON) {
		t.Fatalf("base agent was mutated during eval runs!\nbefore: %s\nafter:  %s", origSnapshotJSON, afterSnapshotJSON)
	}

	// Verify all 4 runs produced 4 distinct config_sha256 hashes
	shas := []string{
		baseRun.Run.ConfigSHA256,
		stageARun.Run.ConfigSHA256,
		stageBRun.Run.ConfigSHA256,
		phase0Run.Run.ConfigSHA256,
	}
	seen := map[string]bool{}
	for _, s := range shas {
		if s == "" {
			t.Fatalf("expected non-empty config_sha256")
		}
		if seen[s] {
			t.Fatalf("expected distinct config_sha256 across baseline / Stage A / Stage B / Phase 0, got duplicate %q in %v", s, shas)
		}
		seen[s] = true
	}

	// Verify snapshots persisted in effective_config_snapshots
	var snapCount int64
	if err := db.Model(&types.EffectiveConfigSnapshotRecord{}).Count(&snapCount).Error; err != nil || snapCount != 4 {
		t.Fatalf("expected 4 deduplicated snapshots, got %d err=%v", snapCount, err)
	}

	// Verify ListRuns filtering by agent_id and config_sha256
	allRuns, total, err := runner.ListRuns(ctx, types.AgentEvalListFilter{AgentID: baseAgent.ID})
	if err != nil || total != 4 || len(allRuns) != 4 {
		t.Fatalf("ListRuns all: total=%d len=%d err=%v", total, len(allRuns), err)
	}
	filtered, fTotal, err := runner.ListRuns(ctx, types.AgentEvalListFilter{ConfigSHA256: stageARun.Run.ConfigSHA256})
	if err != nil || fTotal != 1 || len(filtered) != 1 || filtered[0].ID != stageARun.Run.ID {
		t.Fatalf("ListRuns by config_sha256 failed: total=%d rows=%+v err=%v", fTotal, filtered, err)
	}

	// Verify GetRunDetail returns persisted run, snapshot, and cases
	detail, err := runner.GetRunDetail(ctx, stageARun.Run.ID)
	if err != nil || detail.Snapshot == nil || len(detail.Cases) != 1 || !detail.Cases[0].Passed {
		t.Fatalf("GetRunDetail failed: %+v err=%v", detail, err)
	}

	// Verify CompareRuns produces config diffs and Pareto frontier
	cmp, err := runner.CompareRuns(ctx, []string{baseRun.Run.ID, stageARun.Run.ID, stageBRun.Run.ID, phase0Run.Run.ID})
	if err != nil {
		t.Fatalf("CompareRuns: %v", err)
	}
	if len(cmp.Runs) != 4 || len(cmp.ConfigDiffs) != 3 {
		t.Fatalf("unexpected CompareRuns shape: runs=%d diffs=%d", len(cmp.Runs), len(cmp.ConfigDiffs))
	}
	// Phase 0 (pass=1.0, lat=80ms, tokens=150) dominates baseline (pass=0, lat=220, tokens=250),
	// Stage A (pass=1.0, lat=140, tokens=240), and Stage B (pass=1.0, lat=320, tokens=310).
	if !slices.Equal(cmp.ParetoFrontier, []string{phase0Run.Run.ID}) {
		t.Fatalf("expected ParetoFrontier=[%s], got %v", phase0Run.Run.ID, cmp.ParetoFrontier)
	}
	// Stage A diff against baseline must flag kb_ids
	stageADiffFields := make([]string, 0)
	for _, ch := range cmp.ConfigDiffs[0].Changes {
		stageADiffFields = append(stageADiffFields, ch.Field)
	}
	if !slices.Contains(stageADiffFields, "kb_ids") {
		t.Fatalf("expected Stage A config diff to include kb_ids, got %v", stageADiffFields)
	}
	// Stage B diff against baseline must flag model.model_id
	stageBDiffFields := make([]string, 0)
	for _, ch := range cmp.ConfigDiffs[1].Changes {
		stageBDiffFields = append(stageBDiffFields, ch.Field)
	}
	if !slices.Contains(stageBDiffFields, "model.model_id") {
		t.Fatalf("expected Stage B config diff to include model.model_id, got %v", stageBDiffFields)
	}
	// Phase 0 diff against baseline must flag retrieval.oracle_context_mode
	phase0DiffFields := make([]string, 0)
	for _, ch := range cmp.ConfigDiffs[2].Changes {
		phase0DiffFields = append(phase0DiffFields, ch.Field)
	}
	if !slices.Contains(phase0DiffFields, "retrieval.oracle_context_mode") {
		t.Fatalf("expected Phase 0 config diff to include retrieval.oracle_context_mode, got %v", phase0DiffFields)
	}
}

func TestAgentEvalRunner_RemoteDebugOfflineReplayPassAt3(t *testing.T) {
	db := openAgentEvalTestDB(t)
	opsSvc, err := opsinspect.NewServiceWithRoot(nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	remoteAgent := &types.CustomAgent{
		ID:       "agent-remote-debug",
		TenantID: 42,
		Name:     "Remote Debug Bot",
		Config: types.CustomAgentConfig{
			AgentMode:       types.AgentModeSmartReasoning,
			AccessLevel:     types.AssistantAccessReadOnly,
			OpsMode:         opsinspect.OpsModeRemoteDebug,
			ModelID:         "model-ops",
			KBSelectionMode: "selected",
			KnowledgeBases:  []string{"kb-ops-single"},
			SystemPrompt:    "你是现场只读排障专家。\n{{ops_context}}",
		},
	}

	fixtureRaw := json.RawMessage(`{
		"id": "inline-disk-full",
		"incident": {
			"project_name": "华南站",
			"ticket_no": "ONES-100",
			"endpoint": "10.0.0.8:20022",
			"deploy_mode": "single",
			"modules": ["xanole"]
		},
		"preflight": {
			"summary": "/opt 100% full",
			"ok_count": 1,
			"total": 1
		},
		"commands": [
			{"node": "direct", "command": "df -h / /opt", "exit_code": 0, "stdout": "/dev/sdb1 100% /opt"}
		]
	}`)

	agentSvc := &stubCustomAgentService{agents: map[string]*types.CustomAgent{remoteAgent.ID: remoteAgent}}
	runner := NewAgentEvalRunner(db, nil, agentSvc, nil, nil)
	runner.SetTurnExecutor(func(ctx context.Context, in AgentEvalTurnInput) (AgentEvalTurnOutput, error) {
		if in.ReplayExecutor == nil || in.TurnContext == nil {
			t.Fatalf("expected replay executor and turn context to be attached")
		}
		// Verify context-scoped replay executor works through opsinspect.Service AND sshguard still blocks writes
		if _, err := opsSvc.ExecuteReadOnlySSH(ctx, in.TurnContext, "rm -rf /opt", "direct", nil, false); err == nil {
			t.Fatalf("sshguard must reject rm -rf in eval replay mode")
		}
		res, err := opsSvc.ExecuteReadOnlySSH(ctx, in.TurnContext, "df -h / /opt", "direct", nil, false)
		if err != nil || !strings.Contains(res.Stdout, "100% /opt") {
			t.Fatalf("replay df failed: res=%+v err=%v", res, err)
		}
		// Simulate trial 0 failing, trials 1 & 2 passing -> pass@3=1.0, pass^3=0.0
		if in.TrialIndex == 0 {
			return AgentEvalTurnOutput{Answer: "未发现异常", LatencyMs: 100}, nil
		}
		return AgentEvalTurnOutput{
			Answer:    "## 结论与根因摘要\n/opt 分区已满（100%）。",
			ToolCalls: []types.AgentEvalToolCall{{ToolName: "ops_readonly_ssh", Success: true}},
			LatencyMs: 120,
		}, nil
	})

	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(42))
	detail, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID:       remoteAgent.ID,
		RunsPerCase:   3,
		ReplayFixture: fixtureRaw,
		Cases: []types.AgentEvalCaseInput{
			{
				CaseID:           "ops-disk-1",
				Query:            "排查 xanole 写失败原因",
				ExpectSubstrings: []string{"/opt", "100%"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RunSync remote_debug: %v", err)
	}
	if detail.Run.Status != types.AgentEvalStatusSuccess || len(detail.Cases) != 3 {
		t.Fatalf("unexpected run detail: status=%s cases=%d", detail.Run.Status, len(detail.Cases))
	}
	if detail.Run.Summary.PassAtK != 1.0 || detail.Run.Summary.PassPowK != 0.0 {
		t.Fatalf("expected PassAtK=1.0, PassPowK=0.0 for 2/3 passes, got %+v", detail.Run.Summary)
	}
}
