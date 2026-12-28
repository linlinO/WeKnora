package opsinspect

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	atPrefixRe       = regexp.MustCompile(`^(?:@\S+\s*)+`)
	endpointIPPortRe = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}:\d{1,5}\b`)
	endpointIPRe     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	hostPortRe       = regexp.MustCompile(`\b[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9\-]+)+:\d{1,5}\b`)
	sshCmdRe         = regexp.MustCompile(`(?i)\bssh\b(?:\s+-[^\s]+(?:\s+\S+)?)*?\s+(?:-p\s*(\d{1,5})\s+)?([A-Za-z0-9._-]+)@((?:\d{1,3}\.){3}\d{1,3}|[A-Za-z0-9.-]+)(?:\s+-p\s*(\d{1,5}))?`)
	urlRe            = regexp.MustCompile(`(?i)https?://[^\s<>"'）)]+`)
	onesURLRe        = regexp.MustCompile(`(?i)https?://[^\s<>"'）)]*(?:ones|/project/#/|/issue/|/task/)[^\s<>"'）)]*`)
	onesURLIDRe      = regexp.MustCompile(`(?i)(?:/(?:task|issue|ticket|workitem|item)/|[?&](?:task|issue|ticket|id)=)([A-Za-z0-9][A-Za-z0-9_\-]{2,63})`)
	npcHintRe        = regexp.MustCompile(`(?i)(?:\bnpc\b|内网穿透|远程项目|远程接入|远程隧道)`)
	pointIDRe        = regexp.MustCompile(`\b\d+_\d+(?:_\d+){1,4}\b`)
	intentRe         = regexp.MustCompile(`(排查|定位|分析|查一下|看看|故障|异常|报错|告警|检查)`)
	labelLineRe      = regexp.MustCompile(`^([A-Za-z0-9_\p{Han}\s]{1,20})\s*[:：]\s*(.*)$`)
	sshUserRe        = regexp.MustCompile(`(?i)(?:账号|用户|用户名|user)\s*[:：=]?\s*([^\s/]+)`)
	sshPassRe        = regexp.MustCompile(`(?i)(?:密码|口令|pass|password)\s*[:：=]?\s*([^\s/]+)`)
	schemeStripRe    = regexp.MustCompile(`(?i)^(?:ssh|tcp)://`)

	// Real project code patterns such as Z22018443 (from 【Z22018443-18】), X22038479 (from X22038479-22),
	// W26049443 (from W26049443-655), or W-26-049443 (from W-26-049443-655).
	// Intentionally avoids short ONES/Jira issue keys like YF-15687, T-7788, TASK-88901, or task-ELHHaaC7b4606e32.
	projectCodeRe           = regexp.MustCompile(`\b([A-Za-z]{1,3}(?:\d{6,10}|-\d{2}-\d{5,8}))(?:-\d{1,5})?\b`)
	bracketedProjectTitleRe = regexp.MustCompile(`^[【\[（(]\s*([A-Za-z]{1,3}(?:\d{6,10}|-\d{2}-\d{5,8}))(?:-\d{1,5})?\s*[】\]）)]`)
	opaqueTicketRe          = regexp.MustCompile(`(?i)^(?:task|issue|workitem|item)-[A-Za-z0-9]{10,}$`)

	// Natural-language inline field extraction fallbacks (colon-less or mid-sentence)
	inlineProjectExprRe = regexp.MustCompile(`(?:补充|补全|补发|更新|修改|修正|设置|改为|改成|设为|指定)?(?:所属项目|项目名称|现场项目|项目名|项目)(?:名称|名)?(?:\s*(?:为|是|叫|改为|改成|设为|[:：=]))\s*(.+)`)
	inlineGroupExprRe   = regexp.MustCompile(`(?:补充|补全|更新|修改|设置|改为|改成|设为)?(?:企微群名|群名称|群名|会话名称|会话名)(?:\s*(?:为|是|叫|改为|改成|设为|[:：=]))\s*(.+)`)
	inlineTicketExprRe  = regexp.MustCompile(`(?i)(?:补充|补全|更新|修改)?(?:ones\s*单号|ones\s*编号|工单编号|工单号|单号|编号)(?:\s*(?:为|是|[:：=]))\s*([#A-Za-z0-9_-]{3,64})`)
	inlineNPCExprRe     = regexp.MustCompile(`(?i)(?:补充|补全|更新|修改)?(?:npc\s*(?:地址|入口|映射|连接|隧道)?|远程(?:地址|入口)|现场地址|地址端口)(?:\s*(?:为|是|[:：=]))\s*([^\s，,。;；]+)`)

	// Trailing conversational instructions appended on the same line after a field value
	trailingClauseRe = regexp.MustCompile(`(?:\s*[，,；;。]\s*(?:请|帮我|帮忙|麻烦|现在|立即|马上|直接|开始|然后|顺便|再|去|登录|检查|排查|分析|看看|定位).*|\s+(?:请|帮我|帮忙|麻烦)(?:登录|检查|排查|分析|看看|定位|帮).*)$`)

	// Match whitespace or punctuation separator immediately preceding a known inline "Label:" pair
	// (RE2 has no lookahead; splitInlineLabeledSegments splits at the start of capture group 1).
	inlineLabelBoundaryRe = regexp.MustCompile(`(?i)(?:\s+|[,，;；]+\s*)((?:项目编号|项目号|项目编码|项目代码|所属项目|项目名称|现场项目|项目|群名称|群名|企微群名|会话名称|ones\s*单号|ones\s*编号|工单编号|工单链接|ones\s*链接|单号|编号|npc\s*信息|npc\s*地址|npc\s*入口|地址端口|访问服务器|连接命令|ssh\s*命令|ssh\s*信息|ssh\s*账号|ssh\s*用户名|ssh\s*用户|ssh\s*密码|ssh\s*口令|登录账号|登录用户名|登录用户|登录密码|登录口令|服务器密码|主机密码|设备密码|root\s*密码|故障问题|问题描述|故障现象|需求|账号|用户名|用户|密码|口令|username|user|password|pass|pwd)\s*[:：])`)

	// Natural-language / key=value inline SSH credential extraction fallbacks
	inlineSSHUserExprRe = regexp.MustCompile(`(?i)(?:(?:ssh|登录|主机|服务器)?\s*(?:账号|用户名|用户)|\b(?:username|user))\s*(?:[:：=]|为|是|改为|改成)\s*([^\s,，。;；/]+)`)
	inlineSSHPassExprRe = regexp.MustCompile(`(?i)(?:(?:ssh|登录|主机|服务器|设备|root)?\s*(?:密码|口令)|\b(?:password|passwd|pass|pwd))\s*(?:[:：=]|为|是|改为|改成)\s*([^\s,，。;；/]+)`)

	// Numbered NPC tunnel section header (e.g. "1）SSH（徐-3816） 现场设备 182.201.228.130:22" or "1）HTTP（徐-8080）...")
	numberedSectionRe     = regexp.MustCompile(`^\d+\s*[）)\.、]\s*(.+)$`)
	sshSectionHeaderRe    = regexp.MustCompile(`(?i)(?:\bssh\b|:22\b)`)
	nonSSHSectionHeaderRe = regexp.MustCompile(`(?i)\b(?:https?|web|mysql|mariadb|redis|rdp|vnc|ftp|postgres(?:ql)?|pg|opengauss|oracle|mongo(?:db)?|nginx|kibana|grafana|prometheus)\b`)

	boilerplateRe = regexp.MustCompile(`(?i)^(?:在本群添加知识库助手|打开「添加成员」→「智能机器人」|远程项目现场排查提示|如有远程项目[，,]?请先安装\s*NPC|如已安装\s*NPC[，,]?请打开)`)

	opsResetRe       = regexp.MustCompile(`(?is)^(?:/ops\s+(?:reset|switch)|重置工单|切换工单)(?:\s+(.*))?$`)
	opsStatusRe      = regexp.MustCompile(`(?i)^(?:/ops\s+status|工单状态|当前工单|排查状态)[!！。.\s]*$`)
	opsDetailRe      = regexp.MustCompile(`(?i)^(?:/detail|查看详情|详情|完整报告|看详情|展开详情|查看报告)[!！。.\s]*$`)
	opsDownloadDocRe = regexp.MustCompile(`(?i)^(?:下载文档|导出文档|发文档|下载报告|导出报告|离线文档|/doc)(?:\s+(md|docx))?[!！。.\s]*$`)
	opsReviewRe      = regexp.MustCompile(`(?is)^(?:/review|复盘|记录复盘)\s*[:：]?\s*(.*)$`)

	inlineSSHLineRe        = regexp.MustCompile(`(?im)^(\s*[-*•· ]*(?:ssh\s*信息|ssh)\s*[:：]\s*)(.+)$`)
	inlinePassDelimRe      = regexp.MustCompile(`(?i)((?:(?:ssh|登录|服务器|主机|设备|root)?\s*(?:密码|口令)|\b(?:password|passwd|pass|pwd))\s*[:：=]\s*)([^\s/，,。;；）】》]+)`)
	inlinePassColloquialRe = regexp.MustCompile(`(?i)((?:(?:ssh|登录|服务器|主机|设备|root)?\s*(?:密码|口令))\s*(?:为|是|改为|改成)\s*)([!-~]+)`)
	inlinePassSpaceRe      = regexp.MustCompile(`(?i)((?:(?:ssh|登录|服务器|主机|设备|root)?\s*(?:密码|口令)|\b(?:password|passwd|pwd))\s+)([!-~]+)`)
)

