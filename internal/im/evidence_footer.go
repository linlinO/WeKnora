package im

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// collectIMToolResultReferences extracts knowledge references from agent tool
// outputs (search_knowledge, read_document, etc.) into dst so both WeCom
// evidence footers and persisted message.KnowledgeReferences have real cited
// documents and rerank scores in smart-reasoning (AgentQA) mode.
func collectIMToolResultReferences(dst *[]*types.SearchResult, toolName string, data map[string]interface{}) {
	if dst == nil || len(data) == 0 {
		return
	}
	switch toolName {
	case "search_knowledge", "knowledge_search", "grep_chunks":
		rawResults, ok := data["results"]
		if !ok || rawResults == nil {
			return
		}
		rawBytes, err := json.Marshal(rawResults)
		if err != nil {
			return
		}
		var items []struct {
			KnowledgeID       string  `json:"knowledge_id"`
			KnowledgeTitle    string  `json:"knowledge_title"`
			KnowledgeFilename string  `json:"knowledge_filename"`
			ChunkID           string  `json:"chunk_id"`
			Content           string  `json:"content"`
			Score             float64 `json:"score"`
		}
		if json.Unmarshal(rawBytes, &items) != nil {
			return
		}
		for _, it := range items {
			kid := strings.TrimSpace(it.KnowledgeID)
			if kid == "" {
				continue
			}
			title := strings.TrimSpace(it.KnowledgeTitle)
			if title == "" {
				title = strings.TrimSpace(it.KnowledgeFilename)
			}
			*dst = append(*dst, &types.SearchResult{
				ID:                strings.TrimSpace(it.ChunkID),
				KnowledgeID:       kid,
				KnowledgeTitle:    title,
				KnowledgeFilename: strings.TrimSpace(it.KnowledgeFilename),
				Content:           it.Content,
				Score:             it.Score,
			})
		}
	case "read_document", "get_document_info":
		kid, _ := data["knowledge_id"].(string)
		kid = strings.TrimSpace(kid)
		if kid == "" {
			return
		}
		title, _ := data["knowledge_title"].(string)
		title = strings.TrimSpace(title)
		if title == "" {
			if docMap, ok := data["document"].(map[string]interface{}); ok {
				if t, ok := docMap["title"].(string); ok {
					title = strings.TrimSpace(t)
				}
			}
		}
		// Only synthesize a reference if search_knowledge didn't already record
		// a higher-fidelity scored chunk for this document.
		for _, existing := range *dst {
			if existing != nil && existing.KnowledgeID == kid {
				return
			}
		}
		*dst = append(*dst, &types.SearchResult{
			KnowledgeID:       kid,
			KnowledgeTitle:    title,
			KnowledgeFilename: title,
			Score:             0.85,
		})
	}
}

const (
	imEvidenceHighScoreThreshold = 0.75
	imEvidenceMidScoreThreshold  = 0.30
	imEvidenceMaxSources         = 5
	imEvidenceOutdatedThreshold  = 2 * 365 * 24 * time.Hour
)

type imKnowledgeEvidenceMeta struct {
	ID              string
	Title           string
	FileName        string
	FolderPath      string
	Channel         string
	UpdatedAt       time.Time
	SourceUpdatedAt time.Time
	SourceURL       string
}

type imDedupedRef struct {
	KnowledgeID string
	Title       string
	Score       float64
	Meta        *imKnowledgeEvidenceMeta
}

func shouldAttachIMEvidenceOverlay(
	msg *IncomingMessage,
	customAgent *types.CustomAgent,
	kbIDs []string,
	finalErr error,
	answer string,
) bool {
	if finalErr != nil || strings.TrimSpace(answer) == "" {
		return false
	}
	if msg == nil || msg.Platform != PlatformWeCom {
		return false
	}
	if customAgent == nil {
		return len(kbIDs) > 0
	}
	// Attach evidence overlay when KB retrieval is enabled on this agent.
	if customAgent.Config.KBSelectionMode == "none" {
		return false
	}
	return len(kbIDs) > 0 || len(customAgent.Config.KnowledgeBases) > 0 || customAgent.Config.KBSelectionMode == "all"
}

func (s *Service) decorateIMAnswerWithEvidence(
	ctx context.Context,
	msg *IncomingMessage,
	customAgent *types.CustomAgent,
	kbIDs []string,
	refs []*types.SearchResult,
	answer string,
	finalErr error,
) string {
	if !shouldAttachIMEvidenceOverlay(msg, customAgent, kbIDs, finalErr, answer) {
		return answer
	}
	deduped := dedupeIMReferences(refs)
	if len(deduped) > 0 && s != nil && s.db != nil {
		ids := make([]string, 0, len(deduped))
		for _, r := range deduped {
			if r.KnowledgeID != "" {
				ids = append(ids, r.KnowledgeID)
			}
		}
		metaMap := loadIMKnowledgeEvidenceMeta(ctx, s.db, ids)
		for i := range deduped {
			if m, ok := metaMap[deduped[i].KnowledgeID]; ok {
				deduped[i].Meta = m
			}
		}
	}
	return formatIMEvidenceOverlay(answer, deduped, time.Now())
}

