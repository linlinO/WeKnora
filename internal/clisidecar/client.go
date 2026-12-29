package clisidecar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Client talks to the external weknora-cli-sidecar service over internal HTTP.
type Client struct {
	baseURL    string
	secret     string
	httpClient *http.Client
	streamHTTP *http.Client
}

// NewClient creates a Client for baseURL. It disables outbound HTTP proxies so
// container-to-sidecar traffic always stays on the internal Docker network.
func NewClient(baseURL, secret string) *Client {
	tr := &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        32,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		secret:  strings.TrimSpace(secret),
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   45 * time.Second,
		},
		streamHTTP: &http.Client{
			Transport: tr,
		},
	}
}

// NewClientFromEnv constructs a Client from WEKNORA_CLI_SIDECAR_URL and WEKNORA_CLI_SIDECAR_SECRET.
// Returns nil when WEKNORA_CLI_SIDECAR_URL is empty.
func NewClientFromEnv() *Client {
	baseURL := strings.TrimSpace(os.Getenv("WEKNORA_CLI_SIDECAR_URL"))
	if baseURL == "" {
		return nil
	}
	return NewClient(baseURL, os.Getenv("WEKNORA_CLI_SIDECAR_SECRET"))
}

// BaseURL returns the configured sidecar base URL.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.baseURL
}

// EnvAllowsOnlineLogin returns whether WEKNORA_CLI_ALLOW_ONLINE_LOGIN is set to true.
func EnvAllowsOnlineLogin() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WEKNORA_CLI_ALLOW_ONLINE_LOGIN"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (c *Client) applyHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	if c.secret != "" {
		req.Header.Set(SecretHeader, c.secret)
		req.Header.Set("Authorization", "Bearer "+c.secret)
	}
}

func (c *Client) doJSON(ctx context.Context, method, path string, body, out any) error {
	if c == nil || c.baseURL == "" {
		return errors.New("CLI sidecar is not configured (WEKNORA_CLI_SIDECAR_URL is empty)")
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("CLI sidecar request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errEnv SidecarErrorResponse
		if json.Unmarshal(data, &errEnv) == nil && errEnv.Error != "" {
			return errors.New(errEnv.Error)
		}
		return fmt.Errorf("CLI sidecar HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// Status fetches CLI provider availability and login states from the sidecar.
func (c *Client) Status(ctx context.Context) (*StatusResponse, error) {
	var resp StatusResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/cli/status", nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListModels fetches available models for provider from the sidecar.
func (c *Client) ListModels(ctx context.Context, provider string) (*ModelsResponse, error) {
	var resp ModelsResponse
	q := url.Values{}
	q.Set("provider", provider)
	if err := c.doJSON(ctx, http.MethodGet, "/v1/cli/models?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// StartLogin initiates a headless online login flow on the sidecar.
func (c *Client) StartLogin(ctx context.Context, req StartLoginRequest) (*LoginFlowSnapshot, error) {
	var resp LoginFlowSnapshot
	if err := c.doJSON(ctx, http.MethodPost, "/v1/cli/auth/start", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// SubmitCode submits a pasted auth code or setup-token to the sidecar.
func (c *Client) SubmitCode(ctx context.Context, req SubmitCodeRequest) (*LoginFlowSnapshot, error) {
	var resp LoginFlowSnapshot
	if err := c.doJSON(ctx, http.MethodPost, "/v1/cli/auth/submit-code", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CancelLogin cancels an active login flow on the sidecar.
func (c *Client) CancelLogin(ctx context.Context, provider string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/cli/auth/cancel", ProviderRequest{Provider: provider}, nil)
}

// Logout logs out the provider on the sidecar.
func (c *Client) Logout(ctx context.Context, provider string) (*StatusResponse, error) {
	var resp StatusResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/cli/auth/logout", ProviderRequest{Provider: provider}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Chat sends a non-streaming completion request to the sidecar.
func (c *Client) Chat(ctx context.Context, req ChatCompletionRequest) (*ChatCompletionResponse, error) {
	if c == nil || c.baseURL == "" {
		return nil, errors.New("CLI sidecar is not configured (WEKNORA_CLI_SIDECAR_URL is empty)")
	}
	req.Stream = false
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	c.applyHeaders(httpReq)
	resp, err := c.streamHTTP.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("CLI sidecar chat failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errEnv SidecarErrorResponse
		if json.Unmarshal(data, &errEnv) == nil && errEnv.Error != "" {
			return nil, errors.New(errEnv.Error)
		}
		return nil, fmt.Errorf("CLI sidecar HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out ChatCompletionResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RunAgentStream streams normalized AgentStreamEvent events from POST /v1/agent/run.
func (c *Client) RunAgentStream(ctx context.Context, req AgentRunRequest, onEvent func(AgentStreamEvent)) error {
	if c == nil || c.baseURL == "" {
		return errors.New("CLI sidecar is not configured (WEKNORA_CLI_SIDECAR_URL is empty)")
	}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/agent/run", bytes.NewReader(b))
	if err != nil {
		return err
	}
	c.applyHeaders(httpReq)
	httpReq.Header.Set("Accept", "text/event-stream")
	resp, err := c.streamHTTP.Do(httpReq)
	if err != nil {
		return fmt.Errorf("CLI sidecar agent run failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		var errEnv SidecarErrorResponse
		if json.Unmarshal(data, &errEnv) == nil && errEnv.Error != "" {
			return errors.New(errEnv.Error)
		}
		return fmt.Errorf("CLI sidecar HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var ev AgentStreamEvent
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		if onEvent != nil {
			onEvent(ev)
		}
		if ev.Type == "error" {
			return errors.New(ev.Error)
		}
	}
	return sc.Err()
}
