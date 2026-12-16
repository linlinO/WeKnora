package handler

import (
	"net/http"
	"strconv"
	"strings"

	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

// OpsInspectHandler serves tenant-admin endpoints for ops-inspection SSH defaults
// and bound WeCom group ONES/NPC incident contexts.
type OpsInspectHandler struct {
	svc *opsinspect.Service
}

func NewOpsInspectHandler(svc *opsinspect.Service) *OpsInspectHandler {
	return &OpsInspectHandler{svc: svc}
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
