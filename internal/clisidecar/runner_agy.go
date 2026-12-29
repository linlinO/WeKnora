package clisidecar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

func (r *Runner) runAgy(ctx context.Context, runDir string, req AgentRunRequest, emit func(AgentStreamEvent)) error {
	if info, err := os.Stat(r.authMgr.AgyGeminiDir()); err != nil || !info.IsDir() {
		return errors.New("agy is not logged in; please complete Antigravity online login first")
	}
	cliPath := r.authMgr.ResolveCLI(ProviderAgy)
	if cliPath == "" {
		return errors.New("agy CLI binary not found")
	}
	workDir := filepath.Join(runDir, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return err
	}

	cmd := r.authMgr.execCommand(ctx, cliPath, "acp", "--stdio", "--disable-telemetry")
	cmd.Dir = workDir
	cmd.Env = r.authMgr.ProviderEnv(ProviderAgy)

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
		return fmt.Errorf("start agy acp: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var (
		mu        sync.Mutex
		answerBuf strings.Builder
		rpc       *stdioRPC
	)

	onNotify := func(method string, params json.RawMessage) {
		if method != "session/update" {
			return
		}
		var u struct {
			Update struct {
				Kind    string          `json:"sessionUpdate"`
				Content json.RawMessage `json:"content"`
				Usage   *struct {
					InputTokens  int `json:"inputTokens"`
					OutputTokens int `json:"outputTokens"`
					TotalTokens  int `json:"totalTokens"`
				} `json:"usage"`
			} `json:"update"`
		}
		if json.Unmarshal(params, &u) != nil {
			return
		}
		switch u.Update.Kind {
		case "agent_message_chunk":
			if text := extractACPContentText(u.Update.Content); text != "" {
				mu.Lock()
				answerBuf.WriteString(text)
				mu.Unlock()
				emit(AgentStreamEvent{Type: "answer_delta", Content: text})
			}
		case "agent_thought_chunk":
			if text := extractACPContentText(u.Update.Content); text != "" {
				emit(AgentStreamEvent{Type: "thinking", Content: text})
			}
		case "usage_update":
			if u.Update.Usage != nil {
				ui := UsageInfo{
					PromptTokens:     u.Update.Usage.InputTokens,
					CompletionTokens: u.Update.Usage.OutputTokens,
					TotalTokens:      u.Update.Usage.TotalTokens,
				}
				if ui.TotalTokens == 0 {
					ui.TotalTokens = ui.PromptTokens + ui.CompletionTokens
				}
				emit(AgentStreamEvent{Type: "usage", Usage: &ui})
			}
		}
	}

	onRequest := func(id json.RawMessage, method string, params json.RawMessage) {
		if method != "session/request_permission" {
			_ = rpc.replyResult(id, map[string]any{})
			return
		}
		var p struct {
			ToolCall struct {
				Title string `json:"title"`
			} `json:"toolCall"`
			Options []struct {
				OptionID string `json:"optionId"`
				Kind     string `json:"kind"`
			} `json:"options"`
		}
		_ = json.Unmarshal(params, &p)
		isMCP := strings.Contains(strings.ToLower(p.ToolCall.Title), "mcp") ||
			strings.Contains(strings.ToLower(p.ToolCall.Title), strings.ToLower(req.MCPServerName))
		chosen := ""
		wantKind := "reject_once"
		if isMCP {
			wantKind = "allow_once"
		}
		for _, opt := range p.Options {
			if opt.Kind == wantKind {
				chosen = opt.OptionID
				break
			}
		}
		if chosen == "" && len(p.Options) > 0 && isMCP {
			chosen = p.Options[0].OptionID
		}
		if chosen == "" {
			_ = rpc.replyResult(id, map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})
			return
		}
		_ = rpc.replyResult(id, map[string]any{
			"outcome": map[string]string{"outcome": "selected", "optionId": chosen},
		})
	}

	rpc = newStdioRPC(stdin, stdout, onNotify, onRequest)

	if err := rpc.call(ctx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs": map[string]bool{"readTextFile": false, "writeTextFile": false},
		},
	}, nil); err != nil {
		return fmt.Errorf("agy initialize: %w", err)
	}

	mcpServers := []map[string]any{}
	if req.MCPURL != "" && req.MCPToken != "" {
		mcpServers = append(mcpServers, map[string]any{
			"type": "http",
			"name": req.MCPServerName,
			"url":  req.MCPURL,
			"headers": []map[string]string{
				{"name": "Authorization", "value": "Bearer " + req.MCPToken},
			},
		})
	}
	var sessResp struct {
		SessionID     string `json:"sessionId"`
		ConfigOptions []struct {
			ID           string `json:"id"`
			CurrentValue string `json:"currentValue"`
			Options      []struct {
				Value string `json:"value"`
				Name  string `json:"name"`
			} `json:"options"`
		} `json:"configOptions"`
	}
	if err := rpc.call(ctx, "session/new", map[string]any{
		"cwd":        workDir,
		"mcpServers": mcpServers,
	}, &sessResp); err != nil {
		return fmt.Errorf("agy session/new: %w", err)
	}
	if strings.TrimSpace(sessResp.SessionID) == "" {
		return errors.New("agy session/new returned empty sessionId")
	}

	if wantModel := strings.TrimSpace(req.Model); wantModel != "" {
		for _, opt := range sessResp.ConfigOptions {
			if opt.ID != "model" {
				continue
			}
			for _, v := range opt.Options {
				if strings.EqualFold(v.Value, wantModel) || strings.EqualFold(v.Name, wantModel) {
					if v.Value != opt.CurrentValue {
						_ = rpc.call(ctx, "session/set_config_option", map[string]any{
							"sessionId": sessResp.SessionID,
							"configId":  "model",
							"value":     v.Value,
						}, nil)
					}
					break
				}
			}
		}
	}

	prompt := formatConversationPrompt(req.SystemPrompt, req.Messages, req.Query, true)
	if err := rpc.call(ctx, "session/prompt", map[string]any{
		"sessionId": sessResp.SessionID,
		"prompt":    []map[string]string{{"type": "text", "text": prompt}},
	}, nil); err != nil {
		if strings.TrimSpace(stderrBuf.String()) != "" {
			return fmt.Errorf("agy session/prompt: %w (%s)", err, sanitizeCLIOutput(stderrBuf.String()))
		}
		return fmt.Errorf("agy session/prompt: %w", err)
	}

	mu.Lock()
	finalText := answerBuf.String()
	mu.Unlock()
	emit(AgentStreamEvent{Type: "done", Content: finalText})
	return nil
}

func extractACPContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &block) == nil && block.Text != "" {
		return block.Text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var b strings.Builder
		for _, bl := range blocks {
			b.WriteString(bl.Text)
		}
		return b.String()
	}
	return ""
}
