package service

import (
	"context"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/types"
)

func TestEvaluationService_PersistenceAcrossRestart(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&types.EvaluationTaskRecord{}); err != nil {
		t.Fatalf("automigrate evaluation_tasks: %v", err)
	}

	svc1 := NewEvaluationService(nil, nil, nil, nil, nil, nil, db).(*EvaluationService)

	taskID := "eval-persist-001"
	detail := &types.EvaluationDetail{
		Task: &types.EvaluationTask{
			ID:           taskID,
			TenantID:     99,
			DatasetID:    "ds-rag-1",
			StartTime:    time.Now().UTC().Truncate(time.Second),
			Status:       types.EvaluationStatueSuccess,
			Total:        10,
			Finished:     10,
			ConfigSHA256: "abc123sha",
		},
		Params: &types.ChatManage{
			PipelineRequest: types.PipelineRequest{
				ChatModelID:   "chat-1",
				RerankModelID: "rerank-1",
				EmbeddingTopK: 10,
			},
		},
		Metric: &types.MetricResult{
			RetrievalMetrics: types.RetrievalMetrics{
				Precision: 0.85,
				Recall:    0.90,
				MRR:       0.88,
			},
			GenerationMetrics: types.GenerationMetrics{
				ROUGEL: 0.77,
			},
		},
	}

	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(99))
	svc1.evaluationMemoryStorage.register(detail)
	svc1.persistTaskByID(ctx, taskID)

	// Simulate full service restart: brand-new EvaluationService with empty in-memory map sharing only DB.
	svc2 := NewEvaluationService(nil, nil, nil, nil, nil, nil, db)

	loaded, err := svc2.EvaluationResult(ctx, taskID)
	if err != nil {
		t.Fatalf("EvaluationResult after restart failed: %v", err)
	}
	if loaded.Task == nil || loaded.Task.ID != taskID || loaded.Task.Status != types.EvaluationStatueSuccess {
		t.Fatalf("unexpected task after restart: %+v", loaded.Task)
	}
	if loaded.Task.Total != 10 || loaded.Task.Finished != 10 || loaded.Task.ConfigSHA256 != "abc123sha" {
		t.Fatalf("unexpected task fields after restart: %+v", loaded.Task)
	}
	if loaded.Metric == nil || loaded.Metric.RetrievalMetrics.Recall != 0.90 || loaded.Metric.GenerationMetrics.ROUGEL != 0.77 {
		t.Fatalf("unexpected metrics after restart: %+v", loaded.Metric)
	}

	// Verify tenant isolation is preserved on DB fallback
	otherTenantCtx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(100))
	if _, err := svc2.EvaluationResult(otherTenantCtx, taskID); err == nil {
		t.Fatalf("expected tenant mismatch error for different tenant")
	}
}
