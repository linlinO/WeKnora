package sshguard

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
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
	"zgrep": true, "zcat": true, "xzcat": true, "bzcat": true, "tar": true, "unzip": true, "gzip": true,
	"ls": true, "stat": true, "file": true, "wc": true,
	"du": true, "find": true, "readlink": true, "realpath": true, "md5sum": true, "sha256sum": true,
	"awk": true, "sed": true, "cut": true, "sort": true, "uniq": true, "tr": true, "strings": true,
	"jq": true, "diff": true,
	"ps": true, "top": true, "uptime": true, "free": true, "df": true, "ss": true, "netstat": true,
	"ip": true, "ifconfig": true, "route": true, "lsof": true, "hostname": true, "uname": true,
	"date": true, "timedatectl": true, "who": true, "w": true, "last": true, "dmesg": true,
	"lsblk": true, "mount": true, "env": true, "printenv": true, "id": true, "pwd": true,
	"which": true, "whereis": true, "ping": true, "timeout": true,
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

	validCmdNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	validSubcmdNameRe = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._=-]{0,63}$`)
	validTimeoutDurRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)s?$`)
	alphaOnlyRe       = regexp.MustCompile(`^[A-Za-z]+$`)

	// Built-in commands that carry dedicated read-only argument/subcommand validation
	// and must never be downgraded to unrestricted execution via ExtraRules.
	builtinGuardedCommands = map[string]bool{
		"sed": true, "awk": true, "find": true, "mount": true,
		"systemctl": true, "service": true, "docker": true, "crictl": true,
		"kubectl": true, "supervisorctl": true, "curl": true, "redis-cli": true, "mysql": true,
		"tar": true, "unzip": true, "gzip": true, "ping": true, "timeout": true,
	}

	// Immutable hard denylist: destructive, mutating, shell/interpreter, or privilege-escalation
	// binaries that can NEVER be added to the dynamic read-only whitelist.
	hardForbiddenCommands = map[string]bool{
		"rm": true, "rmdir": true, "mv": true, "cp": true, "dd": true, "mkfs": true,
		"fdisk": true, "parted": true, "shred": true, "truncate": true, "touch": true,
		"mkdir": true, "ln": true, "unlink": true, "chmod": true, "chown": true, "chgrp": true,
		"chattr": true, "install": true,
		"rsync": true, "scp": true, "sftp": true, "ftp": true, "wget": true,
		"kill": true, "killall": true, "pkill": true, "reboot": true, "shutdown": true,
		"poweroff": true, "halt": true, "init": true, "telinit": true,
		"sh": true, "bash": true, "zsh": true, "dash": true, "csh": true, "tcsh": true,
		"ksh": true, "fish": true, "ash": true, "su": true, "sudo": true, "doas": true,
		"pkexec": true, "exec": true, "eval": true, "source": true, "xargs": true,
		"nohup": true, "screen": true, "tmux": true, "at": true, "batch": true, "crontab": true,
		"vi": true, "vim": true, "nvim": true, "nano": true, "ed": true, "ex": true, "tee": true,
		"python": true, "python2": true, "python3": true, "perl": true, "ruby": true,
		"node": true, "php": true, "lua": true, "gcc": true, "cc": true, "make": true,
		"go": true, "java": true, "expect": true, "socat": true, "nc": true, "ncat": true,
		"netcat": true, "ssh": true, "apt": true, "apt-get": true, "yum": true, "dnf": true,
		"rpm": true, "dpkg": true, "apk": true, "pip": true, "pip3": true, "npm": true, "helm": true,
		"useradd": true, "usermod": true, "userdel": true, "groupadd": true, "groupdel": true,
		"passwd": true, "chpasswd": true, "visudo": true, "umount": true, "swapon": true,
		"swapoff": true, "sysctl": true, "ipset": true, "ufw": true, "firewall-cmd": true,
	}

	// Mutating subcommands that cannot be added even inside cmd:sub1,sub2 rules.
	hardForbiddenSubcommands = map[string]bool{
		"rm": true, "remove": true, "delete": true, "del": true, "purge": true,
		"restart": true, "stop": true, "start": true, "reload": true, "kill": true,
		"exec": true, "run": true, "apply": true, "patch": true, "edit": true, "create": true,
		"set": true, "write": true, "update": true, "upgrade": true, "install": true, "uninstall": true,
		"drop": true, "truncate": true, "flushall": true, "flushdb": true,
		"shutdown": true, "reboot": true, "poweroff": true, "reset": true, "switchover": true, "failover": true,
	}
)

