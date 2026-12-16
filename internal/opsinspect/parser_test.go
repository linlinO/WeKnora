package opsinspect

import (
	"strings"
	"testing"
)

func TestParseMessageAndONESURLExtraction(t *testing.T) {
	// 1. Standard ONES group notification with explicit ticket label
	msg := `@知识库助手 告警未触发
编号：#10234
项目：华东数据中心
状态：处理中
负责人：张三
https://ones.example.com/project/#/team/T1/task/ABC98765
NPC：192.168.20.157:20010
SSH信息：root / SuperSecret!99`

	parsed := ParseMessage(msg)
	if parsed.ONES.TicketNo != "#10234" {
		t.Fatalf("expected ticket #10234, got %q", parsed.ONES.TicketNo)
	}
	if parsed.ONES.Project != "华东数据中心" {
		t.Fatalf("expected project 华东数据中心, got %q", parsed.ONES.Project)
	}
	if parsed.ONES.Title != "告警未触发" {
		t.Fatalf("expected title 告警未触发, got %q", parsed.ONES.Title)
	}
	if parsed.Endpoint != "192.168.20.157:20010" || !parsed.AccessViaNPC {
		t.Fatalf("expected NPC endpoint 192.168.20.157:20010, got %q npc=%v", parsed.Endpoint, parsed.AccessViaNPC)
	}
	if parsed.SSHUser != "root" || parsed.SSHPassword != "SuperSecret!99" {
		t.Fatalf("unexpected SSH creds: %q / %q", parsed.SSHUser, parsed.SSHPassword)
	}

	// 2. Fallback ticket extraction from ONES URL when 编号 label is omitted
	msgURLOnly := `项目：上海移动机房
工单链接：https://ones.company.com/project/#/team/xyz/task/TASK-88901
电源模块断连如何排查？`
	parsedURL := ParseMessage(msgURLOnly)
	if parsedURL.ONES.Project != "上海移动机房" {
		t.Fatalf("expected project 上海移动机房, got %q", parsedURL.ONES.Project)
	}
	if parsedURL.ONES.TicketNo != "TASK-88901" {
		t.Fatalf("expected ticket extracted from URL TASK-88901, got %q", parsedURL.ONES.TicketNo)
	}

	// 3. Redact inline passwords
	redacted := RedactInlineCredentials(msg)
	if strings.Contains(redacted, "SuperSecret!99") {
		t.Fatalf("password leaked after RedactInlineCredentials: %s", redacted)
	}
	if !strings.Contains(redacted, "root / ***") {
		t.Fatalf("expected redacted placeholder, got: %s", redacted)
	}
}

func TestParseOpsCommands(t *testing.T) {
	cases := []struct {
		raw  string
		name string
		arg  string
	}{
		{"@机器人 /ops status", "status", ""},
		{"@机器人 /ops reset", "reset", ""},
		{"@机器人 切换工单 项目：A 编号：T-2", "reset", "项目：A 编号：T-2"},
		{"@机器人 查看详情", "detail", ""},
		{"@机器人 /review 确认为配置缺失导致", "review", "确认为配置缺失导致"},
	}
	for _, tc := range cases {
		cmd, ok := ParseOpsCommand(tc.raw)
		if !ok || cmd.Name != tc.name || cmd.Arg != tc.arg {
			t.Fatalf("ParseOpsCommand(%q) = (%+v, %v), want name=%q arg=%q", tc.raw, cmd, ok, tc.name, tc.arg)
		}
	}
}
