package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/cliagent"
	"github.com/Tencent/WeKnora/internal/clisidecar"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/models/chat"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

type fakeCLIAgentChat struct {
	t      *testing.T
	mcpSrv *httptest.Server
}

func (f *fakeCLIAgentChat) Chat(context.Context, []chat.Message, *chat.ChatOptions) (*types.ChatResponse, error) {
	return &types.ChatResponse{Content: "ok"}, nil
}
func (f *fakeCLIAgentChat) ChatStream(context.Context, []chat.Message, *chat.ChatOptions) (<-chan types.StreamResponse, error) {
	return nil, nil
}
func (f *fakeCLIAgentChat) GetModelName() string            { return "gpt-5.4" }
func (f *fakeCLIAgentChat) GetModelID() string              { return "cli-model-1" }
func (f *fakeCLIAgentChat) CLIAgentProvider() string        { return "codex" }
func (f *fakeCLIAgentChat) CLIAgentModel() string           { return "gpt-5.4" }
func (f *fakeCLIAgentChat) CLIAgentReasoningEffort() string { return "" }
func (f *fakeCLIAgentChat) RunCLIAgent(_ context.Context, req clisidecar.AgentRunRequest, onEvent func(clisidecar.AgentStreamEvent)) error {
	onEvent(clisidecar.AgentStreamEvent{Type: "thinking", Content: "checking disk"})
	// Callback into the ephemeral WeKnora MCP bridge just like codex/agy/claude would.
	pathIdx := strings.Index(req.MCPURL, "/internal/cli-mcp/")
	if pathIdx < 0 {
		f.t.Fatalf("expected MCPURL containing /internal/cli-mcp/, got %q", req.MCPURL)
	}
	target := f.mcpSrv.URL + req.MCPURL[pathIdx:]
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mock_readonly_ssh","arguments":{"command":"df -h"}}}`
	httpReq, _ := http.NewRequest(http.MethodPost, target, bytes.NewBufferString(body))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+req.MCPToken)
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		f.t.Fatalf("MCP bridge returned %d", resp.StatusCode)
	}
	onEvent(clisidecar.AgentStreamEvent{Type: "answer_delta", Content: "Disk usage is normal."})
	onEvent(clisidecar.AgentStreamEvent{Type: "usage", Usage: &clisidecar.UsageInfo{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}})
	onEvent(clisidecar.AgentStreamEvent{Type: "done", Content: "Disk usage is normal."})
	return nil
}

type mockReadonlyTool struct{}

func (m *mockReadonlyTool) Name() string        { return "mock_readonly_ssh" }
func (m *mockReadonlyTool) Description() string { return "mock ssh" }
func (m *mockReadonlyTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}}}`)
}
func (m *mockReadonlyTool) Execute(_ context.Context, _ json.RawMessage) (*types.ToolResult, error) {
	return &types.ToolResult{Success: true, Output: "/dev/sda1 20%"}, nil
}

func TestExecuteCLIAgentWithReverseMCP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/internal/cli-mcp/:token", cliagent.DefaultMCPBridge().HandleHTTP)
	ts := httptest.NewServer(r)
	defer ts.Close()

	reg := tools.NewToolRegistry()
	reg.RegisterTool(&mockReadonlyTool{})

	bus := event.NewEventBus()
	var mu sync.Mutex
	seen := map[event.EventType]int{}
	for _, et := range []event.EventType{
		event.EventAgentThought,
		event.EventAgentToolCall,
		event.EventAgentToolResult,
		event.EventAgentFinalAnswer,
		event.EventAgentComplete,
	} {
		bus.On(et, func(_ context.Context, ev event.Event) error {
			mu.Lock()
			seen[ev.Type]++
			mu.Unlock()
			return nil
		})
	}

	eng := NewAgentEngine(
		&types.AgentConfig{MaxIterations: 5, AllowedTools: []string{"mock_readonly_ssh"}},
		&fakeCLIAgentChat{t: t, mcpSrv: ts},
		reg,
		bus,
		nil,
		nil,
		"sess-1",
		"",
	)
	state, err := eng.Execute(context.Background(), "sess-1", "msg-1", "check disk", nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !state.IsComplete || state.FinalAnswer != "Disk usage is normal." {
		t.Fatalf("unexpected state: %+v", state)
	}
	if len(state.RoundSteps) != 1 || len(state.RoundSteps[0].ToolCalls) != 1 {
		t.Fatalf("expected 1 round step with 1 tool call, got %+v", state.RoundSteps)
	}
	if state.TurnUsage.TotalTokens != 15 {
		t.Fatalf("expected total tokens 15, got %d", state.TurnUsage.TotalTokens)
	}
	for _, et := range []event.EventType{
		event.EventAgentThought,
		event.EventAgentToolCall,
		event.EventAgentToolResult,
		event.EventAgentFinalAnswer,
		event.EventAgentComplete,
	} {
		if seen[et] == 0 {
			t.Fatalf("expected event %s to be emitted", et)
		}
	}
}
