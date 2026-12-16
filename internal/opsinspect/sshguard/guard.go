package sshguard

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
)

type ReadOnlyError struct {
	Reason string
}

func (e *ReadOnlyError) Error() string {
	return e.Reason
}

var (
	safeStderrDevNullRe = regexp.MustCompile(`(^|\s)2\s*>\s*/dev/null(\s|\||$)`)
	safeSSHHostRe       = regexp.MustCompile(`^(?:([A-Za-z0-9_.\-]{1,32})@)?([A-Za-z0-9][A-Za-z0-9_.\-]{0,127})(?::(\d{1,5}))?$`)
	safeContainerRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]{0,127}$`)
	safeK8sNameRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-]{0,127}$`)
	sedWriteRe          = regexp.MustCompile(`(?:^|;)\s*w\s+`)
	awkSystemRe         = regexp.MustCompile(`\bsystem\s*\(`)
	mysqlReadOnlyRe     = regexp.MustCompile(`(?i)^(SELECT|SHOW|DESCRIBE|DESC|EXPLAIN)\b`)
	mysqlForbiddenRe    = regexp.MustCompile(`(?i)\b(INTO\s+OUTFILE|INTO\s+DUMPFILE|INSERT|UPDATE|DELETE|DROP|ALTER|TRUNCATE|CREATE|GRANT|REVOKE|SET\s+GLOBAL)\b`)
	passwordRedactRe    = regexp.MustCompile(`(?i)(--password(?:=|\s+)|-p\s+|password[=:]\s*)(\S+)`)
)

type forbiddenPattern struct {
	re     *regexp.Regexp
	reason string
}

var forbiddenShellPatterns = []forbiddenPattern{
	{regexp.MustCompile(`[\r\n]`), "禁止多行命令注入"},
	{regexp.MustCompile(`(?:^|[^0-9])(?:[0-9]&?)?>`), "禁止输出重定向 (>, >>)"},
	{regexp.MustCompile(`<>`), "禁止读写重定向 (<>)"},
	{regexp.MustCompile(`;`), "禁止分号拼接多条命令 (;)"},
	{regexp.MustCompile(`&&|\|\|`), "禁止逻辑连接多条命令 (&&, ||)"},
	{regexp.MustCompile(`(?:^|\s)&(?:\s|$)`), "禁止后台执行 (&)"},
	{regexp.MustCompile("`"), "禁止反引号命令替换 (`...`)"},
	{regexp.MustCompile(`\$\(`), "禁止子命令替换 ($(...))"},
	{regexp.MustCompile(`<\(|>\(`), "禁止进程替换 (<(...), >(...))"},
}

var allowedBaseCommands = map[string]bool{
	"cat": true, "head": true, "tail": true, "grep": true, "egrep": true, "fgrep": true,
	"zgrep": true, "zcat": true, "ls": true, "stat": true, "file": true, "wc": true,
	"du": true, "find": true, "readlink": true, "realpath": true, "md5sum": true, "sha256sum": true,
	"awk": true, "sed": true, "cut": true, "sort": true, "uniq": true, "tr": true, "strings": true,
	"ps": true, "top": true, "uptime": true, "free": true, "df": true, "ss": true, "netstat": true,
	"ip": true, "ifconfig": true, "route": true, "lsof": true, "hostname": true, "uname": true,
	"date": true, "timedatectl": true, "who": true, "w": true, "last": true, "dmesg": true,
	"lsblk": true, "mount": true, "env": true, "printenv": true, "id": true, "pwd": true,
	"which": true, "whereis": true,
	"systemctl": true, "service": true, "journalctl": true, "docker": true, "crictl": true,
	"kubectl": true, "supervisorctl": true,
	"curl": true, "redis-cli": true, "mysql": true,
}

var (
	allowedSystemctlSubcmds     = map[string]bool{"status": true, "is-active": true, "is-enabled": true, "show": true, "list-units": true, "list-unit-files": true, "cat": true}
	allowedDockerSubcmds        = map[string]bool{"ps": true, "logs": true, "inspect": true, "stats": true, "images": true, "top": true, "version": true, "info": true}
	allowedKubectlSubcmds       = map[string]bool{"get": true, "describe": true, "logs": true, "top": true, "events": true, "version": true, "cluster-info": true}
	allowedSupervisorctlSubcmds = map[string]bool{"status": true, "pid": true, "tail": true}
	forbiddenFindArgs           = map[string]bool{"-delete": true, "-exec": true, "-execdir": true, "-ok": true, "-okdir": true, "-fls": true, "-fprint": true, "-fprint0": true, "-fprintf": true}
	forbiddenCurlFlags          = map[string]bool{"-o": true, "--output": true, "-O": true, "--remote-name": true, "-d": true, "--data": true, "--data-raw": true, "--data-binary": true, "--data-urlencode": true, "-F": true, "--form": true, "-T": true, "--upload-file": true}
	allowedRedisCmds            = map[string]bool{"get": true, "mget": true, "hget": true, "hgetall": true, "hmget": true, "hkeys": true, "hlen": true, "lrange": true, "llen": true, "smembers": true, "scard": true, "sismember": true, "zrange": true, "zrevrange": true, "zcard": true, "zscore": true, "type": true, "ttl": true, "pttl": true, "exists": true, "dbsize": true, "info": true, "scan": true, "hscan": true, "sscan": true, "zscan": true, "keys": true, "ping": true, "time": true}
)

