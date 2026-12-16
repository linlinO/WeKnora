package opsinspect

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	atPrefixRe    = regexp.MustCompile(`^(?:@\S+\s*)+`)
	endpointIPRe  = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`)
	hostPortRe    = regexp.MustCompile(`\b[A-Za-z0-9](?:[A-Za-z0-9\-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9\-]+)+:\d{1,5}\b`)
	urlRe         = regexp.MustCompile(`(?i)https?://[^\s<>"'）)]+`)
	onesURLRe     = regexp.MustCompile(`(?i)https?://[^\s<>"'）)]*(?:ones|/project/#/|/issue/|/task/)[^\s<>"'）)]*`)
	onesURLIDRe   = regexp.MustCompile(`(?i)(?:/(?:task|issue|ticket|workitem|item)/|[?&](?:task|issue|ticket|id)=)([A-Za-z0-9][A-Za-z0-9_\-]{2,63})`)
	npcHintRe     = regexp.MustCompile(`(?i)(?:\bnpc\b|内网穿透|远程项目|远程接入|远程隧道)`)
	pointIDRe     = regexp.MustCompile(`\b\d+_\d+(?:_\d+){1,4}\b`)
	intentRe      = regexp.MustCompile(`(排查|定位|分析|查一下|看看|故障|异常|报错|告警|检查)`)
	labelLineRe   = regexp.MustCompile(`^([A-Za-z0-9_\p{Han}\s]{1,16})\s*[:：]\s*(.*)$`)
	sshUserRe     = regexp.MustCompile(`(?i)(?:账号|用户|用户名|user)\s*[:：=]?\s*([^\s/]+)`)
	sshPassRe     = regexp.MustCompile(`(?i)(?:密码|口令|pass|password)\s*[:：=]?\s*([^\s/]+)`)
	schemeStripRe = regexp.MustCompile(`(?i)^(?:ssh|tcp)://`)

	boilerplateRe = regexp.MustCompile(`(?i)^(?:在本群添加知识库助手|打开「添加成员」→「智能机器人」|远程项目现场排查提示|如有远程项目[，,]?请先安装\s*NPC|如已安装\s*NPC[，,]?请打开)`)

	opsResetRe  = regexp.MustCompile(`(?is)^(?:/ops\s+(?:reset|switch)|重置工单|切换工单)(?:\s+(.*))?$`)
	opsStatusRe = regexp.MustCompile(`(?i)^(?:/ops\s+status|工单状态|当前工单|排查状态)[!！。.\s]*$`)
	opsDetailRe = regexp.MustCompile(`(?i)^(?:/detail|查看详情|详情|完整报告|看详情|展开详情|查看报告)[!！。.\s]*$`)
	opsReviewRe = regexp.MustCompile(`(?is)^(?:/review|复盘|记录复盘)\s*[:：]?\s*(.*)$`)

	inlineSSHLineRe = regexp.MustCompile(`(?im)^(\s*[-*•· ]*(?:ssh\s*信息|ssh)\s*[:：]\s*)(.+)$`)
	inlinePassValRe = regexp.MustCompile(`(?i)((?:密码|口令|password|pass)\s*[:：=]?\s*)([^\s/]+)`)
)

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
		user, pass := parseSSHCredentials(val)
		if pass != "" {
			if user != "" {
				return prefix + user + " / ***"
			}
			return prefix + "***"
		}
		return line
	})
	return inlinePassValRe.ReplaceAllString(out, `${1}***`)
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
	"环境信息":    "endpoint",
	"环境入口":    "endpoint",
	"环境":      "endpoint",
	"地址":      "endpoint",
	"ip":      "endpoint",
	"npc":     "npc_endpoint",
	"npc地址":   "npc_endpoint",
	"npc入口":   "npc_endpoint",
	"npc映射":   "npc_endpoint",
	"npc连接":   "npc_endpoint",
	"npc隧道":   "npc_endpoint",
	"远程地址":    "npc_endpoint",
	"远程入口":    "npc_endpoint",
	"现场地址":    "npc_endpoint",
	"映射地址":    "npc_endpoint",
	"ssh信息":   "ssh",
	"ssh":     "ssh",
	"主备":      "deploy_mode",
	"主备切换":    "deploy_mode",
	"部署模式":    "deploy_mode",
	"涉及模块":    "modules",
	"模块":      "modules",
	"涉及设备或测点": "device_or_point",
	"设备或测点":   "device_or_point",
	"测点":      "device_or_point",
	"设备":      "device_or_point",
	"问题描述":    "problem",
	"问题":      "problem",
	"现象":      "problem",
	"需求":      "requirement",
	"编号":      "ones_ticket_no",
	"工单编号":    "ones_ticket_no",
	"ones编号":  "ones_ticket_no",
	"单号":      "ones_ticket_no",
	"工单号":     "ones_ticket_no",
	"单号id":    "ones_ticket_no",
	"工单id":    "ones_ticket_no",
	"标题":      "ones_title",
	"工单标题":    "ones_title",
	"ones标题":  "ones_title",
	"工单名称":    "ones_title",
	"项目":      "ones_project",
	"所属项目":    "ones_project",
	"项目名称":    "ones_project",
	"现场项目":    "ones_project",
	"状态":      "ones_status",
	"工单状态":    "ones_status",
	"负责人":     "ones_assignee",
	"处理人":     "ones_assignee",
	"指派人":     "ones_assignee",
	"提单人":     "ones_reporter",
	"提交人":     "ones_reporter",
	"创建人":     "ones_reporter",
	"创建者":     "ones_reporter",
	"工单链接":    "ones_url",
	"ones链接":  "ones_url",
	"链接":      "ones_url",
	"ones地址":  "ones_url",
}