// CommandPolicy carries tenant-configurable dynamic read-only command adjustments.
// Immutable shell syntax restrictions and hardForbiddenCommands ALWAYS remain enforced.
type CommandPolicy struct {
	ExtraRules       string `json:"extra_readonly_commands"`
	DisabledCommands string `json:"disabled_readonly_commands"`
}

// ParsedCommandPolicy is the validated, ready-to-evaluate representation of CommandPolicy.
type ParsedCommandPolicy struct {
	ExtraUnrestricted map[string]bool
	ExtraSubcommands  map[string]map[string]bool
	Disabled          map[string]bool
}

// BuiltinCommandCategory groups built-in read-only commands for Settings UI display.
type BuiltinCommandCategory struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Commands []string `json:"commands"`
}

// CommandRulePreset is a one-click read-only rule suggestion displayed in Settings UI.
type CommandRulePreset struct {
	Rule  string `json:"rule"`
	Label string `json:"label"`
}

// BuiltinWhitelistInfo exposes built-in read-only command metadata to the Admin Settings UI.
type BuiltinWhitelistInfo struct {
	Categories        []BuiltinCommandCategory `json:"categories"`
	SubcommandRules   map[string][]string      `json:"subcommand_rules"`
	ForbiddenCommands []string                 `json:"forbidden_commands"`
	ImmutableSyntax   []string                 `json:"immutable_syntax"`
	Presets           []CommandRulePreset      `json:"presets"`
}

// BuiltinWhitelistMetadata returns the authoritative built-in read-only whitelist metadata for UI display.
func BuiltinWhitelistMetadata() BuiltinWhitelistInfo {
	sortedKeys := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	categories := []BuiltinCommandCategory{
		{
			Key:      "files_logs",
			Label:    "文件与日志查看",
			Commands: []string{"cat", "head", "tail", "grep", "egrep", "fgrep", "zgrep", "zcat", "xzcat", "bzcat", "tar", "unzip", "gzip", "ls", "stat", "file", "wc", "du", "find", "readlink", "realpath", "md5sum", "sha256sum", "awk", "sed", "cut", "sort", "uniq", "tr", "strings", "jq", "diff"},
		},
		{
			Key:      "system_network",
			Label:    "进程、资源与网络",
			Commands: []string{"ps", "top", "uptime", "free", "df", "ss", "netstat", "ip", "ifconfig", "route", "lsof", "hostname", "uname", "date", "timedatectl", "who", "w", "last", "dmesg", "lsblk", "mount", "env", "printenv", "id", "pwd", "which", "whereis", "ping", "timeout"},
		},
		{
			Key:      "service_container",
			Label:    "服务与容器（受限只读子命令）",
			Commands: []string{"systemctl", "service", "journalctl", "docker", "crictl", "kubectl", "supervisorctl"},
		},
		{
			Key:      "database_probe",
			Label:    "接口与数据库（受限只读参数）",
			Commands: []string{"curl", "redis-cli", "mysql"},
		},
	}

	subRules := map[string][]string{
		"systemctl":     sortedKeys(allowedSystemctlSubcmds),
		"service":       {"status", "--status-all"},
		"docker/crictl": sortedKeys(allowedDockerSubcmds),
		"kubectl":       sortedKeys(allowedKubectlSubcmds),
		"supervisorctl": sortedKeys(allowedSupervisorctlSubcmds),
		"curl":          {"仅 GET/HEAD/OPTIONS，禁止 -o/-O/-d/-F/-T"},
		"redis-cli":     {"仅 GET/HGET/LRANGE/INFO/SCAN/KEYS/PING 等只读命令"},
		"mysql":         {"仅 -e 单条 SELECT/SHOW/DESCRIBE/EXPLAIN"},
		"tar":           {"仅 -t/--list 列目录或 -xO/--to-stdout 解压到标准输出，禁止写盘及危险参数"},
		"unzip":         {"仅 -l/-v/-p/-c/-t/-Z 只读模式，禁止 -d 解压落盘"},
		"gzip":          {"仅 -l/-t 或 -dc 解压到标准输出，不修改原文件"},
		"ping":          {"必须指定 -c 1~20，禁止 -f/--flood"},
		"timeout":       {"时长 1~300s，禁止嵌套 timeout，内层命令继续走只读白名单校验"},
	}

	immutableSyntax := make([]string, 0, len(forbiddenShellPatterns))
	for _, p := range forbiddenShellPatterns {
		immutableSyntax = append(immutableSyntax, p.reason)
	}

	presets := []CommandRulePreset{
		{Rule: "monit:summary,status,procmatch", Label: "Monit 进程状态只读查看"},
		{Rule: "gs_om:status", Label: "openGauss / GBase8c 集群状态"},
		{Rule: "gs_ctl:query", Label: "openGauss / GBase8c 实例查询"},
		{Rule: "ethtool", Label: "网卡链路与速率查看"},
		{Rule: "iostat", Label: "磁盘 I/O 统计"},
		{Rule: "vmstat", Label: "系统内存与 CPU 统计"},
		{Rule: "dmidecode", Label: "硬件 / BIOS 信息查看"},
		{Rule: "ipmitool:sdr,sensor,sel,fru,chassis", Label: "IPMI 传感器与硬件日志只读查看"},
		{Rule: "nginx:-t,-T,-v,-V", Label: "Nginx 配置语法与版本检查"},
	}

	return BuiltinWhitelistInfo{
		Categories:        categories,
		SubcommandRules:   subRules,
		ForbiddenCommands: sortedKeys(hardForbiddenCommands),
		ImmutableSyntax:   immutableSyntax,
		Presets:           presets,
	}
}

