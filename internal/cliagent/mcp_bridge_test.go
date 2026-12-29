package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMCPBridgeLifecycleAndAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	bridge := &MCPBridge{}
	r := gin.New()
	r.POST("/internal/cli-mcp/:token", bridge.HandleHTTP)

	var calledWith string
	token, cleanup := bridge.Register(&MCPSession{
		RunCtx: context.Background(),
		Tools: []ToolSpec{
			{
				Name:        "ops_readonly_ssh",
				Description: "Run read-only SSH",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}}}`),
			},
		},
		Execute: func(_ context.Context, name string, args json.RawMessage) (string, error) {
			calledWith = name + ":" + string(args)
			return "ok-output", nil
		},
	})

	do := func(bearer string, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/internal/cli-mcp/"+token, bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// Reject wrong/missing bearer.
	if w := do("wrong", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}
	// Initialize.
	if w := do(token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`); w.Code != http.StatusOK {
		t.Fatalf("initialize expected 200, got %d: %s", w.Code, w.Body.String())
	}
	// tools/list.
	wList := do(token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if wList.Code != http.StatusOK || !bytes.Contains(wList.Body.Bytes(), []byte("ops_readonly_ssh")) {
		t.Fatalf("tools/list failed: %d %s", wList.Code, wList.Body.String())
	}
	// tools/call.
	wCall := do(token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ops_readonly_ssh","arguments":{"command":"df -h"}}}`)
	if wCall.Code != http.StatusOK || !bytes.Contains(wCall.Body.Bytes(), []byte("ok-output")) {
		t.Fatalf("tools/call failed: %d %s", wCall.Code, wCall.Body.String())
	}
	if calledWith != `ops_readonly_ssh:{"command":"df -h"}` {
		t.Fatalf("unexpected Execute call: %s", calledWith)
	}

	// Cleanup invalidates session.
	cleanup()
	if w := do(token, `{"jsonrpc":"2.0","id":4,"method":"ping"}`); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after cleanup, got %d", w.Code)
	}
}
