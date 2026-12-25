package session

import (
	"context"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

// SetOpsInspectService injects the ops-inspection service so Web sessions created from
// <project>/<ticket> workspaces inherit ONES/NPC context and persist replies back to disk.
func (h *Handler) SetOpsInspectService(svc *opsinspect.Service) {
	if h == nil {
		return
	}
	h.opsInspectService = svc
}

func (h *Handler) attachOpsWorkspaceTurn(ctx context.Context, reqCtx *qaRequestContext, mode qaMode) context.Context {
	if h == nil || h.opsInspectService == nil || reqCtx == nil || reqCtx.session == nil {
		return ctx
	}
	_, _, isWorkspace := opsinspect.ParseSessionWorkspaceMarker(reqCtx.session.Description)
	agentID := ""
	agentOpsMode := ""
	var agentOpsPolicy *types.OpsPolicy
	if reqCtx.customAgent != nil {
		agentID = reqCtx.customAgent.ID
		agentOpsMode = reqCtx.customAgent.Config.OpsMode
		agentOpsPolicy = reqCtx.customAgent.Config.OpsPolicy
	}
	if !isWorkspace && !opsinspect.ResolvePolicy(agentOpsMode, agentOpsPolicy).Enabled {
		return ctx
	}
	kbID := ""
	if reqCtx.customAgent != nil {
		kbID, _ = opsinspect.SingleConflictTargetKBID(reqCtx.customAgent.Config)
	}
	var historyMessages []string
	if h.messageService != nil && reqCtx.session.ID != "" {
		if recent, err := h.messageService.GetRecentUserMessages(ctx, reqCtx.session.ID, 20); err == nil {
			for _, m := range recent {
				if m == nil || (reqCtx.userMessageID != "" && m.ID == reqCtx.userMessageID) {
					continue
				}
				if m.Content != "" {
					historyMessages = append(historyMessages, m.Content)
				}
			}
		}
	}
	tc, err := h.opsInspectService.PrepareWebTurn(ctx, opsinspect.WebTurnRequest{
		TenantID:        reqCtx.session.TenantID,
		SessionID:       reqCtx.session.ID,
		SessionDesc:     reqCtx.session.Description,
		UserID:          reqCtx.session.UserID,
		AgentID:         agentID,
		AgentOpsMode:    agentOpsMode,
		AgentOpsPolicy:  agentOpsPolicy,
		IsAgentMode:     mode == qaModeAgent,
		KnowledgeBaseID: kbID,
		Query:           reqCtx.query,
		HistoryMessages: historyMessages,
	})
	if err != nil {
		logger.Warnf(ctx, "[OpsInspect] PrepareWebTurn failed for session %s: %v", reqCtx.session.ID, err)
		return ctx
	}
	if tc == nil {
		return ctx
	}
	if redacted := opsinspect.RedactInlineCredentials(reqCtx.query); redacted != "" {
		reqCtx.query = redacted
	}
	return opsinspect.WithTurnContext(ctx, tc)
}

func (h *Handler) recordOpsWorkspaceReply(ctx context.Context, reply string) {
	if h == nil || h.opsInspectService == nil {
		return
	}
	tc := opsinspect.TurnContextFromContext(ctx)
	if tc == nil {
		return
	}
	if err := h.opsInspectService.RecordAssistantTurn(context.WithoutCancel(ctx), tc, reply); err != nil {
		logger.Warnf(ctx, "[OpsInspect] RecordAssistantTurn failed for web session %s: %v", tc.SessionID, err)
	}
}
