package im

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

const groupSessionThreadSentinel = "__group__"

// SetOpsInspectService injects the ops-inspection service used by agents with ops_mode configured.
func (s *Service) SetOpsInspectService(svc *opsinspect.Service) {
	if s == nil {
		return
	}
	s.opsInspect = svc
}

func resolveOpsPolicy(agent *types.CustomAgent) opsinspect.ResolvedPolicy {
	if agent == nil {
		return opsinspect.ResolvedPolicy{}
	}
	return opsinspect.ResolvePolicy(agent.Config.OpsMode, agent.Config.OpsPolicy)
}

func isOpsAgent(agent *types.CustomAgent) bool {
	return resolveOpsPolicy(agent).Enabled
}

func buildGroupSessionTitle(msg *IncomingMessage) string {
	if msg != nil && msg.ChatID != "" {
		return fmt.Sprintf("group %s", shortID(msg.ChatID))
	}
	return "group"
}

// resolveGroupSession finds or creates a shared ChannelSession keyed by
// (platform, chat_id, thread_id="__group__", tenant_id, agent_id) so all members
// in the same WeCom group share one conversation context for this bot without
// requiring schema changes to im_channel_sessions.
func (s *Service) resolveGroupSession(ctx context.Context, msg *IncomingMessage, tenantID uint64, agentID string, imChannelID string) (*ChannelSession, error) {
	if msg.ChatType != ChatTypeGroup || strings.TrimSpace(msg.ChatID) == "" {
		return s.resolveUserSession(ctx, msg, tenantID, agentID, imChannelID)
	}

	var cs ChannelSession
	result := s.db.Where(
		"platform = ? AND chat_id = ? AND thread_id = ? AND tenant_id = ? AND agent_id = ? AND deleted_at IS NULL",
		string(msg.Platform), msg.ChatID, groupSessionThreadSentinel, tenantID, agentID,
	).First(&cs)
	if result.Error == nil {
		return &cs, nil
	}
	if result.Error != gorm.ErrRecordNotFound {
		return nil, fmt.Errorf("query group session: %w", result.Error)
	}

	title := imInitialSessionTitle(msg, buildGroupSessionTitle)
	newSession := &types.Session{
		TenantID:    tenantID,
		Title:       title,
		Description: fmt.Sprintf("Group-shared session from %s IM", msg.Platform),
	}
	createdSession, err := s.sessionService.CreateSession(ctx, newSession)
	if err != nil {
		return nil, fmt.Errorf("create group session: %w", err)
	}

	cs = ChannelSession{
		Platform:    string(msg.Platform),
		UserID:      msg.UserID,
		ChatID:      msg.ChatID,
		ThreadID:    groupSessionThreadSentinel,
		SessionID:   createdSession.ID,
		TenantID:    tenantID,
		AgentID:     agentID,
		IMChannelID: imChannelID,
	}
	if err := s.db.Create(&cs).Error; err != nil {
		if delErr := s.db.Where("id = ?", createdSession.ID).Delete(createdSession).Error; delErr != nil {
			logger.Warnf(ctx, "[IM] Failed to clean up orphaned group session %s: %v", createdSession.ID, delErr)
		}
		var existing ChannelSession
		if findErr := s.db.Where(
			"platform = ? AND chat_id = ? AND thread_id = ? AND tenant_id = ? AND agent_id = ? AND deleted_at IS NULL",
			string(msg.Platform), msg.ChatID, groupSessionThreadSentinel, tenantID, agentID,
		).First(&existing).Error; findErr != nil {
			return nil, fmt.Errorf("create group channel session: %w (lookup fallback: %v)", err, findErr)
		}
		return &existing, nil
	}

	logger.Infof(ctx, "[IM] Created group-shared session mapping: platform=%s chat=%s agent=%s -> session=%s",
		msg.Platform, msg.ChatID, agentID, createdSession.ID)
	return &cs, nil
}

// isOpsPassthroughCommand returns true for read-only/control WeKnora IM slash commands
// that should keep working alongside ops_mode (never includes KB-writing commands like /correct).
func isOpsPassthroughCommand(content string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(opsinspect.StripAtMentions(content)))
	for _, prefix := range []string{"/help", "/stop", "/clear", "/info", "/hint"} {
		if trimmed == prefix || strings.HasPrefix(trimmed, prefix+" ") {
			return true
		}
	}
	return false
}