var nonSecretEnglishWords = map[string]bool{
	"no": true, "yes": true, "true": true, "false": true,
	"auth": true, "authentication": true, "failed": true, "error": true,
	"denied": true, "required": true, "empty": true, "missing": true,
	"wrong": true, "invalid": true, "mismatch": true, "method": true,
	"methods": true, "configured": true, "unset": true, "none": true,
	"null": true, "or": true, "and": true, "is": true, "not": true,
	"for": true, "with": true, "from": true, "to": true, "in": true,
	"on": true, "of": true, "the": true, "a": true, "an": true,
}

func isRedactedSecretPlaceholder(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	allMask := true
	for _, r := range trimmed {
		if r != '*' && r != '•' && r != '·' {
			allMask = false
			break
		}
	}
	if allMask {
		return true
	}
	switch strings.ToLower(trimmed) {
	case "<已脱敏>", "已脱敏", "[redacted]", "<redacted>", "redacted", "<hidden>", "[hidden]", "无", "空", "默认", "默认密码", "同上", "略", "n/a", "none", "null":
		return true
	}
	return false
}

func cleanCredentialToken(raw string, isPassword bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	tok := fields[0]
	// Cut at fullwidth Chinese punctuation/parentheses (never part of ASCII SSH credentials,
	// commonly appended inline like "密码：Shebei123!，请立即检查" or "密码：Shebei123!（默认）").
	if idx := strings.IndexAny(tok, "，。；、（）【】《》「」『』"); idx >= 0 {
		tok = tok[:idx]
	}
	if !isPassword {
		if idx := strings.IndexAny(tok, ",;"); idx >= 0 {
			tok = tok[:idx]
		}
	}
	for _, pair := range [][2]string{{"“", "”"}, {"‘", "’"}, {"\"", "\""}, {"'", "'"}, {"`", "`"}} {
		if len(tok) > len(pair[0])+len(pair[1]) && strings.HasPrefix(tok, pair[0]) && strings.HasSuffix(tok, pair[1]) {
			tok = tok[len(pair[0]) : len(tok)-len(pair[1])]
			break
		}
	}
	if isRedactedSecretPlaceholder(tok) {
		return ""
	}
	return tok
}

func classifyNPCSectionHeader(line string) (string, bool) {
	m := numberedSectionRe.FindStringSubmatch(strings.TrimSpace(line))
	if len(m) != 2 {
		return "", false
	}
	body := m[1]
	if sshSectionHeaderRe.MatchString(body) {
		return "ssh", true
	}
	if nonSSHSectionHeaderRe.MatchString(body) {
		return "non_ssh", true
	}
	return "", true
}

// OpsCommand represents an explicit ops control command parsed from a group message.
type OpsCommand struct {
	Name string // reset | status | detail | review
	Arg  string
}

// StripAtMentions removes leading @mention prefixes from a group message.
func StripAtMentions(text string) string {
	return strings.TrimSpace(atPrefixRe.ReplaceAllString(strings.TrimSpace(text), ""))
}

// ParseOpsCommand checks whether the incoming text is an explicit ops control command.
func ParseOpsCommand(raw string) (OpsCommand, bool) {
	text := StripAtMentions(raw)
	if text == "" {
		return OpsCommand{}, false
	}
	if m := opsResetRe.FindStringSubmatch(text); len(m) == 2 {
		return OpsCommand{Name: "reset", Arg: strings.TrimSpace(m[1])}, true
	}
	if opsStatusRe.MatchString(text) {
		return OpsCommand{Name: "status"}, true
	}
	if opsDetailRe.MatchString(text) {
		return OpsCommand{Name: "detail"}, true
	}
	if m := opsDownloadDocRe.FindStringSubmatch(text); len(m) == 2 {
		fmtArg := strings.ToLower(strings.TrimSpace(m[1]))
		if fmtArg == "" {
			fmtArg = "docx"
		}
		return OpsCommand{Name: "download_doc", Arg: fmtArg}, true
	}
	if m := opsReviewRe.FindStringSubmatch(text); len(m) == 2 {
		return OpsCommand{Name: "review", Arg: strings.TrimSpace(m[1])}, true
	}
	return OpsCommand{}, false
}

