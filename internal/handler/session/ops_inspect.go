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
	if _, _, ok := opsinspect.ParseSessionWorkspaceMarker(reqCtx.session.Description); !ok {
		return ctx
	}
	agentID := ""
	agentOpsMode := ""
	var agentOpsPolicy *types.OpsPolicy
	if reqCtx.customAgent != nil {
		agentID = reqCtx.customAgent.ID
		agentOpsMode = reqCtx.customAgent.Config.OpsMode
		agentOpsPolicy = reqCtx.customAgent.Config.OpsPolicy
	}
	kbID := ""
	if len(reqCtx.knowledgeBaseIDs) > 0 {
		kbID = reqCtx.knowledgeBaseIDs[0]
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
	})
	if err != nil {
		logger.Warnf(ctx, "[OpsInspect] PrepareWebTurn failed for session %s: %v", reqCtx.session.ID, err)
		return ctx
	}
	if tc == nil {
		return ctx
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
