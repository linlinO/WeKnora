package opsinspect

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	summaryHeadingRe   = regexp.MustCompile(`(?im)(?:^|\n)#{1,3}\s*(?:\d+[.、]\s*)?(?:结论与根因摘要|结论摘要|核心结论|根因与结论)\s*\n`)
	detailHeadingRe    = regexp.MustCompile(`(?im)(?:^|\n)#{1,3}\s*(?:\d+[.、]\s*)?(?:详细排查过程与证据|详细排查过程|详细证据|排查详情|关键时间线|关键日志证据|附录)`)
	rootCauseHeadingRe = regexp.MustCompile(`(?im)(?:^|\n)#{1,3}\s*(?:\d+[.、]\s*)?(?:根因结论|根因分析|根因|结论与建议|恢复建议|处理建议)[^\n]*\n`)
	fencedCodeBlockRe  = regexp.MustCompile("(?s)```.*?```")
)

const defaultBriefMaxRunes = 1200

// ExtractBriefSummary extracts the concise conclusion / root-cause / suggestion
// portion of a troubleshooting report for WeCom group display, collapsing fenced
// log blocks so full evidence remains in the persisted report / downloadable doc.
func ExtractBriefSummary(report string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = defaultBriefMaxRunes
	}
	text := strings.TrimSpace(report)
	if text == "" {
		return "（本次排查未返回有效文本结论）"
	}

	if loc := summaryHeadingRe.FindStringIndex(text); loc != nil {
		rest := text[loc[1]:]
		if endLoc := detailHeadingRe.FindStringIndex(rest); endLoc != nil {
			rest = rest[:endLoc[0]]
		}
		brief := strings.TrimSpace(fencedCodeBlockRe.ReplaceAllString(rest, "（日志片段详见完整报告文档）"))
		if brief != "" {
			return truncateRunesWithSuffix(brief, maxRunes, "\n...（更多详情见下方完整报告文档）")
		}
	}

	noCode := strings.TrimSpace(fencedCodeBlockRe.ReplaceAllString(text, "（日志片段详见完整报告文档）"))
	if len([]rune(noCode)) <= maxRunes {
		return noCode
	}
	if loc := rootCauseHeadingRe.FindStringIndex(noCode); loc != nil {
		rcPart := strings.TrimSpace(noCode[loc[0]:])
		return truncateRunesWithSuffix(rcPart, maxRunes, "\n...（更多详情见下方完整报告文档）")
	}
	return truncateRunesWithSuffix(noCode, maxRunes, "\n...（更多详情见下方完整报告文档）")
}

func truncateRunesWithSuffix(s string, maxRunes int, suffix string) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(r[:maxRunes])) + suffix
}

// FormatWeComBriefCard renders the concise group-chat conclusion card paired with
// offline download / detail / Web workspace actions (no cross-DM /resume).
func FormatWeComBriefCard(report string, inc *OpsIncidentContext, audits []AuditRecord, durationSeconds int) string {
	brief := ExtractBriefSummary(report, defaultBriefMaxRunes)

	targetLabel := "现场环境"
	round := 0
	if inc != nil {
		parts := make([]string, 0, 2)
		if p := strings.TrimSpace(inc.ProjectName); p != "" {
			parts = append(parts, p)
		}
		if ep := strings.TrimSpace(inc.Endpoint); ep != "" {
			parts = append(parts, "`"+ep+"`")
		}
		if len(parts) > 0 {
			targetLabel = strings.Join(parts, " / ")
		}
		round = inc.RoundCount
	}

	title := fmt.Sprintf("### 排查结论与根因（%s）", targetLabel)
	if round > 1 {
		title = fmt.Sprintf("### 第 %d 轮排查结论（%s）", round, targetLabel)
	}

	executed := 0
	blocked := 0
	for _, a := range audits {
		if a.Status == "BLOCKED" {
			blocked++
		} else {
			executed++
		}
	}

	var stats []string
	if durationSeconds > 0 {
		stats = append(stats, fmt.Sprintf("耗时 `%ds`", durationSeconds))
	}
	if len(audits) > 0 {
		stats = append(stats, fmt.Sprintf("只读命令 `%d` 条", executed))
		if blocked > 0 {
			stats = append(stats, fmt.Sprintf("安全拦截 `%d` 条", blocked))
		}
	}
	statsLine := "全程只读"
	if len(stats) > 0 {
		statsLine = strings.Join(stats, " · ") + "（全程只读）"
	}

	return fmt.Sprintf(
		"%s\n\n%s\n\n---\n- **执行概况**：%s\n- **离线完整报告**：回复 **`下载文档`**（Word `.docx`）或 **`下载文档 md`**（Markdown）即可直接获取\n> 其他操作：回复 **`查看详情`** 展开全文 ｜ 直接 `@我` 继续**追问** ｜ 如需深度浏览历史与审计记录，请前往 **Web 运维工作区**",
		title, brief, statsLine,
	)
}

// FormatWeComBriefReply returns a concise conclusion card for remote_debug ops turns
// whose full report is persisted locally; other roles return fullReport unchanged.
func (s *Service) FormatWeComBriefReply(tc *TurnContext, fullReport string) string {
	if s == nil || tc == nil || tc.Context == nil || tc.Policy == nil {
		return fullReport
	}
	if !tc.Policy.PersistWorkspace || (tc.OpsMode != OpsModeRemoteDebug && !tc.Policy.EnableReadonlySSH) {
		return fullReport
	}
	if !tc.Context.HasDirectoryKeys() {
		return fullReport
	}
	pKey, sKey := tc.Context.WorkspaceDirKeys()
	var audits []AuditRecord
	if s.fs != nil && tc.TraceID != "" {
		audits = s.fs.ReadAuditRecords(pKey, sKey, tc.TraceID)
	}
	durSeconds := 0
	if !tc.StartedAt.IsZero() {
		durSeconds = int(time.Since(tc.StartedAt).Seconds())
		if durSeconds < 1 {
			durSeconds = 1
		}
	}
	return FormatWeComBriefCard(fullReport, tc.Context, audits, durSeconds)
}
