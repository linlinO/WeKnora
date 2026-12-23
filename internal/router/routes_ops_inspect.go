package router

import (
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/gin-gonic/gin"
)

// RegisterOpsInspectRoutes registers:
// 1. JWT tenant-admin endpoints for SSH default credentials & group context resets.
// 2. Workspace member endpoints for browsing persisted <Project>/<Ticket> histories
//    and continuing conversations in WeKnora Web chat sessions.
func RegisterOpsInspectRoutes(r *gin.RouterGroup, h *handler.OpsInspectHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	adminGroup := r.Group("/admin/ops-inspect", g.Admin())
	{
		adminGroup.GET("/settings", h.GetSettings)
		adminGroup.PUT("/settings", h.UpdateSettings)
		adminGroup.POST("/test-command", h.TestCommand)
		adminGroup.GET("/contexts", h.ListContexts)
		adminGroup.POST("/contexts/:chat_id/reset", h.ResetContext)
	}

	wsGroup := r.Group("/ops-inspect", g.Viewer())
	{
		wsGroup.GET("/prompt-templates", h.GetPromptTemplates)
		wsGroup.GET("/workspaces", h.ListWorkspaces)
		wsGroup.GET("/workspaces/:project/:ticket", h.GetWorkspaceDetail)
		wsGroup.GET("/workspaces/:project/:ticket/reports/:file", h.GetWorkspaceReport)
		wsGroup.POST("/workspaces/:project/:ticket/review", h.AppendWorkspaceReview)
		wsGroup.POST("/workspaces/:project/:ticket/continue-session", h.ContinueWorkspaceSession)
	}
}