const (
	defaultOpsBlockedCommandReply = "⚠️ 运维群机器人不支持在群内直接保存或写入知识库。\n如需修订知识库，请由远程排查机器人自动上报冲突或由管理员在后台「回答反馈 / 知识演进」工作台审核入库。"
	defaultChannelBlockedCmdReply = "⚠️ 当前渠道已禁用该斜杠指令，不支持直接写入知识库。\n如需修订知识库，请由管理员在后台「回答反馈 / 知识演进」工作台审核入库。"
	defaultChannelDMBlockedReply  = "⚠️ 当前机器人仅支持在**群聊**中使用，已拦截私聊请求。\n\n请前往对应的群聊 `@机器人` 提问。"
	defaultRemoteDMBlockedReply   = "⚠️ NPC 远程排查机器人仅支持在**企业微信项目群/工单群**中使用，已拦截私聊请求。\n\n请前往对应的项目排查群 `@机器人` 并携带 ONES 工单信息与 NPC 入口地址，以建立群共享会话与 `<项目>/<群会话>` 本地持久化目录。"
)

// NormalizeSlashCommands cleans and deduplicates a list of slash commands (ensuring leading '/').
func NormalizeSlashCommands(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		cmd := strings.ToLower(strings.TrimSpace(item))
		if cmd == "" {
			continue
		}
		if !strings.HasPrefix(cmd, "/") {
			cmd = "/" + cmd
		}
		if _, exists := seen[cmd]; exists {
			continue
		}
		seen[cmd] = struct{}{}
		out = append(out, cmd)
	}
	return out
}

// effectiveAllowDM resolves whether direct messages are allowed for (channel, agent).
// Priority: explicit IMChannel.AllowDM > legacy Agent OpsPolicy.BlockIMDM fallback > true.
func effectiveAllowDM(channel *IMChannel, agent *types.CustomAgent) (bool, string) {
	opsPolicy := resolveOpsPolicy(agent)
	buildReply := func() string {
		if channel != nil && strings.TrimSpace(channel.DMBlockedMessage) != "" {
			return strings.TrimSpace(channel.DMBlockedMessage)
		}
		if strings.TrimSpace(opsPolicy.DMBlockedMessage) != "" {
			return strings.TrimSpace(opsPolicy.DMBlockedMessage)
		}
		if opsPolicy.EnableReadonlySSH || opsPolicy.RequireNPCEndpoint {
			return defaultRemoteDMBlockedReply
		}
		return defaultChannelDMBlockedReply
	}

	if channel != nil && channel.AllowDM != nil {
		if !*channel.AllowDM {
			return false, buildReply()
		}
		return true, ""
	}
	if opsPolicy.Enabled && opsPolicy.BlockIMDM {
		return false, buildReply()
	}
	return true, ""
}

// effectiveAutoIngestFiles resolves whether IM files should be auto-ingested into channel.KnowledgeBaseID.
// Priority: explicit IMChannel.AutoIngestFiles > legacy Agent OpsPolicy.BlockDirectKBWrite fallback > true.
func effectiveAutoIngestFiles(channel *IMChannel, agent *types.CustomAgent) bool {
	if channel != nil && channel.AutoIngestFiles != nil {
		return *channel.AutoIngestFiles
	}
	opsPolicy := resolveOpsPolicy(agent)
	return !(opsPolicy.Enabled && opsPolicy.BlockDirectKBWrite)
}

// effectiveBlockedSlashCommands resolves blocked slash commands and reply message.
// Priority: explicit IMChannel.BlockedSlashCommands > legacy Agent OpsPolicy.BlockDirectKBWrite fallback > nil.
func effectiveBlockedSlashCommands(channel *IMChannel, agent *types.CustomAgent) ([]string, string) {
	opsPolicy := resolveOpsPolicy(agent)
	defaultReply := defaultChannelBlockedCmdReply
	if opsPolicy.Enabled {
		defaultReply = defaultOpsBlockedCommandReply
	}
	if channel != nil && channel.BlockedSlashCommands != nil {
		cmds := NormalizeSlashCommands([]string(*channel.BlockedSlashCommands))
		reply := strings.TrimSpace(channel.BlockedCommandReply)
		if reply == "" {
			reply = defaultReply
		}
		return cmds, reply
	}
	if opsPolicy.Enabled && opsPolicy.BlockDirectKBWrite {
		return opsinspect.DefaultBlockedKBWriteCommands, defaultOpsBlockedCommandReply
	}
	return nil, ""
}

