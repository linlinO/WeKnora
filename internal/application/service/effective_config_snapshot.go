package service

import (
	"context"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/tracing/langfuse"
	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type effectiveConfigSnapshotPersister interface {
	PersistEffectiveConfigSnapshot(ctx context.Context, tenantID uint64, snap *types.EffectiveConfigSnapshot) error
}

// PersistEffectiveConfigSnapshot stores snap deduplicated by config_sha256.
// Identical resolved configurations only store one row in effective_config_snapshots.
func PersistEffectiveConfigSnapshot(ctx context.Context, db *gorm.DB, tenantID uint64, snap *types.EffectiveConfigSnapshot) error {
	if db == nil || snap == nil || snap.ConfigSHA256 == "" {
		return nil
	}
	raw, err := snap.CanonicalJSON()
	if err != nil {
		return err
	}
	row := types.EffectiveConfigSnapshotRecord{
		ConfigSHA256: snap.ConfigSHA256,
		PromptSHA256: snap.PromptSHA256,
		AgentID:      snap.AgentID,
		TenantID:     tenantID,
		SnapshotJSON: raw,
		CreatedAt:    time.Now().UTC(),
	}
	return db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "config_sha256"}},
			DoNothing: true,
		}).
		Create(&row).Error
}

func (s *agentService) PersistEffectiveConfigSnapshot(ctx context.Context, tenantID uint64, snap *types.EffectiveConfigSnapshot) error {
	if s == nil {
		return nil
	}
	return PersistEffectiveConfigSnapshot(ctx, s.db, tenantID, snap)
}

// recordEffectiveConfigSnapshot attaches the turn's EffectiveConfigSnapshot to ctx,
// stamps TurnContext (for incident.json & ReportKBConflict), writes hashes/refs to
// Langfuse trace metadata, and persists the full deduplicated snapshot (best-effort).
func (s *sessionService) recordEffectiveConfigSnapshot(
	ctx context.Context,
	tenantID uint64,
	snap *types.EffectiveConfigSnapshot,
) context.Context {
	if snap == nil {
		return ctx
	}
	ctx = types.WithEffectiveConfigSnapshot(ctx, snap)
	if tc := opsinspect.TurnContextFromContext(ctx); tc != nil {
		tc.ConfigSHA256 = snap.ConfigSHA256
		tc.PromptSHA256 = snap.PromptSHA256
		refsCopy := snap.Refs
		tc.ConfigRefs = &refsCopy
	}
	if tr, ok := langfuse.TraceFromContext(ctx); ok && tr != nil {
		tr.MergeMetadata(snap.MetadataMap())
	}
	if s != nil && s.agentService != nil {
		if persister, ok := s.agentService.(effectiveConfigSnapshotPersister); ok {
			if err := persister.PersistEffectiveConfigSnapshot(ctx, tenantID, snap); err != nil {
				logger.Warnf(ctx, "Persist effective_config_snapshot %s failed: %v", snap.ConfigSHA256, err)
			}
		}
	}
	return ctx
}
