package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/application/access"
	"github.com/Tencent/WeKnora/internal/middleware"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const auditActionFeedbackKnowledgeDeleted = "feedback_knowledge_deleted"

// FeedbackReferenceDoc summarizes one unique knowledge document cited by an
// answer, including chunk hit count, max score, folder path, whether it came
// from WeCom Drive sync, whether it has already been deleted, and whether it is
// blocked from re-syncing.
type FeedbackReferenceDoc struct {
	KnowledgeID      string  `json:"knowledge_id"`
	Title            string  `json:"title"`
	FileName         string  `json:"file_name"`
	FolderPath       string  `json:"folder_path"`
	Channel          string  `json:"channel"`
	ChunkCount       int     `json:"chunk_count"`
	MaxScore         float64 `json:"max_score"`
	DataSourceID     string  `json:"datasource_id,omitempty"`
	ExternalID       string  `json:"external_id,omitempty"`
	WecomFileID      string  `json:"wecom_file_id,omitempty"`
	IsWecomSynced    bool    `json:"is_wecom_synced"`
	Deleted          bool    `json:"deleted"`
	ExcludedFromSync bool    `json:"excluded_from_sync"`
}

type deleteFeedbackKnowledgeRequest struct {
	KnowledgeIDs    []string `json:"knowledge_ids" binding:"required"`
	ExcludeFromSync *bool    `json:"exclude_from_sync"`
	CloseFeedback   bool     `json:"close_feedback"`
	Note            string   `json:"note"`
	ScopeType       string   `json:"scope_type"`
	ScopeID         string   `json:"scope_id"`
}

type deletedFeedbackKnowledgeResult struct {
	KnowledgeID      string `json:"knowledge_id"`
	FileName         string `json:"file_name"`
	DataSourceID     string `json:"datasource_id,omitempty"`
	ExcludedFromSync bool   `json:"excluded_from_sync"`
}

func resolveMessageReferences(msg types.Message) types.References {
	if len(msg.KnowledgeReferences) > 0 {
		return msg.KnowledgeReferences
	}
	if len(msg.AgentSteps) == 0 {
		return nil
	}
	var out types.References
	seen := map[string]bool{}
	for _, step := range msg.AgentSteps {
		for _, tc := range step.ToolCalls {
			if tc.Result == nil || len(tc.Result.Data) == 0 {
				continue
			}
			switch tc.Name {
			case "search_knowledge", "knowledge_search", "grep_chunks":
				raw, err := json.Marshal(tc.Result.Data["results"])
				if err != nil {
					continue
				}
				var items []struct {
					KnowledgeID       string  `json:"knowledge_id"`
					KnowledgeTitle    string  `json:"knowledge_title"`
					KnowledgeFilename string  `json:"knowledge_filename"`
					ChunkID           string  `json:"chunk_id"`
					Content           string  `json:"content"`
					Score             float64 `json:"score"`
				}
				if json.Unmarshal(raw, &items) != nil {
					continue
				}
				for _, it := range items {
					kid := strings.TrimSpace(it.KnowledgeID)
					if kid == "" {
						continue
					}
					key := kid + ":" + strings.TrimSpace(it.ChunkID)
					if seen[key] {
						continue
					}
					seen[key] = true
					title := strings.TrimSpace(it.KnowledgeTitle)
					if title == "" {
						title = strings.TrimSpace(it.KnowledgeFilename)
					}
					out = append(out, &types.SearchResult{
						ID:                it.ChunkID,
						KnowledgeID:       kid,
						KnowledgeTitle:    title,
						KnowledgeFilename: strings.TrimSpace(it.KnowledgeFilename),
						Content:           it.Content,
						Score:             it.Score,
					})
				}
			case "read_document", "get_document_info":
				kid, _ := tc.Result.Data["knowledge_id"].(string)
				kid = strings.TrimSpace(kid)
				if kid == "" {
					continue
				}
				alreadyHasDoc := false
				for _, r := range out {
					if r != nil && r.KnowledgeID == kid {
						alreadyHasDoc = true
						break
					}
				}
				if alreadyHasDoc {
					continue
				}
				title, _ := tc.Result.Data["knowledge_title"].(string)
				title = strings.TrimSpace(title)
				if title == "" {
					if docMap, ok := tc.Result.Data["document"].(map[string]any); ok {
						if t, ok := docMap["title"].(string); ok {
							title = strings.TrimSpace(t)
						}
					}
				}
				out = append(out, &types.SearchResult{
					KnowledgeID:       kid,
					KnowledgeTitle:    title,
					KnowledgeFilename: title,
					Score:             0.85,
				})
			}
		}
	}
	return out
}

