package handler

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
)

// OpsInspectHandler serves tenant-admin ops settings endpoints and member-facing
// <Project>/<Ticket> workspace browsing & Web session continuation endpoints.
type OpsInspectHandler struct {
	svc        *opsinspect.Service
	sessionSvc interfaces.SessionService
	msgSvc     interfaces.MessageService
	agentSvc   interfaces.CustomAgentService
}

func NewOpsInspectHandler(
	svc *opsinspect.Service,
	sessionSvc interfaces.SessionService,
	msgSvc interfaces.MessageService,
	agentSvc interfaces.CustomAgentService,
) *OpsInspectHandler {
	return &OpsInspectHandler{
		svc:        svc,
		sessionSvc: sessionSvc,
		msgSvc:     msgSvc,
		agentSvc:   agentSvc,
	}
}

func (h *OpsInspectHandler) tenantAndActor(c *gin.Context) (uint64, string, bool) {
	tenantID, ok := types.TenantIDFromContext(c.Request.Context())
	if !ok || tenantID == 0 {
		c.Error(apperrors.NewUnauthorizedError("missing tenant context"))
		return 0, "", false
	}
	actorID := c.GetString(types.UserIDContextKey.String())
	if actorID == "" {
		if raw, ok := c.Request.Context().Value(types.UserIDContextKey).(string); ok {
			actorID = raw
		}
	}
	return tenantID, actorID, true
}