// ParseCommandPolicy validates and compiles tenant extra/disabled read-only command rules.
func ParseCommandPolicy(policy CommandPolicy) (*ParsedCommandPolicy, error) {
	parsed := &ParsedCommandPolicy{
		ExtraUnrestricted: map[string]bool{},
		ExtraSubcommands:  map[string]map[string]bool{},
		Disabled:          map[string]bool{},
	}

	// 1. Parse disabled built-in commands (comma/newline/semicolon/whitespace separated)
	for _, rawLine := range strings.Split(strings.ReplaceAll(policy.DisabledCommands, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, part := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ',' || r == '，' || r == ';' || r == '；' || r == ' ' || r == '\t'
		}) {
			cmd := strings.TrimSpace(part)
			if cmd == "" {
				continue
			}
			if !validCmdNameRe.MatchString(cmd) {
				return nil, fmt.Errorf("禁用命令名称 `%s` 格式非法", cmd)
			}
			parsed.Disabled[cmd] = true
		}
	}

	// 2. Parse extra allowed rules: one per line (or semicolon-separated):
	//    - "cmd"               -> read-only command allowed without subcommand filter
	//    - "cmd:sub1,sub2"     -> command allowed ONLY when subcommand / first arg is in {sub1, sub2}
	for lineNo, rawLine := range strings.Split(strings.ReplaceAll(policy.ExtraRules, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Strip trailing inline comment ("# ...")
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		for _, rule := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ';' || r == '；'
		}) {
			rule = strings.TrimSpace(rule)
			if rule == "" {
				continue
			}
			cmdPart := rule
			subPart := ""
			if idx := strings.IndexAny(rule, ":："); idx >= 0 {
				cmdPart = strings.TrimSpace(rule[:idx])
				subPart = strings.TrimSpace(rule[idx+1:])
				if subPart == "" {
					return nil, fmt.Errorf("第 %d 行规则 `%s` 冒号后缺少允许的子命令列表", lineNo+1, rule)
				}
			}
			if !validCmdNameRe.MatchString(cmdPart) {
				return nil, fmt.Errorf("第 %d 行命令名 `%s` 格式非法（仅允许字母、数字、点、下划线和连字符）", lineNo+1, cmdPart)
			}
			lowCmd := strings.ToLower(cmdPart)
			if hardForbiddenCommands[lowCmd] {
				return nil, fmt.Errorf("安全红线禁止将高危命令 `%s` 加入动态白名单", cmdPart)
			}
			if builtinGuardedCommands[lowCmd] {
				return nil, fmt.Errorf("内置受控命令 `%s` 已有固定只读校验规则，不允许在扩展白名单中覆盖", cmdPart)
			}
			if subPart == "" {
				if _, hasSubs := parsed.ExtraSubcommands[cmdPart]; hasSubs {
					return nil, fmt.Errorf("命令 `%s` 同时配置了子命令限制与无限制放行，请合并为一种规则", cmdPart)
				}
				parsed.ExtraUnrestricted[cmdPart] = true
				continue
			}
			if parsed.ExtraUnrestricted[cmdPart] {
				return nil, fmt.Errorf("命令 `%s` 同时配置了无限制放行与子命令限制，请合并为一种规则", cmdPart)
			}
			if parsed.ExtraSubcommands[cmdPart] == nil {
				parsed.ExtraSubcommands[cmdPart] = map[string]bool{}
			}
			subCount := 0
			for _, rawSub := range strings.FieldsFunc(subPart, func(r rune) bool {
				return r == ',' || r == '，' || r == ' ' || r == '\t'
			}) {
				sub := strings.TrimSpace(rawSub)
				if sub == "" {
					continue
				}
				if !validSubcmdNameRe.MatchString(sub) {
					return nil, fmt.Errorf("第 %d 行命令 `%s` 的子命令 `%s` 格式非法", lineNo+1, cmdPart, sub)
				}
				if hardForbiddenSubcommands[strings.ToLower(sub)] {
					return nil, fmt.Errorf("安全红线禁止为 `%s` 放行高危变更子命令 `%s`", cmdPart, sub)
				}
				parsed.ExtraSubcommands[cmdPart][sub] = true
				subCount++
			}
			if subCount == 0 {
				return nil, fmt.Errorf("第 %d 行规则 `%s` 未指定有效子命令", lineNo+1, rule)
			}
		}
	}

	return parsed, nil
}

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
	return ValidateReadOnlyCommandWithPolicy(command, CommandPolicy{})
}

