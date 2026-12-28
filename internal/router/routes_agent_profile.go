package router

import (
	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/handler"
)

// RegisterAgentProfileRoutes registers Phase 3 versioned ModelProfile, RetrievalProfile,
// and CapabilityPack endpoints.
//
// Per D1:
//   - Reads (listing/getting profiles, revision history, capability packs) are Viewer+
//     and granted to read_agents / manage_agents / chat / full-access API keys.
//   - Writes (creating/updating/deleting profiles) are tenant Admin+ and require
//     manage_agents / full-access API keys.
func RegisterAgentProfileRoutes(r *gin.RouterGroup, h *handler.AgentProfileHandler, g *rbacGuards) {
	if h == nil {
		return
	}

	readPolicy := apiKeyReadAgents(apiKeyManageAgents(apiKeyChat(apiKeyFullAccess())))
	writePolicy := apiKeyManageAgents(apiKeyFullAccess())

	modelProfiles := g.apiKeyGroup(r.Group("/model-profiles"), writePolicy)
	modelProfilesRead := modelProfiles.With(readPolicy)
	{
		modelProfilesRead.GET("", g.Viewer(), h.ListModelProfiles)
		modelProfiles.POST("", g.Admin(), h.CreateModelProfile)
		modelProfilesRead.GET("/:id", g.Viewer(), h.GetModelProfile)
		modelProfiles.PUT("/:id", g.Admin(), h.UpdateModelProfile)
		modelProfiles.DELETE("/:id", g.Admin(), h.DeleteModelProfile)
		modelProfilesRead.GET("/:id/revisions", g.Viewer(), h.ListModelProfileRevisions)
	}

	retrievalProfiles := g.apiKeyGroup(r.Group("/retrieval-profiles"), writePolicy)
	retrievalProfilesRead := retrievalProfiles.With(readPolicy)
	{
		retrievalProfilesRead.GET("", g.Viewer(), h.ListRetrievalProfiles)
		retrievalProfiles.POST("", g.Admin(), h.CreateRetrievalProfile)
		retrievalProfilesRead.GET("/:id", g.Viewer(), h.GetRetrievalProfile)
		retrievalProfiles.PUT("/:id", g.Admin(), h.UpdateRetrievalProfile)
		retrievalProfiles.DELETE("/:id", g.Admin(), h.DeleteRetrievalProfile)
		retrievalProfilesRead.GET("/:id/revisions", g.Viewer(), h.ListRetrievalProfileRevisions)
	}

	packs := g.apiKeyGroup(r.Group("/capability-packs"), readPolicy)
	{
		packs.GET("", g.Viewer(), h.ListCapabilityPacks)
	}
}
