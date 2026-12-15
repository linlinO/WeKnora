package repository

import (
	"context"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestWecomSyncRejectsOverlapAndRecoversInterruptedRun(t *testing.T) {
	db := setupDataSourceRepoTestDB(t)
	ctx := context.Background()
	ds := &types.DataSource{ID: "wecom", Type: types.ConnectorTypeWecomDriveIM, Status: types.DataSourceStatusError, SyncSchedule: "CRON_TZ=Asia/Shanghai 0 0 1 * * *"}
	require.NoError(t, NewDataSourceRepository(db).Create(ctx, ds))
	repo := NewSyncLogRepository(db)
	first := &types.SyncLog{ID: "manual", DataSourceID: ds.ID, Status: types.SyncLogStatusRunning, StartedAt: time.Now().UTC()}
	require.NoError(t, repo.Create(ctx, first))
	require.ErrorContains(t, repo.Create(ctx, &types.SyncLog{ID: "scheduled", DataSourceID: ds.ID, Status: types.SyncLogStatusRunning}), "已有同步任务")
	require.NoError(t, db.Model(first).UpdateColumn("started_at", time.Now().UTC().Add(-3*time.Hour)).Error)
	require.NoError(t, repo.Create(ctx, &types.SyncLog{ID: "recovery", DataSourceID: ds.ID, Status: types.SyncLogStatusRunning}))
	prior, err := repo.FindByID(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, types.SyncLogStatusFailed, prior.Status)
	require.Contains(t, prior.ErrorMessage, "中断")
	scheduled, err := NewDataSourceRepository(db).FindActive(ctx)
	require.NoError(t, err)
	require.Len(t, scheduled, 1)
}
