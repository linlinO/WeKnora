package clisidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func (r *Runner) runClaude(ctx context.Context, runDir string, req AgentRunRequest, emit func(AgentStreamEvent)) error {
	cliPath := r.authMgr.ResolveCLI(ProviderClaude)
	if cliPath == "" {
		return errors.New("claude CLI binary not found")
	}
	workDir := filepath.Join(runDir, "work")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return err
	}

	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		// Disable built-in local Bash/Edit/Read tools so ONLY WeKnora MCP tools can run.
		"--tools", "",
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		args = append(args, "--model", m)
	}
	if sys := strings.TrimSpace(req.SystemPrompt); sys != "" {
		args = append(args, "--append-system-prompt", sys)
	}
	if req.MCPURL != "" && req.MCPToken != "" {
		serverName := strings.TrimSpace(req.MCPServerName)
		if serverName == "" {
			serverName = defaultMCPServerName
		}
		cfg := map[string]any{
			"mcpServers": map[string]any{
				serverName: map[string]any{
					"type": "http",
					"url":  req.MCPURL,
					"headers": map[string]string{
						"Authorization": "Bearer " + req.MCPToken,
					},
				},
			},
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		cfgPath := filepath.Join(runDir, "mcp-config.json")
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			return fmt.Errorf("write claude mcp-config.json: %w", err)
		}
		args = append(args,
			"--mcp-config", cfgPath,
			"--strict-mcp-config",
			"--permission-mode", "bypassPermissions",
		)
	}

	cmd := r.authMgr.execCommand(ctx, cliPath, args...)
	cmd.Dir = workDir
	cmd.Env = r.authMgr.ProviderEnv(ProviderClaude)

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
		return fmt.Errorf("start claude cli: %w", err)
	}

	prompt := formatConversationPrompt("", req.Messages, req.Query, false)
	go func() {
		_, _ = io.WriteString(stdin, prompt)
		_ = stdin.Close()
	}()

	var (
		answerBuf strings.Builder
		streamed  bool
		resultErr string
	)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var env struct {
			Type    string          `json:"type"`
			Subtype string          `json:"subtype"`
			Event   json.RawMessage `json:"event"`
			Message *struct {
				Content []struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Thinking string `json:"thinking"`
				} `json:"content"`
			} `json:"message"`
			Result  string `json:"result"`
			IsError bool   `json:"is_error"`
			Usage   *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		switch env.Type {
		case "stream_event":
			var se struct {
				Type  string `json:"type"`
				Delta struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Thinking string `json:"thinking"`
				} `json:"delta"`
			}
			if json.Unmarshal(env.Event, &se) == nil && se.Type == "content_block_delta" {
				switch se.Delta.Type {
				case "text_delta":
					if se.Delta.Text != "" {
						streamed = true
						answerBuf.WriteString(se.Delta.Text)
						emit(AgentStreamEvent{Type: "answer_delta", Content: se.Delta.Text})
					}
				case "thinking_delta":
					if se.Delta.Thinking != "" {
						emit(AgentStreamEvent{Type: "thinking", Content: se.Delta.Thinking})
					}
				}
			}
		case "assistant":
			if !streamed && env.Message != nil {
				for _, blk := range env.Message.Content {
					if blk.Type == "text" && blk.Text != "" {
						answerBuf.WriteString(blk.Text)
						emit(AgentStreamEvent{Type: "answer_delta", Content: blk.Text})
					} else if blk.Type == "thinking" && blk.Thinking != "" {
						emit(AgentStreamEvent{Type: "thinking", Content: blk.Thinking})
					}
				}
			}
		case "result":
			if env.Usage != nil {
				u := UsageInfo{
					PromptTokens:     env.Usage.InputTokens,
					CompletionTokens: env.Usage.OutputTokens,
					TotalTokens:      env.Usage.InputTokens + env.Usage.OutputTokens,
				}
				emit(AgentStreamEvent{Type: "usage", Usage: &u})
			}
			if env.IsError {
				resultErr = sanitizeCLIOutput(env.Result)
			} else if !streamed && answerBuf.Len() == 0 && strings.TrimSpace(env.Result) != "" {
				answerBuf.WriteString(env.Result)
				emit(AgentStreamEvent{Type: "answer_delta", Content: env.Result})
			}
		}
	}

	waitErr := cmd.Wait()
	if resultErr != "" {
		return errors.New(resultErr)
	}
	if waitErr != nil && answerBuf.Len() == 0 {
		if msg := sanitizeCLIOutput(stderrBuf.String()); msg != "" {
			return fmt.Errorf("claude cli failed: %s", msg)
		}
		return fmt.Errorf("claude cli failed: %w", waitErr)
	}
	emit(AgentStreamEvent{Type: "done", Content: answerBuf.String()})
	return nil
}
