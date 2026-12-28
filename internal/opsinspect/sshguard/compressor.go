package sshguard

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	importantLineRe = regexp.MustCompile(`(?i)\b(error|err|warn|warning|fatal|panic|exception|traceback|fail|failed|timeout|refused|denied|disconnect|broken|crash|oom|killed|standby|active|alarm|alert)\b`)
	heartbeatLineRe = regexp.MustCompile(`(?i)(?:\bheartbeat\b.*\b(?:ok|success|ack|alive|received|sent)\b|\b(?:ping|pong)\b.*\b(?:ok|success|alive)\b|\bhealth\s*check\b.*\b(?:ok|pass|passed|healthy|200)\b|\bkeepalive\b.*\b(?:ok|ack|success)\b|心跳(?:正常|成功|回复|保活)|健康检查(?:通过|正常|成功))`)
	timestampRe     = regexp.MustCompile(`\b(?:\d{4}[-/]\d{2}[-/]\d{2}[T\s])?\d{2}:\d{2}:\d{2}(?:[.,]\d{1,6})?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	hexRe           = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`)
	multiSpaceRe    = regexp.MustCompile(`\s+`)

	noCompressCmds = map[string]bool{
		"mysql": true, "redis-cli": true, "cat": true, "head": true, "ls": true,
		"ps": true, "df": true, "free": true, "ss": true, "netstat": true, "stat": true, "file": true,
		"tar": true, "unzip": true, "jq": true, "diff": true,
	}
)

type CompressionStats struct {
	RawLines         int
	KeptLines        int
	DroppedEmpty     int
	DroppedHeartbeat int
	MergedDuplicates int
}

func ShouldCompressOutput(command, rawOut string, enabled bool) bool {
	if !enabled || len(rawOut) <= 3000 {
		return false
	}
	segs := splitPipeline(command)
	if len(segs) == 0 {
		return true
	}
	parts := strings.Fields(segs[0])
	if len(parts) == 0 {
		return true
	}
	base := parts[0]
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	return !noCompressCmds[base]
}

func fingerprintLine(line string) string {
	s := timestampRe.ReplaceAllString(strings.TrimSpace(line), "<TS>")
	s = hexRe.ReplaceAllString(s, "<HEX>")
	return multiSpaceRe.ReplaceAllString(s, " ")
}

func CompressLogOutput(raw string) (string, CompressionStats) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	stats := CompressionStats{RawLines: len(lines)}

	type bucket struct {
		sample string
		count  int
		firstT string
		lastT  string
	}
	var order []string
	buckets := map[string]*bucket{}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			stats.DroppedEmpty++
			continue
		}
		if heartbeatLineRe.MatchString(trimmed) && !importantLineRe.MatchString(trimmed) {
			stats.DroppedHeartbeat++
			continue
		}
		fp := fingerprintLine(trimmed)
		ts := timestampRe.FindString(trimmed)
		if b, ok := buckets[fp]; ok {
			b.count++
			if ts != "" {
				b.lastT = ts
			}
			stats.MergedDuplicates++
		} else {
			order = append(order, fp)
			buckets[fp] = &bucket{sample: line, count: 1, firstT: ts, lastT: ts}
		}
	}

	var out []string
	for _, fp := range order {
		b := buckets[fp]
		if b.count > 1 {
			win := ""
			if b.firstT != "" && b.lastT != "" && b.firstT != b.lastT {
				win = fmt.Sprintf("，时间窗 %s ~ %s", b.firstT, b.lastT)
			}
			out = append(out, fmt.Sprintf("%s  [同类重复 ×%d%s]", b.sample, b.count, win))
		} else {
			out = append(out, b.sample)
		}
	}
	stats.KeptLines = len(out)
	header := fmt.Sprintf("[Layer0 零Token降噪: 原始 %d 行 -> 保留 %d 行 (滤空行 %d / 心跳 %d / 合并重复 %d)]\n",
		stats.RawLines, stats.KeptLines, stats.DroppedEmpty, stats.DroppedHeartbeat, stats.MergedDuplicates)
	return header + strings.Join(out, "\n"), stats
}

func TruncateHeadTail(text string, maxChars int) (string, bool) {
	runes := []rune(text)
	if maxChars <= 0 || len(runes) <= maxChars {
		return text, false
	}
	head := maxChars * 2 / 5
	tail := maxChars - head
	omitted := len(runes) - maxChars
	return string(runes[:head]) + fmt.Sprintf("\n\n... [已省略中间 %d 字符，建议加 grep/tail 缩小范围] ...\n\n", omitted) + string(runes[len(runes)-tail:]), true
}
