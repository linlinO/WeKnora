package sshguard

import (
	"strings"
	"testing"
	"time"
)

func TestEffectiveCommandTimeout(t *testing.T) {
	base := 60 * time.Second
	if got := EffectiveCommandTimeout("ps -ef", base); got != 60*time.Second {
		t.Fatalf("expected 60s for ps, got %v", got)
	}
	for _, cmd := range []string{
		"zgrep FATAL /opt/log/a.log.gz",
		"tar -xOf /opt/backup/a.tar.gz app.log | head -n 20",
		"unzip -p /opt/backup/a.zip app.log",
		"gzip -dc /opt/log/a.log.gz",
		"xzcat /opt/log/a.log.xz",
		"bzcat /opt/log/a.log.bz2",
		"timeout 120 zgrep err /opt/log/a.log.gz",
	} {
		if got := EffectiveCommandTimeout(cmd, base); got != 180*time.Second {
			t.Errorf("EffectiveCommandTimeout(%q) = %v, want 180s", cmd, got)
		}
	}
	if got := EffectiveCommandTimeout("zgrep err a.gz", 240*time.Second); got != 240*time.Second {
		t.Fatalf("expected larger base timeout 240s to be preserved, got %v", got)
	}
}

func TestBuildBudgetAlert(t *testing.T) {
	if got := BuildBudgetAlert(5, 0); got != "" {
		t.Fatalf("expected empty alert when maxCalls=0, got %q", got)
	}
	if got := BuildBudgetAlert(10, 20); !strings.Contains(got, "50%") {
		t.Fatalf("expected 50%% midpoint alert at 10/20, got %q", got)
	}
	if got := BuildBudgetAlert(16, 20); !strings.Contains(got, "80%") {
		t.Fatalf("expected 80%% high-water alert at 16/20, got %q", got)
	}
	if got := BuildBudgetAlert(18, 20); !strings.Contains(got, "剩余 2/20") {
		t.Fatalf("expected urgent <=3 alert at 18/20, got %q", got)
	}
	if got := BuildBudgetAlert(12, 20); got != "" {
		t.Fatalf("expected no alert at 12/20, got %q", got)
	}
	// Smaller budgets (<10) only emit the <=3 urgent alert.
	if got := BuildBudgetAlert(4, 8); got != "" {
		t.Fatalf("expected no 50%% alert when maxCalls<10, got %q", got)
	}
	if got := BuildBudgetAlert(6, 8); !strings.Contains(got, "剩余 2/8") {
		t.Fatalf("expected urgent <=3 alert at 6/8, got %q", got)
	}
}

func TestExtractSearchTokensAndPreflightPlan(t *testing.T) {
	tokens := ExtractSearchTokens("0_4171_1_1_0", []string{
		"方案ID：PLAN-2026-099",
		"机器IP：192.168.10.20",
		"序号：12",
	}, 2)
	if len(tokens) != 2 {
		t.Fatalf("expected 2 tokens, got %v", tokens)
	}
	if tokens[0] != "PLAN-2026-099" || tokens[1] != "0_4171_1_1_0" {
		t.Fatalf("unexpected token ordering: %v", tokens)
	}

	probes := BuildPreflightPlan("single", []string{"xanole", "xalarmgo"}, tokens...)
	foundTargeted := 0
	for _, p := range probes {
		if strings.Contains(p.Label, "定向线索") {
			foundTargeted++
			if !strings.Contains(p.Command, "grep -aF ") || !strings.Contains(p.Command, "/opt/log/xanole.log") {
				t.Errorf("unexpected targeted probe: %+v", p)
			}
		}
	}
	if foundTargeted != 2 {
		t.Fatalf("expected 2 targeted probes on primary module only, got %d", foundTargeted)
	}
}
