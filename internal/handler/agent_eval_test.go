package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
)

type stubAgentEvalService struct {
	startRunFn   func(ctx context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRun, error)
	runSyncFn    func(ctx context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRunDetail, error)
	listRunsFn   func(ctx context.Context, filter types.AgentEvalListFilter) ([]*types.AgentEvalRun, int64, error)
	getDetailFn  func(ctx context.Context, runID string) (*types.AgentEvalRunDetail, error)
	compareRunFn func(ctx context.Context, runIDs []string) (*types.AgentEvalCompareResponse, error)
}

func (s *stubAgentEvalService) StartRun(ctx context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRun, error) {
	return s.startRunFn(ctx, req)
}

func (s *stubAgentEvalService) RunSync(ctx context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRunDetail, error) {
	return s.runSyncFn(ctx, req)
}

func (s *stubAgentEvalService) ListRuns(ctx context.Context, filter types.AgentEvalListFilter) ([]*types.AgentEvalRun, int64, error) {
	return s.listRunsFn(ctx, filter)
}

func (s *stubAgentEvalService) GetRunDetail(ctx context.Context, runID string) (*types.AgentEvalRunDetail, error) {
	return s.getDetailFn(ctx, runID)
}

func (s *stubAgentEvalService) CompareRuns(ctx context.Context, runIDs []string) (*types.AgentEvalCompareResponse, error) {
	return s.compareRunFn(ctx, runIDs)
}

func TestAgentEvalHandler_Endpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	stub := &stubAgentEvalService{
		startRunFn: func(_ context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRun, error) {
			return &types.AgentEvalRun{
				ID:           "eval-async-1",
				AgentID:      req.AgentID,
				ConfigSHA256: "sha-async",
				Status:       types.AgentEvalStatusPending,
			}, nil
		},
		runSyncFn: func(_ context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRunDetail, error) {
			return &types.AgentEvalRunDetail{
				Run: &types.AgentEvalRun{
					ID:           "eval-sync-1",
					AgentID:      req.AgentID,
					ConfigSHA256: "sha-sync",
					Status:       types.AgentEvalStatusSuccess,
				},
			}, nil
		},
		listRunsFn: func(_ context.Context, filter types.AgentEvalListFilter) ([]*types.AgentEvalRun, int64, error) {
			return []*types.AgentEvalRun{{ID: "eval-1", AgentID: filter.AgentID, ConfigSHA256: filter.ConfigSHA256}}, 1, nil
		},
		getDetailFn: func(_ context.Context, runID string) (*types.AgentEvalRunDetail, error) {
			if runID == "missing" {
				return nil, errors.New("agent evaluation run \"missing\" not found")
			}
			return &types.AgentEvalRunDetail{Run: &types.AgentEvalRun{ID: runID}}, nil
		},
		compareRunFn: func(_ context.Context, runIDs []string) (*types.AgentEvalCompareResponse, error) {
			return &types.AgentEvalCompareResponse{
				ParetoFrontier: []string{runIDs[0]},
			}, nil
		},
	}

	h := NewAgentEvalHandler(stub)
	r := gin.New()
	r.Use(middleware.ErrorHandler())
	g := r.Group("/api/v1/agent-evaluations")
	g.POST("", h.CreateRun)
	g.GET("", h.ListRuns)
	g.GET("/compare", h.CompareRuns)
	g.GET("/:id", h.GetRunDetail)

	// 1. POST async
	body := []byte(`{"agent_id":"a1","cases":[{"query":"hi"}]}`)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent-evaluations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST async status=%d body=%s", w.Code, w.Body.String())
	}

	// 2. POST sync
	syncBody := []byte(`{"agent_id":"a1","sync":true,"cases":[{"query":"hi"}]}`)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/agent-evaluations", bytes.NewReader(syncBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST sync status=%d body=%s", w.Code, w.Body.String())
	}

	// 3. GET list with filters
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-evaluations?agent_id=a1&config_sha256=sha1", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET list status=%d body=%s", w.Code, w.Body.String())
	}

	// 4. GET detail found & 404
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-evaluations/eval-1", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET detail status=%d body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-evaluations/missing", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("GET missing status=%d body=%s", w.Code, w.Body.String())
	}

	// 5. GET compare valid & invalid (<2 run_ids)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-evaluations/compare?run_ids=r1,r2", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET compare status=%d body=%s", w.Code, w.Body.String())
	}
	var cmpResp struct {
		Success bool                           `json:"success"`
		Data    types.AgentEvalCompareResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cmpResp); err != nil || len(cmpResp.Data.ParetoFrontier) != 1 {
		t.Fatalf("unexpected compare response: %s", w.Body.String())
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent-evaluations/compare?run_ids=only-one", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for <2 run_ids, got %d body=%s", w.Code, w.Body.String())
	}
}
