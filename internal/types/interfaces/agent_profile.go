package interfaces

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// AgentProfileService manages versioned ModelProfiles, RetrievalProfiles (append-only revisions),
// and Dual-Read resolution for CustomAgents (Phase 3).
type AgentProfileService interface {
	// ModelProfile operations
	CreateModelProfile(ctx context.Context, req *types.ModelProfilePayload) (*types.ModelProfileDetail, error)
	ListModelProfiles(ctx context.Context) ([]*types.ModelProfileDetail, error)
	GetModelProfile(ctx context.Context, id string) (*types.ModelProfileDetail, error)
	UpdateModelProfile(ctx context.Context, id string, req *types.ModelProfilePayload) (*types.ModelProfileDetail, error)
	DeleteModelProfile(ctx context.Context, id string) error
	ListModelProfileRevisions(ctx context.Context, id string) ([]*types.ModelProfileRevision, error)
	GetModelProfileCurrentRevision(ctx context.Context, tenantID uint64, id string) (*types.ModelProfileRevision, error)

	// RetrievalProfile operations
	CreateRetrievalProfile(ctx context.Context, req *types.RetrievalProfilePayload) (*types.RetrievalProfileDetail, error)
	ListRetrievalProfiles(ctx context.Context) ([]*types.RetrievalProfileDetail, error)
	GetRetrievalProfile(ctx context.Context, id string) (*types.RetrievalProfileDetail, error)
	UpdateRetrievalProfile(ctx context.Context, id string, req *types.RetrievalProfilePayload) (*types.RetrievalProfileDetail, error)
	DeleteRetrievalProfile(ctx context.Context, id string) error
	ListRetrievalProfileRevisions(ctx context.Context, id string) ([]*types.RetrievalProfileRevision, error)
	GetRetrievalProfileCurrentRevision(ctx context.Context, tenantID uint64, id string) (*types.RetrievalProfileRevision, error)

	// Dual-Read resolution: returns a cloned agent with bound profiles + pointer overrides applied,
	// alongside the loaded immutable revisions for snapshot refs. If no profile is bound, returns
	// the original agent untouched with nil revisions.
	ResolveAgentWithProfiles(
		ctx context.Context,
		tenantID uint64,
		agent *types.CustomAgent,
	) (*types.CustomAgent, *types.ModelProfileRevision, *types.RetrievalProfileRevision, error)
}
