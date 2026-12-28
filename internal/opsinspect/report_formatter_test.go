package opsinspect

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestExtractBriefSummaryAndCard(t *testing.T) {
	report := `# 排查报告

## 结论与根因摘要
- **结论**：xanole 告警延迟 30s
- **根因**：双机主备切换后备机规则未刷新
` + "```text\nvery long raw log line\n```" + `
- **建议**：检查主备同步状态

## 详细排查过程与证据
这里是非常长的详细日志过程...`

	brief := ExtractBriefSummary(report, 1200)
	if !strings.Contains(brief, "xanole 告警延迟") {
		t.Fatalf("expected conclusion in brief, got %q", brief)
	}
	if strings.Contains(brief, "very long raw log line") {
		t.Fatalf("expected fenced code block to be collapsed, got %q", brief)
	}
	if strings.Contains(brief, "这里是非常长的详细日志过程") {
		t.Fatalf("expected detail section to be excluded, got %q", brief)
	}

	inc := &OpsIncidentContext{ProjectName: "示例项目", Endpoint: "10.0.0.10:20010", RoundCount: 2}
	audits := []AuditRecord{
		{Status: "OK", Command: "ps -ef"},
		{Status: "PREFLIGHT", Command: "df -h"},
		{Status: "BLOCKED", Command: "rm -rf /tmp/x"},
	}
	card := FormatWeComBriefCard(report, inc, audits, 42)
	if !strings.Contains(card, "第 2 轮排查结论") || !strings.Contains(card, "耗时 `42s`") || !strings.Contains(card, "只读命令 `2` 条") || !strings.Contains(card, "安全拦截 `1` 条") {
		t.Fatalf("unexpected card content:\n%s", card)
	}
	if !strings.Contains(card, "下载文档") || !strings.Contains(card, "查看详情") || strings.Contains(card, "/resume") {
		t.Fatalf("unexpected action footer (must include download/detail and exclude /resume):\n%s", card)
	}
}

func TestExportMarkdownToDocx(t *testing.T) {
	md := `# 故障排查报告

## 结论与根因摘要
- **根因**：磁盘空间达到 ` + "`100%`" + `
- 影响服务：xanole

> 提示：现场全程只读

| 节点 | 状态 | 备注 |
| :--- | :--- | :--- |
| master | active | ok |

` + "```bash\ndf -h / /opt\n```" + `
`
	data, err := ExportMarkdownToDocx(md)
	if err != nil {
		t.Fatalf("ExportMarkdownToDocx: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("invalid zip archive: %v", err)
	}
	found := map[string]bool{}
	for _, f := range zr.File {
		found[f.Name] = true
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		// Every XML part inside the .docx must parse cleanly.
		dec := xml.NewDecoder(bytes.NewReader(raw))
		for {
			_, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("invalid XML in %s: %v\n%s", f.Name, err, string(raw))
			}
		}
		if f.Name == "word/document.xml" {
			s := string(raw)
			if !strings.Contains(s, "故障排查报告") || !strings.Contains(s, "df -h / /opt") || !strings.Contains(s, "<w:tbl>") {
				t.Fatalf("missing expected content in document.xml: %s", s)
			}
		}
	}
	for _, req := range []string{"[Content_Types].xml", "_rels/.rels", "word/_rels/document.xml.rels", "word/styles.xml", "word/document.xml"} {
		if !found[req] {
			t.Fatalf("missing required OOXML part %s", req)
		}
	}
}

func TestParseOpsDownloadDocCommand(t *testing.T) {
	cases := []struct {
		in      string
		wantArg string
		wantOK  bool
	}{
		{"下载文档", "docx", true},
		{"下载文档 md", "md", true},
		{"/doc docx", "docx", true},
		{"@机器人 导出报告 md", "md", true},
		{"查看详情", "", false},
	}
	for _, tc := range cases {
		cmd, ok := ParseOpsCommand(tc.in)
		if !tc.wantOK {
			if ok && cmd.Name == "download_doc" {
				t.Errorf("ParseOpsCommand(%q) unexpectedly returned download_doc", tc.in)
			}
			continue
		}
		if !ok || cmd.Name != "download_doc" || cmd.Arg != tc.wantArg {
			t.Errorf("ParseOpsCommand(%q) = (%+v, %v), want (download_doc, %q, true)", tc.in, cmd, ok, tc.wantArg)
		}
	}
}
