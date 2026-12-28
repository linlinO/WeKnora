package wecomdrive

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestReadSpreadsheetsAndSmartRecords(t *testing.T) {
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/get":
			kind := p["file_id"].(string)
			return map[string]any{"file": diskItem{ID: kind, Type: kind, Name: "业务表", DocID: "online-" + kind}}
		case "/sheet/get":
			require.Equal(t, "online-sheet", p["docid"])
			return map[string]any{"sheets": []map[string]any{
				{"sheet_id": "A", "title": "一月", "data_range": "A1:B2"},
				{"sheet_id": "B", "title": "二月", "data_range": "A1:B2"},
			}}
		case "/sheet/ranges/get":
			require.Equal(t, "online-sheet", p["docid"])
			require.Equal(t, "csv", p["mode"])
			require.Equal(t, "A1:B2", p["range"])
			if p["sheet_id"] == "A" {
				return map[string]string{"content": "name,total\nJane,8"}
			}
			return map[string]string{"file_path": "name,total\nJane,11"}
		case "/smartsheet/get":
			require.Equal(t, "online-smartsheet", p["docid"])
			return map[string]any{"sheets": []map[string]any{
				{"sheet_id": "dash", "title": "图表", "type": "dashboard"},
				{"sheet_id": "f", "title": "订单", "type": "smartsheet", "field_count": 150},
			}}
		case "/smartsheet/records/list":
			require.Equal(t, "online-smartsheet", p["docid"])
			require.Equal(t, "f", p["sheet_id"])
			require.Equal(t, "records", p["type"])
			require.Equal(t, "field_title", p["key_type"])
			require.Equal(t, float64(66), p["limit"])
			if p["cursor"] == nil {
				return map[string]any{
					"records": []map[string]any{{"values": map[string]any{
						"数量": 3, "附件": []any{map[string]string{"title": "示例.pdf", "fileUrl": "private-url"}},
						"员工": []any{map[string]string{"userName": "Jane", "userId": "private-id"}},
						"完成": false,
					}}},
					"has_more": true, "next_cursor": "2",
				}
			}
			require.Equal(t, "2", p["cursor"])
			return map[string]any{"records": []map[string]any{{"values": map[string]any{
				"分类": []any{map[string]string{"text": "文本"}, map[string]string{"text": "选项"}},
			}}}}
		}
		t.Fatalf("unexpected request %s", endpoint)
		return nil
	})
	items, err := c.FetchAll(t.Context(), config(), []string{"sheet:sheet", "smartsheet:smartsheet"})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "业务表.md", items[0].FileName)
	require.Equal(t, "## 一月\n\nname,total\nJane,8\n\n## 二月\n\nname,total\nJane,11\n\n", string(items[0].Content))
	text := string(items[1].Content)
	for _, want := range []string{"## 订单", "数量: 3", "附件: 示例.pdf", "员工: Jane", "完成: false", "分类: 文本, 选项"} {
		require.Contains(t, text, want)
	}
	require.NotContains(t, text, "private")
	require.NotContains(t, text, "图表")
}

func TestIncompleteWorkbookIsNotEmitted(t *testing.T) {
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/get":
			return map[string]any{"file": diskItem{ID: "s", Type: "smartsheet", Name: "Sheet", DocID: "123"}}
		case "/smartsheet/get":
			return map[string]any{"sheets": []map[string]string{{"sheet_id": "A", "type": "smartsheet"}}}
		case "/smartsheet/records/list":
			if p["cursor"] != nil {
				return map[string]any{"errcode": 538005, "errmsg": "private"}
			}
			return map[string]any{
				"records":  []map[string]any{{"values": map[string]any{"field": "partial"}}},
				"has_more": true, "next_cursor": "next",
			}
		}
		t.Fatalf("unexpected request %s", endpoint)
		return nil
	})
	items, cur, err := c.FetchIncremental(t.Context(), config("smartsheet:s"), nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Empty(t, items[0].Content)
	require.Empty(t, items[0].URL)
	require.Contains(t, items[0].Metadata["error"], "538005")
	require.NotContains(t, items[0].Metadata["error"], "private")
	require.Empty(t, cur.ConnectorCursor)
}

