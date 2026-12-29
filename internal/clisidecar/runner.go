package clisidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Runner dispatches native CLI agent runs to codex, agy, or claude.
type Runner struct {
	authMgr *AuthManager
}

// NewRunner creates a Runner backed by authMgr.
func NewRunner(authMgr *AuthManager) *Runner {
	return &Runner{authMgr: authMgr}
}

// Run executes one agent turn via the requested native CLI and streams normalized events to emit.
func (r *Runner) Run(ctx context.Context, req AgentRunRequest, emit func(AgentStreamEvent)) error {
	provider, err := validateProvider(req.Provider)
	if err != nil {
		return err
	}
	if !r.authMgr.IsProviderAllowed(provider) {
		return fmt.Errorf("CLI provider %q is not allowed on this sidecar", provider)
	}
	req.Provider = provider
	if strings.TrimSpace(req.MCPServerName) == "" {
		req.MCPServerName = defaultMCPServerName
	}
	timeout := defaultAgentRunTimeout
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Create an isolated empty working directory per run so CLIs never touch host files.
	runDir, err := os.MkdirTemp("", "weknora-cli-run-*")
	if err != nil {
		return fmt.Errorf("create isolated run directory: %w", err)
	}
	defer os.RemoveAll(runDir)

	switch provider {
	case ProviderCodex:
		return r.runCodex(runCtx, runDir, req, emit)
	case ProviderAgy:
		return r.runAgy(runCtx, runDir, req, emit)
	case ProviderClaude:
		return r.runClaude(runCtx, runDir, req, emit)
	default:
		return fmt.Errorf("unsupported provider: %s", provider)
	}
}

// formatConversationPrompt renders system prompt, message history, and current user query
// into a single clean text prompt for CLIs that accept a turn prompt (agy / claude stdin).
func formatConversationPrompt(systemPrompt string, history []ChatMessage, query string, includeSystem bool) string {
	var b strings.Builder
	if includeSystem && strings.TrimSpace(systemPrompt) != "" {
		b.WriteString("## System Instructions\n")
		b.WriteString(strings.TrimSpace(systemPrompt))
		b.WriteString("\n\n")
	}
	if len(history) > 0 {
		b.WriteString("## Conversation History\n")
		for _, m := range history {
			role := strings.ToUpper(strings.TrimSpace(m.Role))
			if role == "" {
				role = "USER"
			}
			content := strings.TrimSpace(m.Content)
			if content == "" {
				continue
			}
			b.WriteString(role)
			b.WriteString(": ")
			b.WriteString(content)
			b.WriteString("\n\n")
		}
	}
	q := strings.TrimSpace(query)
	if q != "" {
		if b.Len() > 0 {
			b.WriteString("## Current Request\n")
		}
		b.WriteString(q)
	}
	return b.String()
}

// stdioRPC is a tiny bidirectional JSON-RPC 2.0 client over child process stdin/stdout.
type stdioRPC struct {
	stdin   io.WriteCloser
	writeMu sync.Mutex
	nextID  atomic.Int64

	pendMu  sync.Mutex
	pending map[int64]chan rpcMessage
	done    chan struct{}
	errMu   sync.Mutex
	doneErr error

	onNotify  func(method string, params json.RawMessage)
	onRequest func(id json.RawMessage, method string, params json.RawMessage)
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErrorObj    `json:"error,omitempty"`
}

type rpcErrorObj struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcErrorObj) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

func newStdioRPC(
	stdin io.WriteCloser,
	stdout io.Reader,
	onNotify func(method string, params json.RawMessage),
	onRequest func(id json.RawMessage, method string, params json.RawMessage),
) *stdioRPC {
	r := &stdioRPC{
		stdin:     stdin,
		pending:   map[int64]chan rpcMessage{},
		done:      make(chan struct{}),
		onNotify:  onNotify,
		onRequest: onRequest,
	}
	go r.readLoop(stdout)
	return r
}

func (r *stdioRPC) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	var readErr error
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
		if msg.Method != "" {
			if hasID {
				if r.onRequest != nil {
					r.onRequest(msg.ID, msg.Method, msg.Params)
				}
			} else if r.onNotify != nil {
				r.onNotify(msg.Method, msg.Params)
			}
			continue
		}
		if hasID {
			var id int64
			if err := json.Unmarshal(msg.ID, &id); err == nil {
				r.pendMu.Lock()
				ch := r.pending[id]
				delete(r.pending, id)
				r.pendMu.Unlock()
				if ch != nil {
					ch <- msg
					close(ch)
				}
			}
		}
	}
	readErr = sc.Err()
	if readErr == nil {
		readErr = io.EOF
	}
	r.errMu.Lock()
	r.doneErr = readErr
	r.errMu.Unlock()

	r.pendMu.Lock()
	for id, ch := range r.pending {
		delete(r.pending, id)
		close(ch)
	}
	r.pendMu.Unlock()
	close(r.done)
}

func (r *stdioRPC) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	_, err = r.stdin.Write(append(b, '\n'))
	return err
}

func (r *stdioRPC) call(ctx context.Context, method string, params any, out any) error {
	id := r.nextID.Add(1)
	ch := make(chan rpcMessage, 1)
	r.pendMu.Lock()
	r.pending[id] = ch
	r.pendMu.Unlock()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := r.writeJSON(req); err != nil {
		r.pendMu.Lock()
		delete(r.pending, id)
		r.pendMu.Unlock()
		return err
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return fmt.Errorf("rpc %s: connection closed (%v)", method, r.err())
		}
		if msg.Error != nil {
			return fmt.Errorf("rpc %s: %w", method, msg.Error)
		}
		if out != nil && len(msg.Result) > 0 {
			return json.Unmarshal(msg.Result, out)
		}
		return nil
	case <-ctx.Done():
		r.pendMu.Lock()
		delete(r.pending, id)
		r.pendMu.Unlock()
		return ctx.Err()
	}
}

func (r *stdioRPC) notify(method string, params any) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	return r.writeJSON(msg)
}

func (r *stdioRPC) replyResult(id json.RawMessage, result any) error {
	return r.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

func (r *stdioRPC) err() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	return r.doneErr
}

func ensureSymlinkOrCopy(src, dst string) error {
	_ = os.Remove(dst)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := os.Symlink(src, dst); err == nil {
		return nil
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}