// RedactInlineCredentials masks inline SSH passwords so plaintext secrets never
// land in WeKnora messages, local messages.jsonl, or LLM prompts.
func RedactInlineCredentials(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	out := inlineSSHLineRe.ReplaceAllStringFunc(raw, func(line string) string {
		m := inlineSSHLineRe.FindStringSubmatch(line)
		if len(m) != 3 {
			return line
		}
		prefix, val := m[1], strings.TrimSpace(m[2])
		_, user, pass := parseSSHFieldValue(val)
		if pass != "" {
			if user != "" {
				return prefix + user + " / ***"
			}
			return prefix + "***"
		}
		return line
	})
	out = inlinePassDelimRe.ReplaceAllString(out, `${1}***`)
	out = inlinePassColloquialRe.ReplaceAllString(out, `${1}***`)
	out = inlinePassSpaceRe.ReplaceAllStringFunc(out, func(match string) string {
		m := inlinePassSpaceRe.FindStringSubmatch(match)
		if len(m) != 3 {
			return match
		}
		tok := strings.TrimRight(m[2], ",.;:!?)]}")
		if tok == "" || nonSecretEnglishWords[strings.ToLower(tok)] {
			return match
		}
		hasAlnum := false
		for _, r := range tok {
			if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				hasAlnum = true
				break
			}
		}
		if !hasAlnum {
			return match
		}
		return m[1] + "***"
	})
	return out
}

// DetectDeployMode infers single / dual / multi / cluster deployment topology.
func DetectDeployMode(text, current string) string {
	if current == "" {
		current = "single"
	}
	low := strings.ToLower(text)
	for _, kw := range []string{"容器化", "容器集群", "k8s", "kubernetes", "docker集群", "集群", "pod", "容器"} {
		if strings.Contains(low, kw) {
			return "cluster"
		}
	}
	for _, kw := range []string{"多机", "多节点", "跳板机", "多级跳转", "多跳"} {
		if strings.Contains(low, kw) {
			return "multi"
		}
	}
	for _, kw := range []string{"双机", "主备", "master", "slave"} {
		if strings.Contains(low, kw) {
			return "dual"
		}
	}
	return current
}

// ExtractTicketNoFromONESURL extracts a fallback ticket ID from an ONES ticket URL
// when the notification did not include an explicit "编号：" label.
func ExtractTicketNoFromONESURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if m := onesURLIDRe.FindStringSubmatch(rawURL); len(m) == 2 {
		return strings.Trim(m[1], "/?#&")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	for _, key := range []string{"task", "issue", "ticket", "issue_id", "task_id", "id"} {
		if v := strings.TrimSpace(parsed.Query().Get(key)); len(v) >= 3 {
			return v
		}
	}
	// Check fragment segments like #/project/.../task/ABC12345 or #/.../issue/12345
	frag := strings.Trim(parsed.Fragment, "/")
	if frag != "" {
		if m := onesURLIDRe.FindStringSubmatch("/" + frag); len(m) == 2 {
			return strings.Trim(m[1], "/?#&")
		}
		parts := strings.Split(frag, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			seg := strings.TrimSpace(parts[i])
			if seg == "" || strings.Contains(seg, "=") {
				continue
			}
			if len(seg) >= 4 && len(seg) <= 48 && isLikelyTicketToken(seg) {
				return seg
			}
			break
		}
	}
	return ""
}

func isLikelyTicketToken(s string) bool {
	hasDigit := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '-' || r == '_':
		default:
			return false
		}
	}
	return hasDigit
}

// ParsedInput is the structured result of parsing a chat message (and optional quote).
type ParsedInput struct {
	CleanText     string
	Endpoint      string
	AccessViaNPC  bool
	SSHUser       string
	SSHPassword   string
	DeployMode    string
	Modules       []string
	DeviceOrPoint string
	Problem       string
	Requirement   string
	ExtraNotes    []string
	ONES          ONESInfo
}

var labelMap = map[string]string{
	"环境信息":     "endpoint",
	"环境入口":     "endpoint",
	"环境":       "endpoint",
	"地址":       "endpoint",
	"ip":       "endpoint",
	"访问服务器":    "endpoint_server",
	"服务器":      "endpoint_server",
	"npc":      "npc_endpoint",
	"npc地址":    "npc_endpoint",
	"npc入口":    "npc_endpoint",
	"npc映射":    "npc_endpoint",
	"npc连接":    "npc_endpoint",
	"npc隧道":    "npc_endpoint",
	"远程地址":     "npc_endpoint",
	"远程入口":     "npc_endpoint",
	"现场地址":     "npc_endpoint",
	"映射地址":     "npc_endpoint",
	"地址端口":     "npc_endpoint",
	"映射端口":     "npc_endpoint",
	"ssh地址":    "npc_endpoint",
	"连接地址":     "npc_endpoint",
	"连接命令":     "ssh_command",
	"ssh命令":    "ssh_command",
	"ssh信息":    "ssh",
	"ssh":      "ssh",
	"账号":       "ssh_user",
	"用户":       "ssh_user",
	"用户名":      "ssh_user",
	"ssh账号":    "ssh_user",
	"ssh用户":    "ssh_user",
	"ssh用户名":   "ssh_user",
	"登录账号":     "ssh_user",
	"登录用户":     "ssh_user",
	"登录用户名":    "ssh_user",
	"主机账号":     "ssh_user",
	"服务器账号":    "ssh_user",
	"user":     "ssh_user",
	"username": "ssh_user",
	"密码":       "ssh_password",
	"口令":       "ssh_password",
	"ssh密码":    "ssh_password",
	"ssh口令":    "ssh_password",
	"登录密码":     "ssh_password",
	"登录口令":     "ssh_password",
	"服务器密码":    "ssh_password",
	"主机密码":     "ssh_password",
	"设备密码":     "ssh_password",
	"root密码":   "ssh_password",
	"password": "ssh_password",
	"pass":     "ssh_password",
	"pwd":      "ssh_password",
	"主备":       "deploy_mode",
	"主备切换":     "deploy_mode",
	"部署模式":     "deploy_mode",
	"涉及模块":     "modules",
	"模块":       "modules",
	"涉及设备或测点":  "device_or_point",
	"设备或测点":    "device_or_point",
	"测点":       "device_or_point",
	"设备":       "device_or_point",
	"问题描述":     "problem",
	"故障问题":     "problem",
	"故障现象":     "problem",
	"报错信息":     "problem",
	"问题":       "problem",
	"现象":       "problem",
	"需求":       "requirement",
	"编号":       "ones_ticket_no",
	"工单编号":     "ones_ticket_no",
	"ones编号":   "ones_ticket_no",
	"ones单号":   "ones_ticket_no",
	"ones工单":   "ones_ticket_no",
	"单号":       "ones_ticket_no",
	"工单号":      "ones_ticket_no",
	"单号id":     "ones_ticket_no",
	"工单id":     "ones_ticket_no",
	"标题":       "ones_title",
	"工单标题":     "ones_title",
	"ones标题":   "ones_title",
	"工单名称":     "ones_title",
	"群名称":      "group_name",
	"群名":       "group_name",
	"企微群名":     "group_name",
	"会话名称":     "group_name",
	"会话名":      "group_name",
	"项目":       "ones_project",
	"所属项目":     "ones_project",
	"项目名称":     "ones_project",
	"项目名":      "ones_project",
	"现场项目":     "ones_project",
	"项目编号":     "project_code",
	"项目号":      "project_code",
	"项目编码":     "project_code",
	"项目代码":     "project_code",
	"状态":       "ones_status",
	"工单状态":     "ones_status",
	"负责人":      "ones_assignee",
	"处理人":      "ones_assignee",
	"指派人":      "ones_assignee",
	"提单人":      "ones_reporter",
	"提交人":      "ones_reporter",
	"创建人":      "ones_reporter",
	"创建者":      "ones_reporter",
	"工单链接":     "ones_url",
	"ones链接":   "ones_url",
	"链接":       "ones_url",
	"ones地址":   "ones_url",
}

