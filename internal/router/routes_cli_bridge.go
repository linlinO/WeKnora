package router

import (
	"github.com/Tencent/WeKnora/internal/handler"
	"github.com/gin-gonic/gin"
)

// RegisterCLIBridgeRoutes mounts admin-only CLI sidecar management & online login APIs.
func RegisterCLIBridgeRoutes(r *gin.RouterGroup, h *handler.CLIBridgeHandler, g *rbacGuards) {
	if h == nil {
		return
	}
	cliGroup := r.Group("/cli-bridge")
	{
		cliGroup.GET("/status", g.AdminOrSystemAdmin(), h.GetStatus)
		cliGroup.GET("/models", g.AdminOrSystemAdmin(), h.ListModels)
		cliGroup.POST("/test", g.AdminOrSystemAdmin(), h.TestConnection)

		// Account login/logout and runtime online-login toggle are available to workspace Admin/Owner and SystemAdmin.
		cliGroup.PUT("/settings", g.AdminOrSystemAdmin(), h.UpdateSettings)
		cliGroup.POST("/auth/start", g.AdminOrSystemAdmin(), h.StartLogin)
		cliGroup.POST("/auth/submit-code", g.AdminOrSystemAdmin(), h.SubmitCode)
		cliGroup.POST("/auth/cancel", g.AdminOrSystemAdmin(), h.CancelLogin)
		cliGroup.POST("/auth/logout", g.AdminOrSystemAdmin(), h.Logout)
	}
}