func TestDriveContentLimitsAndEncodings(t *testing.T) {
	t.Setenv("MAX_FILE_SIZE_MB", "1")
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/get":
			id := p["file_id"].(string)
			file := diskItem{ID: id, Name: "资料.txt", Type: "file"}
			if id == "large" {
				file.Size = 2 << 20
			}
			if id == "d" {
				file.Type = "word"
				file.DocID = "doc-id"
				file.Name = "A/B"
			}
			return map[string]any{"file": file}
		case "/doc/contents/get":
			return map[string]any{"file_path": map[string]any{"content": "IyBUaXRsZQ==", "content_encoding": "base64"}}
		case "/disk/files/download":
			switch p["file_id"] {
			case "invalid":
				return map[string]string{"file_path": "!!"}
			case "short":
				return map[string]any{"file_content": "unexpected", "size": 1}
			case "base64":
				return map[string]any{"file_path": "cGxhaW4=", "size": 5}
			case "text":
				return map[string]any{"file_path": map[string]string{"content": "原文", "content_encoding": "utf-8"}}
			case "overflow":
				return map[string]any{"file_content": strings.Repeat("x", (1<<20)+1)}
			}
		}
		t.Fatalf("unexpected request %s %v", endpoint, p)
		return nil
	})
	cfg := config("file:large", "file:overflow", "file:invalid", "file:short", "file:base64", "file:text", "doc:d")
	items, cur, err := c.FetchIncremental(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Len(t, items, 7)
	require.Equal(t, "wecom_drive_file_too_large", items[0].Metadata["error_reason_code"])
	require.Equal(t, "wecom_drive_file_too_large", items[1].Metadata["error_reason_code"])
	for i := range 4 {
		require.NotEmpty(t, items[i].Metadata["error"], fmt.Sprint(i))
		require.Empty(t, items[i].Content)
	}
	require.Equal(t, "plain", string(items[4].Content))
	require.Equal(t, "原文", string(items[5].Content))
	require.Equal(t, "A_B.md", items[6].FileName)
	require.Equal(t, "# Title", string(items[6].Content))
	require.Len(t, cur.ConnectorCursor, 3)
}

func TestWecomDriveClassifiesKnownAPIErrors(t *testing.T) {
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/get":
			id, _ := p["file_id"].(string)
			return map[string]any{"file": diskItem{ID: id, Type: "word", Name: id, DocID: "w3_" + id}}
		case "/doc/contents/get":
			switch p["docid"] {
			case "w3_notjoined":
				return map[string]any{"error": map[string]any{"code": 640008, "message": "not joined"}}
			case "w3_dailylimit":
				return map[string]any{"error": map[string]any{"code": 640459, "message": "daily limit"}}
			case "w3_authexpired":
				return map[string]any{"error": map[string]any{"code": 850003, "message": "auth expired"}}
			}
		}
		t.Fatalf("unexpected request %s %v", endpoint, p)
		return nil
	})
	items, _, err := c.FetchIncremental(t.Context(), config("doc:notjoined", "doc:authexpired", "doc:dailylimit"), nil)
	require.NoError(t, err)
	require.Len(t, items, 3)
	require.Equal(t, "wecom_drive_doc_not_joined", items[0].Metadata["error_reason_code"])
	require.Contains(t, items[0].Metadata["error_reason"], "640008")
	require.Equal(t, "wecom_drive_auth_expired", items[1].Metadata["error_reason_code"])
	require.Contains(t, items[1].Metadata["error_reason"], "850003")
	require.Equal(t, "wecom_drive_daily_limit_exceeded", items[2].Metadata["error_reason_code"])
	require.Contains(t, items[2].Metadata["error_reason"], "640459")
}