var (
	colloquialKeyPrefixes = []string{
		"再补充一下", "补充一下", "补全一下", "补发一下", "更新一下", "修改一下",
		"再补充", "帮我补", "帮忙补", "麻烦补",
		"请补充", "请补全", "请更新", "请修改",
		"补充", "补全", "补发", "补一下", "更新", "修改", "修正", "更正",
		"改为", "改成", "设置", "设为", "指定", "填写", "提供", "加上",
		"当前", "本群", "该群", "这个", "一下", "帮我", "帮忙", "麻烦", "请", "把", "将", "补",
	}
	colloquialKeySuffixes = []string{
		"设置为", "调整为", "更新为", "修改为", "改为", "改成", "设为", "叫做", "如下", "为", "是", "叫",
	}
	genericPoolSuffixes = []string{
		"管理池", "项目池", "工单池", "任务池", "需求池", "缺陷池", "支持池", "问题池", "公共池",
	}
	genericPoolExact = map[string]bool{
		"研发项目管理池": true,
		"项目管理池":   true,
		"运维项目管理池": true,
		"默认项目":    true,
		"未分类":     true,
	}
)

// IsGenericONESProjectPool returns true when a project name is a generic ONES board/pool
// (e.g. "研发项目管理池") rather than a real customer/field project identifier.
func IsGenericONESProjectPool(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return false
	}
	if genericPoolExact[trimmed] {
		return true
	}
	for _, suffix := range genericPoolSuffixes {
		if strings.HasSuffix(trimmed, suffix) {
			return true
		}
	}
	return false
}

// IsOpaqueTicketNo returns true when ticketNo is empty or looks like an opaque ONES task UUID
// (e.g. "task-ELHHaaC7b4606e32") rather than a concise human-readable ticket code.
func IsOpaqueTicketNo(ticketNo string) bool {
	trimmed := strings.TrimSpace(ticketNo)
	if trimmed == "" {
		return true
	}
	return opaqueTicketRe.MatchString(trimmed)
}

// ExtractProjectCode scans candidate strings in priority order and returns the canonical
// base project code (e.g. "Z22018443" from "【Z22018443-18】门禁单模块...", "X22038479" from "X22038479-22",
// "W-26-049443" from "W-26-049443-655"), or "" if none is present.
func ExtractProjectCode(candidates ...string) string {
	for _, cand := range candidates {
		c := strings.TrimSpace(cand)
		if c == "" {
			continue
		}
		if m := bracketedProjectTitleRe.FindStringSubmatch(c); len(m) == 2 {
			return strings.ToUpper(m[1])
		}
		if m := projectCodeRe.FindStringSubmatch(c); len(m) == 2 {
			return strings.ToUpper(m[1])
		}
	}
	return ""
}

func canonicalizeLabelKey(raw string) (string, bool) {
	key := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(raw)), ""))
	if key == "" {
		return "", false
	}
	if canonical, ok := labelMap[key]; ok {
		return canonical, true
	}
	// Strip conversational prefixes & trailing copulas ("补充项目名称为" -> "项目名称")
	changed := true
	for changed && key != "" {
		changed = false
		for _, p := range colloquialKeyPrefixes {
			if strings.HasPrefix(key, p) && len(key) > len(p) {
				key = strings.TrimPrefix(key, p)
				changed = true
				break
			}
		}
		if canonical, ok := labelMap[key]; ok {
			return canonical, true
		}
		for _, s := range colloquialKeySuffixes {
			if strings.HasSuffix(key, s) && len(key) > len(s) {
				key = strings.TrimSuffix(key, s)
				changed = true
				break
			}
		}
		if canonical, ok := labelMap[key]; ok {
			return canonical, true
		}
	}
	return "", false
}

