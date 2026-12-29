package cliagent

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// ToolSpec defines one tool exposed through the ephemeral reverse MCP endpoint.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// MCPSession binds a single CLI agent run to its authorized WeKnora ToolRegistry.
// All executions run inside WeKnora-app under RunCtx so sshguard, credentials,
// and event emission stay completely inside the trusted server boundary.
type MCPSession struct {
	RunCtx  context.Context
	Tools   []ToolSpec
	Execute func(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// MCPBridge hosts ephemeral per-run HTTP JSON-RPC 2.0 MCP endpoints for weknora-cli-sidecar.
type MCPBridge struct {
	sessions sync.Map // token -> *MCPSession
}

var (
	defaultBridgeOnce sync.Once
	defaultBridge     *MCPBridge
)

// DefaultMCPBridge returns the process-wide MCPBridge singleton.
func DefaultMCPBridge() *MCPBridge {
	defaultBridgeOnce.Do(func() {
		defaultBridge = &MCPBridge{}
	})
	return defaultBridge
}

// Register creates a 256-bit random token bound to session and returns a cleanup func.
func (b *MCPBridge) Register(session *MCPSession) (string, func()) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	token := hex.EncodeToString(raw)
	b.sessions.Store(token, session)
	return token, func() {
		b.sessions.Delete(token)
	}
}

func (b *MCPBridge) lookup(token string) (*MCPSession, bool) {
	if token == "" {
		return nil, false
	}
	v, ok := b.sessions.Load(token)
	if !ok {
		return nil, false
	}
	s, ok := v.(*MCPSession)
	return s, ok && s != nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// HandleHTTP serves POST /internal/cli-mcp/:token using Streamable HTTP JSON-RPC 2.0.
func (b *MCPBridge) HandleHTTP(c *gin.Context) {
	pathToken := strings.TrimSpace(c.Param("token"))
	authHeader := c.GetHeader("Authorization")
	bearer, ok := strings.CutPrefix(authHeader, "Bearer ")
	if !ok || pathToken == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(bearer)), []byte(pathToken)) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	sess, exists := b.lookup(pathToken)
	if !exists {
		c.JSON(http.StatusNotFound, gin.H{"error": "mcp session not found or expired"})
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 4<<20))
	if err != nil {
		c.JSON(http.StatusBadRequest, rpcError(nil, -32700, "failed to read request body"))
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, rpcError(nil, -32700, "invalid JSON-RPC payload"))
		return
	}

	switch req.Method {
	case "initialize":
		c.JSON(http.StatusOK, rpcResult(req.ID, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities": map[string]any{
				"tools": map[string]bool{"listChanged": false},
			},
			"serverInfo": map[string]string{
				"name":    "weknora-cli-mcp-bridge",
				"version": "1.0.0",
			},
		}))
	case "notifications/initialized":
		c.Status(http.StatusAccepted)
	case "ping":
		c.JSON(http.StatusOK, rpcResult(req.ID, map[string]any{}))
	case "tools/list":
		c.JSON(http.StatusOK, rpcResult(req.ID, map[string]any{
			"tools": sess.Tools,
		}))
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			c.JSON(http.StatusOK, rpcError(req.ID, -32602, "invalid tools/call params"))
			return
		}
		if len(params.Arguments) == 0 {
			params.Arguments = json.RawMessage(`{}`)
		}
		// Run under the original agent request context (preserving opsinspect.TurnContext & tenant auth),
		// falling back to HTTP request cancellation if RunCtx is nil.
		execCtx := sess.RunCtx
		if execCtx == nil {
			execCtx = c.Request.Context()
		}
		out, execErr := sess.Execute(execCtx, params.Name, params.Arguments)
		if execErr != nil {
			c.JSON(http.StatusOK, rpcResult(req.ID, map[string]any{
				"isError": true,
				"content": []map[string]string{{"type": "text", "text": execErr.Error()}},
			}))
			return
		}
		c.JSON(http.StatusOK, rpcResult(req.ID, map[string]any{
			"isError": false,
			"content": []map[string]string{{"type": "text", "text": out}},
		}))
	default:
		c.JSON(http.StatusOK, rpcError(req.ID, -32601, "method not found: "+req.Method))
	}
}

func rpcResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
}

func rpcError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	}
}
