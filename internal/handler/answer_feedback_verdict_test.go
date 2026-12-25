package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openFeedbackVerdictTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.AnswerFeedback{}, &types.AuditLog{}))
	return db
}

func newFeedbackVerdictRouter(db *gorm.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := types.WithCaller(c.Request.Context(), types.Caller{TenantID: 1, UserID: "admin-1", Role: types.TenantRoleAdmin})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	h := NewAnswerFeedbackHandler(db, nil, nil, nil)
	v1 := r.Group("/api/v1")
	fb := v1.Group("/answer-feedback")
	fb.GET("/ops-conflict/stats", h.OpsConflictStats)
	fb.PUT("/:session_id/verdict", h.SetVerdict)
	fb.POST("/:session_id/:message_id", h.Create)
	fb.GET("/:session_id/:message_id", h.Get)

	admin := v1.Group("/admin/answer-feedback")
	admin.GET("", h.List)
	admin.GET("/ops-conflict/stats", h.OpsConflictStats)
	admin.GET("/:id", h.Detail)
	admin.POST("/:id/review", h.Review)
	admin.PUT("/:id/verdict", h.SetVerdict)
	return r
}

func TestOpsConflictVerdictMandatoryBeforeCloseAndStats(t *testing.T) {
	db := openFeedbackVerdictTestDB(t)
	r := newFeedbackVerdictRouter(db)
	now := time.Now().UTC()

	rows := []types.AnswerFeedback{
		{
			ID: "fb-1", TenantID: 1, UserID: "u1", Source: types.AnswerFeedbackSourceOpsConflict,
			SessionID: "s1", MessageID: "m1", AgentID: "ag-rd", KnowledgeBaseID: "kb-1",
			Rating: types.AnswerFeedbackNotUseful, Question: "冲突1", Answer: "旧文档",
			Status: types.AnswerFeedbackPending, ConfigSHA256: "cfg-v1", CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "fb-2", TenantID: 1, UserID: "u1", Source: types.AnswerFeedbackSourceOpsConflict,
			SessionID: "s1", MessageID: "m2", AgentID: "ag-rd", KnowledgeBaseID: "kb-1",
			Rating: types.AnswerFeedbackNotUseful, Question: "冲突2", Answer: "旧文档2",
			Status: types.AnswerFeedbackPending, ConfigSHA256: "cfg-v1", CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "fb-3", TenantID: 1, UserID: "u1", Source: types.AnswerFeedbackSourceOpsConflict,
			SessionID: "s1", MessageID: "m3", AgentID: "ag-rd", KnowledgeBaseID: "kb-1",
			Rating: types.AnswerFeedbackNotUseful, Question: "冲突3", Answer: "旧文档3",
			Status: types.AnswerFeedbackPending, ConfigSHA256: "cfg-v2", CreatedAt: now, UpdatedAt: now,
		},
	}
	for i := range rows {
		require.NoError(t, db.Create(&rows[i]).Error)
	}

	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Closing ops_conflict without verdict must return 400
	w := doJSON(http.MethodPost, "/api/v1/admin/answer-feedback/fb-1/review", map[string]any{"action": "ignore"})
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 2. Marking inaccurate without verdict_note must return 400
	w = doJSON(http.MethodPut, "/api/v1/answer-feedback/fb-1/verdict", map[string]any{"verdict": "inaccurate"})
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 3. Submit accurate verdict via PUT /api/v1/answer-feedback/:id/verdict
	w = doJSON(http.MethodPut, "/api/v1/answer-feedback/fb-1/verdict", map[string]any{"verdict": "accurate", "verdict_note": "现场核实一致"})
	require.Equal(t, http.StatusOK, w.Code)

	// 4. Now closing fb-1 succeeds
	w = doJSON(http.MethodPost, "/api/v1/admin/answer-feedback/fb-1/review", map[string]any{"action": "ignore"})
	require.Equal(t, http.StatusOK, w.Code)

	// 5. Updating verdict writes an audit log entry
	w = doJSON(http.MethodPut, "/api/v1/admin/answer-feedback/fb-1/verdict", map[string]any{"verdict": "inaccurate", "verdict_note": "复核发现误报"})
	require.Equal(t, http.StatusOK, w.Code)
	var auditCount int64
	require.NoError(t, db.Model(&types.AuditLog{}).Where("action = ? AND target_id = ?", auditActionFeedbackVerdictUpdated, "fb-1").Count(&auditCount).Error)
	require.Equal(t, int64(2), auditCount)

	// 6. Submit accurate verdict inline with Review on fb-2; leave fb-3 pending
	w = doJSON(http.MethodPost, "/api/v1/admin/answer-feedback/fb-2/review", map[string]any{
		"action": "correct", "verdict": "accurate",
	})
	require.Equal(t, http.StatusOK, w.Code)

	// 7. Stats endpoint returns accurate counts, accuracy rate, and by_config breakdown
	w = doJSON(http.MethodGet, "/api/v1/answer-feedback/ops-conflict/stats?agent_id=ag-rd", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var statsResp struct {
		Success bool                     `json:"success"`
		Data    OpsConflictStatsResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &statsResp))
	require.True(t, statsResp.Success)
	require.Equal(t, int64(3), statsResp.Data.Total)
	require.Equal(t, int64(1), statsResp.Data.Accurate)
	require.Equal(t, int64(1), statsResp.Data.Inaccurate)
	require.Equal(t, int64(1), statsResp.Data.Pending)
	require.InDelta(t, 0.5, statsResp.Data.Accuracy, 1e-6)
	require.Len(t, statsResp.Data.ByConfig, 2)

	// Verify context helper compiles cleanly
	_ = context.Background()
}
