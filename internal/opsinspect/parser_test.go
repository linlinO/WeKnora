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

func TestParseProjectCodeOverridesGenericPoolAndUsesGroupSession(t *testing.T) {
	msg := `【Z22018443-18】门禁单模块安装成功后无法启动
项目：研发项目管理池
编号：task-ELHHaaC7b4606e32
状态：未开始
负责人：刘彬
提单人：蒋大为
https://ones.example.com:8443/project/#/team/TPfsXAwV/task/ELHHaaC7b4606e32`

	parsed := ParseMessage(msg)
	if parsed.ONES.Project != "Z22018443" {
		t.Fatalf("expected project code Z22018443 overriding generic pool, got %q", parsed.ONES.Project)
	}
	if parsed.ONES.GroupName != "【Z22018443-18】门禁单模块安装成功后无法启动" {
		t.Fatalf("expected group_name to capture ticket/group title, got %q", parsed.ONES.GroupName)
	}
	if parsed.ONES.TicketNo != "task-ELHHaaC7b4606e32" {
		t.Fatalf("expected ticket_no task-ELHHaaC7b4606e32, got %q", parsed.ONES.TicketNo)
	}

	inc := &OpsIncidentContext{
		ProjectName: parsed.ONES.Project,
		TicketNo:    parsed.ONES.TicketNo,
		ONES:        parsed.ONES,
	}
	pKey, sKey := inc.WorkspaceDirKeys()
	if pKey != "Z22018443" || sKey != "【Z22018443-18】门禁单模块安装成功后无法启动" {
		t.Fatalf("unexpected WorkspaceDirKeys: (%q, %q)", pKey, sKey)
	}

	// Merging a generic pool name later must never downgrade an already-resolved project code.
	MergeONES(&inc.ONES, ONESInfo{Project: "研发项目管理池"})
	if inc.ONES.Project != "Z22018443" {
		t.Fatalf("generic pool downgraded real project to %q", inc.ONES.Project)
	}
}