// GetSettings returns the tenant's ops-inspection settings without exposing plaintext passwords.
func (h *OpsInspectHandler) GetSettings(c *gin.Context) {
	tenantID, _, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	summary, err := h.svc.GetSettingsSummary(c.Request.Context(), tenantID)
	if err != nil {
		c.Error(apperrors.NewInternalServerError("failed to load ops inspect settings").WithDetails(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": summary})
}

// UpdateSettings validates and updates the tenant's ops-inspection SSH defaults.
func (h *OpsInspectHandler) UpdateSettings(c *gin.Context) {
	tenantID, actorID, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	var req opsinspect.OpsSettingsUpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid request payload").WithDetails(err.Error()))
		return
	}
	summary, err := h.svc.SaveSettings(c.Request.Context(), tenantID, actorID, req)
	if err != nil {
		c.Error(apperrors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": summary})
}

// TestCommand evaluates a candidate SSH command against draft or saved tenant read-only whitelist rules.
func (h *OpsInspectHandler) TestCommand(c *gin.Context) {
	tenantID, _, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	var req opsinspect.OpsCommandTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid request payload").WithDetails(err.Error()))
		return
	}
	result, err := h.svc.TestReadOnlyCommand(c.Request.Context(), tenantID, req)
	if err != nil {
		c.Error(apperrors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

// ListContexts returns recent WeCom group ONES/NPC contexts bound in this tenant.
func (h *OpsInspectHandler) ListContexts(c *gin.Context) {
	tenantID, _, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	items, err := h.svc.ListContexts(c.Request.Context(), tenantID, limit)
	if err != nil {
		c.Error(apperrors.NewInternalServerError("failed to list ops incident contexts").WithDetails(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

// ResetContext unbinds the active ONES/NPC context for one WeCom group while preserving local files.
func (h *OpsInspectHandler) ResetContext(c *gin.Context) {
	tenantID, actorID, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	chatID := strings.TrimSpace(c.Param("chat_id"))
	if chatID == "" {
		c.Error(apperrors.NewBadRequestError("chat_id is required"))
		return
	}
	prev, err := h.svc.ResetContext(c.Request.Context(), tenantID, chatID, actorID)
	if err != nil {
		c.Error(apperrors.NewInternalServerError("failed to reset ops incident context").WithDetails(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": prev})
}

// GetPromptTemplates returns the editable default prompt templates, preset gate policies,
// and immutable code-level safety redlines for the Agent Editor UI.
func (h *OpsInspectHandler) GetPromptTemplates(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    opsinspect.GetPromptTemplates(),
	})
}

// ListWorkspaces lists persisted <Project>/<Ticket>/ directories for the current tenant.
func (h *OpsInspectHandler) ListWorkspaces(c *gin.Context) {
	tenantID, _, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	query := strings.TrimSpace(c.Query("q"))
	tree, err := h.svc.ListWorkspaces(c.Request.Context(), tenantID, query)
	if err != nil {
		c.Error(apperrors.NewInternalServerError("failed to list ops workspaces").WithDetails(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"data":           tree,
		"workspace_root": h.svc.WorkspaceRoot(),
	})
}

// GetWorkspaceDetail loads the persisted snapshot, messages, reports, audits, conflicts and review for one ticket.
func (h *OpsInspectHandler) GetWorkspaceDetail(c *gin.Context) {
	tenantID, _, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	project := strings.TrimSpace(c.Param("project"))
	ticket := strings.TrimSpace(c.Param("ticket"))
	detail, err := h.svc.GetWorkspaceDetail(c.Request.Context(), tenantID, project, ticket)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.Error(apperrors.NewNotFoundError("ticket workspace not found"))
			return
		}
		c.Error(apperrors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": detail})
}

// GetWorkspaceReport reads one saved Markdown report inside reports/.
func (h *OpsInspectHandler) GetWorkspaceReport(c *gin.Context) {
	tenantID, _, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	project := strings.TrimSpace(c.Param("project"))
	ticket := strings.TrimSpace(c.Param("ticket"))
	fileName := strings.TrimSpace(c.Param("file"))
	content, err := h.svc.GetWorkspaceReport(c.Request.Context(), tenantID, project, ticket, fileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.Error(apperrors.NewNotFoundError("report not found"))
			return
		}
		c.Error(apperrors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"name": fileName, "content": content}})
}

// AppendWorkspaceReview appends a review note to review.md from Web UI.
func (h *OpsInspectHandler) AppendWorkspaceReview(c *gin.Context) {
	tenantID, actorID, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	project := strings.TrimSpace(c.Param("project"))
	ticket := strings.TrimSpace(c.Param("ticket"))
	var body struct {
		Note string `json:"note"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.Error(apperrors.NewBadRequestError("invalid request payload"))
		return
	}
	sender := actorID
	if raw, ok := c.Get(types.UserContextKey.String()); ok {
		if user, ok := raw.(*types.User); ok && user != nil && strings.TrimSpace(user.Username) != "" {
			sender = user.Username
		}
	}
	review, err := h.svc.AppendWorkspaceReview(c.Request.Context(), tenantID, project, ticket, sender, body.Note)
	if err != nil {
		c.Error(apperrors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"review": review}})
}

// ContinueWorkspaceSession opens or creates a Web chat session seeded with this ticket's history
// so the user can continue troubleshooting directly in WeKnora's Web chat page.
func (h *OpsInspectHandler) ContinueWorkspaceSession(c *gin.Context) {
	tenantID, actorID, ok := h.tenantAndActor(c)
	if !ok {
		return
	}
	project := strings.TrimSpace(c.Param("project"))
	ticket := strings.TrimSpace(c.Param("ticket"))
	var body struct {
		AgentID string `json:"agent_id"`
	}
	_ = c.ShouldBindJSON(&body)

	ownerID := types.SessionOwnerIDFromContext(c.Request.Context())
	if ownerID == "" {
		ownerID = actorID
	}
	res, err := h.svc.ContinueInWebSession(
		c.Request.Context(),
		tenantID,
		ownerID,
		project,
		ticket,
		body.AgentID,
		h.sessionSvc,
		h.msgSvc,
		h.agentSvc,
	)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.Error(apperrors.NewNotFoundError("ticket workspace not found"))
			return
		}
		c.Error(apperrors.NewBadRequestError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}