// matchBlockedSlashCommand reports whether content starts with any command in blocked.
func matchBlockedSlashCommand(content string, blocked []string) bool {
	if len(blocked) == 0 {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(opsinspect.StripAtMentions(content)))
	if trimmed == "" {
		return false
	}
	for _, prefix := range blocked {
		if prefix == "" {
			continue
		}
		if trimmed == prefix || strings.HasPrefix(trimmed, prefix+" ") {
			return true
		}
	}
	return false
}

// handleOpsInspectGate runs channel-level DM/slash-command guards (with legacy OpsPolicy fallback)
// followed by ops-inspection context gating when the bound agent has ops_mode enabled.
// Returns (nextCtx, handled, err). When handled is true, the caller must stop processing immediately.
func (s *Service) handleOpsInspectGate(
	ctx context.Context,
	msg *IncomingMessage,
	adapter Adapter,
	channel *IMChannel,
	sessionID string,
	customAgent *types.CustomAgent,
) (context.Context, bool, error) {
	if s == nil {
		return ctx, false, nil
	}

	// 1. Channel-level DM control (explicit IMChannel.AllowDM > Agent legacy OpsPolicy.BlockIMDM).
	if allowDM, dmReply := effectiveAllowDM(channel, customAgent); !allowDM && (msg.ChatType != ChatTypeGroup || strings.TrimSpace(msg.ChatID) == "") {
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{Content: dmReply, IsFinal: true})
		return ctx, true, nil
	}

	// 2. Channel-level blocked slash commands (explicit IMChannel.BlockedSlashCommands > Agent legacy BlockDirectKBWrite).
	if blockedCmds, blockedReply := effectiveBlockedSlashCommands(channel, customAgent); matchBlockedSlashCommand(msg.Content, blockedCmds) {
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{
			Content: blockedReply,
			IsFinal: true,
		})
		return ctx, true, nil
	}

	if s.opsInspect == nil || !isOpsAgent(customAgent) {
		// Phase 3 generalized ContextGate: any CapabilityPack with a ContextGateSpec
		// (including newly registered 3rd-party tool bots) runs through EvaluateContextGate
		// without requiring OpsMode or changes to CustomAgentConfig / IM routing.
		if customAgent != nil {
			packIDs := opsinspect.CapabilityPackRefsForConfig(customAgent.Config)
			if gate := types.EffectiveContextGate(packIDs, customAgent.Config.ContextGateOverride); gate != nil {
				quoteContent := ""
				if msg.Quote != nil {
					quoteContent = msg.Quote.Content
				}
				// If the pack uses the built-in ONES/NPC parser and opsInspect is wired,
				// reuse the full ops_inspect pipeline (workspace persistence + commands).
				if gate.ExtractorID == opsinspect.ExtractorIDONESNPCParser && s.opsInspect != nil {
					return s.runPackBackedOpsGate(ctx, msg, adapter, channel, sessionID, customAgent, packIDs, quoteContent)
				}
				gateRes, gateErr := opsinspect.EvaluateContextGate(ctx, s.db, opsinspect.ContextGateEvalRequest{
					TenantID:            channel.TenantID,
					ChannelID:           channel.ID,
					ChatID:              msg.ChatID,
					SessionID:           sessionID,
					UserID:              msg.UserID,
					AgentID:             customAgent.ID,
					CapabilityPackIDs:   packIDs,
					ContextGateOverride: customAgent.Config.ContextGateOverride,
					Gate:                gate,
					Content:             msg.Content,
					QuoteContent:        quoteContent,
				})
				if gateErr != nil {
					logger.Errorf(ctx, "[IM][ContextGate] EvaluateContextGate failed: %v", gateErr)
					return ctx, false, nil
				}
				if gateRes != nil {
					if gateRes.Handled {
						_ = adapter.SendReply(ctx, msg, &ReplyMessage{Content: gateRes.Reply, IsFinal: true})
						return ctx, true, nil
					}
					if gateRes.RedactedContent != "" {
						msg.Content = gateRes.RedactedContent
					}
					if gateRes.TurnCtx != nil {
						ctx = opsinspect.WithTurnContext(ctx, gateRes.TurnCtx)
					}
				}
			}
		}
		return ctx, false, nil
	}

	policy := resolveOpsPolicy(customAgent)
	if !policy.Enabled {
		return ctx, false, nil
	}

	// Allow safe WeKnora utility commands (/help, /stop, /clear, /info) to pass through.
	if isOpsPassthroughCommand(msg.Content) {
		return ctx, false, nil
	}

	quoteContent := ""
	if msg.Quote != nil {
		quoteContent = msg.Quote.Content
	}
	// D2 (§3.9): Conflict reporting target KB is fixed to the agent's single bound KB;
	// IMChannel.KnowledgeBaseID is strictly the file-write target and is no longer reused here.
	kbID := ""
	if customAgent != nil {
		kbID, _ = opsinspect.SingleConflictTargetKBID(customAgent.Config)
	}

	var historyMessages []string
	if s.messageService != nil && strings.TrimSpace(sessionID) != "" {
		if recent, histErr := s.messageService.GetRecentUserMessages(ctx, sessionID, 20); histErr == nil {
			for _, m := range recent {
				if m != nil && m.Content != "" {
					historyMessages = append(historyMessages, m.Content)
				}
			}
		}
	}

	res, err := s.opsInspect.PrepareIMTurn(ctx, opsinspect.PrepareRequest{
		TenantID:        channel.TenantID,
		ChatID:          msg.ChatID,
		ChatType:        string(msg.ChatType),
		SessionID:       sessionID,
		UserID:          msg.UserID,
		SenderName:      msg.UserName,
		ChannelID:       channel.ID,
		AgentID:         customAgent.ID,
		KnowledgeBaseID: kbID,
		OpsMode:         customAgent.Config.OpsMode,
		OpsPolicy:       customAgent.Config.OpsPolicy,
		Content:         msg.Content,
		QuoteContent:    quoteContent,
		HistoryMessages: historyMessages,
	})
	if err != nil {
		logger.Errorf(ctx, "[IM][OpsInspect] PrepareIMTurn failed: %v", err)
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{
			Content: fmt.Sprintf("运维上下文处理异常：%v", err),
			IsFinal: true,
		})
		return ctx, true, nil
	}
	if res == nil {
		return ctx, false, nil
	}
	if res.Handled {
		s.sendOpsPreparedReply(ctx, msg, adapter, res)
		return ctx, true, nil
	}

	// Redact inline credentials before the text reaches WeKnora message storage or the LLM.
	if res.RedactedContent != "" {
		msg.Content = res.RedactedContent
	}
	if msg.Quote != nil && msg.Quote.Content != "" {
		msg.Quote.Content = opsinspect.RedactInlineCredentials(msg.Quote.Content)
	}
	if res.TurnCtx != nil {
		ctx = opsinspect.WithTurnContext(ctx, res.TurnCtx)
		// Keep the WeCom group session titled with the bound group/ticket name rather than a generic placeholder.
		if s.sessionService != nil && strings.TrimSpace(sessionID) != "" && res.TurnCtx.Context != nil {
			if displayTitle := strings.TrimSpace(res.TurnCtx.Context.SessionDisplayName()); displayTitle != "" {
				if sess, getErr := s.sessionService.GetSession(ctx, sessionID); getErr == nil && sess != nil {
					if sess.Title != displayTitle {
						runes := []rune(displayTitle)
						if len(runes) > 100 {
							displayTitle = string(runes[:100])
						}
						sess.Title = displayTitle
						_ = s.sessionService.UpdateSession(ctx, sess)
					}
				}
			}
		}
	}
	return ctx, false, nil
}

