package clisidecar

import "time"

const (
	// ProviderCodex identifies the OpenAI Codex CLI subscription driver.
	ProviderCodex = "codex"
	// ProviderAgy identifies the Google Antigravity CLI subscription driver.
	ProviderAgy = "agy"
	// ProviderClaude identifies the Anthropic Claude Code CLI driver.
	ProviderClaude = "claude"

	// LoginModeDeviceCode uses RFC 8628-style device code polling (Codex).
	LoginModeDeviceCode = "device_code"
	// LoginModeAuthCode uses a browser URL plus pasted authorization code (Agy / Claude).
	LoginModeAuthCode = "auth_code"
	// LoginModeSetupToken accepts a pasted long-lived token (e.g. `claude setup-token`).
	LoginModeSetupToken = "setup_token"

	// SecretHeader is the HTTP header carrying the shared sidecar secret.
	SecretHeader = "X-CLI-Sidecar-Secret"
)

// AllProviders lists the supported CLI providers in UI display order.
var AllProviders = []string{ProviderCodex, ProviderAgy, ProviderClaude}

// IsValidProvider reports whether p is a known CLI provider identifier.
func IsValidProvider(p string) bool {
	switch p {
	case ProviderCodex, ProviderAgy, ProviderClaude:
		return true
	default:
		return false
	}
}

// LoginFlowSnapshot represents an active or recently completed login flow.
// It must NEVER contain raw OAuth tokens, JWTs, or API keys.
type LoginFlowSnapshot struct {
	FlowID          string `json:"flow_id,omitempty"`
	Provider        string `json:"provider"`
	Mode            string `json:"mode,omitempty"`
	State           string `json:"state"` // idle | pending | succeeded | failed
	VerificationURL string `json:"verification_url,omitempty"`
	UserCode        string `json:"user_code,omitempty"`
	NeedsCodeInput  bool   `json:"needs_code_input,omitempty"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
	StartedAt       int64  `json:"started_at,omitempty"`
	ExpiresAt       int64  `json:"expires_at,omitempty"`
}

// ProviderStatus describes availability and login state for a single CLI driver.
type ProviderStatus struct {
	Provider   string             `json:"provider"`
	Available  bool               `json:"available"`
	Allowed    bool               `json:"allowed"`
	CLIPath    string             `json:"cli_path,omitempty"`
	Version    string             `json:"version,omitempty"`
	LoggedIn   bool               `json:"logged_in"`
	StatusText string             `json:"status_text,omitempty"`
	LoginModes []string           `json:"login_modes,omitempty"`
	ActiveFlow *LoginFlowSnapshot `json:"active_flow,omitempty"`
}

// StatusResponse is returned by GET /v1/cli/status.
type StatusResponse struct {
	OK               bool             `json:"ok"`
	Version          string           `json:"version"`
	AllowOnlineLogin bool             `json:"allow_online_login"`
	Providers        []ProviderStatus `json:"providers"`
}

// ModelInfo describes one model exposed by a CLI provider.
type ModelInfo struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Provider      string `json:"provider"`
	ContextWindow int64  `json:"context_window,omitempty"`
	IsDefault     bool   `json:"is_default,omitempty"`
}

// ModelsResponse is returned by GET /v1/cli/models.
type ModelsResponse struct {
	Provider     string      `json:"provider"`
	DefaultModel string      `json:"default_model,omitempty"`
	Models       []ModelInfo `json:"models"`
}

// StartLoginRequest is the payload for POST /v1/cli/auth/start.
type StartLoginRequest struct {
	Provider string `json:"provider"`
	Mode     string `json:"mode,omitempty"`
}

// SubmitCodeRequest is the payload for POST /v1/cli/auth/submit-code.
type SubmitCodeRequest struct {
	Provider string `json:"provider"`
	FlowID   string `json:"flow_id,omitempty"`
	Code     string `json:"code"`
}

// ProviderRequest is the payload for cancel/logout endpoints.
type ProviderRequest struct {
	Provider string `json:"provider"`
}

// ChatMessage is a minimal OpenAI-style chat message shared between WeKnora and sidecar.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// AgentRunRequest asks the sidecar to execute a single agent turn via a native CLI.
type AgentRunRequest struct {
	RunID           string        `json:"run_id,omitempty"`
	Provider        string        `json:"provider"`
	Model           string        `json:"model"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	SystemPrompt    string        `json:"system_prompt,omitempty"`
	Messages        []ChatMessage `json:"messages,omitempty"`
	Query           string        `json:"query"`
	MCPURL          string        `json:"mcp_url,omitempty"`
	MCPToken        string        `json:"mcp_token,omitempty"`
	MCPServerName   string        `json:"mcp_server_name,omitempty"`
	TimeoutSeconds  int           `json:"timeout_seconds,omitempty"`
}

// UsageInfo carries token usage reported by a CLI runner.
type UsageInfo struct {
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

// AgentStreamEvent is one SSE event emitted by POST /v1/agent/run.
type AgentStreamEvent struct {
	Type     string     `json:"type"` // thinking | answer_delta | tool_call | tool_result | usage | done | error
	Content  string     `json:"content,omitempty"`
	ToolName string     `json:"tool_name,omitempty"`
	ToolID   string     `json:"tool_id,omitempty"`
	Error    string     `json:"error,omitempty"`
	Usage    *UsageInfo `json:"usage,omitempty"`
}

// ChatCompletionRequest is a minimal OpenAI-compatible chat request for non-agent usage and health probes.
type ChatCompletionRequest struct {
	Provider        string        `json:"provider,omitempty"`
	Model           string        `json:"model"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	Messages        []ChatMessage `json:"messages"`
	Stream          bool          `json:"stream,omitempty"`
	TimeoutSeconds  int           `json:"timeout_seconds,omitempty"`
}

// ChatCompletionChoice represents one completion choice.
type ChatCompletionChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
}

// ChatCompletionResponse is the non-streaming response from POST /v1/chat/completions.
type ChatCompletionResponse struct {
	ID      string                 `json:"id"`
	Object  string                 `json:"object"`
	Created int64                  `json:"created"`
	Model   string                 `json:"model"`
	Choices []ChatCompletionChoice `json:"choices"`
	Usage   UsageInfo              `json:"usage"`
}

// SidecarErrorResponse is the standard JSON error envelope from the sidecar.
type SidecarErrorResponse struct {
	Error string `json:"error"`
}

const (
	defaultLoginTimeout      = 10 * time.Minute
	defaultStatusTimeout     = 4 * time.Second
	defaultStartWaitTimeout  = 10 * time.Second
	defaultSubmitWaitTimeout = 15 * time.Second
	defaultDiscoverTimeout   = 12 * time.Second
	defaultCatalogTTL        = 2 * time.Minute
	defaultAgentRunTimeout   = 15 * time.Minute
	defaultMCPServerName     = "weknora"
	defaultMCPTokenEnv       = "WEKNORA_MCP_TOKEN"
)