func splitInlineLabeledSegments(line string) []string {
	matches := inlineLabelBoundaryRe.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return []string{line}
	}
	var out []string
	start := 0
	for _, m := range matches {
		// m[0] is the start of the preceding whitespace; m[2] is the start of capture group 1 (the next label).
		if m[0] < start {
			continue
		}
		part := strings.TrimSpace(line[start:m[0]])
		if part != "" {
			out = append(out, part)
		}
		start = m[2]
	}
	if tail := strings.TrimSpace(line[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func unwrapBracketedValue(s string) (string, bool) {
	pairs := [][2]string{
		{"【", "】"},
		{"[", "]"},
		{"「", "」"},
		{"『", "』"},
		{"“", "”"},
		{"\"", "\""},
	}
	trimmed := strings.TrimSpace(s)
	for _, p := range pairs {
		if !strings.HasPrefix(trimmed, p[0]) {
			continue
		}
		rest := trimmed[len(p[0]):]
		end := strings.Index(rest, p[1])
		if end <= 0 {
			continue
		}
		inner := strings.TrimSpace(rest[:end])
		after := strings.TrimSpace(rest[end+len(p[1]):])
		// Only unwrap when the closing bracket ends the value (optionally followed by punctuation / trailing instruction).
		if after == "" || strings.HasPrefix(after, "，") || strings.HasPrefix(after, ",") ||
			strings.HasPrefix(after, "。") || strings.HasPrefix(after, "；") || strings.HasPrefix(after, ";") ||
			trailingClauseRe.MatchString(" "+after) {
			return inner, true
		}
	}
	return trimmed, false
}

func cleanStructuredValue(raw string, unwrapBrackets bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if unwrapBrackets {
		if inner, ok := unwrapBracketedValue(s); ok {
			return inner
		}
	}
	s = strings.TrimSpace(trailingClauseRe.ReplaceAllString(s, ""))
	if unwrapBrackets {
		if inner, ok := unwrapBracketedValue(s); ok {
			return inner
		}
	}
	s = strings.TrimRight(s, "，,。；;！! ")
	return strings.TrimSpace(s)
}

func preferEndpointWithPort(current, candidate string) string {
	cur := strings.TrimSpace(current)
	cand := strings.TrimSpace(candidate)
	if cand == "" {
		return cur
	}
	if cur == "" {
		return cand
	}
	curHasPort := endpointIPPortRe.MatchString(cur) || hostPortRe.MatchString(cur)
	candHasPort := endpointIPPortRe.MatchString(cand) || hostPortRe.MatchString(cand)
	if !curHasPort && candHasPort {
		return cand
	}
	return cur
}

func extractEndpointValue(raw string) string {
	cleaned := strings.TrimSpace(schemeStripRe.ReplaceAllString(strings.TrimSpace(raw), ""))
	if m := endpointIPPortRe.FindString(cleaned); m != "" {
		return m
	}
	if m := hostPortRe.FindString(cleaned); m != "" {
		return m
	}
	if m := endpointIPRe.FindString(cleaned); m != "" {
		return m
	}
	return cleanStructuredValue(cleaned, true)
}

func extractSSHCommandDetails(raw string) (endpoint, user string) {
	m := sshCmdRe.FindStringSubmatch(raw)
	if len(m) != 5 {
		return "", ""
	}
	port := m[1]
	if port == "" {
		port = m[4]
	}
	user = strings.TrimSpace(m[2])
	host := strings.TrimSpace(m[3])
	if host != "" {
		if port != "" {
			endpoint = host + ":" + port
		} else {
			endpoint = host
		}
	}
	return endpoint, user
}

func extractColloquialFields(text string, fields map[string]string) {
	sectionKind := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || boilerplateRe.MatchString(line) {
			continue
		}
		if kind, isHeader := classifyNPCSectionHeader(line); isHeader {
			sectionKind = kind
		}
		if fields["ones_project"] == "" {
			if m := inlineProjectExprRe.FindStringSubmatch(line); len(m) == 2 {
				if val := cleanStructuredValue(m[1], true); val != "" {
					fields["ones_project"] = val
				}
			}
		}
		if fields["group_name"] == "" {
			if m := inlineGroupExprRe.FindStringSubmatch(line); len(m) == 2 {
				if val := cleanStructuredValue(m[1], false); val != "" {
					fields["group_name"] = val
				}
			}
		}
		if fields["ones_ticket_no"] == "" {
			if m := inlineTicketExprRe.FindStringSubmatch(line); len(m) == 2 {
				if val := cleanStructuredValue(m[1], true); val != "" && !strings.HasPrefix(strings.ToLower(val), "http") {
					fields["ones_ticket_no"] = val
				}
			}
		}
		if sectionKind != "non_ssh" {
			if fields["npc_endpoint"] == "" {
				if m := inlineNPCExprRe.FindStringSubmatch(line); len(m) == 2 {
					ep := extractEndpointValue(m[1])
					if endpointIPRe.MatchString(ep) || hostPortRe.MatchString(ep) {
						fields["npc_endpoint"] = ep
					}
				}
			}
			if fields["ssh_user"] == "" {
				if m := inlineSSHUserExprRe.FindStringSubmatch(line); len(m) == 2 {
					if u := cleanCredentialToken(m[1], false); u != "" {
						fields["ssh_user"] = u
					}
				}
			}
			if fields["ssh_password"] == "" {
				if m := inlineSSHPassExprRe.FindStringSubmatch(line); len(m) == 2 {
					if p := cleanCredentialToken(m[1], true); p != "" {
						fields["ssh_password"] = p
					}
				}
			}
		}
	}
}

func parseSSHCredentials(s string) (user, pass string) {
	if m := sshUserRe.FindStringSubmatch(s); len(m) == 2 {
		user = cleanCredentialToken(m[1], false)
	}
	if m := sshPassRe.FindStringSubmatch(s); len(m) == 2 {
		pass = cleanCredentialToken(m[1], true)
	}
	if user == "" && strings.Contains(s, "/") {
		parts := strings.SplitN(s, "/", 2)
		user = cleanCredentialToken(parts[0], false)
		pass = cleanCredentialToken(parts[1], true)
	}
	return user, pass
}

// parseSSHFieldValue extracts optional endpoint plus user/password from a composite
// "SSH：" / "SSH信息：" line (e.g. "root / Pass123!" or "192.168.20.157:3816 root / Pass123!").
func parseSSHFieldValue(s string) (endpoint, user, pass string) {
	rest := strings.TrimSpace(s)
	if ep, u := extractSSHCommandDetails(rest); ep != "" {
		endpoint = ep
		if u != "" {
			user = cleanCredentialToken(u, false)
		}
		rest = strings.TrimSpace(sshCmdRe.ReplaceAllString(rest, " "))
	}
	if endpoint == "" {
		if m := endpointIPPortRe.FindString(rest); m != "" {
			endpoint = m
			rest = strings.TrimSpace(strings.Replace(rest, m, " ", 1))
		} else if m := hostPortRe.FindString(rest); m != "" {
			endpoint = m
			rest = strings.TrimSpace(strings.Replace(rest, m, " ", 1))
		}
	}
	u2, p2 := parseSSHCredentials(rest)
	if user == "" {
		user = u2
	}
	if pass == "" {
		pass = p2
	}
	return endpoint, user, pass
}

// ParseMessage extracts ONES, NPC, SSH, deploy mode, module and symptom details from text.
func ParseMessage(raw string) ParsedInput {
	text := StripAtMentions(raw)
	out := ParsedInput{CleanText: text}
	if text == "" {
		return out
	}

	fields := map[string]string{}
	var extraNotes []string
	var leadingUnlabeled []string
	currentKey := ""
	sawAnyLabel := false

	var bestNPCEndpoint string
	var bestServerEndpoint string
	var sshSectionEndpoint string
	var sshSectionUser string
	var sshSectionPassword string
	var sshCmdEndpoint string
	var sshCmdUser string
	sectionKind := "" // "" | "ssh" | "non_ssh"

	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawLine), "-*•· "))
		if line == "" {
			continue
		}
		if boilerplateRe.MatchString(line) || strings.Contains(line, DefaultNPCDocURL) {
			currentKey = ""
			continue
		}
		if kind, isHeader := classifyNPCSectionHeader(line); isHeader {
			sectionKind = kind
			currentKey = ""
		}
		if loc := urlRe.FindStringIndex(line); loc != nil && loc[0] == 0 && loc[1] == len(line) {
			if onesURLRe.MatchString(line) && fields["ones_url"] == "" {
				fields["ones_url"] = line
			} else {
				extraNotes = append(extraNotes, RedactInlineCredentials(line))
			}
			currentKey = ""
			continue
		}

		segments := splitInlineLabeledSegments(line)
		for _, seg := range segments {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			if m := labelLineRe.FindStringSubmatch(seg); len(m) == 3 {
				if canonical, ok := canonicalizeLabelKey(m[1]); ok {
					sawAnyLabel = true
					currentKey = canonical
					val := strings.TrimSpace(m[2])
					if val == "" {
						continue
					}
					switch canonical {
					case "ones_project":
						sectionKind = ""
						if cleaned := cleanStructuredValue(val, true); cleaned != "" {
							fields[canonical] = cleaned
						}
					case "project_code":
						sectionKind = ""
						if cleaned := cleanStructuredValue(val, true); cleaned != "" {
							fields[canonical] = cleaned
						}
					case "group_name":
						sectionKind = ""
						if cleaned := cleanStructuredValue(val, false); cleaned != "" {
							fields[canonical] = cleaned
						}
					case "ones_ticket_no":
						sectionKind = ""
						if urlMatch := onesURLRe.FindString(val); urlMatch != "" {
							if fields["ones_url"] == "" {
								fields["ones_url"] = urlMatch
							}
							if extracted := ExtractTicketNoFromONESURL(urlMatch); extracted != "" {
								fields[canonical] = extracted
							}
						} else if cleaned := cleanStructuredValue(val, true); cleaned != "" {
							fields[canonical] = cleaned
						}
					case "npc_endpoint":
						ep := extractEndpointValue(val)
						if sectionKind == "ssh" {
							sshSectionEndpoint = preferEndpointWithPort(sshSectionEndpoint, ep)
						}
						if sectionKind != "non_ssh" {
							bestNPCEndpoint = preferEndpointWithPort(bestNPCEndpoint, ep)
							fields[canonical] = bestNPCEndpoint
						} else if bestNPCEndpoint == "" {
							fields["non_ssh_endpoint"] = preferEndpointWithPort(fields["non_ssh_endpoint"], ep)
						}
					case "endpoint":
						ep := extractEndpointValue(val)
						fields[canonical] = preferEndpointWithPort(fields[canonical], ep)
					case "endpoint_server":
						ep := extractEndpointValue(val)
						bestServerEndpoint = preferEndpointWithPort(bestServerEndpoint, ep)
					case "ssh_command":
						ep, u := extractSSHCommandDetails(val)
						sshCmdEndpoint = preferEndpointWithPort(sshCmdEndpoint, ep)
						if sshCmdUser == "" && u != "" {
							sshCmdUser = cleanCredentialToken(u, false)
						}
						if sectionKind == "ssh" && ep != "" {
							sshSectionEndpoint = preferEndpointWithPort(sshSectionEndpoint, ep)
						}
					case "ssh_user":
						if u := cleanCredentialToken(val, false); u != "" {
							if sectionKind == "ssh" {
								if sshSectionUser == "" {
									sshSectionUser = u
								}
							} else if sectionKind != "non_ssh" && fields[canonical] == "" {
								fields[canonical] = u
							}
						}
					case "ssh_password":
						if p := cleanCredentialToken(val, true); p != "" {
							if sectionKind == "ssh" {
								if sshSectionPassword == "" {
									sshSectionPassword = p
								}
							} else if sectionKind != "non_ssh" && fields[canonical] == "" {
								fields[canonical] = p
							}
						}
					case "problem", "requirement":
						sectionKind = ""
						fields[canonical] = val
					default:
						fields[canonical] = val
					}
					continue
				}
				// Unrecognized label: check if line contains an inline SSH command before falling back
				if ep, u := extractSSHCommandDetails(seg); ep != "" {
					sshCmdEndpoint = preferEndpointWithPort(sshCmdEndpoint, ep)
					if sshCmdUser == "" && u != "" {
						sshCmdUser = cleanCredentialToken(u, false)
					}
				}
				sawAnyLabel = true
				currentKey = ""
				extraNotes = append(extraNotes, RedactInlineCredentials(seg))
				continue
			}

			// Standalone SSH command without a label (e.g. "ssh -p 3816 root@192.168.20.157")
			if ep, u := extractSSHCommandDetails(seg); ep != "" {
				sshCmdEndpoint = preferEndpointWithPort(sshCmdEndpoint, ep)
				if sshCmdUser == "" && u != "" {
					sshCmdUser = cleanCredentialToken(u, false)
				}
			}

			if currentKey == "problem" || currentKey == "device_or_point" || currentKey == "requirement" {
				if prev := fields[currentKey]; prev != "" {
					fields[currentKey] = prev + "\n" + seg
				} else {
					fields[currentKey] = seg
				}
			} else {
				if !sawAnyLabel {
					leadingUnlabeled = append(leadingUnlabeled, seg)
				}
				extraNotes = append(extraNotes, RedactInlineCredentials(seg))
			}
		}
	}

	// Natural-language fallback for messages without colons (e.g. "补充项目名称为【xxx】，请检查" / "项目是Z22018443")
	extractColloquialFields(text, fields)
	if fields["npc_endpoint"] != "" {
		bestNPCEndpoint = preferEndpointWithPort(bestNPCEndpoint, fields["npc_endpoint"])
	}

	if fields["ones_url"] == "" {
		if m := onesURLRe.FindString(text); m != "" {
			fields["ones_url"] = m
		}
	}
	// Allow extracting ticket ID from the ONES URL when no explicit ticket label was supplied.
	if fields["ones_ticket_no"] == "" && fields["ones_url"] != "" {
		fields["ones_ticket_no"] = ExtractTicketNoFromONESURL(fields["ones_url"])
	}

	isONESPayload := fields["ones_ticket_no"] != "" || fields["ones_url"] != "" ||
		(fields["ones_project"] != "" && (fields["ones_reporter"] != "" || fields["ones_assignee"] != ""))
	if isONESPayload && fields["ones_title"] == "" {
		for _, cand := range leadingUnlabeled {
			if endpointIPRe.FindString(cand) != cand && hostPortRe.FindString(cand) != cand {
				fields["ones_title"] = cand
				var filtered []string
				removed := false
				for _, n := range extraNotes {
					if !removed && n == cand {
						removed = true
						continue
					}
					filtered = append(filtered, n)
				}
				extraNotes = filtered
				break
			}
		}
	}

	var sshFieldEndpoint, sshFieldUser, sshFieldPass string
	if v := fields["ssh"]; v != "" {
		sshFieldEndpoint, sshFieldUser, sshFieldPass = parseSSHFieldValue(v)
	}

	// Resolve Endpoint: prefer explicit SSH command / SSH section IP:port over generic NPC or bare server IP.
	epCandidate := ""
	epCandidate = preferEndpointWithPort(epCandidate, sshCmdEndpoint)
	epCandidate = preferEndpointWithPort(epCandidate, sshSectionEndpoint)
	epCandidate = preferEndpointWithPort(epCandidate, sshFieldEndpoint)
	epCandidate = preferEndpointWithPort(epCandidate, bestNPCEndpoint)
	epCandidate = preferEndpointWithPort(epCandidate, fields["endpoint"])
	epCandidate = preferEndpointWithPort(epCandidate, fields["non_ssh_endpoint"])
	epCandidate = preferEndpointWithPort(epCandidate, bestServerEndpoint)
	if epCandidate != "" {
		out.Endpoint = epCandidate
		if sshCmdEndpoint != "" || sshSectionEndpoint != "" || sshFieldEndpoint != "" || bestNPCEndpoint != "" {
			out.AccessViaNPC = true
		}
	} else if npcHintRe.MatchString(text) {
		// Only auto-pick bare IP:port when the message mentions NPC / remote access,
		// avoiding false positives from IP addresses mentioned in ordinary QA questions.
		noURL := urlRe.ReplaceAllString(text, " ")
		if m := endpointIPPortRe.FindString(noURL); m != "" {
			out.Endpoint = m
		} else if m := hostPortRe.FindString(noURL); m != "" {
			out.Endpoint = m
		} else if m := endpointIPRe.FindString(noURL); m != "" {
			out.Endpoint = m
		}
	}
	if npcHintRe.MatchString(text) {
		out.AccessViaNPC = true
	}

	// Resolve real Project identifier:
	// 1. If an explicit project code was supplied (e.g. "项目编号：【X22038479-22】" -> "X22038479")
	// 2. Or if ONES project is empty / a generic pool name (e.g. "研发项目管理池") and title/ticket has a real project code (e.g. "【Z22018443-18】..." -> "Z22018443")
	resolvedProject := strings.TrimSpace(fields["ones_project"])
	extractedCode := ExtractProjectCode(
		fields["project_code"],
		fields["group_name"],
		fields["ones_title"],
		fields["ones_ticket_no"],
	)
	if extractedCode != "" {
		if resolvedProject == "" || IsGenericONESProjectPool(resolvedProject) || strings.TrimSpace(fields["project_code"]) != "" {
			resolvedProject = extractedCode
		}
	}

	// Resolve GroupName: explicit "群名称：" takes priority; otherwise, when ONES title represents a group-scoped
	// ticket (e.g. "【Z22018443-18】门禁单模块安装成功后无法启动" with an opaque task-* ID), treat it as the group session name.
	resolvedGroupName := strings.TrimSpace(fields["group_name"])
	resolvedTitle := strings.TrimSpace(fields["ones_title"])
	resolvedTicketNo := strings.TrimSpace(fields["ones_ticket_no"])
	if resolvedGroupName == "" && resolvedTitle != "" {
		if bracketedProjectTitleRe.MatchString(resolvedTitle) || IsOpaqueTicketNo(resolvedTicketNo) {
			resolvedGroupName = resolvedTitle
		}
	}

	out.ONES = ONESInfo{
		TicketNo:  resolvedTicketNo,
		Title:     resolvedTitle,
		GroupName: resolvedGroupName,
		Project:   resolvedProject,
		Status:    strings.TrimSpace(fields["ones_status"]),
		Assignee:  strings.TrimSpace(fields["ones_assignee"]),
		Reporter:  strings.TrimSpace(fields["ones_reporter"]),
		URL:       strings.TrimSpace(fields["ones_url"]),
	}
	if out.ONES.HasContext() && out.Endpoint != "" {
		out.AccessViaNPC = true
	}

	if sshSectionUser != "" {
		out.SSHUser = sshSectionUser
	} else if sshFieldUser != "" {
		out.SSHUser = sshFieldUser
	} else if fields["ssh_user"] != "" {
		out.SSHUser = fields["ssh_user"]
	} else if sshCmdUser != "" {
		out.SSHUser = sshCmdUser
	}
	if sshSectionPassword != "" {
		out.SSHPassword = sshSectionPassword
	} else if sshFieldPass != "" {
		out.SSHPassword = sshFieldPass
	} else if fields["ssh_password"] != "" {
		out.SSHPassword = fields["ssh_password"]
	}
	out.DeployMode = DetectDeployMode(fields["deploy_mode"]+" "+text, "")

	if v := fields["modules"]; v != "" {
		split := regexp.MustCompile(`[,，、/\s]+`).Split(v, -1)
		for _, item := range split {
			item = strings.TrimSpace(item)
			if item == "" || item == "无" || item == "空" || item == "未知" || item == "自动" {
				continue
			}
			out.Modules = append(out.Modules, item)
		}
	}
	if v := fields["device_or_point"]; v != "" {
		out.DeviceOrPoint = v
	} else if m := pointIDRe.FindString(text); m != "" {
		out.DeviceOrPoint = m
	}

	out.Problem = fields["problem"]
	if out.Problem == "" && out.ONES.Title != "" {
		out.Problem = out.ONES.Title
	}
	out.Requirement = fields["requirement"]
	if out.Requirement == "" && out.ONES.HasContext() {
		out.Requirement = "结合知识库与 ONES 工单上下文排查定位问题"
	} else if out.Requirement == "" && intentRe.MatchString(text) {
		out.Requirement = "排查定位问题"
	}

	out.ExtraNotes = extraNotes
	return out
}