func TestParseColloquialSupplementsAndMultiFieldNPCCard(t *testing.T) {
	// 1. Natural-language supplement with colon + brackets + trailing action
	msg1 := `@NPC运维机器人 补充项目名称为：【恒丰银行股份有限公司总行黄务数据中心三层扩容动环监控项目】 ，请登录环境进行检查`
	p1 := ParseMessage(msg1)
	if p1.ONES.Project != "恒丰银行股份有限公司总行黄务数据中心三层扩容动环监控项目" {
		t.Fatalf("expected clean project name from colloquial supplement, got %q", p1.ONES.Project)
	}

	// 2. Natural-language supplement without colon
	msg2 := `@NPC运维机器人 补充项目名称为【恒丰银行动环监控项目】，帮我查一下`
	p2 := ParseMessage(msg2)
	if p2.ONES.Project != "恒丰银行动环监控项目" {
		t.Fatalf("expected clean project name without colon, got %q", p2.ONES.Project)
	}

	// 3. Short natural-language form "项目是Z22018443，请检查"
	msg3 := `@NPC运维机器人 项目是Z22018443，请检查`
	p3 := ParseMessage(msg3)
	if p3.ONES.Project != "Z22018443" {
		t.Fatalf("expected Z22018443, got %q", p3.ONES.Project)
	}

	// 4. Inline multi-field line: 项目编号 + 项目 on same line -> prefers canonical base project code X22038479
	msg4 := `项目编号：【X22038479-22】 项目：【恒丰银行股份有限公司总行黄务数据中心三层扩容动环监控项目】`
	p4 := ParseMessage(msg4)
	if p4.ONES.Project != "X22038479" {
		t.Fatalf("expected canonical project code X22038479, got %q", p4.ONES.Project)
	}

	// 5. Explicit colloquial group name
	msg5 := `@NPC运维机器人 群名称改为：恒丰银行黄务三层排查群，请登录排查`
	p5 := ParseMessage(msg5)
	if p5.ONES.GroupName != "恒丰银行黄务三层排查群" {
		t.Fatalf("expected group_name 恒丰银行黄务三层排查群, got %q", p5.ONES.GroupName)
	}

	// 6. Real-world NPC card with bare server IP, IP:port, ssh command, standalone user/pass, and inline problem
	npcCard := `ones单号：https://ones.example.com:8443/project/#/team/TPfsXAwV/project/YF/component/GEfxMqNk/view/Ts7qn1Gz/issue/YF-15687?isHideDialog=1  NPC信息：客户端：DESKTOP-3O9NUQM
访问服务器：192.168.20.157
1）SSH（DESKTOP-3O9NUQM-16259）　现场设备 55.6.64.200:22
连接命令：ssh -p 16259 root@192.168.20.157
地址端口：192.168.20.157:16259
账号：root
密码：TestFieldPass@2026
2）SSH（DESKTOP-3O9NUQM-22709）　现场设备 55.6.64.201:22
连接命令：ssh -p 22709 root@192.168.20.157
地址端口：192.168.20.157:22709
密码：TestFieldPass@2026  故障问题：opengauss安装失败，请定位失败原因`

	p6 := ParseMessage(npcCard)
	if p6.ONES.TicketNo != "YF-15687" {
		t.Fatalf("expected YF-15687, got %q", p6.ONES.TicketNo)
	}
	if p6.Endpoint != "192.168.20.157:16259" {
		t.Fatalf("expected IP:port 192.168.20.157:16259 instead of bare IP, got %q", p6.Endpoint)
	}
	if p6.SSHUser != "root" || p6.SSHPassword != "TestFieldPass@2026" {
		t.Fatalf("unexpected SSH creds: user=%q pass=%q", p6.SSHUser, p6.SSHPassword)
	}
	if !strings.Contains(p6.Problem, "opengauss安装失败") {
		t.Fatalf("expected inline problem extracted, got %q", p6.Problem)
	}
	for _, note := range p6.ExtraNotes {
		if strings.Contains(note, "TestFieldPass@2026") {
			t.Fatalf("plaintext password leaked into ExtraNotes: %q", note)
		}
	}
}

func TestQAOnlyContextBlockDoesNotExposeNPC(t *testing.T) {
	qaPol := ResolvePolicy(OpsModeQAOnly, nil)
	tc := &TurnContext{
		OpsMode: OpsModeQAOnly,
		Policy:  &qaPol,
		Context: &OpsIncidentContext{
			ProjectName: "Z22018443",
			TicketNo:    "task-ELHHaaC7b4606e32",
			Endpoint:    "192.168.20.157:16259",
			ONES: ONESInfo{
				Project:   "Z22018443",
				TicketNo:  "task-ELHHaaC7b4606e32",
				GroupName: "【Z22018443-18】门禁单模块安装成功后无法启动",
			},
		},
	}
	block := BuildRuntimeContextBlock(tc)
	if strings.Contains(block, "NPC 入口地址") || strings.Contains(block, "192.168.20.157:16259") {
		t.Fatalf("qa_only runtime context must not expose NPC endpoint: %s", block)
	}
	if !strings.Contains(block, "Z22018443") || !strings.Contains(block, "【Z22018443-18】门禁单模块安装成功后无法启动") {
		t.Fatalf("expected project and group session in runtime context: %s", block)
	}
}

