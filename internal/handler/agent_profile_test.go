package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type stubAgentProfileService struct {
	interfaces.AgentProfileService
	models     map[string]*types.ModelProfileDetail
	modelRevs  map[string][]*types.ModelProfileRevision
	retrievals map[string]*types.RetrievalProfileDetail
	retRevs    map[string][]*types.RetrievalProfileRevision
}

func (s *stubAgentProfileService) CreateModelProfile(_ context.Context, req *types.ModelProfilePayload) (*types.ModelProfileDetail, error) {
	id := "mp-test-1"
	rev := &types.ModelProfileRevision{ProfileID: id, Revision: 1, PrimaryModelID: req.PrimaryModelID}
	d := &types.ModelProfileDetail{
		ModelProfile: types.ModelProfile{ID: id, Name: req.Name, CurrentRevision: 1},
		Current:      rev,
	}
	s.models[id] = d
	s.modelRevs[id] = []*types.ModelProfileRevision{rev}
	return d, nil
}

func (s *stubAgentProfileService) ListModelProfiles(_ context.Context) ([]*types.ModelProfileDetail, error) {
	out := make([]*types.ModelProfileDetail, 0, len(s.models))
	for _, v := range s.models {
		out = append(out, v)
	}
	return out, nil
}

func (s *stubAgentProfileService) GetModelProfile(_ context.Context, id string) (*types.ModelProfileDetail, error) {
	d, ok := s.models[id]
	if !ok {
		return nil, service.ErrModelProfileNotFound
	}
	return d, nil
}

func (s *stubAgentProfileService) UpdateModelProfile(_ context.Context, id string, req *types.ModelProfilePayload) (*types.ModelProfileDetail, error) {
	d, ok := s.models[id]
	if !ok {
		return nil, service.ErrModelProfileNotFound
	}
	nextRev := d.CurrentRevision + 1
	rev := &types.ModelProfileRevision{ProfileID: id, Revision: nextRev, PrimaryModelID: req.PrimaryModelID}
	d.Name = req.Name
	d.CurrentRevision = nextRev
	d.Current = rev
	s.modelRevs[id] = append([]*types.ModelProfileRevision{rev}, s.modelRevs[id]...)
	return d, nil
}

func (s *stubAgentProfileService) ListModelProfileRevisions(_ context.Context, id string) ([]*types.ModelProfileRevision, error) {
	revs, ok := s.modelRevs[id]
	if !ok {
		return nil, service.ErrModelProfileNotFound
	}
	return revs, nil
}

func (s *stubAgentProfileService) DeleteModelProfile(_ context.Context, id string) error {
	if _, ok := s.models[id]; !ok {
		return service.ErrModelProfileNotFound
	}
	delete(s.models, id)
	return nil
}

func TestAgentProfileHandler_Endpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stub := &stubAgentProfileService{
		models:     map[string]*types.ModelProfileDetail{},
		modelRevs:  map[string][]*types.ModelProfileRevision{},
		retrievals: map[string]*types.RetrievalProfileDetail{},
		retRevs:    map[string][]*types.RetrievalProfileRevision{},
	}
	h := NewAgentProfileHandler(stub)

	r := gin.New()
	r.Use(middleware.ErrorHandler())
	r.GET("/api/v1/capability-packs", h.ListCapabilityPacks)
	r.POST("/api/v1/model-profiles", h.CreateModelProfile)
	r.GET("/api/v1/model-profiles", h.ListModelProfiles)
	r.GET("/api/v1/model-profiles/:id", h.GetModelProfile)
	r.PUT("/api/v1/model-profiles/:id", h.UpdateModelProfile)
	r.GET("/api/v1/model-profiles/:id/revisions", h.ListModelProfileRevisions)
	r.DELETE("/api/v1/model-profiles/:id", h.DeleteModelProfile)

	// 1. GET /api/v1/capability-packs
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/capability-packs", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var packResp struct {
		Success bool                   `json:"success"`
		Data    []types.CapabilityPack `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &packResp))
	require.True(t, packResp.Success)
	require.GreaterOrEqual(t, len(packResp.Data), 3)

	// 2. POST -> PUT -> GET revisions -> DELETE on /model-profiles
	createBody, _ := json.Marshal(types.ModelProfilePayload{Name: "mp-1", PrimaryModelID: "m1"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/model-profiles", bytes.NewReader(createBody)))
	require.Equal(t, http.StatusCreated, w.Code)

	updateBody, _ := json.Marshal(types.ModelProfilePayload{Name: "mp-1", PrimaryModelID: "m2"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/model-profiles/mp-test-1", bytes.NewReader(updateBody)))
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/model-profiles/mp-test-1/revisions", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var revResp struct {
		Success bool                         `json:"success"`
		Data    []types.ModelProfileRevision `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &revResp))
	require.Len(t, revResp.Data, 2)
	require.Equal(t, 2, revResp.Data[0].Revision)
	require.Equal(t, 1, revResp.Data[1].Revision)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/model-profiles/mp-test-1", nil))
	require.Equal(t, http.StatusOK, w.Code)

	// 404 after delete
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/model-profiles/mp-test-1", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}