// ParseMessageWithQuote parses quoted message first, then overlays current message
// so fields explicitly typed in the current message take precedence.
func ParseMessageWithQuote(content, quoteContent string) ParsedInput {
	if strings.TrimSpace(quoteContent) == "" {
		return ParseMessage(content)
	}
	base := ParseMessage(quoteContent)
	cur := ParseMessage(content)
	merged := base
	merged.CleanText = cur.CleanText
	if cur.Endpoint != "" {
		merged.Endpoint = preferEndpointWithPort(cur.Endpoint, merged.Endpoint)
		if endpointIPPortRe.MatchString(cur.Endpoint) || hostPortRe.MatchString(cur.Endpoint) || merged.Endpoint == "" {
			merged.Endpoint = cur.Endpoint
		}
	}
	if cur.AccessViaNPC {
		merged.AccessViaNPC = true
	}
	if cur.SSHUser != "" {
		merged.SSHUser = cur.SSHUser
	}
	if cur.SSHPassword != "" {
		merged.SSHPassword = cur.SSHPassword
	}
	if cur.DeployMode != "" && cur.DeployMode != "single" {
		merged.DeployMode = cur.DeployMode
	}
	if len(cur.Modules) > 0 {
		merged.Modules = cur.Modules
	}
	if cur.DeviceOrPoint != "" {
		merged.DeviceOrPoint = cur.DeviceOrPoint
	}
	if cur.Problem != "" {
		merged.Problem = cur.Problem
	}
	if cur.Requirement != "" {
		merged.Requirement = cur.Requirement
	}
	MergeONES(&merged.ONES, cur.ONES)
	for _, n := range cur.ExtraNotes {
		if !containsString(merged.ExtraNotes, n) {
			merged.ExtraNotes = append(merged.ExtraNotes, n)
		}
	}
	return merged
}