func TestParseSSHCredentialsVariantsAndSectionPriority(t *testing.T) {
	// 1. Exact real-world NPC card reported by user
	userCard := `客户端：徐
访问服务器：192.168.20.157

1）SSH（徐-3816）　现场设备 182.201.228.130:22
   连接命令：ssh -p 3816 root@192.168.20.157
   地址端口：192.168.20.157:3816
   账号：root
   密码：Shebei123!`

	p := ParseMessage(userCard)
	if p.Endpoint != "192.168.20.157:3816" {
		t.Fatalf("expected 192.168.20.157:3816, got %q", p.Endpoint)
	}
	if p.SSHUser != "root" || p.SSHPassword != "Shebei123!" {
		t.Fatalf("expected root / Shebei123!, got %q / %q", p.SSHUser, p.SSHPassword)
	}

	// 2. Multi-section NPC card where HTTP/WEB section precedes SSH section: SSH section must win
	multiSec := `访问服务器：192.168.20.157
1）WEB（徐-8080）　现场设备 182.201.228.130:80
   地址端口：192.168.20.157:8080
   账号：webadmin
   密码：WebOnlyPass99
2）SSH（徐-3816）　现场设备 182.201.228.130:22
   连接命令：ssh -p 3816 root@192.168.20.157
   地址端口：192.168.20.157:3816
   账号：root
   密码：Shebei123!`

	pm := ParseMessage(multiSec)
	if pm.Endpoint != "192.168.20.157:3816" {
		t.Fatalf("expected SSH section endpoint 192.168.20.157:3816 over HTTP port, got %q", pm.Endpoint)
	}
	if pm.SSHUser != "root" || pm.SSHPassword != "Shebei123!" {
		t.Fatalf("expected SSH section creds root / Shebei123!, got %q / %q", pm.SSHUser, pm.SSHPassword)
	}

	// 3. Inline comma-separated, English labels, colloquial Chinese, standalone ssh command, and trailing Chinese punctuation
	inlineComma := `ssh -p 3816 opsuser@192.168.20.157
账号：root，密码：Shebei123!，请立即检查`
	pi := ParseMessage(inlineComma)
	if pi.Endpoint != "192.168.20.157:3816" {
		t.Fatalf("expected standalone ssh command endpoint, got %q", pi.Endpoint)
	}
	if pi.SSHUser != "root" || pi.SSHPassword != "Shebei123!" {
		t.Fatalf("expected root / Shebei123!, got %q / %q", pi.SSHUser, pi.SSHPassword)
	}

	colloquial := `NPC地址：192.168.20.157:3816，账号是ops，密码为 Shebei123!。`
	pc := ParseMessage(colloquial)
	if pc.Endpoint != "192.168.20.157:3816" || pc.SSHUser != "ops" || pc.SSHPassword != "Shebei123!" {
		t.Fatalf("colloquial parse mismatch: ep=%q user=%q pass=%q", pc.Endpoint, pc.SSHUser, pc.SSHPassword)
	}

	// 4. Redacted placeholders (*** / 已脱敏) must NEVER be parsed as real passwords
	redactedMsg := "地址端口：192.168.20.157:3816\n账号：root\n密码：***\nSSH信息：root / ***"
	pr := ParseMessage(redactedMsg)
	if pr.SSHPassword != "" {
		t.Fatalf("redacted placeholder must not be parsed as password, got %q", pr.SSHPassword)
	}
}

func TestRedactInlineCredentialsPreservesSSHErrorAndProse(t *testing.T) {
	errMsg := "SSH 鉴权 192.168.20.157:3816 失败: ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password], no supported methods remain (PasswordAuthentication no); 服务器密码与现场不一致"
	out := RedactInlineCredentials(errMsg)
	if out != errMsg {
		t.Fatalf("RedactInlineCredentials corrupted diagnostic/prose text:\ngot:  %s\nwant: %s", out, errMsg)
	}

	withSecret := "账号：root，密码：Shebei123!，password=Secret#2，密码是MyPass99"
	redacted := RedactInlineCredentials(withSecret)
	for _, secret := range []string{"Shebei123!", "Secret#2", "MyPass99"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("secret %q leaked after redaction: %s", secret, redacted)
		}
	}
}

