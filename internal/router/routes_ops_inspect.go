package router

import (
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/gin-gonic/gin"
)

// RegisterOpsInspectRoutes registers JWT tenant-admin endpoints for ops-inspection
// SSH default credentials and bound group ONES/NPC contexts.
func RegisterOpsInspectRoutes(r *gin.RouterGroup, h *handler.OpsInspectHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	adminGroup := r.Group("/admin/ops-inspect", g.Admin())
	{
		adminGroup.GET("/settings", h.GetSettings)
		adminGroup.PUT("/settings", h.UpdateSettings)
		adminGroup.GET("/contexts", h.ListContexts)
		adminGroup.POST("/contexts/:chat_id/reset", h.ResetContext)
	}
}
