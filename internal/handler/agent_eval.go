package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// AgentEvalHandler exposes Admin / Eval-Key HTTP endpoints for Agent-level evaluations.
type AgentEvalHandler struct {
	service interfaces.AgentEvalService
}

// NewAgentEvalHandler constructs an AgentEvalHandler.
func NewAgentEvalHandler(service interfaces.AgentEvalService) *AgentEvalHandler {
	return &AgentEvalHandler{service: service}
}

// CreateRun starts an Agent evaluation run (async by default, or sync when sync=true).
// POST /api/v1/agent-evaluations
func (h *AgentEvalHandler) CreateRun(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent evaluation service is not initialized"))
		return
	}

	var req types.AgentEvalRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError("Invalid request parameters").WithDetails(err.Error()))
		return
	}

	if req.Sync {
		detail, err := h.service.RunSync(ctx, &req)
		if err != nil {
			logger.Errorf(ctx, "Sync agent evaluation failed: %v", err)
			c.Error(classifyAgentEvalError(err))
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data":    detail,
		})
		return
	}

	run, err := h.service.StartRun(ctx, &req)
	if err != nil {
		logger.Errorf(ctx, "Start agent evaluation failed: %v", err)
		c.Error(classifyAgentEvalError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    run,
	})
}

// ListRuns lists Agent evaluation runs for the current tenant.
// GET /api/v1/agent-evaluations?agent_id=&config_sha256=&limit=&offset=
func (h *AgentEvalHandler) ListRuns(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent evaluation service is not initialized"))
		return
	}

	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	filter := types.AgentEvalListFilter{
		AgentID:      strings.TrimSpace(c.Query("agent_id")),
		ConfigSHA256: strings.TrimSpace(c.Query("config_sha256")),
		Limit:        limit,
		Offset:       offset,
	}

	runs, total, err := h.service.ListRuns(ctx, filter)
	if err != nil {
		logger.Errorf(ctx, "List agent evaluations failed: %v", err)
		c.Error(classifyAgentEvalError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    runs,
		"total":   total,
	})
}

// GetRunDetail returns one Agent evaluation run with its snapshot and per-case trial results.
// GET /api/v1/agent-evaluations/:id
func (h *AgentEvalHandler) GetRunDetail(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent evaluation service is not initialized"))
		return
	}

	runID := strings.TrimSpace(c.Param("id"))
	if runID == "" {
		c.Error(errors.NewBadRequestError("run id is required"))
		return
	}

	detail, err := h.service.GetRunDetail(ctx, runID)
	if err != nil {
		logger.Errorf(ctx, "Get agent evaluation %s failed: %v", runID, err)
		c.Error(classifyAgentEvalError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    detail,
	})
}

// CompareRuns returns a Pareto comparison table and effective config diff across runs.
// GET /api/v1/agent-evaluations/compare?run_ids=a,b
func (h *AgentEvalHandler) CompareRuns(c *gin.Context) {
	ctx := c.Request.Context()
	if h == nil || h.service == nil {
		c.Error(errors.NewInternalServerError("agent evaluation service is not initialized"))
		return
	}

	var runIDs []string
	for _, raw := range c.QueryArray("run_ids") {
		for _, part := range strings.Split(raw, ",") {
			if id := strings.TrimSpace(part); id != "" {
				runIDs = append(runIDs, id)
			}
		}
	}
	if len(runIDs) < 2 {
		c.Error(errors.NewBadRequestError("run_ids query parameter must include at least 2 run IDs (e.g. ?run_ids=a,b)"))
		return
	}

	resp, err := h.service.CompareRuns(ctx, runIDs)
	if err != nil {
		logger.Errorf(ctx, "Compare agent evaluations failed: %v", err)
		c.Error(classifyAgentEvalError(err))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    resp,
	})
}

func classifyAgentEvalError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "unauthorized"):
		return errors.NewUnauthorizedError(msg)
	case strings.Contains(lower, "not found"):
		return errors.NewNotFoundError(msg)
	case strings.Contains(lower, "required"),
		strings.Contains(lower, "invalid"),
		strings.Contains(lower, "at least 2"):
		return errors.NewBadRequestError(msg)
	default:
		return errors.NewInternalServerError(msg)
	}
}