// sendOpsPreparedReply sends a PrepareResult reply and, when an offline report
// attachment is attached (e.g. 下载文档), uploads it via FileSender if supported.
func (s *Service) sendOpsPreparedReply(ctx context.Context, msg *IncomingMessage, adapter Adapter, res *opsinspect.PrepareResult) {
	if res == nil {
		return
	}
	if res.FileAttachment != nil {
		fs, ok := adapter.(FileSender)
		if !ok {
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: "⚠️ 当前渠道暂不支持离线文件直传，请回复 **`查看详情`** 展开完整报告，或前往 **Web 运维工作区** 查看。",
				IsFinal: true,
			})
			return
		}
		if err := fs.SendFile(ctx, msg, res.FileAttachment.FileName, res.FileAttachment.Data); err != nil {
			logger.Warnf(ctx, "[IM][OpsInspect] Failed to send offline report file %s: %v", res.FileAttachment.FileName, err)
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: fmt.Sprintf("⚠️ 离线报告推送失败（%v）。\n请回复 **`查看详情`** 展开完整报告，或前往 **Web 运维工作区** 查看。", err),
				IsFinal: true,
			})
			return
		}
	}
	if strings.TrimSpace(res.Reply) != "" {
		if err := adapter.SendReply(ctx, msg, &ReplyMessage{Content: res.Reply, IsFinal: true}); err != nil {
			logger.Warnf(ctx, "[IM][OpsInspect] Failed to send reply: %v", err)
		}
	}
}