func dedupeIMReferences(refs []*types.SearchResult) []imDedupedRef {
	if len(refs) == 0 {
		return nil
	}
	byID := make(map[string]int, len(refs))
	out := make([]imDedupedRef, 0, len(refs))
	for _, r := range refs {
		if r == nil {
			continue
		}
		id := strings.TrimSpace(r.KnowledgeID)
		title := strings.TrimSpace(r.KnowledgeTitle)
		if title == "" {
			title = strings.TrimSpace(r.KnowledgeFilename)
		}
		key := id
		if key == "" {
			key = title
		}
		if key == "" {
			continue
		}
		if idx, exists := byID[key]; exists {
			if r.Score > out[idx].Score {
				out[idx].Score = r.Score
			}
			if out[idx].Title == "" && title != "" {
				out[idx].Title = title
			}
			continue
		}
		byID[key] = len(out)
		out = append(out, imDedupedRef{
			KnowledgeID: id,
			Title:       title,
			Score:       r.Score,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	if len(out) > imEvidenceMaxSources {
		out = out[:imEvidenceMaxSources]
	}
	return out
}

func loadIMKnowledgeEvidenceMeta(ctx context.Context, db *gorm.DB, ids []string) map[string]*imKnowledgeEvidenceMeta {
	if db == nil || len(ids) == 0 {
		return nil
	}
	var rows []struct {
		ID         string     `gorm:"column:id"`
		Title      string     `gorm:"column:title"`
		FileName   string     `gorm:"column:file_name"`
		FolderPath string     `gorm:"column:folder_path"`
		Channel    string     `gorm:"column:channel"`
		UpdatedAt  time.Time  `gorm:"column:updated_at"`
		Metadata   types.JSON `gorm:"column:metadata"`
	}
	if err := db.WithContext(ctx).
		Table("knowledges").
		Select("id, title, file_name, folder_path, channel, updated_at, metadata").
		Where("id IN ? AND deleted_at IS NULL", ids).
		Find(&rows).Error; err != nil {
		return nil
	}
	out := make(map[string]*imKnowledgeEvidenceMeta, len(rows))
	for _, r := range rows {
		m := &imKnowledgeEvidenceMeta{
			ID:         r.ID,
			Title:      strings.TrimSpace(r.Title),
			FileName:   strings.TrimSpace(r.FileName),
			FolderPath: strings.TrimSpace(r.FolderPath),
			Channel:    strings.TrimSpace(r.Channel),
			UpdatedAt:  r.UpdatedAt,
		}
		if len(r.Metadata) > 0 {
			var kv map[string]any
			if json.Unmarshal(r.Metadata, &kv) == nil {
				if u, ok := kv["source_url"].(string); ok {
					m.SourceURL = strings.TrimSpace(u)
				}
				if ts, ok := kv["source_updated_at"].(string); ok {
					if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(ts)); err == nil {
						m.SourceUpdatedAt = parsed
					}
				}
			}
		}
		out[r.ID] = m
	}
	return out
}

func isHistoricalTicketDoc(name string) bool {
	lower := strings.ToLower(name)
	if !(strings.HasSuffix(lower, ".xls") || strings.HasSuffix(lower, ".xlsx") || strings.HasSuffix(lower, ".csv")) {
		return false
	}
	for _, kw := range []string{"故障单", "任务单", "问题收集", "问题汇总", "工单"} {
		if strings.Contains(name, kw) {
			return true
		}
	}
	return false
}

func stripTrailingEmptySourceLine(answer string) string {
	lines := strings.Split(strings.TrimRight(answer, " \t\r\n"), "\n")
	for len(lines) > 0 {
		last := strings.TrimSpace(lines[len(lines)-1])
		clean := strings.Trim(last, "*`_- ")
		if clean == "" || clean == "来源:" || clean == "来源：" || clean == "参考来源:" || clean == "参考来源：" {
			lines = lines[:len(lines)-1]
			continue
		}
		break
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func formatIMEvidenceOverlay(answer string, refs []imDedupedRef, now time.Time) string {
	trimmed := stripTrailingEmptySourceLine(answer)
	if trimmed == "" {
		return answer
	}

	var header string
	if len(refs) == 0 {
		header = "🔴 **知识库未命中相关文档**（以下仅为通用参考建议，切勿直接照搬命令或参数）"
	} else {
		top := refs[0]
		topScore := top.Score
		var warnTags []string
		if top.Meta != nil {
			docTime := top.Meta.SourceUpdatedAt
			if docTime.IsZero() {
				docTime = top.Meta.UpdatedAt
			}
			if !docTime.IsZero() && now.Sub(docTime) > imEvidenceOutdatedThreshold {
				warnTags = append(warnTags, "⚠️ 主参考文档超过2年未更新，请核实")
			}
		}
		displayName := top.Title
		if top.Meta != nil && top.Meta.FileName != "" {
			displayName = top.Meta.FileName
		} else if top.Meta != nil && top.Meta.Title != "" {
			displayName = top.Meta.Title
		}
		if isHistoricalTicketDoc(displayName) {
			warnTags = append(warnTags, "⚠️ 主参考来自历史工单，仅作排查线索")
		}
		warnSuffix := ""
		if len(warnTags) > 0 {
			warnSuffix = "；" + strings.Join(warnTags, "；")
		}
		switch {
		case topScore >= imEvidenceHighScoreThreshold:
			header = fmt.Sprintf("🟢 **知识库直接命中**（最高相关度 %.2f%s）", topScore, warnSuffix)
		case topScore >= imEvidenceMidScoreThreshold:
			header = fmt.Sprintf("🟡 **知识库部分匹配**（最高相关度 %.2f，动手前请先核对版本与现场是否一致%s）", topScore, warnSuffix)
		default:
			header = fmt.Sprintf("🔴 **知识库弱匹配**（最高相关度 %.2f，以下内容仅供参考，请务必先在现场核验%s）", topScore, warnSuffix)
		}
	}

	var sb strings.Builder
	sb.WriteString(header)
	sb.WriteString("\n\n")
	sb.WriteString(trimmed)
	return sb.String()
}