func TestContextSSHCredentialsPriorityAndHistoryBackfill(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", "12345678901234567890123456789012")

	// Backfill SSH credentials from earlier unredacted chat history when current turn has none
	inc := &OpsIncidentContext{
		ProjectName: "W26049443",
		TicketNo:    "W26049443-655",
		Endpoint:    "192.168.20.157:3816",
	}
	history := []string{
		"客户端：徐\n访问服务器：192.168.20.157\n1）SSH（徐-3816）　现场设备 182.201.228.130:22\n连接命令：ssh -p 3816 root@192.168.20.157\n地址端口：192.168.20.157:3816\n账号：root\n密码：Shebei123!",
		"密码：***", // later redacted message must not overwrite real password
	}
	changed, _ := backfillIncidentFromHistory(inc, history)
	if !changed {
		t.Fatalf("expected backfillIncidentFromHistory to recover credentials")
	}
	if inc.SSHUser != "root" {
		t.Fatalf("expected backfilled user root, got %q", inc.SSHUser)
	}
	if got := decryptSecret(inc.SSHPasswordEnc); got != "Shebei123!" {
		t.Fatalf("expected backfilled password Shebei123!, got %q", got)
	}

	// Verify resolveSSHParams strictly uses context credentials and marks credSource=context
	svc := &Service{}
	tc := &TurnContext{
		TenantID: 1,
		OpsMode:  OpsModeRemoteDebug,
		Context:  inc,
	}
	ep, user, pass, credSource, _, _, _, _, _, err := svc.resolveSSHParams(t.Context(), tc)
	if err != nil {
		t.Fatalf("resolveSSHParams failed: %v", err)
	}
	if ep != "192.168.20.157:3816" || user != "root" || pass != "Shebei123!" || credSource != "context" {
		t.Fatalf("unexpected resolved SSH params: ep=%q user=%q pass=%q source=%q", ep, user, pass, credSource)
	}

	// Runtime context block should indicate custom credentials without exposing plaintext password
	block := BuildRuntimeContextBlock(tc)
	if strings.Contains(block, "Shebei123!") {
		t.Fatalf("plaintext password leaked into runtime context block: %s", block)
	}
	if !strings.Contains(block, "上下文自定义 SSH 凭据") {
		t.Fatalf("expected custom credential indicator in runtime context block: %s", block)
	}

	// Corrupted encrypted context password must error loudly instead of silently falling back to default
	incBad := *inc
	incBad.SSHPasswordEnc = "enc:v1:corrupted-ciphertext"
	_, _, _, _, _, _, _, _, _, err = svc.resolveSSHParams(t.Context(), &TurnContext{
		TenantID: 1,
		OpsMode:  OpsModeRemoteDebug,
		Context:  &incBad,
	})
	if err == nil || !strings.Contains(err.Error(), "解密失败") {
		t.Fatalf("expected decryption error for corrupted context password, got %v", err)
	}

	// Standalone Web session with ops-enabled agent extracts inline SSH info and history
	webTC, err := svc.PrepareWebTurn(t.Context(), WebTurnRequest{
		TenantID:     1,
		SessionID:    "web-standalone-1",
		UserID:       "u-1",
		AgentOpsMode: OpsModeRemoteDebug,
		IsAgentMode:  true,
		Query:        "请帮我再排查一下",
		HistoryMessages: []string{
			"客户端：徐\n访问服务器：192.168.20.157\n1）SSH（徐-3816）　现场设备 182.201.228.130:22\n连接命令：ssh -p 3816 root@192.168.20.157\n地址端口：192.168.20.157:3816\n账号：root\n密码：Shebei123!",
		},
	})
	if err != nil || webTC == nil || webTC.Context == nil {
		t.Fatalf("PrepareWebTurn standalone failed: tc=%+v err=%v", webTC, err)
	}
	if webTC.Context.Endpoint != "192.168.20.157:3816" || webTC.Context.SSHUser != "root" || decryptSecret(webTC.Context.SSHPasswordEnc) != "Shebei123!" {
		t.Fatalf("unexpected standalone web turn context: ep=%q user=%q pass=%q",
			webTC.Context.Endpoint, webTC.Context.SSHUser, decryptSecret(webTC.Context.SSHPasswordEnc))
	}
}
