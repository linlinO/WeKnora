package clisidecar

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultCodexDeviceURL = "https://auth.openai.com/codex/device"
	claudeTokenFileName   = "oauth_token"
)

var (
	reANSI       = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	reHTTPSURL   = regexp.MustCompile(`https://[^\s"'<>()]+`)
	reDeviceCode = regexp.MustCompile(`\b([A-Z0-9]{4,5}-[A-Z0-9]{4,5})\b`)
	reSecretJWT  = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	reSecretSK   = regexp.MustCompile(`\b(?:sk|ya29)[A-Za-z0-9._-]{12,}\b`)
	reBearer     = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

// AuthManagerConfig configures AuthManager.
type AuthManagerConfig struct {
	AuthDir          string
	AllowOnlineLogin bool
	AllowedProviders []string
	Version          string
	Catalog          *ModelCatalog
	ExecCommand      func(ctx context.Context, name string, args ...string) *exec.Cmd
	LookPath         func(file string) (string, error)
	Now              func() time.Time
}

type activeLoginFlow struct {
	snap        LoginFlowSnapshot
	cancel      context.CancelFunc
	stdin       io.WriteCloser
	readyCh     chan struct{}
	readyOnce   sync.Once
	doneCh      chan struct{}
	lastErrLine string
	lastLine    string
}

// AuthManager manages persistent credentials, CLI health probing, and online login flows
// for codex, agy, and claude without exposing raw tokens.
type AuthManager struct {
	authDir          string
	allowOnlineLogin bool
	allowed          map[string]bool
	version          string
	catalog          *ModelCatalog
	execCommand      func(ctx context.Context, name string, args ...string) *exec.Cmd
	lookPath         func(file string) (string, error)
	now              func() time.Time

	mu     sync.Mutex
	flows  map[string]*activeLoginFlow
	closed bool
}

// NewAuthManager creates an AuthManager with safe defaults.
func NewAuthManager(cfg AuthManagerConfig) *AuthManager {
	authDir := strings.TrimSpace(cfg.AuthDir)
	if authDir == "" {
		authDir = "/data/cli-auth"
	}
	allowed := map[string]bool{}
	if len(cfg.AllowedProviders) == 0 {
		for _, p := range AllProviders {
			allowed[p] = true
		}
	} else {
		for _, p := range cfg.AllowedProviders {
			np := normalizeProviderName(p)
			if IsValidProvider(np) {
				allowed[np] = true
			}
		}
	}
	execFn := cfg.ExecCommand
	if execFn == nil {
		execFn = exec.CommandContext
	}
	lookFn := cfg.LookPath
	if lookFn == nil {
		lookFn = exec.LookPath
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ver := strings.TrimSpace(cfg.Version)
	if ver == "" {
		ver = "1.0.0"
	}
	return &AuthManager{
		authDir:          authDir,
		allowOnlineLogin: cfg.AllowOnlineLogin,
		allowed:          allowed,
		version:          ver,
		catalog:          cfg.Catalog,
		execCommand:      execFn,
		lookPath:         lookFn,
		now:              nowFn,
		flows:            map[string]*activeLoginFlow{},
	}
}

func normalizeProviderName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "codex", "chatgpt", "openai-codex":
		return ProviderCodex
	case "agy", "antigravity", "gemini":
		return ProviderAgy
	case "claude", "claude-code", "anthropic":
		return ProviderClaude
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func validateProvider(raw string) (string, error) {
	p := normalizeProviderName(raw)
	if !IsValidProvider(p) {
		return "", fmt.Errorf("unsupported CLI provider %q (allowed: codex, agy, claude)", raw)
	}
	return p, nil
}

// AuthDir returns the root directory storing persistent CLI credentials.
func (m *AuthManager) AuthDir() string {
	return m.authDir
}

// AllowOnlineLogin reports whether this sidecar allows online login flows.
func (m *AuthManager) AllowOnlineLogin() bool {
	return m.allowOnlineLogin
}

// IsProviderAllowed reports whether provider is enabled in the allowlist.
func (m *AuthManager) IsProviderAllowed(provider string) bool {
	return m.allowed[normalizeProviderName(provider)]
}

// CodexHome returns the persistent CODEX_HOME directory.
func (m *AuthManager) CodexHome() string {
	return filepath.Join(m.authDir, "codex")
}

// CodexAuthFile returns the persistent Codex auth.json path.
func (m *AuthManager) CodexAuthFile() string {
	return filepath.Join(m.CodexHome(), "auth.json")
}

// AgyHome returns the persistent HOME directory for agy (.gemini lives inside it).
func (m *AuthManager) AgyHome() string {
	return filepath.Join(m.authDir, "agy")
}

// AgyGeminiDir returns the persistent .gemini directory for agy.
func (m *AuthManager) AgyGeminiDir() string {
	return filepath.Join(m.AgyHome(), ".gemini")
}

// ClaudeConfigDir returns the persistent CLAUDE_CONFIG_DIR directory.
func (m *AuthManager) ClaudeConfigDir() string {
	return filepath.Join(m.authDir, "claude")
}

// ClaudeTokenFile returns the path where a pasted Claude setup-token is stored.
func (m *AuthManager) ClaudeTokenFile() string {
	return filepath.Join(m.ClaudeConfigDir(), claudeTokenFileName)
}

// ReadClaudeToken returns the stored setup-token if present (never log or return to clients).
func (m *AuthManager) ReadClaudeToken() string {
	b, err := os.ReadFile(m.ClaudeTokenFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ResolveCLI locates the executable path for a CLI provider.
func (m *AuthManager) ResolveCLI(provider string) string {
	p := normalizeProviderName(provider)
	var envKey, binName string
	switch p {
	case ProviderCodex:
		envKey = "CLI_CODEX_BIN"
		binName = "codex"
	case ProviderAgy:
		envKey = "CLI_AGY_BIN"
		binName = "agy"
	case ProviderClaude:
		envKey = "CLI_CLAUDE_BIN"
		binName = "claude"
	default:
		return ""
	}
	if override := strings.TrimSpace(os.Getenv(envKey)); override != "" {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			return override
		}
	}
	if resolved, err := m.lookPath(binName); err == nil && resolved != "" {
		return resolved
	}
	if p == ProviderAgy {
		candidates := []string{"/usr/local/bin/agy"}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			candidates = append(candidates, filepath.Join(home, ".local", "bin", "agy"))
		}
		for _, cand := range candidates {
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	return ""
}

// ProviderEnv constructs a clean environment for subscription CLI execution,
// stripping conflicting API keys so official subscription login is always honored.
func (m *AuthManager) ProviderEnv(provider string) []string {
	p := normalizeProviderName(provider)
	switch p {
	case ProviderCodex:
		return filterEnv(os.Environ(), map[string]bool{
			"OPENAI_API_KEY":      true,
			"OPENAI_BASE_URL":     true,
			"ANTHROPIC_API_KEY":   true,
			"DEEPSEEK_API_KEY":    true,
			"WEKNORA_LLM_API_KEY": true,
		}, map[string]string{
			"CODEX_HOME": m.CodexHome(),
		})
	case ProviderAgy:
		return filterEnv(os.Environ(), map[string]bool{
			"GEMINI_API_KEY": true,
			"GOOGLE_API_KEY": true,
		}, map[string]string{
			"HOME": m.AgyHome(),
		})
	case ProviderClaude:
		overrides := map[string]string{
			"CLAUDE_CONFIG_DIR": m.ClaudeConfigDir(),
			"BROWSER":           "false",
		}
		if tok := m.ReadClaudeToken(); tok != "" {
			overrides["CLAUDE_CODE_OAUTH_TOKEN"] = tok
		}
		return filterEnv(os.Environ(), map[string]bool{
			"ANTHROPIC_API_KEY":    true,
			"ANTHROPIC_AUTH_TOKEN": true,
			"ANTHROPIC_BASE_URL":   true,
		}, overrides)
	default:
		return os.Environ()
	}
}

func loginModesForProvider(provider string) []string {
	switch provider {
	case ProviderCodex:
		return []string{LoginModeDeviceCode}
	case ProviderAgy:
		return []string{LoginModeAuthCode}
	case ProviderClaude:
		return []string{LoginModeSetupToken, LoginModeAuthCode}
	default:
		return nil
	}
}

// Status returns availability, version, and login status for all supported providers.
func (m *AuthManager) Status(ctx context.Context) StatusResponse {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	flowSnaps := make(map[string]*LoginFlowSnapshot, len(m.flows))
	for k, f := range m.flows {
		cp := f.snap
		flowSnaps[k] = &cp
	}
	m.mu.Unlock()

	providers := make([]ProviderStatus, 0, len(AllProviders))
	for _, p := range AllProviders {
		providers = append(providers, m.checkProviderStatus(ctx, p, flowSnaps[p]))
	}
	return StatusResponse{
		OK:               true,
		Version:          m.version,
		AllowOnlineLogin: m.allowOnlineLogin,
		Providers:        providers,
	}
}

func (m *AuthManager) checkProviderStatus(ctx context.Context, provider string, flow *LoginFlowSnapshot) ProviderStatus {
	cliPath := m.ResolveCLI(provider)
	st := ProviderStatus{
		Provider:   provider,
		Available:  cliPath != "",
		Allowed:    m.allowed[provider],
		CLIPath:    cliPath,
		LoginModes: loginModesForProvider(provider),
		ActiveFlow: flow,
	}
	if !st.Allowed {
		st.StatusText = "disabled by sidecar allowlist"
		return st
	}
	if cliPath == "" {
		st.StatusText = fmt.Sprintf("%s CLI binary not found", provider)
		return st
	}

	// Probe version best-effort (fast, non-fatal).
	vctx, vcancel := context.WithTimeout(ctx, defaultStatusTimeout)
	if vout, err := m.execCommand(vctx, cliPath, "--version").CombinedOutput(); err == nil {
		st.Version = firstLine(sanitizeCLIOutput(string(vout)))
	}
	vcancel()

	// Claude setup-token shortcut: non-empty persisted oauth_token counts as logged in.
	if provider == ProviderClaude && m.ReadClaudeToken() != "" {
		st.LoggedIn = true
		st.StatusText = "Logged in via setup-token"
		return st
	}

	sctx, cancel := context.WithTimeout(ctx, defaultStatusTimeout)
	defer cancel()
	var args []string
	switch provider {
	case ProviderCodex:
		args = []string{"login", "status"}
	case ProviderAgy:
		args = []string{"login", "--status"}
	case ProviderClaude:
		args = []string{"auth", "status"}
	}
	cmd := m.execCommand(sctx, cliPath, args...)
	cmd.Env = m.ProviderEnv(provider)
	raw, err := cmd.CombinedOutput()
	text := sanitizeCLIOutput(string(raw))
	if err == nil {
		if provider == ProviderClaude && strings.Contains(strings.ToLower(text), `"loggedin":false`) {
			st.LoggedIn = false
			st.StatusText = "Not logged in"
			return st
		}
		if provider == ProviderClaude && strings.Contains(strings.ToLower(text), `"loggedin": false`) {
			st.LoggedIn = false
			st.StatusText = "Not logged in"
			return st
		}
		st.LoggedIn = true
		if text != "" {
			st.StatusText = text
		} else {
			st.StatusText = "Logged in"
		}
		return st
	}
	st.LoggedIn = false
	if text != "" {
		st.StatusText = text
	} else {
		st.StatusText = "Not logged in"
	}
	return st
}

// StartLogin initiates a headless online login flow for the given provider.
func (m *AuthManager) StartLogin(providerRaw, modeRaw string) (LoginFlowSnapshot, error) {
	if !m.allowOnlineLogin {
		return LoginFlowSnapshot{}, errors.New("online login is disabled on CLI sidecar (CLI_SIDECAR_ALLOW_ONLINE_LOGIN=false)")
	}
	provider, err := validateProvider(providerRaw)
	if err != nil {
		return LoginFlowSnapshot{}, err
	}
	if !m.allowed[provider] {
		return LoginFlowSnapshot{}, fmt.Errorf("CLI provider %q is not allowed on this sidecar", provider)
	}
	cliPath := m.ResolveCLI(provider)
	mode := strings.ToLower(strings.TrimSpace(modeRaw))
	if mode == "" {
		switch provider {
		case ProviderCodex:
			mode = LoginModeDeviceCode
		case ProviderAgy:
			mode = LoginModeAuthCode
		case ProviderClaude:
			mode = LoginModeSetupToken
		}
	}
	if provider == ProviderClaude && mode == LoginModeSetupToken {
		return m.startClaudeSetupTokenFlow()
	}
	if cliPath == "" {
		return LoginFlowSnapshot{}, fmt.Errorf("%s CLI binary not found", provider)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return LoginFlowSnapshot{}, errors.New("auth manager is closed")
	}
	if prev := m.flows[provider]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	flowID := newFlowID()
	now := m.now()
	flowCtx, cancel := context.WithTimeout(context.Background(), defaultLoginTimeout)
	flow := &activeLoginFlow{
		snap: LoginFlowSnapshot{
			FlowID:         flowID,
			Provider:       provider,
			Mode:           mode,
			State:          "pending",
			NeedsCodeInput: provider != ProviderCodex,
			Message:        "Starting login flow...",
			StartedAt:      now.UnixMilli(),
			ExpiresAt:      now.Add(defaultLoginTimeout).UnixMilli(),
		},
		cancel:  cancel,
		readyCh: make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	m.flows[provider] = flow
	m.mu.Unlock()

	m.ensureProviderAuthDir(provider)

	var args []string
	switch provider {
	case ProviderCodex:
		args = []string{"login", "--device-auth"}
	case ProviderAgy:
		args = []string{"login", "--no-browser"}
	case ProviderClaude:
		args = []string{"auth", "login"}
	}

	cmd := m.execCommand(flowCtx, cliPath, args...)
	cmd.Env = m.ProviderEnv(provider)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	var stdin io.WriteCloser
	if provider != ProviderCodex {
		stdin, err = cmd.StdinPipe()
		if err != nil {
			_ = pw.Close()
			_ = pr.Close()
			cancel()
			m.setFlowFailed(provider, flowID, "failed to open stdin pipe for auth code input")
			return LoginFlowSnapshot{}, fmt.Errorf("open %s stdin: %w", provider, err)
		}
		m.mu.Lock()
		if m.flows[provider] == flow {
			flow.stdin = stdin
		}
		m.mu.Unlock()
	}

	if err := cmd.Start(); err != nil {
		if stdin != nil {
			_ = stdin.Close()
		}
		_ = pw.Close()
		_ = pr.Close()
		cancel()
		msg := fmt.Sprintf("failed to start %s login command: %v", provider, err)
		m.setFlowFailed(provider, flowID, msg)
		return LoginFlowSnapshot{}, errors.New(msg)
	}

	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		defer pr.Close()
		m.scanLoginOutput(provider, flow, pr)
	}()

	go func() {
		waitErr := cmd.Wait()
		_ = pw.Close()
		<-scanDone
		ctxErr := flowCtx.Err()
		cancel()
		succeeded := false
		m.mu.Lock()
		if m.flows[provider] == flow {
			if flow.stdin != nil {
				_ = flow.stdin.Close()
				flow.stdin = nil
			}
			if flow.snap.State == "pending" {
				switch {
				case waitErr == nil:
					flow.snap.State = "succeeded"
					flow.snap.NeedsCodeInput = false
					flow.snap.Message = "Login succeeded"
					flow.snap.Error = ""
					succeeded = true
				case errors.Is(ctxErr, context.DeadlineExceeded):
					flow.snap.State = "failed"
					flow.snap.NeedsCodeInput = false
					flow.snap.Error = "Login timed out (10m), please retry"
				case errors.Is(ctxErr, context.Canceled):
					flow.snap.State = "failed"
					flow.snap.NeedsCodeInput = false
					flow.snap.Error = "Login cancelled"
				default:
					flow.snap.State = "failed"
					flow.snap.NeedsCodeInput = false
					if flow.snap.Error == "" {
						switch {
						case flow.lastErrLine != "":
							flow.snap.Error = flow.lastErrLine
						case flow.lastLine != "":
							flow.snap.Error = fmt.Sprintf("%s login failed: %s", provider, flow.lastLine)
						default:
							flow.snap.Error = sanitizeCLIOutput(fmt.Sprintf("%s login failed: %v", provider, waitErr))
						}
					}
				}
			}
		}
		flow.readyOnce.Do(func() { close(flow.readyCh) })
		close(flow.doneCh)
		m.mu.Unlock()
		if succeeded && m.catalog != nil {
			m.catalog.Invalidate(provider)
		}
	}()

	select {
	case <-flow.readyCh:
	case <-flow.doneCh:
	case <-time.After(defaultStartWaitTimeout):
	}

	m.mu.Lock()
	snap := flow.snap
	if provider == ProviderCodex && snap.State == "pending" && snap.VerificationURL == "" {
		snap.VerificationURL = defaultCodexDeviceURL
		flow.snap.VerificationURL = defaultCodexDeviceURL
	}
	m.mu.Unlock()
	return snap, nil
}

func (m *AuthManager) startClaudeSetupTokenFlow() (LoginFlowSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return LoginFlowSnapshot{}, errors.New("auth manager is closed")
	}
	if prev := m.flows[ProviderClaude]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	now := m.now()
	flowID := newFlowID()
	snap := LoginFlowSnapshot{
		FlowID:         flowID,
		Provider:       ProviderClaude,
		Mode:           LoginModeSetupToken,
		State:          "pending",
		NeedsCodeInput: true,
		Message:        "Run `claude setup-token` in a trusted terminal and paste the generated token below.",
		StartedAt:      now.UnixMilli(),
		ExpiresAt:      now.Add(defaultLoginTimeout).UnixMilli(),
	}
	doneCh := make(chan struct{})
	close(doneCh)
	m.flows[ProviderClaude] = &activeLoginFlow{
		snap:    snap,
		readyCh: make(chan struct{}),
		doneCh:  doneCh,
	}
	return snap, nil
}

func (m *AuthManager) ensureProviderAuthDir(provider string) {
	switch provider {
	case ProviderCodex:
		_ = os.MkdirAll(m.CodexHome(), 0o700)
	case ProviderAgy:
		_ = os.MkdirAll(m.AgyGeminiDir(), 0o700)
	case ProviderClaude:
		_ = os.MkdirAll(m.ClaudeConfigDir(), 0o700)
	}
}

func (m *AuthManager) scanLoginOutput(provider string, flow *activeLoginFlow, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		rawLine := strings.TrimSpace(reANSI.ReplaceAllString(sc.Text(), ""))
		if rawLine == "" {
			continue
		}
		m.mu.Lock()
		if m.flows[provider] != flow {
			m.mu.Unlock()
			return
		}
		if flow.snap.VerificationURL == "" {
			if u := reHTTPSURL.FindString(rawLine); u != "" {
				flow.snap.VerificationURL = strings.TrimRight(u, ".,;:")
			}
		}
		if provider == ProviderCodex {
			if flow.snap.UserCode == "" {
				if match := reDeviceCode.FindStringSubmatch(rawLine); len(match) == 2 {
					flow.snap.UserCode = match[1]
				}
			}
			if flow.snap.VerificationURL != "" && flow.snap.UserCode != "" {
				flow.snap.Message = "Open the verification URL and enter the short device code to authorize."
				flow.readyOnce.Do(func() { close(flow.readyCh) })
			}
		} else if flow.snap.VerificationURL != "" {
			flow.snap.Message = "Open the authorization URL in your browser and paste the returned code below."
			flow.readyOnce.Do(func() { close(flow.readyCh) })
		}
		cleaned := sanitizeCLIOutput(rawLine)
		if cleaned != "" && !strings.HasPrefix(cleaned, "https://") {
			flow.lastLine = cleaned
			lc := strings.ToLower(cleaned)
			if strings.HasPrefix(lc, "error:") ||
				strings.Contains(lc, "failed") ||
				strings.Contains(lc, "invalid_grant") ||
				strings.Contains(lc, "timed out") ||
				strings.Contains(lc, "timeout") ||
				strings.Contains(lc, "server misbehaving") {
				flow.lastErrLine = cleaned
			}
			if flow.snap.VerificationURL == "" {
				flow.snap.Message = cleaned
			}
		}
		m.mu.Unlock()
	}
}

func (m *AuthManager) setFlowFailed(provider, flowID, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f := m.flows[provider]; f != nil && f.snap.FlowID == flowID {
		f.snap.State = "failed"
		f.snap.NeedsCodeInput = false
		f.snap.Error = sanitizeCLIOutput(msg)
	}
}

// SubmitCode submits either a pasted setup-token (Claude) or an authorization code (Agy / Claude).
func (m *AuthManager) SubmitCode(providerRaw, flowID, code string) (LoginFlowSnapshot, error) {
	if !m.allowOnlineLogin {
		return LoginFlowSnapshot{}, errors.New("online login is disabled on CLI sidecar (CLI_SIDECAR_ALLOW_ONLINE_LOGIN=false)")
	}
	provider, err := validateProvider(providerRaw)
	if err != nil {
		return LoginFlowSnapshot{}, err
	}
	if !m.allowed[provider] {
		return LoginFlowSnapshot{}, fmt.Errorf("CLI provider %q is not allowed on this sidecar", provider)
	}
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return LoginFlowSnapshot{}, errors.New("code/token must be non-empty and single-line")
	}

	// Claude setup-token mode or direct sk-ant-oat* paste.
	if provider == ProviderClaude {
		m.mu.Lock()
		flow := m.flows[provider]
		isSetupToken := strings.HasPrefix(trimmed, "sk-ant-oat") || (flow != nil && flow.snap.Mode == LoginModeSetupToken)
		if flow != nil && flowID != "" && flow.snap.FlowID != strings.TrimSpace(flowID) {
			m.mu.Unlock()
			return LoginFlowSnapshot{}, errors.New("no matching active login flow")
		}
		m.mu.Unlock()
		if isSetupToken {
			return m.saveClaudeSetupToken(flowID, trimmed)
		}
	}

	m.mu.Lock()
	flow := m.flows[provider]
	if flow == nil || (flowID != "" && flow.snap.FlowID != strings.TrimSpace(flowID)) {
		m.mu.Unlock()
		return LoginFlowSnapshot{}, errors.New("no matching active login flow, please restart login")
	}
	if flow.snap.State != "pending" || !flow.snap.NeedsCodeInput || flow.stdin == nil {
		snap := flow.snap
		m.mu.Unlock()
		return snap, errors.New("login flow is not awaiting code input")
	}
	stdin := flow.stdin
	flow.stdin = nil
	flow.snap.Message = "Verifying authorization code..."
	doneCh := flow.doneCh
	m.mu.Unlock()

	_, writeErr := io.WriteString(stdin, trimmed+"\n")
	_ = stdin.Close()
	if writeErr != nil {
		return LoginFlowSnapshot{}, fmt.Errorf("submit code failed: %w", writeErr)
	}

	select {
	case <-doneCh:
	case <-time.After(defaultSubmitWaitTimeout):
	}
	m.mu.Lock()
	snap := flow.snap
	m.mu.Unlock()
	if snap.State == "succeeded" && m.catalog != nil {
		m.catalog.Invalidate(provider)
	}
	return snap, nil
}

func (m *AuthManager) saveClaudeSetupToken(flowID, token string) (LoginFlowSnapshot, error) {
	if !strings.HasPrefix(token, "sk-ant-") || len(token) < 20 {
		return LoginFlowSnapshot{}, errors.New("invalid Claude setup-token format (expected sk-ant-...)")
	}
	m.ensureProviderAuthDir(ProviderClaude)
	target := m.ClaudeTokenFile()
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(token+"\n"), 0o600); err != nil {
		return LoginFlowSnapshot{}, fmt.Errorf("write Claude setup-token: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return LoginFlowSnapshot{}, fmt.Errorf("persist Claude setup-token: %w", err)
	}

	m.mu.Lock()
	if prev := m.flows[ProviderClaude]; prev != nil && prev.cancel != nil {
		prev.cancel()
	}
	fid := strings.TrimSpace(flowID)
	if fid == "" {
		fid = newFlowID()
	}
	now := m.now()
	snap := LoginFlowSnapshot{
		FlowID:         fid,
		Provider:       ProviderClaude,
		Mode:           LoginModeSetupToken,
		State:          "succeeded",
		NeedsCodeInput: false,
		Message:        "Claude setup-token saved",
		StartedAt:      now.UnixMilli(),
	}
	doneCh := make(chan struct{})
	close(doneCh)
	m.flows[ProviderClaude] = &activeLoginFlow{
		snap:    snap,
		readyCh: make(chan struct{}),
		doneCh:  doneCh,
	}
	m.mu.Unlock()

	if m.catalog != nil {
		m.catalog.Invalidate(ProviderClaude)
	}
	return snap, nil
}

// CancelLogin cancels any active login flow for provider.
func (m *AuthManager) CancelLogin(providerRaw string) error {
	provider, err := validateProvider(providerRaw)
	if err != nil {
		return err
	}
	m.mu.Lock()
	flow := m.flows[provider]
	delete(m.flows, provider)
	m.mu.Unlock()
	if flow != nil && flow.cancel != nil {
		flow.cancel()
		if flow.doneCh != nil {
			select {
			case <-flow.doneCh:
			case <-time.After(2 * time.Second):
			}
		}
	}
	return nil
}

// Logout logs out the specified provider and cleans up persisted token files.
func (m *AuthManager) Logout(ctx context.Context, providerRaw string) error {
	provider, err := validateProvider(providerRaw)
	if err != nil {
		return err
	}
	_ = m.CancelLogin(provider)

	if provider == ProviderClaude {
		_ = os.Remove(m.ClaudeTokenFile())
	}

	cliPath := m.ResolveCLI(provider)
	if cliPath != "" {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		args := []string{"logout"}
		if provider == ProviderClaude {
			args = []string{"auth", "logout"}
		}
		cmd := m.execCommand(lctx, cliPath, args...)
		cmd.Env = m.ProviderEnv(provider)
		raw, runErr := cmd.CombinedOutput()
		if runErr != nil {
			// Best-effort local cleanup for codex/claude.
			if provider == ProviderCodex {
				_ = os.Remove(m.CodexAuthFile())
			} else if provider == ProviderClaude {
				// Token file already removed above.
				_ = raw
			} else {
				return fmt.Errorf("%s logout failed: %s", provider, sanitizeCLIOutput(string(raw)))
			}
		}
	} else {
		switch provider {
		case ProviderCodex:
			_ = os.Remove(m.CodexAuthFile())
		case ProviderClaude:
			_ = os.Remove(m.ClaudeTokenFile())
		}
	}

	if m.catalog != nil {
		m.catalog.Invalidate(provider)
	}
	return nil
}

// Close cancels and waits for all active login subprocesses.
func (m *AuthManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	flows := make([]*activeLoginFlow, 0, len(m.flows))
	for k, f := range m.flows {
		flows = append(flows, f)
		delete(m.flows, k)
	}
	m.mu.Unlock()
	for _, f := range flows {
		if f.cancel != nil {
			f.cancel()
		}
		if f.doneCh != nil {
			select {
			case <-f.doneCh:
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func filterEnv(base []string, dropKeys map[string]bool, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if dropKeys[k] {
			continue
		}
		if _, replaced := overrides[k]; replaced {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func newFlowID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func firstLine(s string) string {
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}

// sanitizeCLIOutput strips ANSI sequences and redacts JWT / sk- / ya29 / Bearer secrets.
func sanitizeCLIOutput(raw string) string {
	s := reANSI.ReplaceAllString(raw, "")
	s = reSecretJWT.ReplaceAllString(s, "[REDACTED_JWT]")
	s = reBearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reSecretSK.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > 220 {
		return string(runes[:220]) + "..."
	}
	return s
}