func (h *AnswerFeedbackHandler) buildFeedbackReferenceDocs(
	ctx context.Context,
	tenantID uint64,
	refs types.References,
) []FeedbackReferenceDoc {
	if h == nil || h.db == nil {
		return []FeedbackReferenceDoc{}
	}
	return buildReferenceDocSummaries(ctx, h.db, tenantID, refs)
}

func buildReferenceDocSummaries(
	ctx context.Context,
	db *gorm.DB,
	tenantID uint64,
	refs types.References,
) []FeedbackReferenceDoc {
	if db == nil || len(refs) == 0 {
		return []FeedbackReferenceDoc{}
	}
	order := make([]string, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	fallbackTitle := make(map[string]string, len(refs))
	chunkCount := make(map[string]int, len(refs))
	maxScore := make(map[string]float64, len(refs))
	for _, r := range refs {
		if r == nil {
			continue
		}
		id := strings.TrimSpace(r.KnowledgeID)
		if id == "" {
			continue
		}
		chunkCount[id]++
		if r.Score > maxScore[id] {
			maxScore[id] = r.Score
		}
		title := strings.TrimSpace(r.KnowledgeTitle)
		if title == "" {
			title = strings.TrimSpace(r.KnowledgeFilename)
		}
		if fallbackTitle[id] == "" && title != "" {
			fallbackTitle[id] = title
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		order = append(order, id)
	}
	if len(order) == 0 {
		return []FeedbackReferenceDoc{}
	}

	var rows []types.Knowledge
	_ = db.WithContext(ctx).Unscoped().
		Where("id IN ? AND tenant_id = ?", order, tenantID).
		Find(&rows).Error

	byID := make(map[string]*types.Knowledge, len(rows))
	dsIDSet := map[string]bool{}
	for i := range rows {
		k := &rows[i]
		byID[k.ID] = k
		if dsID := extractMetadataString(k.Metadata, "datasource_id"); dsID != "" {
			dsIDSet[dsID] = true
		}
	}

	dsExcluded := map[string]map[string]bool{}
	if len(dsIDSet) > 0 {
		dsIDs := make([]string, 0, len(dsIDSet))
		for id := range dsIDSet {
			dsIDs = append(dsIDs, id)
		}
		var sources []types.DataSource
		_ = db.WithContext(ctx).
			Where("id IN ? AND tenant_id = ? AND deleted_at IS NULL", dsIDs, tenantID).
			Find(&sources).Error
		for _, ds := range sources {
			dsExcluded[ds.ID] = extractDataSourceExcludedSet(ds.Config)
		}
	}

	out := make([]FeedbackReferenceDoc, 0, len(order))
	for _, id := range order {
		doc := FeedbackReferenceDoc{
			KnowledgeID: id,
			Title:       fallbackTitle[id],
			ChunkCount:  chunkCount[id],
			MaxScore:    maxScore[id],
		}
		if k, ok := byID[id]; ok {
			if strings.TrimSpace(k.Title) != "" {
				doc.Title = strings.TrimSpace(k.Title)
			}
			doc.FileName = strings.TrimSpace(k.FileName)
			doc.FolderPath = strings.TrimSpace(k.FolderPath)
			doc.Channel = strings.TrimSpace(k.Channel)
			doc.Deleted = k.DeletedAt.Valid
			doc.DataSourceID = extractMetadataString(k.Metadata, "datasource_id")
			doc.ExternalID = extractMetadataString(k.Metadata, "external_id")
			doc.WecomFileID = extractMetadataString(k.Metadata, "wecom_file_id")
			doc.IsWecomSynced = doc.Channel == types.ChannelWecomDrive ||
				doc.Channel == "wecom_drive_im" ||
				doc.DataSourceID != ""
			if excl := dsExcluded[doc.DataSourceID]; len(excl) > 0 {
				if (doc.ExternalID != "" && excl[doc.ExternalID]) ||
					(doc.WecomFileID != "" && excl[doc.WecomFileID]) {
					doc.ExcludedFromSync = true
				}
			}
		} else {
			doc.Deleted = true
		}
		out = append(out, doc)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].MaxScore > out[j].MaxScore
	})
	return out
}

