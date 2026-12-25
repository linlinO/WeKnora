package types

import (
	"math"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestComputePassAtKAndPassPowK(t *testing.T) {
	tests := []struct {
		name        string
		n, c, k     int
		wantPassAtK float64
		wantPassPow float64
	}{
		{"k=3 none passed", 3, 0, 3, 0.0, 0.0},
		{"k=3 one passed", 3, 1, 3, 1.0, 0.0},
		{"k=3 two passed", 3, 2, 3, 1.0, 0.0},
		{"k=3 all passed", 3, 3, 3, 1.0, 1.0},
		{"k=1 single pass", 1, 1, 1, 1.0, 1.0},
		{"k=1 single fail", 1, 0, 1, 0.0, 0.0},
		// n=5, k=3, c=4: pass@3 = 1 - C(1,3)/C(5,3) = 1.0; pass^3 = C(4,3)/C(5,3) = 4/10 = 0.4
		{"n=5 c=4 k=3", 5, 4, 3, 1.0, 0.4},
		// n=4, k=2, c=1: pass@2 = 1 - C(3,2)/C(4,2) = 1 - 3/6 = 0.5; pass^2 = 0
		{"n=4 c=1 k=2", 4, 1, 2, 0.5, 0.0},
		// n=4, k=2, c=2: pass@2 = 1 - C(2,2)/C(4,2) = 1 - 1/6 = 5/6; pass^2 = C(2,2)/C(4,2) = 1/6
		{"n=4 c=2 k=2", 4, 2, 2, 5.0 / 6.0, 1.0 / 6.0},
		{"edge zero n", 0, 0, 3, 0.0, 0.0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAtK := ComputePassAtK(tc.n, tc.c, tc.k)
			gotPowK := ComputePassPowK(tc.n, tc.c, tc.k)
			if !almostEqual(gotAtK, tc.wantPassAtK) {
				t.Fatalf("ComputePassAtK(%d,%d,%d) = %.6f, want %.6f", tc.n, tc.c, tc.k, gotAtK, tc.wantPassAtK)
			}
			if !almostEqual(gotPowK, tc.wantPassPow) {
				t.Fatalf("ComputePassPowK(%d,%d,%d) = %.6f, want %.6f", tc.n, tc.c, tc.k, gotPowK, tc.wantPassPow)
			}
		})
	}
}

func TestComputeAgentEvalSummary(t *testing.T) {
	results := []*AgentEvalCaseResult{
		// case-a: 3/3 passed -> pass@3=1, pass^3=1
		{CaseID: "case-a", TrialIndex: 0, Passed: true, Score: 1.0, LatencyMs: 100, PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70},
		{CaseID: "case-a", TrialIndex: 1, Passed: true, Score: 1.0, LatencyMs: 120, PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70},
		{CaseID: "case-a", TrialIndex: 2, Passed: true, Score: 1.0, LatencyMs: 140, PromptTokens: 50, CompletionTokens: 20, TotalTokens: 70},
		// case-b: 1/3 passed -> pass@3=1, pass^3=0
		{CaseID: "case-b", TrialIndex: 0, Passed: false, Score: 0.0, LatencyMs: 200, PromptTokens: 60, CompletionTokens: 30, TotalTokens: 90, ErrorMessage: "timeout"},
		{CaseID: "case-b", TrialIndex: 1, Passed: true, Score: 1.0, LatencyMs: 180, PromptTokens: 60, CompletionTokens: 30, TotalTokens: 90},
		{CaseID: "case-b", TrialIndex: 2, Passed: false, Score: 0.5, LatencyMs: 160, PromptTokens: 60, CompletionTokens: 30, TotalTokens: 90},
		// case-c: 0/3 passed -> pass@3=0, pass^3=0
		{CaseID: "case-c", TrialIndex: 0, Passed: false, Score: 0.0, LatencyMs: 300, PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50},
		{CaseID: "case-c", TrialIndex: 1, Passed: false, Score: 0.0, LatencyMs: 280, PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50},
		{CaseID: "case-c", TrialIndex: 2, Passed: false, Score: 0.0, LatencyMs: 260, PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50},
	}

	sum := ComputeAgentEvalSummary(results, 3)
	if sum.TotalCases != 3 || sum.TotalTrials != 9 || sum.PassedTrials != 4 || sum.FailedTrials != 5 || sum.ErrorTrials != 1 {
		t.Fatalf("unexpected counts: %+v", sum)
	}
	if !almostEqual(sum.PassRate, 4.0/9.0) {
		t.Fatalf("PassRate = %.6f, want %.6f", sum.PassRate, 4.0/9.0)
	}
	if !almostEqual(sum.PassAtK, 2.0/3.0) {
		t.Fatalf("PassAtK = %.6f, want %.6f", sum.PassAtK, 2.0/3.0)
	}
	if !almostEqual(sum.PassPowK, 1.0/3.0) {
		t.Fatalf("PassPowK = %.6f, want %.6f", sum.PassPowK, 1.0/3.0)
	}
	if sum.TotalPromptTokens != 450 || sum.TotalCompletionTokens != 180 || sum.TotalTokens != 630 {
		t.Fatalf("unexpected token totals: %+v", sum)
	}
	if sum.P95LatencyMs != 300 {
		t.Fatalf("P95LatencyMs = %d, want 300", sum.P95LatencyMs)
	}
}
