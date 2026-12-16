package opsinspect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFSStoreHierarchyAndRedaction(t *testing.T) {
	root := t.TempDir()
	store, err := NewFSStore(root)
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}

	inc := &OpsIncidentContext{
		TenantID:       1,
		ChatID:         "group-100",
		ProjectName:    "深圳IDC/核心机房",
		TicketNo:       "ONES#4096",
		Endpoint:       "192.168.20.157:20010",
		SSHUser:        "root",
		SSHPasswordEnc: "enc:v1:secret-must-not-leak",
		ONES: ONESInfo{
			Project:  "深圳IDC/核心机房",
			TicketNo: "ONES#4096",
			Title:    "采集进程异常重启",
		},
	}

	absDir, relPath, err := store.EnsureTicketDir(inc)
	if err != nil {
		t.Fatalf("EnsureTicketDir: %v", err)
	}
	if !strings.HasPrefix(absDir, root) {
		t.Fatalf("absDir %q escaped root %q", absDir, root)
	}
	if relPath != "深圳IDC_核心机房/ONES#4096" {
		t.Fatalf("unexpected relPath %q", relPath)
	}

	// Verify project.json at parent dir and incident.json at ticket dir without passwords
	if _, err := os.Stat(filepath.Join(filepath.Dir(absDir), "project.json")); err != nil {
		t.Fatalf("missing project.json: %v", err)
	}
	incBytes, err := os.ReadFile(filepath.Join(absDir, "incident.json"))
	if err != nil {
		t.Fatalf("missing incident.json: %v", err)
	}
	if strings.Contains(string(incBytes), "secret-must-not-leak") {
		t.Fatalf("incident.json must never contain SSH passwords: %s", string(incBytes))
	}

	// Verify message redaction
	if err := store.AppendMessage(inc.ProjectName, inc.TicketNo, MessageRecord{
		Role:    "user",
		BotRole: OpsModeRemoteDebug,
		Sender:  "alice",
		Content: "SSH信息：root / TopSecret123\n帮我查一下",
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}
	msgBytes, err := os.ReadFile(filepath.Join(absDir, "messages.jsonl"))
	if err != nil {
		t.Fatalf("read messages.jsonl: %v", err)
	}
	if strings.Contains(string(msgBytes), "TopSecret123") {
		t.Fatalf("messages.jsonl leaked inline password: %s", string(msgBytes))
	}

	// Verify report & latest.md
	if _, err := store.SaveReport(inc.ProjectName, inc.TicketNo, 1, "trace01", "## 结论与根因摘要\nOK"); err != nil {
		t.Fatalf("SaveReport: %v", err)
	}
	latest, err := store.ReadLatestReport(inc.ProjectName, inc.TicketNo)
	if err != nil || !strings.Contains(latest, "结论与根因摘要") {
		t.Fatalf("ReadLatestReport: %q err=%v", latest, err)
	}
}