func extractEndpointValue(raw string) string {
	cleaned := strings.TrimSpace(schemeStripRe.ReplaceAllString(strings.TrimSpace(raw), ""))
	if m := endpointIPRe.FindString(cleaned); m != "" {
		return m
	}
	if m := hostPortRe.FindString(cleaned); m != "" {
		return m
	}
	return cleaned
}

func parseSSHCredentials(s string) (user, pass string) {
	if m := sshUserRe.FindStringSubmatch(s); len(m) == 2 {
		user = strings.TrimSpace(m[1])
	}
	if m := sshPassRe.FindStringSubmatch(s); len(m) == 2 {
		pass = strings.TrimSpace(m[1])
	}
	if user == "" && strings.Contains(s, "/") {
		parts := strings.SplitN(s, "/", 2)
		user = strings.TrimSpace(parts[0])
		pass = strings.TrimSpace(parts[1])
	}
	return user, pass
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

	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawLine), "-*•· "))
		if line == "" {
			continue
		}
		if boilerplateRe.MatchString(line) || strings.Contains(line, DefaultNPCDocURL) {
			currentKey = ""
			continue
		}
		if loc := urlRe.FindStringIndex(line); loc != nil && loc[0] == 0 && loc[1] == len(line) {
			if onesURLRe.MatchString(line) && fields["ones_url"] == "" {
				fields["ones_url"] = line
			} else {
				extraNotes = append(extraNotes, line)
			}
			currentKey = ""
			continue
		}
		if m := labelLineRe.FindStringSubmatch(line); len(m) == 3 {
			rawKey := strings.ToLower(strings.Join(strings.Fields(m[1]), ""))
			if canonical, ok := labelMap[rawKey]; ok {
				sawAnyLabel = true
				currentKey = canonical
				if val := strings.TrimSpace(m[2]); val != "" {
					fields[canonical] = val
				}
				continue
			}
			sawAnyLabel = true
			currentKey = ""
			extraNotes = append(extraNotes, line)
			continue
		}
		if currentKey == "problem" || currentKey == "device_or_point" || currentKey == "requirement" {
			if prev := fields[currentKey]; prev != "" {
				fields[currentKey] = prev + "\n" + line
			} else {
				fields[currentKey] = line
			}
		} else {
			if !sawAnyLabel {
				leadingUnlabeled = append(leadingUnlabeled, line)
			}
			extraNotes = append(extraNotes, line)
		}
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

	if v := fields["npc_endpoint"]; v != "" {
		out.Endpoint = extractEndpointValue(v)
		out.AccessViaNPC = true
	} else if v := fields["endpoint"]; v != "" {
		out.Endpoint = extractEndpointValue(v)
	} else if npcHintRe.MatchString(text) {
		// Only auto-pick bare IP:port when the message mentions NPC / remote access,
		// avoiding false positives from IP addresses mentioned in ordinary QA questions.
		noURL := urlRe.ReplaceAllString(text, " ")
		if m := endpointIPRe.FindString(noURL); m != "" {
			out.Endpoint = m
		} else if m := hostPortRe.FindString(noURL); m != "" {
			out.Endpoint = m
		}
	}
	if npcHintRe.MatchString(text) {
		out.AccessViaNPC = true
	}

	out.ONES = ONESInfo{
		TicketNo: strings.TrimSpace(fields["ones_ticket_no"]),
		Title:    strings.TrimSpace(fields["ones_title"]),
		Project:  strings.TrimSpace(fields["ones_project"]),
		Status:   strings.TrimSpace(fields["ones_status"]),
		Assignee: strings.TrimSpace(fields["ones_assignee"]),
		Reporter: strings.TrimSpace(fields["ones_reporter"]),
		URL:      strings.TrimSpace(fields["ones_url"]),
	}
	if out.ONES.HasContext() && out.Endpoint != "" {
		out.AccessViaNPC = true
	}

	if v := fields["ssh"]; v != "" {
		out.SSHUser, out.SSHPassword = parseSSHCredentials(v)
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
		merged.Endpoint = cur.Endpoint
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
	if src.Project != "" {
		dst.Project = src.Project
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
			"当前群会话还缺少 **%s**，暂时无法归属项目目录并启动持久化问答。%s\n"+
				"请直接粘贴群里的 **ONES 建群通知**（或右键引用 ONES 通知并 `@机器人`），也可以按如下格式补充：\n\n"+
				"```text\n"+
				"项目：<项目名称>\n"+
				"编号：<ONES单号 或 粘贴ONES工单链接>\n"+
				"```\n"+
				"> 提示：补齐后本群所有成员及同群的远程排查机器人将自动共享该 ONES 上下文，无需重复发送。",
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
