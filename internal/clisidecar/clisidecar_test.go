package clisidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSanitizeCLIOutput(t *testing.T) {
	raw := "\x1b[32mBearer eyJhbGciOiJIUzI1NiJ9.abcdefghijkl.mnopqrstuvwx\x1b[0m sk-ant-oat01-1234567890abcdef ya29.a0ARrdaM1234567890"
	got := sanitizeCLIOutput(raw)
	for _, secret := range []string{"eyJhbGciOiJIUzI1NiJ9", "sk-ant-oat01", "ya29.a0ARrdaM", "\x1b["} {
		if strings.Contains(got, secret) {
			t.Fatalf("expected %q to be redacted, got: %s", secret, got)
		}
	}
	if !strings.Contains(got, "[REDACTED") {
		t.Fatalf("expected redaction marker, got: %s", got)
	}
}

func TestParseCodexModelListResponse(t *testing.T) {
	raw := `{"jsonrpc":"2.0","id":2,"result":{"data":[{"id":"gpt-5.4","displayName":"GPT 5.4","isDefault":true},{"id":"hidden-m","hidden":true},{"id":"gpt-5.3-codex","displayName":"GPT 5.3 Codex"}]}}`
	models, def, err := parseCodexModelListResponse([]byte(raw))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if def != "gpt-5.4" {
		t.Fatalf("expected default gpt-5.4, got %s", def)
	}
	if len(models) != 2 {
		t.Fatalf("expected 2 visible models, got %d", len(models))
	}
}