func ValidateReadOnlyCommandWithPolicy(command string, policy CommandPolicy) (string, error) {
	parsedPolicy, err := ParseCommandPolicy(policy)
	if err != nil {
		return "", &ReadOnlyError{Reason: fmt.Sprintf("只读白名单策略配置异常: %v", err)}
	}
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
		if err := validateSingleSegment(segClean, parsedPolicy); err != nil {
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

func validateSingleSegment(segment string, policy *ParsedCommandPolicy) error {
	tokens, err := splitPOSIXArgs(segment)
	if err != nil {
		return &ReadOnlyError{Reason: fmt.Sprintf("命令语法无法解析，已拒绝执行: %v", err)}
	}
	return validateSingleTokens(tokens, policy, 0)
}

func validateSingleTokens(tokens []string, policy *ParsedCommandPolicy, depth int) error {
	if len(tokens) == 0 {
		return &ReadOnlyError{Reason: "禁止空管道段"}
	}
	base := tokens[0]
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	if hardForbiddenCommands[strings.ToLower(base)] {
		return &ReadOnlyError{Reason: fmt.Sprintf("命令 `%s` 属于高危黑名单命令，已拒绝执行", base)}
	}
	if policy != nil && policy.Disabled[base] {
		return &ReadOnlyError{Reason: fmt.Sprintf("命令 `%s` 已被管理员在运维排查设置中禁用", base)}
	}

	args := tokens[1:]
	if !allowedBaseCommands[base] {
		if policy != nil && policy.ExtraUnrestricted[base] {
			return nil
		}
		if policy != nil {
			if allowedSubs, ok := policy.ExtraSubcommands[base]; ok && len(allowedSubs) > 0 {
				if len(args) == 0 {
					return &ReadOnlyError{Reason: fmt.Sprintf("命令 `%s` 必须携带允许的只读子命令/参数（允许：%s）", base, joinSortedKeys(allowedSubs))}
				}
				firstArg := args[0]
				firstPos := firstPositional(args)
				if allowedSubs[firstArg] || (firstPos != "" && allowedSubs[firstPos]) {
					return nil
				}
				shown := firstPos
				if shown == "" {
					shown = firstArg
				}
				return &ReadOnlyError{Reason: fmt.Sprintf("命令 `%s` 仅允许只读子命令 [%s]，已拒绝 `%s`", base, joinSortedKeys(allowedSubs), shown)}
			}
		}
		return &ReadOnlyError{Reason: fmt.Sprintf("命令 `%s` 不在只读白名单内，已拒绝执行（如需放行可在「系统设置 → 运维排查设置」动态调整）", base)}
	}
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
	case "tar":
		return validateTarArgs(args)
	case "unzip":
		return validateUnzipArgs(args)
	case "gzip":
		return validateGzipArgs(args)
	case "ping":
		return validatePingArgs(args)
	case "timeout":
		return validateTimeoutArgs(args, policy, depth)
	}
	return nil
}

func extractTarShortFlags(args []string) map[rune]bool {
	flags := map[rune]bool{}
	for idx, a := range args {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "--") {
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			for _, ch := range a[1:] {
				flags[ch] = true
				if ch == 'f' || ch == 'C' || ch == 'T' || ch == 'X' {
					break
				}
			}
		} else if idx == 0 && alphaOnlyRe.MatchString(a) {
			for _, ch := range a {
				flags[ch] = true
				if ch == 'f' || ch == 'C' || ch == 'T' || ch == 'X' {
					break
				}
			}
		}
	}
	return flags
}

