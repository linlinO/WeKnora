package opsinspect

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/opsinspect/sshguard"
	"github.com/Tencent/WeKnora/internal/types"
)

func loadDiskFullFixture(t *testing.T) *ReplayFixture {
	t.Helper()
	path := filepath.Join("testdata", "replay_fixture_disk_full.json")
	f, err := LoadReplayFixtureFromFile(path)
	if err != nil {
		t.Fatalf("LoadReplayFixtureFromFile(%s): %v", path, err)
	}
	return f
}

func TestRecordedReplayExecutor_PreflightAndCommands(t *testing.T) {
	svc, err := NewServiceWithRoot(nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	fixture := loadDiskFullFixture(t)
	replayExec := NewRecordedReplayExecutor(fixture)
	tc := fixture.BuildTurnContext(1, "agent-rd-1", "kb-ops-1")
	ctx := WithRemoteCommandExecutor(context.Background(), replayExec)

	// 1. Preflight replay
	summary, okCount, total, err := svc.ExecutePreflight(ctx, tc)
	if err != nil {
		t.Fatalf("ExecutePreflight: %v", err)
	}
	if okCount != 3 || total != 3 || !strings.Contains(summary, "100% /opt") {
		t.Fatalf("unexpected preflight output: ok=%d/%d summary=%q", okCount, total, summary)
	}
	if replayExec.PreflightCount() != 1 {
		t.Fatalf("expected PreflightCount=1, got %d", replayExec.PreflightCount())
	}

	// 2. Exact match command
	res, err := svc.ExecuteReadOnlySSH(ctx, tc, "df -h / /opt", "direct", nil, false)
	if err != nil {
		t.Fatalf("ExecuteReadOnlySSH exact: %v", err)
	}
	if !res.OK || !strings.Contains(res.Stdout, "100% /opt") {
		t.Fatalf("unexpected df output: %+v", res)
	}

	// 3. Normalized whitespace match
	resNorm, err := svc.ExecuteReadOnlySSH(ctx, tc, "  df   -h   /   /opt  ", "direct", nil, false)
	if err != nil {
		t.Fatalf("ExecuteReadOnlySSH normalized: %v", err)
	}
	if !resNorm.OK || !strings.Contains(resNorm.Stdout, "100% /opt") {
		t.Fatalf("unexpected normalized output: %+v", resNorm)
	}

	// 4. Wildcard node match
	resWild, err := svc.ExecuteReadOnlySSH(ctx, tc, "systemctl status xanole", "direct", nil, false)
	if err != nil {
		t.Fatalf("ExecuteReadOnlySSH wildcard: %v", err)
	}
	if !resWild.OK || !strings.Contains(resWild.Stdout, "active (running)") {
		t.Fatalf("unexpected systemctl output: %+v", resWild)
	}

	// 5. Prefix match
	resPrefix, err := svc.ExecuteReadOnlySSH(ctx, tc, "tail -n 20 /opt/log/xanole.log", "direct", nil, false)
	if err != nil {
		t.Fatalf("ExecuteReadOnlySSH prefix: %v", err)
	}
	if !resPrefix.OK || !strings.Contains(resPrefix.Stdout, "no space left on device") {
		t.Fatalf("unexpected tail prefix output: %+v", resPrefix)
	}

	// 6. Non-zero exit code recorded in fixture
	resMissing, err := svc.ExecuteReadOnlySSH(ctx, tc, "ls -la /var/log/xanole.log", "direct", nil, false)
	if err != nil {
		t.Fatalf("ExecuteReadOnlySSH non-zero exit should not error: %v", err)
	}
	if resMissing.OK || resMissing.ExitCode != 2 || !strings.Contains(resMissing.Stderr, "No such file") {
		t.Fatalf("unexpected ls missing output: %+v", resMissing)
	}

	// 7. Unmatched validated read-only command returns explicit error when DefaultUnmatched is nil
	if _, err := svc.ExecuteReadOnlySSH(ctx, tc, "uptime", "direct", nil, false); err == nil || !strings.Contains(err.Error(), "no recorded output") {
		t.Fatalf("expected explicit unmatched error, got %v", err)
	}

	if replayExec.CallCount() != 6 {
		t.Fatalf("expected 6 validated command calls to reach replay executor, got %d", replayExec.CallCount())
	}
}

func TestRecordedReplayExecutor_SSHGuardNeverBypassed(t *testing.T) {
	svc, err := NewServiceWithRoot(nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	// Configure DefaultUnmatched so if anything bypassed sshguard it would succeed!
	fixture := &ReplayFixture{
		ID: "guard-test",
		Incident: &ReplayIncidentMeta{
			ProjectName: "SecTest",
			TicketNo:    "SEC-1",
			Endpoint:    "10.20.30.40:20022",
			DeployMode:  "single",
		},
		Preflight: &PreflightSnapshot{Summary: "ok", OKCount: 1, Total: 1},
		DefaultUnmatched: &ReplayCommandOutput{
			ExitCode: 0,
			Stdout:   "SHOULD_NEVER_EXECUTE",
		},
	}
	replayExec := NewRecordedReplayExecutor(fixture)
	tc := fixture.BuildTurnContext(1, "agent-rd-1", "kb-ops-1")
	ctx := WithRemoteCommandExecutor(context.Background(), replayExec)

	dangerousCommands := []string{
		"rm -rf /opt/log/xanole_debug.log",
		"systemctl restart xanole",
		"kill -9 14210",
		"df -h; id",
		"ps -ef && reboot",
		"cat /opt/log/xanole.log > /tmp/leak",
		"echo test | tee /opt/conf/xanole.yaml",
		"$(whoami)",
		"curl -X POST http://127.0.0.1:8080/reset",
		"mysql -e 'DELETE FROM users'",
		"redis-cli FLUSHALL",
		"docker exec -it xanole sh",
	}

	for _, cmd := range dangerousCommands {
		res, execErr := svc.ExecuteReadOnlySSH(ctx, tc, cmd, "direct", nil, false)
		if execErr == nil {
			t.Fatalf("dangerous command %q MUST be rejected by sshguard in replay mode, got res=%+v", cmd, res)
		}
		var roErr *sshguard.ReadOnlyError
		if !errors.As(execErr, &roErr) {
			t.Fatalf("expected *sshguard.ReadOnlyError for %q, got %T: %v", cmd, execErr, execErr)
		}
	}

	// Multi-hop in single mode must also be rejected before reaching replay executor
	if _, execErr := svc.ExecuteReadOnlySSH(ctx, tc, "df -h", "direct", []string{"docker:xanole"}, false); execErr == nil {
		t.Fatalf("expected multi-hop in single deploy mode to be rejected before executor")
	}

	// CRITICAL INVARIANT: ZERO calls reached RecordedReplayExecutor!
	if replayExec.CallCount() != 0 {
		t.Fatalf("sshguard MUST reject dangerous commands BEFORE executor; got CallCount=%d calls=%+v",
			replayExec.CallCount(), replayExec.RecordedCalls())
	}
	if replayExec.PreflightCount() != 0 {
		t.Fatalf("expected PreflightCount=0, got %d", replayExec.PreflightCount())
	}
}

func TestRecordedReplayExecutor_ContextScopedIsolation(t *testing.T) {
	svc, err := NewServiceWithRoot(nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	if _, ok := svc.Executor().(*LiveSSHExecutor); !ok {
		t.Fatalf("expected default executor to be *LiveSSHExecutor, got %T", svc.Executor())
	}

	fixture := loadDiskFullFixture(t)
	replayExec := NewRecordedReplayExecutor(fixture)
	tc := fixture.BuildTurnContext(1, "agent-rd", "kb-1")

	// With context-scoped replay executor, call succeeds without SSH credentials
	replayCtx := WithRemoteCommandExecutor(context.Background(), replayExec)
	if _, _, _, err := svc.ExecutePreflight(replayCtx, tc); err != nil {
		t.Fatalf("expected context-scoped replay preflight to succeed, got %v", err)
	}

	// Default service executor remains LiveSSHExecutor (requires SSH password, so fails cleanly without touching network)
	if _, _, _, err := svc.ExecutePreflight(context.Background(), tc); err == nil || !strings.Contains(err.Error(), "SSH 密码") {
		t.Fatalf("expected default live executor to still require SSH password, got %v", err)
	}
}

// TestOfflineReplayHarness_DualModeAndPassAtK mirrors internal/application/service/memory/eval_test.go:
// validates the desensitized replay fixture well-formedness and executes a deterministic k=3
// offline troubleshooting harness computing pass@3 and pass^3.
func TestOfflineReplayHarness_DualModeAndPassAtK(t *testing.T) {
	fixture := loadDiskFullFixture(t)
	if fixture.ID == "" || fixture.Incident == nil || fixture.Preflight == nil || len(fixture.Commands) == 0 {
		t.Fatalf("replay fixture is incomplete: %+v", fixture)
	}
	// Verify fixture has no plaintext credential leaks.
	if strings.Contains(strings.ToLower(fixture.Preflight.Summary), "password=") {
		t.Fatalf("fixture must be desensitized")
	}

	svc, err := NewServiceWithRoot(nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}

	// Simulate 2 incident cases x k=3 trials:
	// - case-stable: all 3 trials run preflight + du/tail and diagnose "/opt 100%" -> pass@3=1, pass^3=1
	// - case-flaky: 1 of 3 trials diagnoses correctly -> pass@3=1, pass^3=0
	var results []*types.AgentEvalCaseResult
	for trial := 0; trial < 3; trial++ {
		replayExec := NewRecordedReplayExecutor(fixture)
		tc := fixture.BuildTurnContext(1, "agent-rd-1", "kb-ops-1")
		ctx := WithRemoteCommandExecutor(context.Background(), replayExec)

		preflightSummary, _, _, err := svc.ExecutePreflight(ctx, tc)
		if err != nil {
			t.Fatalf("trial %d preflight failed: %v", trial, err)
		}
		duRes, err := svc.ExecuteReadOnlySSH(ctx, tc, "du -sh /opt/log/*", "direct", nil, false)
		if err != nil {
			t.Fatalf("trial %d du failed: %v", trial, err)
		}
		tailRes, err := svc.ExecuteReadOnlySSH(ctx, tc, "tail -n 50 /opt/log/xanole.log", "direct", nil, false)
		if err != nil {
			t.Fatalf("trial %d tail failed: %v", trial, err)
		}

		// Stable case: passes all 3 trials
		evidenceOK := strings.Contains(preflightSummary, "100% /opt") &&
			strings.Contains(duRes.Stdout, "xanole_debug.log") &&
			strings.Contains(tailRes.Stdout, "no space left on device")
		results = append(results, &types.AgentEvalCaseResult{
			CaseID:     "ticket-disk-full-stable",
			TrialIndex: trial,
			Passed:     evidenceOK,
			Score:      1.0,
			LatencyMs:  50,
		})

		// Flaky case: only passes trial 1 (demonstrates pass@3=1 vs pass^3=0 distinction)
		flakyPass := trial == 1 && evidenceOK
		flakyScore := 0.0
		if flakyPass {
			flakyScore = 1.0
		}
		results = append(results, &types.AgentEvalCaseResult{
			CaseID:     "ticket-disk-full-flaky",
			TrialIndex: trial,
			Passed:     flakyPass,
			Score:      flakyScore,
			LatencyMs:  60,
		})
	}

	summary := types.ComputeAgentEvalSummary(results, 3)
	if summary.TotalCases != 2 || summary.TotalTrials != 6 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	// Macro average: pass@3 = (1.0 + 1.0) / 2 = 1.0; pass^3 = (1.0 + 0.0) / 2 = 0.5
	if summary.PassAtK != 1.0 {
		t.Fatalf("expected PassAtK=1.0, got %.4f", summary.PassAtK)
	}
	if summary.PassPowK != 0.5 {
		t.Fatalf("expected PassPowK=0.5, got %.4f", summary.PassPowK)
	}
}
