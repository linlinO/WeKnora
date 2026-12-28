package wecomdriveim

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
)

func reply(w http.ResponseWriter, result any) {
	b, _ := json.Marshal(result)
	inner, _ := json.Marshal(map[string]any{"result": string(b)})
	_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "results_json": string(inner)})
}
func testConnector(server *httptest.Server) *Connector {
	c := NewConnector(func(context.Context, string) (string, string, error) { return "bot", "secret", nil })
	c.makeClient = func(id, secret string) *apiClient {
		return &apiClient{http: server.Client(), base: server.URL, token: "test-token", botID: id, secret: secret}
	}
	return c
}
func testConfig() *types.DataSourceConfig {
	return &types.DataSourceConfig{Settings: map[string]any{"im_channel_id": "connection", "directories": []Directory{{Source: "root", Target: "故障报告"}, {Source: "month", Target: "故障报告/2026年10月"}}}}
}

func TestScopedPaginatedSyncAndOverlap(t *testing.T) {
	searches, reads := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Payload string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		var req map[string]any
		_ = json.Unmarshal([]byte(env.Payload), &req)
		switch r.URL.Path {
		case "/cli/disk/files/get":
			f := file{ID: "root", SpaceID: "space", Path: "我的空间/故障报告", Type: "folder"}
			if req["file_id"] == "month" {
				f.ID = "month"
				f.Path += "/2026年10月"
			}
			reply(w, map[string]any{"file": f})
		case "/cli/disk/files/search":
			searches++
			if req["search_type"] != "file" || req["keywords"] != nil {
				t.Error("inventory must not be title or recent-file search")
			}
			f := file{ID: "1", DocID: "a1_report", SpaceID: "space", Path: "我的空间/故障报告/2026年10月/报告", Name: "报告", Type: "smartpage"}
			if req["cursor"] == "" {
				outside := f
				outside.ID = "2"
				outside.Path = "我的空间/故障报告旧/报告"
				reply(w, map[string]any{"files": []file{f, outside}, "has_more": true, "next_cursor": "p2"})
			} else {
				otherSpace := f
				otherSpace.ID = "3"
				otherSpace.SpaceID = "other"
				reply(w, map[string]any{"files": []file{f, otherSpace}})
			}
		case "/cli/smartpage/pages/get":
			reads++
			if req["page_id"] == nil {
				reply(w, map[string]any{"pages": []any{map[string]string{"page_id": "p", "page_title": "报告"}}})
			} else {
				body, _ := json.Marshal("## 原因\n\n数据库权限不足\n\n| 措施 | 结果 |\n| --- | --- |\n| 授权 | 已恢复 |")
				reply(w, map[string]any{"pages": []any{map[string]string{"page_id": "p", "content_file_inner": string(body)}}})
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	items, e := testConnector(server).FetchAll(context.Background(), testConfig(), nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(items) != 1 || searches != 2 || reads != 2 {
		t.Fatalf("items=%d searches=%d reads=%d", len(items), searches, reads)
	}
	if items[0].FileName != "故障报告/2026年10月/报告.md" || items[0].ExternalID != "a1_report" || !strings.Contains(string(items[0].Content), "\n\n数据库权限不足") {
		t.Fatalf("unexpected result: %#v", items[0])
	}
}
func TestIncompleteInventoryAbortsBeforeIngest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/get") {
			reply(w, map[string]any{"file": file{ID: "root", SpaceID: "s", Path: "root", Type: "folder"}})
		} else {
			reply(w, map[string]any{"has_more": true, "next_cursor": "repeat"})
		}
	}))
	defer server.Close()
	h := &collector{}
	_, err := testConnector(server).FetchStream(context.Background(), testConfig(), nil, h)
	if err == nil || len(h.items) != 0 {
		t.Fatalf("incomplete inventory must fail before any writes: %v", err)
	}
}
func TestConflictingTargetsAndBoundary(t *testing.T) {
	f := file{SpaceID: "s", Path: "r/month/report"}
	rs := []root{{Directory: Directory{Target: "A"}, File: file{SpaceID: "s", Path: "r"}}, {Directory: Directory{Target: "B"}, File: file{SpaceID: "s", Path: "r/month"}}}
	if _, _, e := destination(f, rs); e == nil {
		t.Fatal("conflicting mappings accepted")
	}
	for _, p := range []string{"r2/report", "r/../escape"} {
		f.Path = p
		d, _, e := destination(f, rs)
		if d != "" && e == nil {
			t.Fatalf("outside path accepted: %s", p)
		}
	}
}
func TestReadFailureIsPerDocumentAndDoesNotLeakPayload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cli/disk/files/get":
			reply(w, map[string]any{"file": file{ID: "root", SpaceID: "s", Path: "r", Type: "folder"}})
		case "/cli/disk/files/search":
			reply(w, map[string]any{"files": []file{{ID: "f", DocID: "a1_d", SpaceID: "s", Path: "r/report", Name: "report", Type: "smartpage"}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 851008, "errmsg": "secret-token sensitive-identity"})
		}
	}))
	defer server.Close()
	cfg := testConfig()
	cfg.Settings["directories"] = []Directory{{Source: "root", Target: "target"}}
	items, e := testConnector(server).FetchAll(context.Background(), cfg, nil)
	if e != nil || len(items) != 1 {
		t.Fatalf("%v %#v", e, items)
	}
	if len(items[0].Content) > 0 || items[0].URL != "" || !strings.Contains(items[0].Metadata["error"], "851008") || strings.Contains(items[0].Metadata["error"], "secret") {
		t.Fatal("unsafe failure item")
	}
}
func TestReportContentPreservesEscapesAndTable(t *testing.T) {
	original := "# 原因\n\n代码 `\\n` 应保持字面值\n<table><tr><th>措施</th><th>状态</th></tr><tr><td>授权</td><td>已恢复</td></tr></table>"
	quoted, _ := json.Marshal(original)
	got, e := normalizeMarkdown(string(quoted))
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"# 原因\n", "`\\n`", "措施", "状态", "授权", "已恢复"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lost content %q in %s", want, got)
		}
	}
	if strings.Contains(got, "<table") || !strings.Contains(got, "|") {
		t.Fatal("table relationships lost")
	}
	raw, _ := json.Marshal(map[string]string{"content": base64.StdEncoding.EncodeToString([]byte(original)), "content_encoding": "base64"})
	content, e := savedContent(raw)
	if e != nil || content != original {
		t.Fatalf("large content: %v", e)
	}
}
func TestAuthRefreshAndLongTaskProtocol(t *testing.T) {
	auth, calls, polls := 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/aibot/cli/get_cli_config":
			auth++
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "token": "renewed"})
		case "/cli/doc/contents/get":
			calls++
			if calls == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 853004})
				return
			}
			inner, _ := json.Marshal(map[string]any{"taskid": "task", "poll_mode": 0})
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "results_json": string(inner)})
		case "/cli/task/query":
			polls++
			var env struct {
				Payload string `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&env)
			var req map[string]string
			_ = json.Unmarshal([]byte(env.Payload), &req)
			if req["method"] != "PollClawLongTask" {
				t.Error("invalid poll envelope")
			}
			b, _ := json.Marshal(map[string]string{"content": "报告"})
			inner, _ := json.Marshal(map[string]any{"result": string(b), "long_task_poll": map[string]bool{"done": true}})
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "results_json": string(inner)})
		}
	}))
	defer server.Close()
	c := &apiClient{http: server.Client(), base: server.URL, token: "expired", botID: "bot", secret: "secret"}
	var out map[string]string
	e := c.call(context.Background(), "/doc/contents/get", map[string]string{"docid": "d"}, &out)
	if e != nil || out["content"] != "报告" || auth != 1 || calls != 2 || polls != 1 {
		t.Fatalf("err=%v auth=%d calls=%d polls=%d", e, auth, calls, polls)
	}
}

func TestWecomDriveIMIncrementalSkipsUnchangedAndShortCircuitsQuota(t *testing.T) {
	docCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Payload string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		var req map[string]any
		_ = json.Unmarshal([]byte(env.Payload), &req)
		switch r.URL.Path {
		case "/cli/disk/files/get":
			reply(w, map[string]any{"file": file{ID: "root", SpaceID: "s", Path: "r", Type: "folder"}})
		case "/cli/disk/files/search":
			reply(w, map[string]any{"files": []file{
				{ID: "1", DocID: "w3_1", SpaceID: "s", Path: "r/r1", Name: "r1", Type: "word", Updated: "2026-12-24 00:01:00"},
				{ID: "2", DocID: "w3_2", SpaceID: "s", Path: "r/r2", Name: "r2", Type: "word", Updated: "2026-12-24 00:02:00"},
				{ID: "3", DocID: "w3_3", SpaceID: "s", Path: "r/r3", Name: "r3", Type: "word", Updated: "2026-12-24 00:03:00"},
			}})
		case "/cli/doc/contents/get":
			docCalls++
			if req["docid"] == "w3_1" {
				reply(w, map[string]any{"content": "ok-body"})
				return
			}
			if req["docid"] == "w3_2" {
				inner, _ := json.Marshal(map[string]any{"error": map[string]any{"code": 640459}})
				_ = json.NewEncoder(w).Encode(map[string]any{"errcode": 0, "results_json": string(inner)})
				return
			}
			t.Fatalf("w3_3 must short-circuit after 640459")
		}
	}))
	defer server.Close()
	cfg := testConfig()
	cfg.Settings["directories"] = []Directory{{Source: "root", Target: "target"}}

	h1 := &collector{}
	cur1, err := testConnector(server).FetchStream(context.Background(), cfg, nil, h1)
	if err != nil {
		t.Fatal(err)
	}
	if docCalls != 2 {
		t.Fatalf("round1 docCalls=%d want 2", docCalls)
	}
	if len(h1.items) != 3 || !strings.Contains(h1.items[1].Metadata["error"], "640459") || !strings.Contains(h1.items[2].Metadata["error"], "640459") {
		t.Fatalf("unexpected round1 items: %#v", h1.items)
	}

	// Round 2 with cur1: w3_1 skips /doc/contents/get completely; only w3_2 hits API before short-circuiting w3_3.
	docCalls = 0
	h2 := &collector{}
	_, err = testConnector(server).FetchStream(context.Background(), cfg, cur1, h2)
	if err != nil {
		t.Fatal(err)
	}
	if docCalls != 1 {
		t.Fatalf("round2 docCalls=%d want 1 (w3_1 must be skipped by cursor)", docCalls)
	}
	if h2.items[0].Metadata["unchanged_by_cursor"] != "true" {
		t.Fatalf("expected w3_1 to be marked unchanged_by_cursor, got %#v", h2.items[0].Metadata)
	}
}
