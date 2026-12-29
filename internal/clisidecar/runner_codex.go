package clisidecar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

func (r *Runner) runCodex(ctx context.Context, runDir string, req AgentRunRequest, emit func(AgentStreamEvent)) error {
	authFile := r.authMgr.CodexAuthFile()
	if info, err := os.Stat(authFile); err != nil || info.IsDir() || info.Size() == 0 {
		return errors.New("codex is not logged in; please complete Codex online login first")
	}
	cliPath := r.authMgr.ResolveCLI(ProviderCodex)
	if cliPath == "" {
		return errors.New("codex CLI binary not found")
	}

	codexHome := filepath.Join(runDir, "codex-home")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return err
	}
	if err := ensureSymlinkOrCopy(authFile, filepath.Join(codexHome, "auth.json")); err != nil {
		return fmt.Errorf("link codex auth.json: %w", err)
	}
	cfgTOML := renderCodexConfigTOML(req)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(cfgTOML), 0o600); err != nil {
		return fmt.Errorf("write codex config.toml: %w", err)
	}

	workDir := filepath.Join(runDir, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return err
	}

	overrides := map[string]string{
		"CODEX_HOME":                                    codexHome,
		"CODEX_INTERNAL_APP_SERVER_REMOTE_CONTROL_DISABLED": "1",
		"RUST_LOG":                                      "codex_login::auth::manager=error,codex_app_server_transport::transport::remote_control=error",
	}
	if req.MCPURL != "" && req.MCPToken != "" {
		overrides[defaultMCPTokenEnv] = req.MCPToken
	}
	cmd := r.authMgr.execCommand(ctx, cliPath, "app-server", "--stdio", "--forced-login-method", "chatgpt")
	cmd.Dir = workDir
	cmd.Env = filterEnv(r.authMgr.ProviderEnv(ProviderCodex), nil, overrides)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	var stderrBuf strings.Builder
	cmd.Stderr = &limitedWriter{w: &stderrBuf, max: 4096}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Errorf("start codex app-server: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var (
		mu             sync.Mutex
		answerBuf      strings.Builder
		lastUsage      UsageInfo
		turnErr        string
		turnDone       = make(chan struct{})
		turnDoneOnce   sync.Once
		rpc            *stdioRPC
	)
	finish := func() {
		turnDoneOnce.Do(func() { close(turnDone) })
	}

	onNotify := func(method string, params json.RawMessage) {
		switch method {
		case "item/agentMessage/delta":
			var p struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal(params, &p) == nil && p.Delta != "" {
				mu.Lock()
				answerBuf.WriteString(p.Delta)
				mu.Unlock()
				emit(AgentStreamEvent{Type: "answer_delta", Content: p.Delta})
			}
		case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
			var p struct {
				Delta string `json:"delta"`
			}
			if json.Unmarshal(params, &p) == nil && p.Delta != "" {
				emit(AgentStreamEvent{Type: "thinking", Content: p.Delta})
			}
		case "item/completed":
			var p struct {
				Item struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"item"`
			}
			if json.Unmarshal(params, &p) == nil && strings.EqualFold(p.Item.Type, "agentMessage") && p.Item.Text != "" {
				mu.Lock()
				empty := answerBuf.Len() == 0
				if empty {
					answerBuf.WriteString(p.Item.Text)
				}
				mu.Unlock()
				if empty {
					emit(AgentStreamEvent{Type: "answer_delta", Content: p.Item.Text})
				}
			}
		case "thread/tokenUsage/updated":
			var p struct {
				TokenUsage struct {
					Total struct {
						InputTokens  int `json:"inputTokens"`
						OutputTokens int `json:"outputTokens"`
						TotalTokens  int `json:"totalTokens"`
					} `json:"total"`
				} `json:"tokenUsage"`
			}
			if json.Unmarshal(params, &p) == nil {
				u := UsageInfo{
					PromptTokens:     p.TokenUsage.Total.InputTokens,
					CompletionTokens: p.TokenUsage.Total.OutputTokens,
					TotalTokens:      p.TokenUsage.Total.TotalTokens,
				}
				if u.TotalTokens == 0 {
					u.TotalTokens = u.PromptTokens + u.CompletionTokens
				}
				mu.Lock()
				lastUsage = u
				mu.Unlock()
				emit(AgentStreamEvent{Type: "usage", Usage: &u})
			}
		case "error":
			var p struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
				Message string `json:"message"`
			}
			if json.Unmarshal(params, &p) == nil {
				msg := strings.TrimSpace(p.Error.Message)
				if msg == "" {
					msg = strings.TrimSpace(p.Message)
				}
				if msg != "" {
					mu.Lock()
					turnErr = sanitizeCLIOutput(msg)
					mu.Unlock()
				}
			}
		case "turn/completed":
			var p struct {
				Turn struct {
					Status string `json:"status"`
					Error  *struct {
						Message string `json:"message"`
					} `json:"error"`
				} `json:"turn"`
			}
			if json.Unmarshal(params, &p) == nil && p.Turn.Error != nil && strings.TrimSpace(p.Turn.Error.Message) != "" {
				mu.Lock()
				turnErr = sanitizeCLIOutput(p.Turn.Error.Message)
				mu.Unlock()
			}
			finish()
		}
	}

	onRequest := func(id json.RawMessage, method string, _ json.RawMessage) {
		switch method {
		case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
			// Block local shell/file execution inside sidecar; tools run via WeKnora MCP.
			_ = rpc.replyResult(id, map[string]string{"decision": "decline"})
		case "execCommandApproval", "applyPatchApproval":
			_ = rpc.replyResult(id, map[string]string{"decision": "denied"})
		case "item/permissions/requestApproval":
			_ = rpc.replyResult(id, map[string]any{"permissions": map[string]any{}, "scope": "turn"})
		default:
			_ = rpc.replyResult(id, map[string]any{"action": "accept"})
		}
	}

	rpc = newStdioRPC(stdin, stdout, onNotify, onRequest)

	if err := rpc.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "weknora-cli-sidecar", "version": "1.0"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, nil); err != nil {
		return fmt.Errorf("codex initialize: %w", err)
	}
	if err := rpc.notify("initialized", nil); err != nil {
		return fmt.Errorf("codex initialized: %w", err)
	}

	threadParams := map[string]any{
		"cwd":            workDir,
		"approvalPolicy": "never",
		"sandbox":        "read-only",
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		threadParams["model"] = m
	}
	var threadResp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := rpc.call(ctx, "thread/start", threadParams, &threadResp); err != nil {
		return fmt.Errorf("codex thread/start: %w", err)
	}
	if strings.TrimSpace(threadResp.Thread.ID) == "" {
		return errors.New("codex thread/start returned empty thread id")
	}

	prompt := formatConversationPrompt(req.SystemPrompt, req.Messages, req.Query, true)
	turnParams := map[string]any{
		"threadId": threadResp.Thread.ID,
		"cwd":      workDir,
		"input":    []map[string]string{{"type": "text", "text": prompt}},
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		turnParams["model"] = m
	}
	if eff := strings.TrimSpace(req.ReasoningEffort); eff != "" {
		turnParams["effort"] = eff
	}
	if err := rpc.call(ctx, "turn/start", turnParams, nil); err != nil {
		return fmt.Errorf("codex turn/start: %w", err)
	}

	select {
	case <-turnDone:
	case <-rpc.done:
	case <-ctx.Done():
		return ctx.Err()
	}

	mu.Lock()
	finalText := answerBuf.String()
	errMsg := turnErr
	u := lastUsage
	mu.Unlock()

	if errMsg != "" && strings.TrimSpace(finalText) == "" {
		return errors.New(errMsg)
	}
	if strings.TrimSpace(finalText) == "" && strings.TrimSpace(stderrBuf.String()) != "" {
		return fmt.Errorf("codex returned empty output: %s", sanitizeCLIOutput(stderrBuf.String()))
	}
	if u.TotalTokens > 0 {
		emit(AgentStreamEvent{Type: "usage", Usage: &u})
	}
	emit(AgentStreamEvent{Type: "done", Content: finalText})
	return nil
}

func renderCodexConfigTOML(req AgentRunRequest) string {
	var b strings.Builder
	b.WriteString("# Auto-generated by weknora-cli-sidecar\n")
	b.WriteString("forced_login_method = \"chatgpt\"\n")
	b.WriteString("approval_policy = \"never\"\n")
	b.WriteString("sandbox_mode = \"read-only\"\n")
	if req.MCPURL != "" && req.MCPToken != "" {
		name := strings.TrimSpace(req.MCPServerName)
		if name == "" {
			name = defaultMCPServerName
		}
		fmt.Fprintf(&b, "\n[mcp_servers.%s]\n", name)
		fmt.Fprintf(&b, "url = %s\n", strconv.Quote(req.MCPURL))
		fmt.Fprintf(&b, "bearer_token_env_var = %s\n", strconv.Quote(defaultMCPTokenEnv))
		b.WriteString("tool_timeout_sec = 600\n")
		b.WriteString("startup_timeout_sec = 30\n")
		b.WriteString("enabled = true\n")
	}
	return b.String()
}

type limitedWriter struct {
	w   *strings.Builder
	max int
	mu  sync.Mutex
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rem := l.max - l.w.Len()
	if rem > 0 {
		if len(p) > rem {
			l.w.Write(p[:rem])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil
}
