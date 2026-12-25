package handler

import (
	stderrors "errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// AgentProfileHandler exposes CRUD endpoints for versioned ModelProfile / RetrievalProfile
// assets (D1: tenant Admin+ writes, Viewer+ reads) and read-only CapabilityPack metadata.
type AgentProfileHandler struct {
	service interfaces.AgentProfileService
}

// NewAgentProfileHandler constructs an AgentProfileHandler.
func NewAgentProfileHandler(svc interfaces.AgentProfileService) *AgentProfileHandler {
	return &AgentProfileHandler{service: svc}
}

func classifyProfileError(err error) error {
	if err == nil {
		return nil
	}
	if stderrors.Is(err, service.ErrModelProfileNotFound) || stderrors.Is(err, service.ErrRetrievalProfileNotFound) {
		return errors.NewNotFoundError(err.Error())
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "unauthorized"):
		return errors.NewUnauthorizedError(err.Error())
	case strings.Contains(lower, "not found"):
		return errors.NewNotFoundError(err.Error())
	case strings.Contains(lower, "required"),
		strings.Contains(lower, "invalid"),
		strings.Contains(lower, "must be"):
		return errors.NewBadRequestError(err.Error())
	default:
		return errors.NewInternalServerError(err.Error())
	}
}

// ---------- ModelProfiles ----------

func (h *AgentProfileHandler) ListModelProfiles(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	items, err := h.service.ListModelProfiles(ctx)
	if err != nil {
		logger.Errorf(ctx, "List model profiles failed: %v", err)
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (h *AgentProfileHandler) CreateModelProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	var req types.ModelProfilePayload
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("Invalid request parameters").WithDetails(err.Error()))
		return
	}
	created, err := h.service.CreateModelProfile(ctx, &req)
	if err != nil {
		logger.Errorf(ctx, "Create model profile failed: %v", err)
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": created})
}

func (h *AgentProfileHandler) GetModelProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	item, err := h.service.GetModelProfile(ctx, c.Param("id"))
	if err != nil {
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": item})
}

func (h *AgentProfileHandler) UpdateModelProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	var req types.ModelProfilePayload
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("Invalid request parameters").WithDetails(err.Error()))
		return
	}
	updated, err := h.service.UpdateModelProfile(ctx, c.Param("id"), &req)
	if err != nil {
		logger.Errorf(ctx, "Update model profile failed: %v", err)
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": updated})
}

func (h *AgentProfileHandler) DeleteModelProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	if err := h.service.DeleteModelProfile(ctx, c.Param("id")); err != nil {
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *AgentProfileHandler) ListModelProfileRevisions(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	revs, err := h.service.ListModelProfileRevisions(ctx, c.Param("id"))
	if err != nil {
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": revs})
}

// ---------- RetrievalProfiles ----------

func (h *AgentProfileHandler) ListRetrievalProfiles(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	items, err := h.service.ListRetrievalProfiles(ctx)
	if err != nil {
		logger.Errorf(ctx, "List retrieval profiles failed: %v", err)
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

func (h *AgentProfileHandler) CreateRetrievalProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	var req types.RetrievalProfilePayload
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("Invalid request parameters").WithDetails(err.Error()))
		return
	}
	created, err := h.service.CreateRetrievalProfile(ctx, &req)
	if err != nil {
		logger.Errorf(ctx, "Create retrieval profile failed: %v", err)
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": created})
}

func (h *AgentProfileHandler) GetRetrievalProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	item, err := h.service.GetRetrievalProfile(ctx, c.Param("id"))
	if err != nil {
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": item})
}

func (h *AgentProfileHandler) UpdateRetrievalProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	var req types.RetrievalProfilePayload
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("Invalid request parameters").WithDetails(err.Error()))
		return
	}
	updated, err := h.service.UpdateRetrievalProfile(ctx, c.Param("id"), &req)
	if err != nil {
		logger.Errorf(ctx, "Update retrieval profile failed: %v", err)
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": updated})
}

func (h *AgentProfileHandler) DeleteRetrievalProfile(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	if err := h.service.DeleteRetrievalProfile(ctx, c.Param("id")); err != nil {
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *AgentProfileHandler) ListRetrievalProfileRevisions(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent profile service is not initialized"))
		return
	}
	revs, err := h.service.ListRetrievalProfileRevisions(ctx, c.Param("id"))
	if err != nil {
		c.Error(classifyProfileError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": revs})
}

// ---------- CapabilityPacks ----------

// ListCapabilityPacks returns metadata for all registered reusable CapabilityPacks.
// GET /api/v1/capability-packs
func (h *AgentProfileHandler) ListCapabilityPacks(c *gin.Context) {
	packs := types.ListCapabilityPacks()
	c.JSON(http.StatusOK, gin.H{"success": true, "data": packs})
}