// ValidateAllowedTarget checks whether host is permitted by allowedRules (comma/newline-separated
// CIDRs, exact IPs, exact hostnames, or *.suffix wildcard domains). Loopback and link-local hosts
// are blocked unless explicitly matched by a rule.
func ValidateAllowedTarget(host string, allowedRules string) error {
	h := strings.TrimSpace(host)
	if h == "" {
		return &ReadOnlyError{Reason: "目标主机不能为空"}
	}
	var rules []string
	for _, part := range strings.FieldsFunc(allowedRules, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';'
	}) {
		if p := strings.TrimSpace(part); p != "" {
			rules = append(rules, p)
		}
	}

	ip := net.ParseIP(h)
	if len(rules) == 0 {
		if ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()) {
			return &ReadOnlyError{Reason: fmt.Sprintf("默认禁止连接本机或链路本地地址 `%s`，如需放行请在运维设置中配置白名单", h)}
		}
		if strings.EqualFold(h, "localhost") {
			return &ReadOnlyError{Reason: "默认禁止连接 localhost，如需放行请在运维设置中配置白名单"}
		}
		return nil
	}

	lowHost := strings.ToLower(h)
	for _, rule := range rules {
		if strings.Contains(rule, "/") {
			if _, ipNet, err := net.ParseCIDR(rule); err == nil && ip != nil && ipNet.Contains(ip) {
				return nil
			}
			continue
		}
		if rIP := net.ParseIP(rule); rIP != nil && ip != nil && rIP.Equal(ip) {
			return nil
		}
		lowRule := strings.ToLower(rule)
		if strings.HasPrefix(lowRule, "*.") {
			suffix := lowRule[1:]
			if strings.HasSuffix(lowHost, suffix) && len(lowHost) > len(suffix) {
				return nil
			}
			continue
		}
		if lowHost == lowRule {
			return nil
		}
	}
	return &ReadOnlyError{Reason: fmt.Sprintf("目标地址 `%s` 不在管理员配置的 NPC 允许白名单内，已拒绝连接", h)}
}

func ValidateReadOnlyCommand(command string) (string, error) {
	cleaned := strings.TrimSpace(command)
	if cleaned == "" {
		return "", &ReadOnlyError{Reason: "命令不能为空"}
	}
	unquoted := stripQuotedStrings(cleaned)
	unquoted = safeStderrDevNullRe.ReplaceAllString(unquoted, "${1} ${2}")
	for _, pat := range forbiddenShellPatterns {
		if pat.re.MatchString(unquoted) {
			return "", &ReadOnlyError{Reason: pat.reason}
		}
	}
	segments := splitPipeline(cleaned)
	if len(segments) == 0 {
		return "", &ReadOnlyError{Reason: "命令不能为空"}
	}
	for _, seg := range segments {
		segClean := strings.TrimSpace(safeStderrDevNullRe.ReplaceAllString(seg, "${1} ${2}"))
		if err := validateSingleSegment(segClean); err != nil {
			return "", err
		}
	}
	return cleaned, nil
}