// MergeONES overlays non-empty fields from src onto dst.
func MergeONES(dst *ONESInfo, src ONESInfo) {
	if src.TicketNo != "" {
		dst.TicketNo = src.TicketNo
	}
	if src.Title != "" {
		dst.Title = src.Title
	}
	if src.GroupName != "" {
		dst.GroupName = src.GroupName
	}
	if src.Project != "" {
		// Never downgrade an already-resolved real project name back to a generic ONES pool name.
		if dst.Project == "" || !IsGenericONESProjectPool(src.Project) || IsGenericONESProjectPool(dst.Project) {
			dst.Project = src.Project
		}
	}
	if src.Status != "" {
		dst.Status = src.Status
	}
	if src.Assignee != "" {
		dst.Assignee = src.Assignee
	}
	if src.Reporter != "" {
		dst.Reporter = src.Reporter
	}
	if src.URL != "" {
		dst.URL = src.URL
	}
	// Post-merge refinement: if Project is still empty or a generic pool, try extracting a real project code from merged title/group/ticket.
	if dst.Project == "" || IsGenericONESProjectPool(dst.Project) {
		if code := ExtractProjectCode(dst.GroupName, dst.Title, dst.TicketNo); code != "" {
			dst.Project = code
		}
	}
	if dst.GroupName == "" && dst.Title != "" && (bracketedProjectTitleRe.MatchString(dst.Title) || IsOpaqueTicketNo(dst.TicketNo)) {
		dst.GroupName = dst.Title
	}
}