func validateTarArgs(args []string) error {
	if len(args) == 0 {
		return &ReadOnlyError{Reason: "tar 缺少参数，仅允许 -t（列出目录）或 -xO（解压到标准输出）只读模式"}
	}
	forbiddenLong := []string{
		"--create", "--append", "--update", "--delete", "--concatenate", "--catenate",
		"--to-command", "--checkpoint-action", "--checkpoint", "--rsh-command",
		"--use-compress-program", "--remove-files",
	}
	hasList := false
	hasExtract := false
	toStdout := false
	for _, a := range args {
		low := strings.ToLower(a)
		for _, fl := range forbiddenLong {
			if low == fl || strings.HasPrefix(low, fl+"=") {
				return &ReadOnlyError{Reason: fmt.Sprintf("tar 禁止写盘或命令执行参数 `%s`", a)}
			}
		}
		switch a {
		case "--list":
			hasList = true
		case "--extract", "--get":
			hasExtract = true
		case "--to-stdout":
			toStdout = true
		}
	}
	shortFlags := extractTarShortFlags(args)
	for _, bad := range []rune{'c', 'r', 'u', 'A', 'I'} {
		if shortFlags[bad] {
			return &ReadOnlyError{Reason: "tar 禁止创建/追加/更新归档或自定义压缩程序（-c/-r/-u/-A/-I）"}
		}
	}
	if shortFlags['t'] {
		hasList = true
	}
	if shortFlags['x'] {
		hasExtract = true
	}
	if shortFlags['O'] {
		toStdout = true
	}
	if hasList && !hasExtract {
		return nil
	}
	if hasExtract && toStdout {
		return nil
	}
	if hasExtract && !toStdout {
		return &ReadOnlyError{Reason: "tar 解压禁止直接写盘，请加上 -O / --to-stdout 输出到标准输出"}
	}
	return &ReadOnlyError{Reason: "tar 仅允许只读列目录（-t/--list）或解压到标准输出（-xO/--to-stdout）"}
}

func validateUnzipArgs(args []string) error {
	if len(args) == 0 {
		return &ReadOnlyError{Reason: "unzip 仅允许只读模式（-l 列目录 / -p 解压到标准输出 / -t 校验）"}
	}
	hasReadonly := false
	for _, a := range args {
		if a == "-d" || strings.HasPrefix(a, "-d") {
			return &ReadOnlyError{Reason: "unzip 禁止 -d 解压落盘"}
		}
		switch a {
		case "-l", "-v", "-p", "-c", "-t", "-Z":
			hasReadonly = true
		}
	}
	if !hasReadonly {
		return &ReadOnlyError{Reason: "unzip 禁止直接解压落盘，仅允许 -l/-v/-p/-c/-t/-Z 只读模式"}
	}
	return nil
}

