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
	for _, prefix := range []string{"/help", "/stop", "/clear", "/info"} {
		if trimmed == prefix || strings.HasPrefix(trimmed, prefix+" ") {
			return true
		}
	}
	return false
}

// isOpsBlockedKBWriteCommand blocks group-side direct KB modification commands such as /correct or /archive.
func isOpsBlockedKBWriteCommand(content string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(opsinspect.StripAtMentions(content)))
	for _, prefix := range []string{"/correct", "/archive", "/save"} {
		if trimmed == prefix || strings.HasPrefix(trimmed, prefix+" ") {
			return true
		}
	}
	return false
}

// handleOpsInspectGate runs before WeKnora IM command/QA dispatch for agents with ops_mode configured.
// Returns (nextCtx, handled, err). When handled is true, the caller must stop processing immediately.
func (s *Service) handleOpsInspectGate(
	ctx context.Context,
	msg *IncomingMessage,
	adapter Adapter,
	channel *IMChannel,
	sessionID string,
	customAgent *types.CustomAgent,
) (context.Context, bool, error) {
	if s == nil || s.opsInspect == nil || !isOpsAgent(customAgent) {
		return ctx, false, nil
	}

	policy := resolveOpsPolicy(customAgent)
	if !policy.Enabled {
		return ctx, false, nil
	}

	// Block WeCom DM early before any command or session mutation when policy requires it.
	if policy.BlockIMDM && (msg.ChatType != ChatTypeGroup || strings.TrimSpace(msg.ChatID) == "") {
		res, err := s.opsInspect.PrepareIMTurn(ctx, opsinspect.PrepareRequest{
			TenantID:  channel.TenantID,
			ChatID:    msg.ChatID,
			ChatType:  string(msg.ChatType),
			OpsMode:   customAgent.Config.OpsMode,
			OpsPolicy: customAgent.Config.OpsPolicy,
			Content:   msg.Content,
		})
		if err != nil {
			return ctx, true, err
		}
		if res != nil && res.Handled {
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{Content: res.Reply, IsFinal: true})
			return ctx, true, nil
		}
	}

	// Disallow direct KB writes from ops WeCom groups when configured by policy.
	if policy.BlockDirectKBWrite && isOpsBlockedKBWriteCommand(msg.Content) {
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{
			Content: "⚠️ 运维群机器人不支持在群内直接保存或写入知识库。\n如需修订知识库，请由远程排查机器人自动上报冲突或由管理员在后台「回答反馈 / 知识演进」工作台审核入库。",
			IsFinal: true,
		})
		return ctx, true, nil
	}

	// Allow safe WeKnora utility commands (/help, /stop, /clear, /info) to pass through.
	if isOpsPassthroughCommand(msg.Content) {
		return ctx, false, nil
	}

	quoteContent := ""
	if msg.Quote != nil {
		quoteContent = msg.Quote.Content
	}
	kbID := channel.KnowledgeBaseID
	if kbID == "" && len(customAgent.Config.KnowledgeBases) > 0 {
		kbID = customAgent.Config.KnowledgeBases[0]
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
		if err := adapter.SendReply(ctx, msg, &ReplyMessage{Content: res.Reply, IsFinal: true}); err != nil {
			logger.Warnf(ctx, "[IM][OpsInspect] Failed to send reply: %v", err)
		}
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
