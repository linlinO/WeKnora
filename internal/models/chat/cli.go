package chat

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/clisidecar"
	"github.com/Tencent/WeKnora/internal/types"
)

// CLIAgentExecutor is implemented by CLIChat so AgentEngine can run native CLI
// turns through weknora-cli-sidecar with an ephemeral reverse HTTP MCP bridge.
type CLIAgentExecutor interface {
	CLIAgentProvider() string
	CLIAgentModel() string
	CLIAgentReasoningEffort() string
	RunCLIAgent(ctx context.Context, req clisidecar.AgentRunRequest, onEvent func(clisidecar.AgentStreamEvent)) error
}

// CLIChat adapts weknora-cli-sidecar to both chat.Chat (non-agent completions / tests)
// and CLIAgentExecutor (agent runs with reverse MCP tool calling).
type CLIChat struct {
	client          *clisidecar.Client
	modelID         string
	modelName       string
	provider        string
	reasoningEffort string
}

// NewCLIChat builds a CLIChat from ChatConfig.
func NewCLIChat(config *ChatConfig) (*CLIChat, error) {
	if config == nil {
		return nil, fmt.Errorf("cli chat config is nil")
	}
	client := clisidecar.NewClientFromEnv()
	if client == nil {
		return nil, fmt.Errorf("CLI sidecar is not configured (set WEKNORA_CLI_SIDECAR_URL)")
	}
	provider := strings.TrimSpace(config.Provider)
	reasoningEffort := ""
	if config.CLI != nil {
		if p := strings.TrimSpace(config.CLI.Provider); p != "" {
			provider = p
		}
		reasoningEffort = strings.TrimSpace(config.CLI.ReasoningEffort)
	}
	if !clisidecar.IsValidProvider(provider) {
		return nil, fmt.Errorf("invalid CLI provider %q (allowed: codex, agy, claude)", provider)
	}
	return &CLIChat{
		client:          client,
		modelID:         config.ModelID,
		modelName:       config.ModelName,
		provider:        provider,
		reasoningEffort: reasoningEffort,
	}, nil
}

func (c *CLIChat) GetModelName() string             { return c.modelName }
func (c *CLIChat) GetModelID() string               { return c.modelID }
func (c *CLIChat) CLIAgentProvider() string         { return c.provider }
func (c *CLIChat) CLIAgentModel() string            { return c.modelName }
func (c *CLIChat) CLIAgentReasoningEffort() string  { return c.reasoningEffort }

// RunCLIAgent runs one native CLI agent turn via the sidecar.
func (c *CLIChat) RunCLIAgent(ctx context.Context, req clisidecar.AgentRunRequest, onEvent func(clisidecar.AgentStreamEvent)) error {
	if req.Provider == "" {
		req.Provider = c.provider
	}
	if req.Model == "" {
		req.Model = c.modelName
	}
	if req.ReasoningEffort == "" {
		req.ReasoningEffort = c.reasoningEffort
	}
	return c.client.RunAgentStream(ctx, req, onEvent)
}

func (c *CLIChat) Chat(ctx context.Context, messages []Message, opts *ChatOptions) (*types.ChatResponse, error) {
	req := clisidecar.ChatCompletionRequest{
		Provider:        c.provider,
		Model:           c.modelName,
		ReasoningEffort: c.reasoningEffort,
		Messages:        toSidecarMessages(messages),
	}
	if opts != nil && opts.ReasoningEffort != "" {
		req.ReasoningEffort = string(opts.ReasoningEffort)
	}
	resp, err := c.client.Chat(ctx, req)
	if err != nil {
		return nil, err
	}
	content := ""
	finish := "stop"
	if len(resp.Choices) > 0 {
		content = resp.Choices[0].Message.Content
		if resp.Choices[0].FinishReason != "" {
			finish = resp.Choices[0].FinishReason
		}
	}
	return &types.ChatResponse{
		Content:      content,
		FinishReason: finish,
		Usage: types.TokenUsage{
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		},
	}, nil
}

func (c *CLIChat) ChatStream(ctx context.Context, messages []Message, opts *ChatOptions) (<-chan types.StreamResponse, error) {
	ch := make(chan types.StreamResponse, 16)
	sysPrompt, history, query := splitMessagesForCLI(messages)
	req := clisidecar.AgentRunRequest{
		Provider:        c.provider,
		Model:           c.modelName,
		ReasoningEffort: c.reasoningEffort,
		SystemPrompt:    sysPrompt,
		Messages:        history,
		Query:           query,
	}
	if opts != nil && opts.ReasoningEffort != "" {
		req.ReasoningEffort = string(opts.ReasoningEffort)
	}
	go func() {
		defer close(ch)
		var lastUsage *types.TokenUsage
		err := c.client.RunAgentStream(ctx, req, func(ev clisidecar.AgentStreamEvent) {
			switch ev.Type {
			case "thinking":
				ch <- types.StreamResponse{ResponseType: types.ResponseTypeThinking, Content: ev.Content}
			case "answer_delta":
				ch <- types.StreamResponse{ResponseType: types.ResponseTypeAnswer, Content: ev.Content}
			case "usage":
				if ev.Usage != nil {
					lastUsage = &types.TokenUsage{
						PromptTokens:     ev.Usage.PromptTokens,
						CompletionTokens: ev.Usage.CompletionTokens,
						TotalTokens:      ev.Usage.TotalTokens,
					}
				}
			case "done":
				ch <- types.StreamResponse{ResponseType: types.ResponseTypeAnswer, Done: true, Usage: lastUsage}
			}
		})
		if err != nil {
			ch <- types.StreamResponse{ResponseType: types.ResponseTypeError, Content: err.Error(), Done: true}
		}
	}()
	return ch, nil
}

// UnwrapCLIAgent walks decorator wrappers (concurrency/langfuse/debug) to check
// whether the underlying Chat is a native CLI executor.
func UnwrapCLIAgent(c Chat) (CLIAgentExecutor, bool) {
	type unwrapper interface {
		Unwrap() Chat
	}
	curr := c
	for curr != nil {
		if exec, ok := curr.(CLIAgentExecutor); ok {
			return exec, true
		}
		u, ok := curr.(unwrapper)
		if !ok {
			return nil, false
		}
		curr = u.Unwrap()
	}
	return nil, false
}

func toSidecarMessages(messages []Message) []clisidecar.ChatMessage {
	out := make([]clisidecar.ChatMessage, 0, len(messages))
	for _, m := range messages {
		content := strings.TrimSpace(m.Content)
		if content == "" && len(m.MultiContent) > 0 {
			var parts []string
			for _, p := range m.MultiContent {
				if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
					parts = append(parts, p.Text)
				}
			}
			content = strings.Join(parts, "\n")
		}
		if content == "" {
			continue
		}
		out = append(out, clisidecar.ChatMessage{Role: m.Role, Content: content})
	}
	return out
}

func splitMessagesForCLI(messages []Message) (sysPrompt string, history []clisidecar.ChatMessage, query string) {
	converted := toSidecarMessages(messages)
	var sys []string
	var rest []clisidecar.ChatMessage
	for _, m := range converted {
		if strings.EqualFold(m.Role, "system") {
			sys = append(sys, m.Content)
		} else {
			rest = append(rest, m)
		}
	}
	if len(rest) > 0 && strings.EqualFold(rest[len(rest)-1].Role, "user") {
		query = rest[len(rest)-1].Content
		rest = rest[:len(rest)-1]
	}
	return strings.Join(sys, "\n\n"), rest, query
}
