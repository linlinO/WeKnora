package clisidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type cachedModelList struct {
	models       []ModelInfo
	defaultModel string
	expiresAt    time.Time
}

// ModelCatalog discovers and caches models for codex, agy, and claude.
type ModelCatalog struct {
	authMgr     *AuthManager
	ttl         time.Duration
	now         func() time.Time
	execCommand func(ctx context.Context, name string, args ...string) *exec.Cmd

	fetchMu map[string]*sync.Mutex
	mu      sync.Mutex
	cache   map[string]cachedModelList
}

// NewModelCatalog creates a ModelCatalog. Call SetAuthManager after AuthManager is constructed.
func NewModelCatalog(ttl time.Duration) *ModelCatalog {
	if ttl <= 0 {
		ttl = defaultCatalogTTL
	}
	return &ModelCatalog{
		ttl:         ttl,
		now:         time.Now,
		execCommand: exec.CommandContext,
		fetchMu: map[string]*sync.Mutex{
			ProviderCodex:  {},
			ProviderAgy:    {},
			ProviderClaude: {},
		},
		cache: map[string]cachedModelList{},
	}
}

// SetAuthManager attaches the AuthManager used to resolve CLIs and credentials.
func (c *ModelCatalog) SetAuthManager(m *AuthManager) {
	c.mu.Lock()
	c.authMgr = m
	if m != nil && m.execCommand != nil {
		c.execCommand = m.execCommand
	}
	if m != nil && m.now != nil {
		c.now = m.now
	}
	c.mu.Unlock()
}

// Invalidate drops the cached model list for provider (or all providers if empty).
func (c *ModelCatalog) Invalidate(provider string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if provider == "" {
		c.cache = map[string]cachedModelList{}
	} else {
		delete(c.cache, normalizeProviderName(provider))
	}
	c.mu.Unlock()
}

// List returns the cached or freshly discovered models for provider.
func (c *ModelCatalog) List(ctx context.Context, providerRaw string) (ModelsResponse, error) {
	provider, err := validateProvider(providerRaw)
	if err != nil {
		return ModelsResponse{}, err
	}
	now := c.now()
	c.mu.Lock()
	if entry, ok := c.cache[provider]; ok && now.Before(entry.expiresAt) {
		c.mu.Unlock()
		return ModelsResponse{
			Provider:     provider,
			DefaultModel: entry.defaultModel,
			Models:       append([]ModelInfo(nil), entry.models...),
		}, nil
	}
	fmu := c.fetchMu[provider]
	if fmu == nil {
		fmu = &sync.Mutex{}
		c.fetchMu[provider] = fmu
	}
	c.mu.Unlock()

	fmu.Lock()
	defer fmu.Unlock()

	now = c.now()
	c.mu.Lock()
	if entry, ok := c.cache[provider]; ok && now.Before(entry.expiresAt) {
		c.mu.Unlock()
		return ModelsResponse{
			Provider:     provider,
			DefaultModel: entry.defaultModel,
			Models:       append([]ModelInfo(nil), entry.models...),
		}, nil
	}
	authMgr := c.authMgr
	c.mu.Unlock()

	var models []ModelInfo
	var def string
	switch provider {
	case ProviderCodex:
		models, def, err = c.discoverCodexModels(ctx, authMgr)
	case ProviderAgy:
		models, def, err = c.discoverAgyModels(ctx, authMgr)
	case ProviderClaude:
		models, def = defaultClaudeModels()
	}
	if err != nil {
		return ModelsResponse{}, err
	}

	c.mu.Lock()
	c.cache[provider] = cachedModelList{
		models:       models,
		defaultModel: def,
		expiresAt:    c.now().Add(c.ttl),
	}
	c.mu.Unlock()
	return ModelsResponse{
		Provider:     provider,
		DefaultModel: def,
		Models:       append([]ModelInfo(nil), models...),
	}, nil
}

func (c *ModelCatalog) discoverCodexModels(ctx context.Context, authMgr *AuthManager) ([]ModelInfo, string, error) {
	if authMgr == nil {
		return nil, "", errors.New("auth manager not initialized")
	}
	authFile := authMgr.CodexAuthFile()
	if info, err := os.Stat(authFile); err != nil || info.IsDir() || info.Size() == 0 {
		return nil, "", errors.New("codex is not logged in")
	}
	cliPath := authMgr.ResolveCLI(ProviderCodex)
	if cliPath == "" {
		return nil, "", errors.New("codex CLI binary not found")
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultDiscoverTimeout)
	defer cancel()

	cmd := c.execCommand(runCtx, cliPath, "-c", `forced_login_method="chatgpt"`, "app-server")
	cmd.Env = authMgr.ProviderEnv(ProviderCodex)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", fmt.Errorf("open codex app-server stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, "", fmt.Errorf("open codex app-server stdout: %w", err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, "", fmt.Errorf("start codex app-server: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		cancel()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	for _, line := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"weknora-cli-sidecar","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"model/list","params":{}}`,
	} {
		if _, err := io.WriteString(stdin, line+"\n"); err != nil {
			return nil, "", fmt.Errorf("send codex model/list: %w", err)
		}
	}

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var env struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		if strings.TrimSpace(string(env.ID)) != "2" {
			continue
		}
		return parseCodexModelListResponse([]byte(line))
	}
	if err := sc.Err(); err != nil {
		return nil, "", fmt.Errorf("read codex model/list: %w", err)
	}
	return nil, "", errors.New("codex app-server did not return model/list response")
}

type codexModelListEnvelope struct {
	Result *struct {
		Data []struct {
			ID          string `json:"id"`
			Model       string `json:"model"`
			DisplayName string `json:"displayName"`
			Hidden      bool   `json:"hidden"`
			IsDefault   bool   `json:"isDefault"`
		} `json:"data"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func parseCodexModelListResponse(raw []byte) ([]ModelInfo, string, error) {
	var parsed codexModelListEnvelope
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, "", fmt.Errorf("parse codex model/list JSON: %w", err)
	}
	if parsed.Error != nil {
		return nil, "", fmt.Errorf("codex model/list error %d: %s", parsed.Error.Code, sanitizeCLIOutput(parsed.Error.Message))
	}
	if parsed.Result == nil {
		return nil, "", errors.New("codex model/list missing result field")
	}
	seen := map[string]struct{}{}
	out := make([]ModelInfo, 0, len(parsed.Result.Data))
	def := ""
	for _, it := range parsed.Result.Data {
		if it.Hidden {
			continue
		}
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = strings.TrimSpace(it.Model)
		}
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		label := strings.TrimSpace(it.DisplayName)
		if label == "" {
			label = id
		}
		out = append(out, ModelInfo{
			ID:            id,
			Label:         label,
			Provider:      ProviderCodex,
			ContextWindow: DefaultContextWindowForModel(id),
			IsDefault:     it.IsDefault,
		})
		if it.IsDefault && def == "" {
			def = id
		}
	}
	if len(out) == 0 {
		return nil, "", errors.New("codex model/list returned empty list")
	}
	if def == "" {
		def = out[0].ID
	}
	return out, def, nil
}