func TestOnlineDocSkipsByUpdateTimeAndShortCircuitsOnDailyQuota(t *testing.T) {
	docCalls := 0
	fileDownloads := 0
	updated := "2026-12-24 00:01:00"
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/list":
			return map[string]any{"files": []diskItem{
				{ID: "d1", Type: "word", FolderID: "f1", Name: "Doc1", DocID: "w3_d1", Updated: updated},
				{ID: "d2", Type: "word", FolderID: "f1", Name: "Doc2", DocID: "w3_d2", Updated: "2026-12-24 00:02:00"},
				{ID: "d3", Type: "word", FolderID: "f1", Name: "Doc3", DocID: "w3_d3", Updated: "2026-12-24 00:03:00"},
				{ID: "p1", Type: "file", FolderID: "f1", Name: "Manual.pdf", Size: 4, Updated: "2026-12-24 00:04:00"},
			}}
		case "/doc/contents/get":
			docCalls++
			switch p["docid"] {
			case "w3_d1":
				return map[string]any{"content": "doc1-body-" + updated}
			case "w3_d2":
				return map[string]any{"error": map[string]any{"code": 640459, "message": "daily limit"}}
			default:
				t.Fatalf("must short-circuit %v after 640459", p["docid"])
			}
		case "/disk/files/download":
			fileDownloads++
			return map[string]any{"file_content": "%PDF", "size": 4}
		}
		t.Fatalf("unexpected endpoint %s %v", endpoint, p)
		return nil
	})
	cfg := config("folder:f1")

	// Round 1: d1 succeeds, d2 hits 640459, d3 short-circuits with 0 API calls, p1 still downloads.
	items, cur, err := c.FetchIncremental(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Len(t, items, 4)
	require.Equal(t, 2, docCalls, "only d1 and d2 should hit /doc/contents/get; d3 must short-circuit")
	require.Equal(t, 1, fileDownloads, "uploaded PDF must still download after online-doc 640459")
	require.Equal(t, "wecom_drive_daily_limit_exceeded", items[1].Metadata["error_reason_code"])
	require.Equal(t, "wecom_drive_daily_limit_exceeded", items[2].Metadata["error_reason_code"])
	require.Equal(t, "%PDF", string(items[3].Content))

	// Round 2 (same update_time): d1 and p1 are skipped via cursor without calling /doc/contents/get or /disk/files/download.
	docCalls = 0
	fileDownloads = 0
	items2, cur2, err := c.FetchIncremental(t.Context(), cfg, cur)
	require.NoError(t, err)
	require.Len(t, items2, 2, "only previously failed d2 and d3 should be retried")
	require.Equal(t, 1, docCalls, "d1 must be skipped; only d2 hits API before short-circuiting d3")
	require.Equal(t, 0, fileDownloads)

	// Round 3 (d1 updated): d1 re-fetches because update_time changed.
	updated = "2026-12-24 10:00:00"
	docCalls = 0
	items3, _, err := c.FetchIncremental(t.Context(), cfg, cur2)
	require.NoError(t, err)
	require.Len(t, items3, 3)
	require.Equal(t, "doc1-body-2026-12-24 10:00:00", string(items3[0].Content))
	require.Equal(t, 2, docCalls)
}

func TestEmptyWorkbookKeepsPreviousContent(t *testing.T) {
	for _, kind := range []string{"sheet", "smartsheet"} {
		t.Run(kind, func(t *testing.T) {
			empty := false
			c := mockDrive(t, func(endpoint string, _ map[string]any) any {
				switch endpoint {
				case "/disk/files/get":
					return map[string]any{"file": diskItem{ID: "1", Type: kind, Name: "Book", DocID: "doc-1"}}
				case "/sheet/get", "/smartsheet/get":
					return map[string]any{"sheets": []map[string]string{{"sheet_id": "a", "title": "Sales"}}}
				case "/sheet/ranges/get":
					if empty {
						return map[string]string{"content": "\r\n"}
					}
					return map[string]string{"content": "Revenue\n123"}
				case "/smartsheet/records/list":
					values := map[string]any{}
					if !empty {
						values["Revenue"] = 123
					}
					return map[string]any{"records": []map[string]any{{"values": values}}}
				}
				t.Fatal(endpoint)
				return nil
			})
			cfg := config(kind + ":1")
			items, initial, err := c.FetchIncremental(t.Context(), cfg, nil)
			require.NoError(t, err)
			require.Len(t, items, 1)
			require.Contains(t, string(items[0].Content), "123")
			empty = true
			items, next, err := c.FetchIncremental(t.Context(), cfg, initial)
			require.NoError(t, err)
			require.Len(t, items, 1)
			require.Empty(t, items[0].Content)
			require.NotEmpty(t, items[0].Metadata["error"])
			require.Equal(t, initial.ConnectorCursor, next.ConnectorCursor)
		})
	}
}

