package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type deleteKnowledgeServiceStub struct {
	interfaces.KnowledgeService
	db      *gorm.DB
	deleted []string
}

func (s *deleteKnowledgeServiceStub) DeleteKnowledge(ctx context.Context, id string) error {
	var k types.Knowledge
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&k).Error; err != nil {
		return err
	}
	if err := access.RequireKBWrite(ctx, &types.KnowledgeBase{ID: k.KnowledgeBaseID, TenantID: k.TenantID}); err != nil {
		return err
	}
	s.deleted = append(s.deleted, id)
	return s.db.WithContext(ctx).Where("id = ?", id).Delete(&types.Knowledge{}).Error
}

func TestDeleteReferencedKnowledge_ExcludesFromWecomSyncAndPreservesCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.AnswerFeedback{}, &types.Knowledge{}, &types.DataSource{}, &types.AuditLog{}, &types.Session{}, &types.Message{}))

	// Seed datasource with encrypted credentials that must stay byte-identical.
	ds := types.DataSource{
		ID:              "ds-wecom-1",
		TenantID:        10000,
		KnowledgeBaseID: "kb-1",
		Name:            "企业微信微盘",
		Type:            types.ConnectorTypeWecomDrive,
		Config: types.JSON(`{
			"type": "wecom_drive",
			"credentials": {"bot_id": "enc:v1:KEEP_ME_UNTOUCHED", "bot_secret": "enc:v1:SECRET_UNTOUCHED"},
			"resource_ids": ["space:sp1"],
			"settings": {"wecom_names": {"space:sp1": {"name": "共享"}}}
		}`),
	}
	require.NoError(t, db.Create(&ds).Error)

	kn := types.Knowledge{
		ID:              "kn-bad-1",
		TenantID:        10000,
		KnowledgeBaseID: "kb-1",
		Title:           "过时手册",
		FileName:        "过时手册.md",
		FolderPath:      "维护手册",
		Channel:         types.ChannelWecomDrive,
		Metadata:        types.JSON(`{"datasource_id":"ds-wecom-1","external_id":"wecom_drive:f99","wecom_file_id":"f99"}`),
	}
	require.NoError(t, db.Create(&kn).Error)

	fb := types.AnswerFeedback{
		ID:        "fb-1",
		TenantID:  10000,
		UserID:    "u1",
		Source:    "wecom",
		SessionID: "sess-1",
		MessageID: "msg-1",
		Rating:    types.AnswerFeedbackNotUseful,
		Question:  "某配置怎么改",
		Answer:    "旧方案",
		Status:    types.AnswerFeedbackPending,
	}
	require.NoError(t, db.Create(&fb).Error)

	ksvc := &deleteKnowledgeServiceStub{db: db}
	h := NewAnswerFeedbackHandler(db, nil, ksvc, nil)

	body := `{"knowledge_ids":["kn-bad-1"],"exclude_from_sync":true,"close_feedback":true,"note":"文档已过时"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/answer-feedback/fb-1/delete-knowledge", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), types.TenantIDContextKey, uint64(10000))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-1")
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	c.Params = gin.Params{{Key: "id", Value: "fb-1"}}

	h.DeleteReferencedKnowledge(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, []string{"kn-bad-1"}, ksvc.deleted)

	// Verify datasource credentials are completely untouched AND excluded_external_ids contains both IDs.
	var updatedDS types.DataSource
	require.NoError(t, db.Where("id = ?", "ds-wecom-1").First(&updatedDS).Error)
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(updatedDS.Config, &cfg))
	creds := cfg["credentials"].(map[string]any)
	require.Equal(t, "enc:v1:KEEP_ME_UNTOUCHED", creds["bot_id"])
	require.Equal(t, "enc:v1:SECRET_UNTOUCHED", creds["bot_secret"])
	settings := cfg["settings"].(map[string]any)
	require.Contains(t, settings["excluded_external_ids"], "wecom_drive:f99")
	require.Contains(t, settings["excluded_external_ids"], "f99")

	// Verify feedback closed as resolved with note.
	var updatedFB types.AnswerFeedback
	require.NoError(t, db.Where("id = ?", "fb-1").First(&updatedFB).Error)
	require.Equal(t, types.AnswerFeedbackResolved, updatedFB.Status)
	require.Contains(t, updatedFB.ReviewNote, "过时手册.md")
	require.Contains(t, updatedFB.ReviewNote, "已屏蔽企微重同步")
}

func TestBuildReferenceDocSummariesAndBatchDeleteFromQAInsights(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&types.Knowledge{}, &types.DataSource{}, &types.AuditLog{}))

	ds := types.DataSource{
		ID:              "ds-1",
		TenantID:        10000,
		KnowledgeBaseID: "kb-1",
		Name:            "企业微信微盘",
		Type:            types.ConnectorTypeWecomDrive,
		Config:          types.JSON(`{"type":"wecom_drive","credentials":{"bot_secret":"enc:KEEP"},"settings":{}}`),
	}
	require.NoError(t, db.Create(&ds).Error)
	require.NoError(t, db.Create(&types.Knowledge{
		ID: "kn-manual", TenantID: 10000, KnowledgeBaseID: "kb-1",
		Title: "设备路径与模型继承链数据刷新手册.pdf", FileName: "设备路径与模型继承链数据刷新手册.pdf",
		FolderPath: "技术专项组", Channel: "web",
	}).Error)
	require.NoError(t, db.Create(&types.Knowledge{
		ID: "kn-csv-04", TenantID: 10000, KnowledgeBaseID: "kb-1",
		Title: "完成及时率.xlsx", FileName: "完成及时率.xlsx",
		FolderPath: "禅道/202504", Channel: types.ChannelWecomDrive,
		Metadata: types.JSON(`{"datasource_id":"ds-1","external_id":"wecom_drive:csv04"}`),
	}).Error)
	require.NoError(t, db.Create(&types.Knowledge{
		ID: "kn-csv-12", TenantID: 10000, KnowledgeBaseID: "kb-1",
		Title: "完成及时率.xlsx", FileName: "完成及时率.xlsx",
		FolderPath: "禅道/202512", Channel: "web",
	}).Error)

	// 5 chunks from the same manual + 2 distinct files sharing the same filename
	refs := types.References{
		{KnowledgeID: "kn-csv-04", KnowledgeTitle: "完成及时率.xlsx", Score: 0.58},
		{KnowledgeID: "kn-manual", KnowledgeTitle: "设备路径与模型继承链数据刷新手册.pdf", Score: 0.91},
		{KnowledgeID: "kn-manual", KnowledgeTitle: "设备路径与模型继承链数据刷新手册.pdf", Score: 1.00},
		{KnowledgeID: "kn-manual", KnowledgeTitle: "设备路径与模型继承链数据刷新手册.pdf", Score: 0.87},
		{KnowledgeID: "kn-manual", KnowledgeTitle: "设备路径与模型继承链数据刷新手册.pdf", Score: 0.85},
		{KnowledgeID: "kn-manual", KnowledgeTitle: "设备路径与模型继承链数据刷新手册.pdf", Score: 0.82},
		{KnowledgeID: "kn-csv-12", KnowledgeTitle: "完成及时率.xlsx", Score: 0.50},
	}

	docs := buildReferenceDocSummaries(context.Background(), db, 10000, refs)
	require.Len(t, docs, 3)
	require.Equal(t, "kn-manual", docs[0].KnowledgeID)
	require.Equal(t, 5, docs[0].ChunkCount)
	require.InDelta(t, 1.00, docs[0].MaxScore, 1e-6)
	require.Equal(t, "技术专项组", docs[0].FolderPath)
	require.Equal(t, "kn-csv-04", docs[1].KnowledgeID)
	require.Equal(t, "禅道/202504", docs[1].FolderPath)
	require.True(t, docs[1].IsWecomSynced)
	require.Equal(t, "kn-csv-12", docs[2].KnowledgeID)
	require.Equal(t, "禅道/202512", docs[2].FolderPath)

	// Test direct batch delete from QA insights page
	ksvc := &deleteKnowledgeServiceStub{db: db}
	h := NewAnswerFeedbackHandler(db, nil, ksvc, nil)
	body := `{"knowledge_ids":["kn-csv-04"],"exclude_from_sync":true,"scope_type":"qa_insight","scope_id":"q-123","note":"历史工单噪声"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/answer-feedback/delete-knowledge", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), types.TenantIDContextKey, uint64(10000))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-1")
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	h.DeleteKnowledgeBatch(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, []string{"kn-csv-04"}, ksvc.deleted)

	var audit types.AuditLog
	require.NoError(t, db.Where("target_id = ?", "kn-csv-04").First(&audit).Error)
	require.Equal(t, "qa_insight", audit.ScopeType)
	require.Equal(t, "q-123", audit.ScopeID)
}