func (c *ModelCatalog) discoverAgyModels(ctx context.Context, authMgr *AuthManager) ([]ModelInfo, string, error) {
	if authMgr == nil {
		return nil, "", errors.New("auth manager not initialized")
	}
	if info, err := os.Stat(authMgr.AgyGeminiDir()); err != nil || !info.IsDir() {
		return nil, "", errors.New("agy is not logged in")
	}
	cliPath := authMgr.ResolveCLI(ProviderAgy)
	if cliPath == "" {
		return nil, "", errors.New("agy CLI binary not found")
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultDiscoverTimeout)
	defer cancel()
	cmd := c.execCommand(runCtx, cliPath, "models")
	cmd.Env = authMgr.ProviderEnv(ProviderAgy)
	out, err := cmd.Output()
	if err != nil {
		detail := sanitizeCLIOutput(string(out))
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			detail = sanitizeCLIOutput(string(exitErr.Stderr))
		}
		if detail != "" {
			return nil, "", fmt.Errorf("agy models failed: %s", detail)
		}
		return nil, "", fmt.Errorf("agy models failed: %w", err)
	}
	return parseAgyModelsOutput(string(out))
}

func parseAgyModelsOutput(raw string) ([]ModelInfo, string, error) {
	cleaned := reANSI.ReplaceAllString(raw, "")
	seen := map[string]struct{}{}
	out := make([]ModelInfo, 0)
	for _, rawLine := range strings.Split(cleaned, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "Fetching") || strings.HasPrefix(line, "Error:") {
			continue
		}
		idPart, labelPart, hasTab := strings.Cut(line, "\t")
		if !hasTab {
			continue
		}
		id := strings.TrimSpace(idPart)
		if id == "" || strings.ContainsAny(id, " \t\r\n") {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		label := strings.TrimSpace(labelPart)
		if label == "" {
			label = id
		}
		out = append(out, ModelInfo{
			ID:            id,
			Label:         label,
			Provider:      ProviderAgy,
			ContextWindow: DefaultContextWindowForModel(id),
		})
	}
	if len(out) == 0 {
		return nil, "", errors.New("agy models returned empty list")
	}
	out[0].IsDefault = true
	return out, out[0].ID, nil
}

func defaultClaudeModels() ([]ModelInfo, string) {
	if raw := strings.TrimSpace(os.Getenv("CLI_CLAUDE_MODELS")); raw != "" {
		parts := strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n'
		})
		seen := map[string]struct{}{}
		out := make([]ModelInfo, 0, len(parts))
		for _, p := range parts {
			id := strings.TrimSpace(p)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, ModelInfo{
				ID:            id,
				Label:         id,
				Provider:      ProviderClaude,
				ContextWindow: DefaultContextWindowForModel(id),
			})
		}
		if len(out) > 0 {
			out[0].IsDefault = true
			return out, out[0].ID
		}
	}
	models := []ModelInfo{
		{ID: "claude-sonnet-4-6", Label: "Claude Sonnet 4.6", Provider: ProviderClaude, ContextWindow: 200000, IsDefault: true},
		{ID: "claude-opus-4-6", Label: "Claude Opus 4.6", Provider: ProviderClaude, ContextWindow: 200000},
		{ID: "claude-haiku-4-5", Label: "Claude Haiku 4.5", Provider: ProviderClaude, ContextWindow: 200000},
	}
	return models, models[0].ID
}

// DefaultContextWindowForModel provides conservative context window defaults by model family.
func DefaultContextWindowForModel(modelID string) int64 {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	switch {
	case strings.HasPrefix(lower, "gemini"):
		return 1048576
	case strings.HasPrefix(lower, "claude"):
		return 200000
	case strings.HasPrefix(lower, "gpt-5"), strings.HasPrefix(lower, "o3"), strings.HasPrefix(lower, "o4"):
		return 200000
	case strings.HasPrefix(lower, "gpt-4"):
		return 128000
	default:
		return 128000
	}
}