func TestDriveTruncatedDownloadRemainsRetryable(t *testing.T) {
	downloads := 0
	c := mockDrive(t, func(endpoint string, _ map[string]any) any {
		if endpoint == "/disk/files/list" {
			return map[string]any{"files": []diskItem{{
				ID: "a", FolderID: "f", Type: "file", Name: "data.csv", Size: 4, Updated: "2026-01-02 03:04:05",
			}}}
		}
		require.Equal(t, "/disk/files/download", endpoint)
		downloads++
		if downloads == 1 {
			return map[string]string{"file_path": "YWJj"}
		}
		return map[string]string{"file_content": "a,b\n"}
	})
	cfg := config("folder:f")
	items, cursor, err := c.FetchIncremental(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Empty(t, items[0].Content)
	require.Contains(t, items[0].Metadata["error"], "size mismatch")
	require.Empty(t, cursor.ConnectorCursor)

	items, cursor, err = c.FetchIncremental(t.Context(), cfg, cursor)
	require.NoError(t, err)
	require.Equal(t, 2, downloads)
	require.Len(t, items, 1)
	require.Equal(t, "a,b\n", string(items[0].Content))
	require.Contains(t, cursor.ConnectorCursor, "file:a")
}

func TestSeedBaselineCursorMetadataOnlyAndSubsequentIncrementalSkip(t *testing.T) {
	docUpdated := "2026-12-20 10:00:00"
	includeNewDoc := false
	contentCalls := 0
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/list":
			switch p["folder_id"] {
			case "sp1":
				return map[string]any{"files": []diskItem{
					{ID: "sub1", Type: "folder", FolderID: "sp1", Name: "手册"},
					{ID: "d1", Type: "word", FolderID: "sp1", Name: "安装指南", DocID: "w3_d1", Updated: docUpdated},
					{ID: "p1", Type: "file", FolderID: "sp1", Name: "架构图.pdf", Size: 128, Updated: "2026-12-19 09:00:00"},
				}}
			case "sub1":
				files := []diskItem{
					{ID: "s1", Type: "sheet", FolderID: "sub1", Name: "排班表", DocID: "w3_s1", Updated: "2026-12-18 08:00:00"},
					{ID: "notime", Type: "word", FolderID: "sub1", Name: "旧文档", DocID: "w3_old"},
				}
				if includeNewDoc {
					files = append(files, diskItem{
						ID: "d_new", Type: "word", FolderID: "sub1", Name: "新增文档", DocID: "w3_new", Updated: "2026-12-25 15:00:00",
					})
				}
				return map[string]any{"files": files}
			}
		case "/disk/files/get":
			require.Equal(t, "leaf1", p["file_id"])
			return map[string]any{"file": diskItem{
				ID: "leaf1", Type: "word", Name: "单独文档", DocID: "w3_leaf1", Updated: "2026-12-21 11:00:00",
			}}
		case "/doc/contents/get":
			contentCalls++
			return map[string]any{"content": "body-" + p["docid"].(string)}
		case "/sheet/get", "/smartsheet/get", "/disk/files/download":
			t.Fatalf("unexpected content fetch %s during seeded incremental check", endpoint)
		}
		t.Fatalf("unexpected endpoint %s %v", endpoint, p)
		return nil
	})
	cfg := config("space:sp1", "doc:leaf1")
	cfg.Settings = map[string]any{
		"wecom_names": map[string]any{
			"space:sp1": map[string]any{"name": "共享空间"},
		},
	}

	// Seed with an existing cursor entry for the doc lacking update_time, plus a stale key.
	old := &types.SyncCursor{
		LastSchemaHash: fmt.Sprintf("%x", sha256.Sum256([]byte("bot"))),
		ConnectorCursor: map[string]any{
			"doc:notime": "existing-content-hash",
			"doc:stale":  "stale-hash",
		},
	}

	seeded, summary, err := c.SeedBaselineCursor(t.Context(), cfg, old)
	require.NoError(t, err)
	require.Equal(t, 0, contentCalls, "SeedBaselineCursor must never call content APIs")
	require.Equal(t, 2, summary.DirectoriesVisited)
	require.Equal(t, 5, summary.TotalFiles)
	require.Equal(t, 4, summary.OnlineDocs)
	require.Equal(t, 1, summary.UploadedFiles)
	require.Equal(t, 4, summary.Seeded)
	require.Equal(t, 1, summary.PreservedWithoutTime)
	require.Equal(t, 0, summary.MissingUpdatedAt)
	require.Empty(t, summary.ListErrors)
	require.Equal(t, 5, summary.CursorEntriesAfter)
	require.NotContains(t, seeded.ConnectorCursor, "doc:stale")
	require.Equal(t, "existing-content-hash", seeded.ConnectorCursor["doc:notime"])

	// Subsequent incremental sync with no changes must skip every seeded file (only doc without update_time would read content).
	// Give doc:notime a matching content hash by checking only the 4 seeded items via updating doc:notime's expected content.
	// Wait: doc:notime has no update_time, so FetchIncremental will read doc:notime once; the 4 seeded items must make 0 calls.
	items, curAfter, err := c.FetchIncremental(t.Context(), cfg, seeded)
	require.NoError(t, err)
	require.Equal(t, 1, contentCalls, "only doc without update_time should be read; all 4 seeded items must be skipped")
	require.Len(t, items, 1)
	require.Equal(t, "wecom_drive:notime", items[0].ExternalID)

	// Next incremental sync with 1 updated doc + 1 brand-new doc must fetch ONLY those 2 (plus notime content-hash check).
	docUpdated = "2026-12-25 16:00:00"
	includeNewDoc = true
	contentCalls = 0
	items2, _, err := c.FetchIncremental(t.Context(), cfg, curAfter)
	require.NoError(t, err)
	require.Equal(t, 3, contentCalls, "should read updated d1, new d_new, and timeless notime (skipped by content hash)")
	require.Len(t, items2, 2, "only updated d1 and new d_new should be emitted")
	require.Equal(t, "wecom_drive:d_new", items2[0].ExternalID)
	require.Equal(t, "wecom_drive:d1", items2[1].ExternalID)
}