func (h *AnswerFeedbackHandler) deleteKnowledgeDocsWithWeComExclusion(
	c *gin.Context,
	caller types.Caller,
	uniqueIDs []string,
	excludeFromSync bool,
	scopeType, scopeID, note string,
) ([]deletedFeedbackKnowledgeResult, []string, int, string) {
	ctx := c.Request.Context()
	kbReq := middleware.KBAccessRequest(c)
	deleted := make([]deletedFeedbackKnowledgeResult, 0, len(uniqueIDs))
	excludedDS := make([]string, 0)
	excludedDSSet := map[string]bool{}

	for _, kid := range uniqueIDs {
		var k types.Knowledge
		if err := h.db.WithContext(ctx).Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", kid, caller.TenantID).First(&k).Error; err != nil {
			continue
		}
		fileName := strings.TrimSpace(k.FileName)
		if fileName == "" {
			fileName = strings.TrimSpace(k.Title)
		}

		// Authorize KB write access via the standard RBAC resolver so
		// knowledgeService.DeleteKnowledge receives the required KB write grant.
		kb := &types.KnowledgeBase{ID: k.KnowledgeBaseID, TenantID: k.TenantID}
		grant, err := access.ResolveKB(ctx, kbReq, kb, types.OrgRoleEditor, nil, nil)
		if err != nil {
			return nil, nil, http.StatusForbidden, fmt.Sprintf("无权删除文档「%s」所属的知识库", fileName)
		}
		effCtx := grant.Context(ctx)

		dsID := extractMetadataString(k.Metadata, "datasource_id")
		extID := extractMetadataString(k.Metadata, "external_id")
		wecomFileID := extractMetadataString(k.Metadata, "wecom_file_id")

		excluded := false
		if excludeFromSync && dsID != "" && (extID != "" || wecomFileID != "") {
			if err := addDataSourceExcludedIDs(effCtx, h.db, caller.TenantID, dsID, []string{extID, wecomFileID}, fileName, note, caller.UserID); err != nil {
				return nil, nil, http.StatusInternalServerError, fmt.Sprintf("写入防重同步屏蔽名单失败：%v", err)
			}
			excluded = true
			if !excludedDSSet[dsID] {
				excludedDSSet[dsID] = true
				excludedDS = append(excludedDS, dsID)
			}
		}

		if err := h.knowledgeService.DeleteKnowledge(effCtx, k.ID); err != nil {
			return nil, nil, http.StatusInternalServerError, fmt.Sprintf("删除文档「%s」失败：%v", fileName, err)
		}

		h.writeKnowledgeDeleteAuditLog(effCtx, caller.TenantID, caller.UserID, scopeType, scopeID, k.ID, fileName, dsID, extID, excluded, note)
		deleted = append(deleted, deletedFeedbackKnowledgeResult{
			KnowledgeID:      k.ID,
			FileName:         fileName,
			DataSourceID:     dsID,
			ExcludedFromSync: excluded,
		})
	}
	if len(deleted) == 0 {
		return nil, nil, http.StatusNotFound, "所选文档不存在或已被删除"
	}
	return deleted, excludedDS, http.StatusOK, ""
}

