package wecomdriveim

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
)

type discoveryCollector struct {
	collector
	report types.SyncDiscoveryResult
}

func TestRateLimitBackoffAndCircuitBreaker(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		calls, waits := 0, []time.Duration{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if permanent || calls < 3 {
				_ = json.NewEncoder(w).Encode(map[string]int{"errcode": 850005})
				return
			}
			reply(w, map[string]string{"content": "正文"})
		}))
		c := &apiClient{http: server.Client(), base: server.URL, token: "test", sleep: func(ctx context.Context, d time.Duration) error { waits = append(waits, d); return nil }}
		var out map[string]string
		err := c.call(context.Background(), "/doc/contents/get", nil, &out)
		if calls != 3 || len(waits) != 2 || waits[0] != 30*time.Second || waits[1] != time.Minute {
			t.Fatalf("calls=%d waits=%v", calls, waits)
		}
		if permanent {
			if err == nil || !strings.Contains(err.Error(), "850005") {
				t.Fatalf("missing quota error: %v", err)
			}
			_ = c.call(context.Background(), "/doc/contents/get", nil, &out)
			if calls != 3 {
				t.Fatal("exhausted client repeatedly consumes quota")
			}
		} else if err != nil || out["content"] != "正文" {
			t.Fatalf("failed to recover: %v", err)
		}
		server.Close()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitContext(ctx, time.Minute); err == nil {
		t.Fatal("backoff ignores cancellation")
	}
}

func (h *discoveryCollector) ReportDiscovery(_ context.Context, r types.SyncDiscoveryResult) error {
	h.report = r
	return nil
}

func TestSupplementalSearchFindsAliasesAndHiddenPathsWithoutEscapingScope(t *testing.T) {
	queries := map[string]int{}
	reads := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Payload string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		var req map[string]any
		_ = json.Unmarshal([]byte(env.Payload), &req)
		f := func(id, doc, p string) file {
			return file{ID: id, DocID: doc, Name: doc, SpaceID: "s", Path: p, Type: "word"}
		}
		switch r.URL.Path {
		case "/cli/disk/files/get":
			reply(w, map[string]any{"file": file{ID: "root", SpaceID: "s", Path: "我的空间/故障报告", Type: "folder"}})
		case "/cli/disk/files/search":
			keyword := ""
			if ks, ok := req["keywords"].([]any); ok {
				if len(ks) != 1 {
					t.Error("keywords must be separate requests")
				}
				keyword = ks[0].(string)
			}
			queries[keyword]++
			switch keyword {
			case "":
				hidden := f("hidden-ref", "hidden", "无权限查看文件所在路径")
				hidden.SpaceID = ""
				unresolved := hidden
				unresolved.ID, unresolved.DocID, unresolved.Name = "unknown", "unknown", "unknown"
				reply(w, map[string]any{"files": []file{f("base", "base", "我的空间/故障报告/10月/base"), hidden, unresolved}})
			case "故障":
				if req["cursor"] == "" {
					reply(w, map[string]any{"files": []file{f("alias-base", "base", "我的空间/故障报告/10月/base"), f("new", "new", "我的空间/故障报告/11月/new")}, "has_more": true, "next_cursor": "page2"})
				} else {
					outside := f("other-space", "other-space", "我的空间/故障报告/11月/other-space")
					outside.SpaceID = "other"
					reply(w, map[string]any{"files": []file{outside, f("outside", "outside", "我的空间/故障报告旧/outside")}})
				}
			case "报告":
				reply(w, map[string]any{"files": []file{f("alias-new", "new", "我的空间/故障报告/11月/new")}})
			case "hidden":
				reply(w, map[string]any{"files": []file{f("located-ref", "hidden", "我的空间/故障报告/7月/hidden")}})
			case "unknown":
				reply(w, map[string]any{"files": []file{}})
			default:
				t.Errorf("unexpected lookup %q", keyword)
			}
		case "/cli/doc/contents/get":
			id := req["docid"].(string)
			reads[id]++
			reply(w, map[string]string{"content": "# 正文\n\n故障分析"})
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer server.Close()
	cfg := testConfig()
	cfg.Settings["directories"] = []Directory{{Source: "root", Target: "故障报告"}}
	cfg.Settings["search_keywords"] = []string{"故障", "报告", "故障", " "}
	h := &discoveryCollector{}
	_, err := testConnector(server).FetchStream(context.Background(), cfg, nil, h)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.items) != 3 || len(reads) != 3 || reads["hidden"] != 1 || reads["base"] != 1 || reads["new"] != 1 {
		t.Fatalf("items=%d reads=%v", len(h.items), reads)
	}
	if h.report.Complete || h.report.Matched != 3 || h.report.Recovered != 2 || h.report.Unlocated != 1 || h.report.Queries != 6 {
		t.Fatalf("bad discovery report: %+v", h.report)
	}
	if queries["报告"] != 1 || queries["故障"] != 2 || queries["hidden"] != 1 {
		t.Fatalf("queries=%v", queries)
	}
}

func TestSupplementalSearchFailureAbortsBeforeWriting(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/get") {
			reply(w, map[string]any{"file": file{ID: "root", SpaceID: "s", Path: "root", Type: "folder"}})
			return
		}
		var env struct {
			Payload string `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&env)
		if strings.Contains(env.Payload, "keywords") {
			reply(w, map[string]any{"has_more": true})
			return
		}
		reply(w, map[string]any{"files": []file{{ID: "f", DocID: "d", Type: "word", SpaceID: "s", Path: "root/report"}}})
	}))
	defer server.Close()
	cfg := testConfig()
	cfg.Settings["directories"] = []Directory{{Source: "root", Target: "target"}}
	cfg.Settings["search_keywords"] = []string{"report"}
	h := &collector{}
	_, err := testConnector(server).FetchStream(context.Background(), cfg, nil, h)
	if err == nil || len(h.items) != 0 {
		t.Fatalf("partial discovery wrote documents: %v", err)
	}
}

func TestCapabilityErrorsIdentifyOperationWithoutLeakingResponse(t *testing.T) {
	for _, code := range []int{850003, 640008} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"errcode": code, "errmsg": "secret-token sensitive-identity"})
		}))
		c := &apiClient{http: server.Client(), base: server.URL, token: "test"}
		var out map[string]any
		err := c.call(context.Background(), "/doc/contents/get", map[string]string{"docid": "doc"}, &out)
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "读取在线文档正文") || strings.Contains(err.Error(), "secret") {
			t.Fatalf("bad error: %v", err)
		}
	}
}