// formatOpsWeComFinalDisplay renders the concise conclusion card for WeCom
// remote-debug turns whose full report is persisted in the ticket workspace.
// Database assistantMsg.Content and local reports/latest.md always keep the full text.
func (s *Service) formatOpsWeComFinalDisplay(ctx context.Context, msg *IncomingMessage, fullAnswer, fallbackDisplay string) string {
	if s == nil || s.opsInspect == nil || msg == nil || msg.Platform != PlatformWeCom {
		return fallbackDisplay
	}
	tc := opsinspect.TurnContextFromContext(ctx)
	if tc == nil {
		return fallbackDisplay
	}
	card := s.opsInspect.FormatWeComBriefReply(tc, fullAnswer)
	if card == fullAnswer {
		return fallbackDisplay
	}
	return card
}

const (
	opsRemoteDebugWelcomeText = "你好！我是现场运维只读排查助手（全程严格只读，不修改目标环境）。\n\n" +
		"请携带 **ONES 工单信息** 与 **NPC 入口地址** `@我` 发起排查，或引用工单通知消息后 `@我`。\n\n" +
		"常用指令：\n" +
		"· `/ops status` — 查看当前群绑定的工单与排查状态\n" +
		"· `/hint <线索>` — 排查运行中不中断注入新线索\n" +
		"· `/stop` — 中止当前正在进行的排查\n" +
		"· `查看详情` — 展开最新完整排查报告\n" +
		"· `下载文档` / `下载文档 md` — 获取离线 Word/Markdown 报告\n" +
		"· `/review <复盘结论>` — 追加故障复盘记录\n" +
		"· `/ops reset` — 解绑当前工单并切换新工单"

	opsQAOnlyWelcomeText = "你好！我是团队运维知识库问答助手，直接发消息（群聊请 `@我`）即可提问。\n\n" +
		"常用指令：\n" +
		"· `/search <关键词>` — 检索知识库原文片段\n" +
		"· `/hint <线索>` — 运行中不中断补充线索\n" +
		"· `/stop` — 中止当前正在生成的回答\n" +
		"· `/clear` — 清空对话上下文\n" +
		"· `/help` — 查看完整使用说明"
)

// resolveChannelWelcomeMessage returns a role-specific enter_chat welcome message
// for ops agents; empty string lets the adapter fall back to its built-in default.
func (s *Service) resolveChannelWelcomeMessage(ctx context.Context, channelID string) string {
	if s == nil || channelID == "" {
		return ""
	}
	_, ch, ok := s.GetChannelAdapter(channelID)
	if !ok || ch == nil || strings.TrimSpace(ch.AgentID) == "" || s.agentService == nil || s.tenantService == nil {
		return ""
	}
	tenant, err := s.tenantService.GetTenantByID(ctx, ch.TenantID)
	if err != nil || tenant == nil {
		return ""
	}
	agentCtx := context.WithValue(ctx, types.TenantInfoContextKey, tenant)
	agent, err := s.agentService.GetAgentByID(agentCtx, ch.AgentID)
	if err != nil || agent == nil {
		return ""
	}
	policy := resolveOpsPolicy(agent)
	if !policy.Enabled {
		return ""
	}
	if policy.EnableReadonlySSH || policy.PersistWorkspace {
		return opsRemoteDebugWelcomeText
	}
	return opsQAOnlyWelcomeText
}