// DeleteKnowledgeBatch deletes administrator-selected knowledge documents
// directly from QA Insights or Feedback audit pages (without requiring an
// AnswerFeedback row), optionally blocking WeCom re-sync.
func (h *AnswerFeedbackHandler) DeleteKnowledgeBatch(c *gin.Context) {
	ctx := c.Request.Context()
	caller := types.CallerFromContext(ctx)
	if h.db == nil || h.knowledgeService == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "知识删除服务未配置"})
		return
	}
	var req deleteFeedbackKnowledgeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "删除参数不合法"})
		return
	}
	uniqueIDs := dedupeNonEmptyStrings(req.KnowledgeIDs)
	if len(uniqueIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请至少选择一篇要删除的知识文档"})
		return
	}
	excludeFromSync := true
	if req.ExcludeFromSync != nil {
		excludeFromSync = *req.ExcludeFromSync
	}
	scopeType := strings.TrimSpace(req.ScopeType)
	if scopeType == "" {
		scopeType = "qa_insight"
	}
	scopeID := strings.TrimSpace(req.ScopeID)
	note := strings.TrimSpace(req.Note)

	deleted, excludedDS, status, errMsg := h.deleteKnowledgeDocsWithWeComExclusion(
		c, caller, uniqueIDs, excludeFromSync, scopeType, scopeID, note,
	)
	if status != http.StatusOK {
		c.JSON(status, gin.H{"message": errMsg})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":              true,
		"deleted":              deleted,
		"excluded_datasources": excludedDS,
	})
}

func dedupeNonEmptyStrings(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, raw := range items {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// DeleteReferencedKnowledge deletes administrator-confirmed inapplicable
// knowledge documents referenced by a feedback item, and optionally adds
// WeCom-synced sources to their datasource's excluded_external_ids blocklist
// so future incremental or full syncs never re-import them.
func (h *AnswerFeedbackHandler) DeleteReferencedKnowledge(c *gin.Context) {
	ctx := c.Request.Context()
	caller := types.CallerFromContext(ctx)
	if h.db == nil || h.knowledgeService == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "知识删除服务未配置"})
		return
	}
	var req deleteFeedbackKnowledgeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "删除参数不合法"})
		return
	}
	uniqueIDs := dedupeNonEmptyStrings(req.KnowledgeIDs)
	if len(uniqueIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请至少选择一篇要删除的知识文档"})
		return
	}

	var row types.AnswerFeedback
	if err := h.db.WithContext(ctx).Where("id = ? AND tenant_id = ?", c.Param("id"), caller.TenantID).First(&row).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"message": "反馈记录不存在"})
		return
	}

	excludeFromSync := true
	if req.ExcludeFromSync != nil {
		excludeFromSync = *req.ExcludeFromSync
	}
	note := strings.TrimSpace(req.Note)

	deleted, excludedDS, status, errMsg := h.deleteKnowledgeDocsWithWeComExclusion(
		c, caller, uniqueIDs, excludeFromSync, "answer_feedback", row.ID, note,
	)
	if status != http.StatusOK {
		c.JSON(status, gin.H{"message": errMsg})
		return
	}

	if req.CloseFeedback && (row.Status == types.AnswerFeedbackPending || row.Status == types.AnswerFeedbackCorrecting) {
		names := make([]string, 0, len(deleted))
		for _, d := range deleted {
			suffix := ""
			if d.ExcludedFromSync {
				suffix = "(已屏蔽企微重同步)"
			}
			names = append(names, d.FileName+suffix)
		}
		summary := "已从知识库删除不适用文档：" + strings.Join(names, "、")
		if note != "" {
			summary += "；说明：" + note
		}
		row.Status = types.AnswerFeedbackResolved
		row.ReviewerID = caller.UserID
		if strings.TrimSpace(row.ReviewNote) == "" {
			row.ReviewNote = summary
		} else {
			row.ReviewNote = row.ReviewNote + "\n" + summary
		}
		row.UpdatedAt = time.Now().UTC()
		_ = h.db.WithContext(ctx).Save(&row).Error
	}

	var message types.Message
	h.db.WithContext(ctx).Model(&types.Message{}).Select("messages.knowledge_references, messages.agent_steps").
		Joins("JOIN sessions ON sessions.id = messages.session_id").
		Where("messages.id = ? AND messages.session_id = ? AND sessions.tenant_id = ?", row.MessageID, row.SessionID, caller.TenantID).
		Find(&message)
	resolvedRefs := resolveMessageReferences(message)
	refDocs := h.buildFeedbackReferenceDocs(ctx, caller.TenantID, resolvedRefs)

	c.JSON(http.StatusOK, gin.H{
		"success":              true,
		"data":                 row,
		"deleted":              deleted,
		"excluded_datasources": excludedDS,
		"reference_docs":       refDocs,
	})
}