func stripQuotedStrings(cmd string) string {
	var b strings.Builder
	inSingle, inDouble, escaped := false, false, false
	for _, ch := range cmd {
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

func splitPipeline(cmd string) []string {
	var segs []string
	var b strings.Builder
	inSingle, inDouble, escaped := false, false, false
	for _, ch := range cmd {
		if escaped {
			b.WriteRune(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			b.WriteRune(ch)
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			b.WriteRune(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			b.WriteRune(ch)
			continue
		}
		if ch == '|' && !inSingle && !inDouble {
			segs = append(segs, strings.TrimSpace(b.String()))
			b.Reset()
			continue
		}
		b.WriteRune(ch)
	}
	if tail := strings.TrimSpace(b.String()); tail != "" {
		segs = append(segs, tail)
	}
	return segs
}

func splitPOSIXArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inSingle, inDouble, escaped, hasToken := false, false, false, false
	for _, ch := range s {
		if escaped {
			cur.WriteRune(ch)
			escaped = false
			hasToken = true
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			hasToken = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t') {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteRune(ch)
		hasToken = true
	}
	if inSingle || inDouble || escaped {
		return nil, errors.New("未闭合的引号或转义符")
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args, nil
}

func validateSingleSegment(segment string) error {
	tokens, err := splitPOSIXArgs(segment)
	if err != nil {
		return &ReadOnlyError{Reason: fmt.Sprintf("命令语法无法解析，已拒绝执行: %v", err)}
	}
	if len(tokens) == 0 {
		return &ReadOnlyError{Reason: "禁止空管道段"}
	}
	base := tokens[0]
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	if !allowedBaseCommands[base] {
		return &ReadOnlyError{Reason: fmt.Sprintf("命令 `%s` 不在只读白名单内，已拒绝执行", base)}
	}
	args := tokens[1:]
	switch base {
	case "sed":
		for _, a := range args {
			if a == "-i" || strings.HasPrefix(a, "-i") || strings.HasPrefix(a, "--in-place") {
				return &ReadOnlyError{Reason: "禁止 sed 原地修改文件 (-i)"}
			}
			if sedWriteRe.MatchString(a) {
				return &ReadOnlyError{Reason: "禁止 sed 写文件指令 (w)"}
			}
		}
	case "awk":
		joined := strings.Join(args, " ")
		if awkSystemRe.MatchString(joined) || strings.Contains(joined, ">") || strings.Contains(joined, "getline") {
			return &ReadOnlyError{Reason: "禁止 awk 执行外部命令或写文件"}
		}
	case "find":
		for _, a := range args {
			if forbiddenFindArgs[a] {
				return &ReadOnlyError{Reason: fmt.Sprintf("禁止 find 使用危险参数 `%s`", a)}
			}
		}
	case "mount":
		if len(args) > 0 {
			return &ReadOnlyError{Reason: "mount 仅允许无参数只读查看挂载状态"}
		}
	case "systemctl":
		sub := firstPositional(args)
		if !allowedSystemctlSubcmds[sub] {
			return &ReadOnlyError{Reason: fmt.Sprintf("systemctl 仅允许只读子命令，已拒绝 `%s`", sub)}
		}
	case "service":
		ok := false
		for _, a := range args {
			if a == "status" || a == "--status-all" {
				ok = true
				break
			}
		}
		if !ok {
			return &ReadOnlyError{Reason: "service 仅允许 status / --status-all 只读查询"}
		}
	case "docker", "crictl":
		sub := firstPositional(args)
		if !allowedDockerSubcmds[sub] {
			return &ReadOnlyError{Reason: fmt.Sprintf("%s 仅允许只读子命令，已拒绝 `%s`", base, sub)}
		}
	case "kubectl":
		sub := firstPositional(args)
		if !allowedKubectlSubcmds[sub] {
			return &ReadOnlyError{Reason: fmt.Sprintf("kubectl 仅允许只读子命令，已拒绝 `%s`", sub)}
		}
	case "supervisorctl":
		sub := firstPositional(args)
		if !allowedSupervisorctlSubcmds[sub] {
			return &ReadOnlyError{Reason: fmt.Sprintf("supervisorctl 仅允许只读子命令，已拒绝 `%s`", sub)}
		}
	case "curl":
		for i, a := range args {
			if forbiddenCurlFlags[a] || strings.HasPrefix(a, "--output=") || strings.HasPrefix(a, "--data=") {
				return &ReadOnlyError{Reason: fmt.Sprintf("curl 禁止写操作或落盘参数 `%s`", a)}
			}
			if (a == "-X" || a == "--request") && i+1 < len(args) {
				m := strings.ToUpper(args[i+1])
				if m != "GET" && m != "HEAD" && m != "OPTIONS" {
					return &ReadOnlyError{Reason: fmt.Sprintf("curl 禁止非只读 HTTP 方法 `%s`", m)}
				}
			}
		}
	case "redis-cli":
		optsWithVal := map[string]bool{"-h": true, "-p": true, "-a": true, "-n": true, "-s": true, "--user": true, "--pass": true, "-u": true}
		redisCmd := ""
		for i := 0; i < len(args); i++ {
			if optsWithVal[args[i]] {
				i++
				continue
			}
			if strings.HasPrefix(args[i], "-") {
				continue
			}
			redisCmd = strings.ToLower(args[i])
			break
		}
		if !allowedRedisCmds[redisCmd] {
			return &ReadOnlyError{Reason: fmt.Sprintf("redis-cli 仅允许只读命令，已拒绝 `%s`", redisCmd)}
		}
	case "mysql":
		sql := ""
		for i, a := range args {
			if (a == "-e" || a == "--execute") && i+1 < len(args) {
				sql = strings.TrimSpace(args[i+1])
				break
			}
			if strings.HasPrefix(a, "--execute=") {
				sql = strings.TrimSpace(strings.TrimPrefix(a, "--execute="))
				break
			}
		}
		if sql == "" {
			return &ReadOnlyError{Reason: "mysql 仅允许通过 -e 执行单条只读查询"}
		}
		if !mysqlReadOnlyRe.MatchString(sql) {
			return &ReadOnlyError{Reason: "mysql 仅允许 SELECT / SHOW / DESCRIBE / EXPLAIN 只读语句"}
		}
		if mysqlForbiddenRe.MatchString(sql) {
			return &ReadOnlyError{Reason: "mysql 查询包含写操作关键字，已拒绝"}
		}
	}
	return nil
}

func firstPositional(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func RedactCommand(cmd string) string {
	return passwordRedactRe.ReplaceAllString(cmd, `${1}***`)
}