// MissingFieldsForMode returns the human-readable missing required fields
// for qa_only (ONES project + ticket) vs remote_debug (ONES project + ticket + NPC endpoint).
func MissingFieldsForMode(mode string, ctx *OpsIncidentContext) []string {
	var missing []string
	if ctx == nil || strings.TrimSpace(ctx.ProjectName) == "" {
		missing = append(missing, "ONES 所属项目")
	}
	if ctx == nil || strings.TrimSpace(ctx.TicketNo) == "" {
		missing = append(missing, "ONES 单号（或工单链接）")
	}
	if mode == OpsModeRemoteDebug {
		if ctx == nil || strings.TrimSpace(ctx.Endpoint) == "" {
			missing = append(missing, "NPC 远程入口地址（IP:端口）")
		}
	}
	return missing
}

// BuildMissingPrompt generates the smart guidance card tailored to qa_only vs remote_debug.
func BuildMissingPrompt(mode string, ctx *OpsIncidentContext, npcDocURL string) string {
	return BuildMissingPromptForPolicy(ResolvePolicy(mode, nil), ctx, npcDocURL)
}

// BuildMissingPromptForPolicy generates the guidance card according to a ResolvedPolicy,
// honoring per-agent required fields and optional custom MissingContextHint.
func BuildMissingPromptForPolicy(policy ResolvedPolicy, ctx *OpsIncidentContext, npcDocURL string) string {
	missing := policy.MissingFields(ctx)
	if len(missing) == 0 {
		return ""
	}
	if strings.TrimSpace(npcDocURL) == "" {
		npcDocURL = DefaultNPCDocURL
	}

	var recognized []string
	if ctx != nil {
		recognized = append(recognized, ctx.ONES.SummaryLines()...)
		if ctx.Endpoint != "" {
			recognized = append(recognized, "NPC："+ctx.Endpoint)
		}
	}
	recognizedBlock := ""
	if len(recognized) > 0 {
		recognizedBlock = "\n已识别并暂存的本群上下文：\n- " + strings.Join(recognized, "\n- ") + "\n"
	}

	if strings.TrimSpace(policy.MissingContextHint) != "" {
		hint := strings.ReplaceAll(policy.MissingContextHint, "{{missing}}", strings.Join(missing, "、"))
		hint = strings.ReplaceAll(hint, "{{npc_doc_url}}", npcDocURL)
		if recognizedBlock != "" {
			return hint + "\n" + strings.TrimSpace(recognizedBlock)
		}
		return hint
	}

	if !policy.RequireNPCEndpoint && !policy.EnableReadonlySSH {
		return fmt.Sprintf(
			"当前群会话还缺少 **%s**，暂时无法归属项目目录并启动问答。%s\n"+
				"请直接粘贴群里的 **ONES 建群通知**（或右键引用 ONES 通知并 `@机器人`），也可以按如下格式补充：\n\n"+
				"```text\n"+
				"项目：<项目名称>\n"+
				"编号：<ONES单号 或 粘贴ONES工单链接>\n"+
				"```",
			strings.Join(missing, "、"),
			recognizedBlock,
		)
	}

	npcTip := ""
	if policy.RequireNPCEndpoint && (ctx == nil || strings.TrimSpace(ctx.Endpoint) == "") {
		npcTip = fmt.Sprintf(
			"\n**NPC 远程接入提示**：\n"+
				"- 如现场尚未安装 NPC，请先按文档安装：%s\n"+
				"- 如已安装 NPC，直接回复 `NPC：<映射地址:端口>`（例如 `NPC：192.168.20.157:20010`）即可自动开展只读现场排查。\n",
			npcDocURL,
		)
	}
	sampleProject := "<项目名称>"
	sampleTicket := "<ONES单号 或 工单链接>"
	sampleEndpoint := "192.168.20.157:20010"
	if ctx != nil {
		if ctx.ProjectName != "" {
			sampleProject = ctx.ProjectName
		}
		if ctx.TicketNo != "" {
			sampleTicket = ctx.TicketNo
		}
		if ctx.Endpoint != "" {
			sampleEndpoint = ctx.Endpoint
		}
	}
	var sampleLines []string
	if policy.RequireONESProject {
		sampleLines = append(sampleLines, "项目："+sampleProject)
	}
	if policy.RequireONESTicket {
		sampleLines = append(sampleLines, "编号："+sampleTicket)
	}
	if policy.RequireNPCEndpoint {
		sampleLines = append(sampleLines, "NPC："+sampleEndpoint)
	}
	return fmt.Sprintf(
		"当前群会话还缺少 **%s**，暂未触发远程只读排查。%s\n"+
			"请补充缺失信息（可直接粘贴 ONES 建群通知或引用历史消息并 `@机器人`）：\n\n"+
			"```text\n"+
			"%s\n"+
			"```\n"+
			"%s"+
			"> 提示：全程通过只读白名单访问现场，绝不修改任何文件、配置或进程；若本群已绑定过 ONES 工单，只需补发 `NPC：<地址:端口>` 即可。",
		strings.Join(missing, "、"),
		recognizedBlock,
		strings.Join(sampleLines, "\n"),
		npcTip,
	)
}

// BuildTicketSwitchBlockedReply informs the group that switching to a different ONES ticket
// requires an explicit manual reset command.
func BuildTicketSwitchBlockedReply(curProject, curTicket, newProject, newTicket string) string {
	target := newTicket
	if newProject != "" {
		target = newProject + " / " + newTicket
	}
	return fmt.Sprintf(
		"当前群已绑定工单 **`%s / %s`**，检测到消息中包含新的 ONES 单号 **`%s`**。\n\n"+
			"为避免误覆盖当前工单目录与排查上下文，系统不会自动切换工单。\n"+
			"- 如需切换到新工单，请发送 **`@机器人 /ops reset`**（或 **`@机器人 切换工单`**），再发送新 ONES 信息（原工单目录将完整保留）。\n"+
			"- 如只需查看当前绑定信息，可发送 **`@机器人 /ops status`**。",
		curProject, curTicket, target,
	)
}

// BuildTicketSwitchBlockedReplyForPolicy allows custom per-agent ticket switch wording.
func BuildTicketSwitchBlockedReplyForPolicy(policy ResolvedPolicy, curProject, curTicket, newProject, newTicket string) string {
	if strings.TrimSpace(policy.TicketSwitchMessage) != "" {
		target := newTicket
		if newProject != "" {
			target = newProject + " / " + newTicket
		}
		msg := strings.ReplaceAll(policy.TicketSwitchMessage, "{{current_ticket}}", curProject+" / "+curTicket)
		msg = strings.ReplaceAll(msg, "{{new_ticket}}", target)
		return msg
	}
	return BuildTicketSwitchBlockedReply(curProject, curTicket, newProject, newTicket)
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