func extractMetadataString(raw types.JSON, key string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func extractDataSourceExcludedSet(raw types.JSON) map[string]bool {
	out := map[string]bool{}
	if len(raw) == 0 {
		return out
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return out
	}
	settingsRaw, ok := top["settings"]
	if !ok || len(settingsRaw) == 0 {
		return out
	}
	var settings map[string]any
	if json.Unmarshal(settingsRaw, &settings) != nil {
		return out
	}
	if list, ok := settings["excluded_external_ids"].([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out[s] = true
				}
			}
		}
	}
	return out
}

// addDataSourceExcludedIDs updates ONLY the "settings" key inside data_sources.config,
// preserving the raw "credentials" JSON bytes untouched so encrypted credentials
// can never be altered or corrupted.
func addDataSourceExcludedIDs(
	ctx context.Context,
	db *gorm.DB,
	tenantID uint64,
	dataSourceID string,
	ids []string,
	fileName, reason, actorUserID string,
) error {
	var ds types.DataSource
	if err := db.WithContext(ctx).
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", dataSourceID, tenantID).
		First(&ds).Error; err != nil {
		return err
	}
	top := map[string]json.RawMessage{}
	if len(ds.Config) > 0 {
		if err := json.Unmarshal(ds.Config, &top); err != nil {
			return err
		}
	}
	settings := map[string]any{}
	if rawSettings, ok := top["settings"]; ok && len(rawSettings) > 0 && string(rawSettings) != "null" {
		if err := json.Unmarshal(rawSettings, &settings); err != nil {
			return err
		}
	}

	existing := make([]string, 0)
	seen := map[string]bool{}
	if rawList, ok := settings["excluded_external_ids"].([]any); ok {
		for _, item := range rawList {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" && !seen[s] {
					seen[s] = true
					existing = append(existing, s)
				}
			}
		}
	}
	addedAny := false
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			existing = append(existing, id)
			addedAny = true
		}
	}
	settings["excluded_external_ids"] = existing

	if addedAny {
		var auditItems []any
		if rawItems, ok := settings["excluded_items"].([]any); ok {
			auditItems = rawItems
		}
		auditItems = append(auditItems, map[string]any{
			"external_ids": ids,
			"file_name":    fileName,
			"reason":       reason,
			"excluded_by":  actorUserID,
			"excluded_at":  time.Now().UTC().Format(time.RFC3339),
		})
		settings["excluded_items"] = auditItems
	}

	settingsBytes, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	top["settings"] = settingsBytes
	configBytes, err := json.Marshal(top)
	if err != nil {
		return err
	}

	return db.WithContext(ctx).
		Model(&types.DataSource{}).
		Where("id = ? AND tenant_id = ? AND deleted_at IS NULL", dataSourceID, tenantID).
		Updates(map[string]any{
			"config":     types.JSON(configBytes),
			"updated_at": time.Now().UTC(),
		}).Error
}

func (h *AnswerFeedbackHandler) writeKnowledgeDeleteAuditLog(
	ctx context.Context,
	tenantID uint64,
	actorUserID, scopeType, scopeID, knowledgeID, fileName, dsID, extID string,
	excluded bool,
	note string,
) {
	if h == nil || h.db == nil {
		return
	}
	if scopeType == "" {
		scopeType = "answer_feedback"
	}
	raw, _ := json.Marshal(map[string]any{
		"scope_type":         scopeType,
		"scope_id":           scopeID,
		"knowledge_id":       knowledgeID,
		"file_name":          fileName,
		"datasource_id":      dsID,
		"external_id":        extID,
		"excluded_from_sync": excluded,
		"note":               note,
	})
	row := types.AuditLog{
		TenantID:    tenantID,
		ActorUserID: actorUserID,
		Action:      auditActionFeedbackKnowledgeDeleted,
		ScopeType:   scopeType,
		ScopeID:     scopeID,
		TargetType:  "knowledge",
		TargetID:    knowledgeID,
		Outcome:     types.AuditOutcomeSuccess,
		Details:     types.JSON(raw),
		CreatedAt:   time.Now().UTC(),
	}
	_ = h.db.WithContext(ctx).Create(&row).Error
}