func TestParseAgyModelsOutput(t *testing.T) {
	raw := "Fetching models...\n\x1b[0mgemini-2.5-pro\tGemini 2.5 Pro\nclaude-sonnet-4\tClaude Sonnet 4\n"
	models, def, err := parseAgyModelsOutput(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if def != "gemini-2.5-pro" || len(models) != 2 {
		t.Fatalf("unexpected parse result: def=%s models=%+v", def, models)
	}
}

func TestAuthManagerClaudeSetupTokenAndDisableGate(t *testing.T) {
	dir := t.TempDir()
	mgrOff := NewAuthManager(AuthManagerConfig{
		AuthDir:          dir,
		AllowOnlineLogin: false,
	})
	if _, err := mgrOff.StartLogin(ProviderClaude, LoginModeSetupToken); err == nil {
		t.Fatal("expected StartLogin to fail when allowOnlineLogin is false")
	}

	cat := NewModelCatalog(time.Minute)
	mgr := NewAuthManager(AuthManagerConfig{
		AuthDir:          dir,
		AllowOnlineLogin: true,
		Catalog:          cat,
		LookPath:         func(string) (string, error) { return "", exec.ErrNotFound },
	})
	cat.SetAuthManager(mgr)

	snap, err := mgr.StartLogin(ProviderClaude, LoginModeSetupToken)
	if err != nil {
		t.Fatalf("StartLogin failed: %v", err)
	}
	if snap.State != "pending" || !snap.NeedsCodeInput {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	fakeToken := "sk-ant-oat01-abcdefghijklmnopqrstuvwxyz123456"
	res, err := mgr.SubmitCode(ProviderClaude, snap.FlowID, fakeToken)
	if err != nil {
		t.Fatalf("SubmitCode failed: %v", err)
	}
	if res.State != "succeeded" {
		t.Fatalf("expected succeeded, got %+v", res)
	}
	if strings.Contains(res.Message, "sk-ant-") {
		t.Fatalf("token leaked into snapshot message: %s", res.Message)
	}
	if got := mgr.ReadClaudeToken(); got != fakeToken {
		t.Fatalf("stored token mismatch")
	}
	if info, err := os.Stat(filepath.Join(dir, "claude", claudeTokenFileName)); err != nil || info.Size() == 0 {
		t.Fatalf("expected persisted token file: %v", err)
	}

	if err := mgr.Logout(context.Background(), ProviderClaude); err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if got := mgr.ReadClaudeToken(); got != "" {
		t.Fatalf("expected token removed after logout")
	}
}

func TestSidecarServerAuthAndModels(t *testing.T) {
	dir := t.TempDir()
	cat := NewModelCatalog(time.Minute)
	authMgr := NewAuthManager(AuthManagerConfig{
		AuthDir:          dir,
		AllowOnlineLogin: false,
		Catalog:          cat,
		LookPath:         func(string) (string, error) { return "", exec.ErrNotFound },
	})
	cat.SetAuthManager(authMgr)
	srv := NewServer(ServerConfig{
		Secret:  "test-secret",
		AuthMgr: authMgr,
		Catalog: cat,
		Runner:  NewRunner(authMgr),
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Healthz is public.
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Unauthenticated status rejected.
	resp, err = http.Get(ts.URL + "/v1/cli/status")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// Client with secret succeeds.
	client := NewClient(ts.URL, "test-secret")
	st, err := client.Status(context.Background())
	if err != nil {
		t.Fatalf("client.Status failed: %v", err)
	}
	if !st.OK || len(st.Providers) != 3 || st.AllowOnlineLogin {
		t.Fatalf("unexpected status: %+v", st)
	}
	models, err := client.ListModels(context.Background(), ProviderClaude)
	if err != nil || len(models.Models) == 0 {
		t.Fatalf("ListModels(claude) failed: models=%+v err=%v", models, err)
	}

	// Auth start forbidden when disabled.
	if _, err := client.StartLogin(context.Background(), StartLoginRequest{Provider: ProviderClaude, Mode: LoginModeSetupToken}); err == nil {
		t.Fatal("expected StartLogin to return error when disabled")
	}

	// Check JSON encoding does not include raw secrets.
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "test-secret") {
		t.Fatal("secret leaked into status JSON")
	}
}

func TestRenderCodexConfigTOML(t *testing.T) {
	cfg := renderCodexConfigTOML(AgentRunRequest{
		Provider:      ProviderCodex,
		Model:         "gpt-5.4",
		MCPURL:        "http://app:8080/internal/cli-mcp/abc123",
		MCPToken:      "abc123",
		MCPServerName: "weknora",
	})
	for _, want := range []string{
		`forced_login_method = "chatgpt"`,
		`sandbox_mode = "read-only"`,
		`[mcp_servers.weknora]`,
		`url = "http://app:8080/internal/cli-mcp/abc123"`,
		`bearer_token_env_var = "WEKNORA_MCP_TOKEN"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("missing %q in config.toml:\n%s", want, cfg)
		}
	}
}

func TestHelperCLIProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	fmt.Fprintln(os.Stdout, "https://accounts.google.com/o/oauth2/auth?client_id=test")
	sc := bufio.NewScanner(os.Stdin)
	sc.Scan()
	fmt.Fprintln(os.Stderr, `Error: token exchange failed: oauth2: "invalid_grant" "Malformed auth code."`)
	os.Exit(1)
}

func TestAuthManagerLoginFailureSurfacesRealError(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	dir := t.TempDir()
	mgr := NewAuthManager(AuthManagerConfig{
		AuthDir:          dir,
		AllowOnlineLogin: true,
		LookPath:         func(string) (string, error) { return os.Args[0], nil },
		ExecCommand: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			return exec.CommandContext(ctx, os.Args[0], "-test.run=TestHelperCLIProcess", "--")
		},
	})

	startSnap, err := mgr.StartLogin(ProviderAgy, LoginModeAuthCode)
	if err != nil {
		t.Fatalf("StartLogin failed: %v", err)
	}
	if !strings.Contains(startSnap.VerificationURL, "https://accounts.google.com/o/oauth2/auth") {
		t.Fatalf("expected verification URL, got: %+v", startSnap)
	}

	res, err := mgr.SubmitCode(ProviderAgy, startSnap.FlowID, "bad-code")
	if err != nil {
		t.Fatalf("SubmitCode returned unexpected error: %v", err)
	}
	if res.State != "failed" {
		t.Fatalf("expected state=failed, got: %+v", res)
	}
	if res.Error == "Login cancelled" {
		t.Fatalf("real CLI error was masked as Login cancelled: %+v", res)
	}
	if !strings.Contains(res.Error, "invalid_grant") {
		t.Fatalf("expected error to contain invalid_grant, got: %q", res.Error)
	}
}
