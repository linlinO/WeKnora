package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/cliagent"
	"github.com/Tencent/WeKnora/internal/clisidecar"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/models/chat"
	"github.com/Tencent/WeKnora/internal/types"
)

func resolveInternalBaseURL() string {
	if raw := strings.TrimSpace(os.Getenv("WEKNORA_INTERNAL_BASE_URL")); raw != "" {
		return strings.TrimRight(raw, "/")
	}
	port := strings.TrimSpace(os.Getenv("SERVER_PORT"))
	if port == "" {
		port = "8080"
	}
	return "http://app:" + port
}

func (e *AgentEngine) executeCLIAgent(
	ctx context.Context,
	cliExec chat.CLIAgentExecutor,
	state *types.AgentState,
	query string,
	messages []chat.Message,
	tools []chat.Tool,
	sessionID string,
	messageID string,
) (*types.AgentState, error) {
	// Collect system prompt and prior conversation turns.
	var sysParts []string
	var history []clisidecar.ChatMessage
	for i, m := range messages {
		if strings.EqualFold(m.Role, "system") {
			if strings.TrimSpace(m.Content) != "" {
				sysParts = append(sysParts, m.Content)
			}
			continue
		}
		// Skip the trailing user message if it matches query to avoid duplicating it.
		if i == len(messages)-1 && strings.EqualFold(m.Role, "user") && strings.TrimSpace(m.Content) == strings.TrimSpace(query) {
			continue
		}
		if strings.TrimSpace(m.Content) != "" {
			history = append(history, clisidecar.ChatMessage{Role: m.Role, Content: m.Content})
		}
	}

	toolSpecs := make([]cliagent.ToolSpec, 0, len(tools))
	for _, t := range tools {
		schema := t.Function.Parameters
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		toolSpecs = append(toolSpecs, cliagent.ToolSpec{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			InputSchema: schema,
		})
	}

	var (
		mu          sync.Mutex
		thoughtBuf  strings.Builder
		answerBuf   strings.Builder
		stepSeq     int
		step        = types.AgentStep{Iteration: 0, Timestamp: time.Now()}
		bridge      = cliagent.DefaultMCPBridge()
		mcpURL      string
		mcpToken    string
		unregister  = func() {}
	)

	if len(toolSpecs) > 0 && e.toolRegistry != nil {
		mcpToken, unregister = bridge.Register(&cliagent.MCPSession{
			RunCtx: ctx,
			Tools:  toolSpecs,
			Execute: func(execCtx context.Context, name string, args json.RawMessage) (string, error) {
				start := time.Now()
				var argMap map[string]any
				_ = json.Unmarshal(args, &argMap)

				mu.Lock()
				stepSeq++
				callID := fmt.Sprintf("cli-tc-%d", stepSeq)
				mu.Unlock()

				e.eventBus.Emit(execCtx, event.Event{
					ID:        generateEventID("tool_call"),
					Type:      event.EventAgentToolCall,
					SessionID: sessionID,
					Data: event.AgentToolCallData{
						ToolCallID: callID,
						ToolName:   name,
						Arguments:  argMap,
						Iteration:  0,
					},
				})

				result, err := e.toolRegistry.ExecuteTool(execCtx, name, args)
				duration := time.Since(start).Milliseconds()

				if result == nil {
					if err != nil {
						result = &types.ToolResult{Success: false, Error: err.Error()}
					} else {
						result = &types.ToolResult{Success: true, Output: ""}
					}
				}

				tc := types.ToolCall{
					ID:       callID,
					Name:     name,
					Args:     argMap,
					Result:   result,
					Duration: duration,
				}
				mu.Lock()
				step.ToolCalls = append(step.ToolCalls, tc)
				if refs := extractSearchRefsFromToolResult(result); len(refs) > 0 {
					state.KnowledgeRefs = append(state.KnowledgeRefs, refs...)
				}
				mu.Unlock()

				e.eventBus.Emit(execCtx, event.Event{
					ID:        generateEventID("tool_result"),
					Type:      event.EventAgentToolResult,
					SessionID: sessionID,
					Data: event.AgentToolResultData{
						ToolCallID: callID,
						ToolName:   name,
						Output:     result.Output,
						Error:      result.Error,
						Success:    result.Success,
						Duration:   duration,
						Iteration:  0,
						Data:       result.Data,
					},
				})

				if err != nil {
					return "", err
				}
				if !result.Success && result.Error != "" {
					return "", fmt.Errorf("%s", result.Error)
				}
				return result.Output, nil
			},
		})
		defer unregister()
		mcpURL = resolveInternalBaseURL() + "/internal/cli-mcp/" + mcpToken
	}

	req := clisidecar.AgentRunRequest{
		RunID:           messageID,
		Provider:        cliExec.CLIAgentProvider(),
		Model:           cliExec.CLIAgentModel(),
		ReasoningEffort: cliExec.CLIAgentReasoningEffort(),
		SystemPrompt:    strings.Join(sysParts, "\n\n"),
		Messages:        history,
		Query:           query,
		MCPURL:          mcpURL,
		MCPToken:        mcpToken,
		MCPServerName:   "weknora",
	}

	logger.Infof(ctx, "[Agent][CLI] Starting run: session=%s provider=%s model=%s tools=%d",
		sessionID, req.Provider, req.Model, len(toolSpecs))

	err := cliExec.RunCLIAgent(ctx, req, func(ev clisidecar.AgentStreamEvent) {
		switch ev.Type {
		case "thinking":
			if ev.Content == "" {
				return
			}
			mu.Lock()
			thoughtBuf.WriteString(ev.Content)
			mu.Unlock()
			e.eventBus.Emit(ctx, event.Event{
				ID:        generateEventID("thought"),
				Type:      event.EventAgentThought,
				SessionID: sessionID,
				Data: event.AgentThoughtData{
					Content:   ev.Content,
					Iteration: 0,
					Done:      false,
				},
			})
		case "answer_delta":
			if ev.Content == "" {
				return
			}
			mu.Lock()
			answerBuf.WriteString(ev.Content)
			mu.Unlock()
			e.eventBus.Emit(ctx, event.Event{
				ID:        generateEventID("answer"),
				Type:      event.EventAgentFinalAnswer,
				SessionID: sessionID,
				Data: event.AgentFinalAnswerData{
					Content: ev.Content,
					Done:    false,
				},
			})
		case "usage":
			if ev.Usage != nil {
				mu.Lock()
				state.TurnUsage.PromptTokens = ev.Usage.PromptTokens
				state.TurnUsage.CompletionTokens = ev.Usage.CompletionTokens
				state.TurnUsage.TotalTokens = ev.Usage.TotalTokens
				mu.Unlock()
			}
		case "done":
			mu.Lock()
			if answerBuf.Len() == 0 && ev.Content != "" {
				answerBuf.WriteString(ev.Content)
				e.eventBus.Emit(ctx, event.Event{
					ID:        generateEventID("answer"),
					Type:      event.EventAgentFinalAnswer,
					SessionID: sessionID,
					Data: event.AgentFinalAnswerData{
						Content: ev.Content,
						Done:    false,
					},
				})
			}
			mu.Unlock()
		}
	})

	mu.Lock()
	step.Thought = thoughtBuf.String()
	finalAnswer := answerBuf.String()
	if len(step.ToolCalls) > 0 || strings.TrimSpace(step.Thought) != "" {
		state.RoundSteps = append(state.RoundSteps, step)
	}
	state.CurrentRound = 1
	mu.Unlock()

	if err != nil {
		return state, err
	}

	state.FinalAnswer = finalAnswer
	state.IsComplete = true
	e.eventBus.Emit(ctx, event.Event{
		ID:        generateEventID("answer"),
		Type:      event.EventAgentFinalAnswer,
		SessionID: sessionID,
		Data: event.AgentFinalAnswerData{
			Content: "",
			Done:    true,
			Usage:   &state.TurnUsage,
		},
	})
	return state, nil
}

func extractSearchRefsFromToolResult(res *types.ToolResult) []*types.SearchResult {
	if res == nil || res.Data == nil {
		return nil
	}
	raw, ok := res.Data["results"]
	if !ok || raw == nil {
		return nil
	}
	if refs, ok := raw.([]*types.SearchResult); ok {
		return refs
	}
	return nil
}