func validateGzipArgs(args []string) error {
	shortFlags := map[rune]bool{}
	hasList := false
	hasTest := false
	hasDecompress := false
	hasStdout := false
	for _, a := range args {
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") {
			for _, ch := range a[1:] {
				shortFlags[ch] = true
			}
			continue
		}
		switch a {
		case "--list":
			hasList = true
		case "--test":
			hasTest = true
		case "--decompress", "--uncompress":
			hasDecompress = true
		case "--stdout", "--to-stdout":
			hasStdout = true
		}
	}
	if shortFlags['l'] || hasList || shortFlags['t'] || hasTest {
		return nil
	}
	if (shortFlags['d'] || hasDecompress) && (shortFlags['c'] || hasStdout) {
		return nil
	}
	return &ReadOnlyError{Reason: "gzip 仅允许 -l（列表）、-t（测试）或 -dc（解压到标准输出，不修改原文件）"}
}

func validatePingArgs(args []string) error {
	count := -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-f" || a == "--flood" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'f')) {
			return &ReadOnlyError{Reason: "ping 禁止 flood 模式 (-f/--flood)"}
		}
		if a == "-c" && i+1 < len(args) {
			n, err := strconv.Atoi(args[i+1])
			if err != nil {
				return &ReadOnlyError{Reason: fmt.Sprintf("ping -c 次数非法：`%s`", args[i+1])}
			}
			count = n
			i++
			continue
		}
		if strings.HasPrefix(a, "-c") && len(a) > 2 {
			n, err := strconv.Atoi(a[2:])
			if err != nil {
				return &ReadOnlyError{Reason: fmt.Sprintf("ping -c 次数非法：`%s`", a[2:])}
			}
			count = n
		}
	}
	if count < 0 {
		return &ReadOnlyError{Reason: "ping 必须指定 -c <次数>（1~20），禁止无限运行"}
	}
	if count < 1 || count > 20 {
		return &ReadOnlyError{Reason: fmt.Sprintf("ping -c 次数必须在 1~20 之间（当前 %d）", count)}
	}
	return nil
}

func validateTimeoutArgs(args []string, policy *ParsedCommandPolicy, depth int) error {
	if depth > 0 {
		return &ReadOnlyError{Reason: "禁止嵌套使用 timeout"}
	}
	idx := 0
	for idx < len(args) && strings.HasPrefix(args[idx], "-") {
		if args[idx] == "-k" || args[idx] == "-s" || args[idx] == "--kill-after" || args[idx] == "--signal" {
			idx += 2
		} else {
			idx++
		}
	}
	if idx+1 >= len(args) {
		return &ReadOnlyError{Reason: "timeout 用法错误，期望：`timeout <秒数> <只读命令>`"}
	}
	durStr := args[idx]
	m := validTimeoutDurRe.FindStringSubmatch(durStr)
	if len(m) < 2 {
		return &ReadOnlyError{Reason: fmt.Sprintf("timeout 时长非法：`%s`（必须在 1~300 秒内）", durStr)}
	}
	durVal, err := strconv.ParseFloat(m[1], 64)
	if err != nil || durVal <= 0 || durVal > 300 {
		return &ReadOnlyError{Reason: fmt.Sprintf("timeout 时长必须在 1~300 秒内（当前 `%s`）", durStr)}
	}
	subTokens := args[idx+1:]
	subName := subTokens[0]
	if slash := strings.LastIndex(subName, "/"); slash >= 0 {
		subName = subName[slash+1:]
	}
	if subName == "timeout" {
		return &ReadOnlyError{Reason: "禁止嵌套使用 timeout"}
	}
	return validateSingleTokens(subTokens, policy, depth+1)
}

func firstPositional(args []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

func joinSortedKeys(m map[string]bool) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func RedactCommand(cmd string) string {
	return passwordRedactRe.ReplaceAllString(cmd, `${1}***`)
}