// recordOpsAssistantTurn persists the completed assistant reply into the shared local ticket directory.
func (s *Service) recordOpsAssistantTurn(ctx context.Context, answer string) {
	if s == nil || s.opsInspect == nil {
		return
	}
	tc := opsinspect.TurnContextFromContext(ctx)
	if tc == nil {
		return
	}
	if err := s.opsInspect.RecordAssistantTurn(context.WithoutCancel(ctx), tc, answer); err != nil {
		logger.Warnf(ctx, "[IM][OpsInspect] RecordAssistantTurn failed: %v", err)
	}
}

// runPackBackedOpsGate bridges agents configured purely via CapabilityPackIDs (without
// legacy ops_mode) into PrepareIMTurn when their pack declares the ones_npc_parser extractor.
func (s *Service) runPackBackedOpsGate(
	ctx context.Context,
	msg *IncomingMessage,
	adapter Adapter,
	channel *IMChannel,
	sessionID string,
	customAgent *types.CustomAgent,
	packIDs []string,
	quoteContent string,
) (context.Context, bool, error) {
	if isOpsPassthroughCommand(msg.Content) {
		return ctx, false, nil
	}
	gate := types.EffectiveContextGate(packIDs, customAgent.Config.ContextGateOverride)
	boolPtr := func(v bool) *bool { return &v }
	hasSlot := func(name string) bool {
		if gate == nil {
			return false
		}
		for _, s := range gate.RequiredSlots {
			if strings.EqualFold(strings.TrimSpace(s), name) {
				return true
			}
		}
		return false
	}
	hasPack := func(id string) bool {
		for _, p := range packIDs {
			if p == id {
				return true
			}
		}
		return false
	}
	synthesizedPolicy := &types.OpsPolicy{
		RequireONESProject:     boolPtr(hasSlot("project")),
		RequireONESTicket:      boolPtr(hasSlot("ticket_no")),
		RequireNPCEndpoint:     boolPtr(hasSlot("npc_endpoint")),
		PersistWorkspace:       boolPtr(hasPack(types.CapabilityPackOpsReadonlySSH)),
		EnableReadonlySSH:      boolPtr(hasPack(types.CapabilityPackOpsReadonlySSH)),
		EnableKBConflictReport: boolPtr(hasPack(types.CapabilityPackKBConflictFeedback)),
	}
	if gate != nil {
		synthesizedPolicy.TicketSwitchMode = gate.SwitchMode
		synthesizedPolicy.MissingContextHint = gate.MissingSlotsTemplate
		synthesizedPolicy.TicketSwitchMessage = gate.SwitchNoticeTemplate
	}
	kbID, _ := opsinspect.SingleConflictTargetKBID(customAgent.Config)
	res, err := s.opsInspect.PrepareIMTurn(ctx, opsinspect.PrepareRequest{
		TenantID:        channel.TenantID,
		ChatID:          msg.ChatID,
		ChatType:        string(msg.ChatType),
		SessionID:       sessionID,
		UserID:          msg.UserID,
		SenderName:      msg.UserName,
		ChannelID:       channel.ID,
		AgentID:         customAgent.ID,
		KnowledgeBaseID: kbID,
		OpsMode:         opsinspect.OpsModeCustom,
		OpsPolicy:       synthesizedPolicy,
		Content:         msg.Content,
		QuoteContent:    quoteContent,
	})
	if err != nil {
		logger.Errorf(ctx, "[IM][OpsInspect] Pack-backed PrepareIMTurn failed: %v", err)
		return ctx, false, nil
	}
	if res == nil {
		return ctx, false, nil
	}
	if res.Handled {
		s.sendOpsPreparedReply(ctx, msg, adapter, res)
		return ctx, true, nil
	}
	if res.RedactedContent != "" {
		msg.Content = res.RedactedContent
	}
	if res.TurnCtx != nil {
		if gate != nil && len(gate.RenderSlots) > 0 {
			res.TurnCtx.ExtractorID = gate.ExtractorID
			res.TurnCtx.RenderSlots = append([]string(nil), gate.RenderSlots...)
		}
		ctx = opsinspect.WithTurnContext(ctx, res.TurnCtx)
	}
	return ctx, false, nil
}