func TestExcludedExternalIDNeverResyncsEvenOnUpdateOrFullSync(t *testing.T) {
	docCalls := 0
	fileDownloads := 0
	c := mockDrive(t, func(endpoint string, p map[string]any) any {
		switch endpoint {
		case "/disk/files/list":
			return map[string]any{"files": []diskItem{
				{ID: "d_blocked", Type: "word", FolderID: "f1", Name: "过时手册", DocID: "w3_blocked", Updated: "2026-12-28 12:00:00"},
				{ID: "p_blocked", Type: "file", FolderID: "f1", Name: "旧工单.pdf", Size: 4, Updated: "2026-12-28 12:00:00"},
				{ID: "d_keep", Type: "word", FolderID: "f1", Name: "新版手册", DocID: "w3_keep", Updated: "2026-12-28 12:00:00"},
			}}
		case "/doc/contents/get":
			docCalls++
			require.Equal(t, "w3_keep", p["docid"], "blocked online doc must never be read")
			return map[string]any{"content": "fresh-manual"}
		case "/disk/files/download":
			fileDownloads++
			t.Fatalf("blocked uploaded file must never be downloaded: %v", p)
		}
		t.Fatalf("unexpected endpoint %s %v", endpoint, p)
		return nil
	})
	cfg := config("folder:f1")
	cfg.Settings = map[string]any{
		"excluded_external_ids": []any{"wecom_drive:d_blocked", "p_blocked"},
	}

	// Full sync (old = nil) must completely skip both blocked items and emit only d_keep.
	items, cur, err := c.FetchIncremental(t.Context(), cfg, nil)
	require.NoError(t, err)
	require.Equal(t, 1, docCalls)
	require.Equal(t, 0, fileDownloads)
	require.Len(t, items, 1)
	require.Equal(t, "wecom_drive:d_keep", items[0].ExternalID)
	require.NotContains(t, cur.ConnectorCursor, "doc:d_blocked")
	require.NotContains(t, cur.ConnectorCursor, "file:p_blocked")
}
