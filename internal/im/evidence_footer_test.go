package im

import (
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestFormatIMEvidenceOverlay_ConfidenceAndSources(t *testing.T) {
	now := time.Date(2026, 12, 28, 14, 0, 0, 0, time.FixedZone("CST", 8*3600))

	// 1. High confidence with fresh doc + old historical ticket doc
	refs := []imDedupedRef{
		{
			KnowledgeID: "k1",
			Title:       "xnorth_alib运维手册.pdf",
			Score:       0.985,
			Meta: &imKnowledgeEvidenceMeta{
				FileName:   "xnorth_alib运维手册.pdf",
				FolderPath: "维护手册/北向",
				UpdatedAt:  time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC),
			},
		},
		{
			KnowledgeID: "k2",
			Title:       "2022年软件故障单.xls",
			Score:       0.61,
			Meta: &imKnowledgeEvidenceMeta{
				FileName:        "2022年软件故障单.xls",
				FolderPath:      "维护手册/历史",
				SourceUpdatedAt: time.Date(2022, 11, 1, 0, 0, 0, 0, time.UTC),
			},
		},
	}
	got := formatIMEvidenceOverlay("这是回答正文。\n\n来源：", refs, now)
	require.Contains(t, got, "🟢 **知识库直接命中**（最高相关度 0.98）")
	require.NotContains(t, got, "📚 **参考来源**")
	require.NotContains(t, got, "来源：")

	// 1b. Outdated historical ticket as top source triggers inline warning in header (still no bottom list)
	oldTicket := formatIMEvidenceOverlay("排查线索。", refs[1:], now)
	require.Contains(t, oldTicket, "🟡 **知识库部分匹配**")
	require.Contains(t, oldTicket, "⚠️ 主参考文档超过2年未更新")
	require.Contains(t, oldTicket, "⚠️ 主参考来自历史工单")
	require.NotContains(t, oldTicket, "📚 **参考来源**")

	// 2. Medium confidence
	mid := formatIMEvidenceOverlay("部分匹配回答。", []imDedupedRef{{KnowledgeID: "k3", Title: "手册.docx", Score: 0.55}}, now)
	require.Contains(t, mid, "🟡 **知识库部分匹配**")
	require.NotContains(t, mid, "📚 **参考来源**")

	// 3. No references -> explicit miss warning
	miss := formatIMEvidenceOverlay("通用建议。", nil, now)
	require.Contains(t, miss, "🔴 **知识库未命中相关文档**")
	require.NotContains(t, miss, "📚 **参考来源**")
}

func TestDedupeIMReferencesKeepsHighestScorePerDoc(t *testing.T) {
	refs := []*types.SearchResult{
		{KnowledgeID: "a", KnowledgeTitle: "DocA", Score: 0.4},
		{KnowledgeID: "b", KnowledgeTitle: "DocB", Score: 0.9},
		{KnowledgeID: "a", KnowledgeTitle: "DocA", Score: 0.95},
	}
	got := dedupeIMReferences(refs)
	require.Len(t, got, 2)
	require.Equal(t, "a", got[0].KnowledgeID)
	require.InDelta(t, 0.95, got[0].Score, 1e-6)
	require.Equal(t, "b", got[1].KnowledgeID)
}

func TestCollectIMToolResultReferences_SearchAndReadDocument(t *testing.T) {
	var refs []*types.SearchResult
	collectIMToolResultReferences(&refs, "search_knowledge", map[string]interface{}{
		"results": []interface{}{
			map[string]interface{}{
				"knowledge_id":       "kn-1",
				"knowledge_title":    "设备路径与模型继承链数据刷新手册.pdf",
				"knowledge_filename": "设备路径与模型继承链数据刷新手册.pdf",
				"score":              0.92,
				"content":            "刷新步骤...",
			},
		},
	})
	// read_document on the same doc should preserve search_knowledge's exact score.
	collectIMToolResultReferences(&refs, "read_document", map[string]interface{}{
		"knowledge_id":    "kn-1",
		"knowledge_title": "设备路径与模型继承链数据刷新手册.pdf",
	})
	// read_document on another doc not in search_knowledge still gets recorded.
	collectIMToolResultReferences(&refs, "read_document", map[string]interface{}{
		"knowledge_id":    "kn-2",
		"knowledge_title": "补充手册.pdf",
	})

	deduped := dedupeIMReferences(refs)
	require.Len(t, deduped, 2)
	require.Equal(t, "kn-1", deduped[0].KnowledgeID)
	require.InDelta(t, 0.92, deduped[0].Score, 1e-6)
	require.Equal(t, "kn-2", deduped[1].KnowledgeID)
}
