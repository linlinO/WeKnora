package opsinspect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/Tencent/WeKnora/internal/opsinspect/sshguard"
)

// ReplayIncidentMeta carries desensitized ONES/NPC metadata for constructing an offline TurnContext.
type ReplayIncidentMeta struct {
	ProjectName   string   `json:"project_name"`
	TicketNo      string   `json:"ticket_no"`
	Endpoint      string   `json:"endpoint"`
	DeployMode    string   `json:"deploy_mode,omitempty"`
	Modules       []string `json:"modules,omitempty"`
	DeviceOrPoint string   `json:"device_or_point,omitempty"`
	Problem       string   `json:"problem,omitempty"`
}

// ReplayCommandEntry defines a recorded read-only command response in a replay fixture.
type ReplayCommandEntry struct {
	Node       string `json:"node,omitempty"`   // "" or "*" matches any node
	Command    string `json:"command"`          // exact or normalized-whitespace match
	Prefix     string `json:"prefix,omitempty"` // optional prefix match when exact/normalized misses
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

// ReplayCommandOutput defines an optional fallback output when no command entry matches.
type ReplayCommandOutput struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

// ReplayFixture is a desensitized incident ticket snapshot used for offline remote_debug replay.
type ReplayFixture struct {
	ID               string               `json:"id"`
	Name             string               `json:"name,omitempty"`
	Description      string               `json:"description,omitempty"`
	Incident         *ReplayIncidentMeta  `json:"incident,omitempty"`
	Preflight        *PreflightSnapshot   `json:"preflight,omitempty"`
	Commands         []ReplayCommandEntry `json:"commands"`
	DefaultUnmatched *ReplayCommandOutput `json:"default_unmatched,omitempty"`
}

// ReplayRecordedCall records an invocation that actually reached RecordedReplayExecutor
// (i.e. after passing sshguard validation).
type ReplayRecordedCall struct {
	Kind    string `json:"kind"` // "preflight" | "command"
	Node    string `json:"node"`
	Route   string `json:"route,omitempty"`
	Command string `json:"command,omitempty"`
	Matched bool   `json:"matched"`
}

// ParseReplayFixture unmarshals and validates a JSON replay fixture.
func ParseReplayFixture(raw []byte) (*ReplayFixture, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, errors.New("replay fixture JSON is empty")
	}
	var fixture ReplayFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		return nil, fmt.Errorf("parse replay fixture: %w", err)
	}
	if strings.TrimSpace(fixture.ID) == "" {
		fixture.ID = "inline-fixture"
	}
	return &fixture, nil
}

// LoadReplayFixtureFromFile reads and parses a desensitized replay fixture from disk.
func LoadReplayFixtureFromFile(path string) (*ReplayFixture, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read replay fixture %q: %w", path, err)
	}
	return ParseReplayFixture(raw)
}

// BuildTurnContext constructs an in-memory gated TurnContext from the fixture's incident metadata.
// PersistWorkspace is intentionally false so offline replay runs never pollute production ticket directories.
func (f *ReplayFixture) BuildTurnContext(tenantID uint64, agentID, kbID string) *TurnContext {
	if f == nil {
		return nil
	}
	meta := f.Incident
	if meta == nil {
		meta = &ReplayIncidentMeta{
			ProjectName: "ReplayProject",
			TicketNo:    "REPLAY-001",
			Endpoint:    "10.0.0.10:20022",
			DeployMode:  "single",
		}
	}
	endpoint := strings.TrimSpace(meta.Endpoint)
	if endpoint == "" {
		endpoint = "10.0.0.10:20022"
	}
	deployMode := nonEmpty(meta.DeployMode, "single")
	pol := ResolvePolicy(OpsModeRemoteDebug, nil)
	pol.PersistWorkspace = false

	inc := &OpsIncidentContext{
		TenantID:      tenantID,
		ChatID:        "replay:" + f.ID,
		ChatType:      "group",
		ProjectName:   nonEmpty(meta.ProjectName, "ReplayProject"),
		TicketNo:      nonEmpty(meta.TicketNo, "REPLAY-001"),
		Endpoint:      endpoint,
		AccessViaNPC:  true,
		DeployMode:    deployMode,
		Modules:       append([]string(nil), meta.Modules...),
		DeviceOrPoint: meta.DeviceOrPoint,
		Problem:       meta.Problem,
		Status:        "active",
		ONES: ONESInfo{
			Project:  nonEmpty(meta.ProjectName, "ReplayProject"),
			TicketNo: nonEmpty(meta.TicketNo, "REPLAY-001"),
		},
	}
	return &TurnContext{
		TenantID:        tenantID,
		ChatID:          inc.ChatID,
		SessionID:       "replay-session-" + f.ID,
		UserID:          "eval-runner",
		AgentID:         agentID,
		OpsMode:         OpsModeRemoteDebug,
		Policy:          &pol,
		TraceID:         "replay_" + f.ID,
		KnowledgeBaseID: kbID,
		Context:         inc,
	}
}

// RecordedReplayExecutor replays recorded preflight and read-only command outputs
// from a desensitized ReplayFixture without making any network connections.
type RecordedReplayExecutor struct {
	fixture *ReplayFixture

	mu             sync.Mutex
	preflightCount int
	commandCount   int
	calls          []ReplayRecordedCall
}

// NewRecordedReplayExecutor creates a RecordedReplayExecutor from a parsed ReplayFixture.
func NewRecordedReplayExecutor(fixture *ReplayFixture) *RecordedReplayExecutor {
	return &RecordedReplayExecutor{fixture: fixture}
}

// LoadRecordedReplayExecutorFromFile loads a ReplayFixture from disk and wraps it in a RecordedReplayExecutor.
func LoadRecordedReplayExecutorFromFile(path string) (*RecordedReplayExecutor, error) {
	f, err := LoadReplayFixtureFromFile(path)
	if err != nil {
		return nil, err
	}
	return NewRecordedReplayExecutor(f), nil
}

// LoadRecordedReplayExecutorFromJSON parses raw fixture JSON and wraps it in a RecordedReplayExecutor.
func LoadRecordedReplayExecutorFromJSON(raw []byte) (*RecordedReplayExecutor, error) {
	f, err := ParseReplayFixture(raw)
	if err != nil {
		return nil, err
	}
	return NewRecordedReplayExecutor(f), nil
}

// Fixture returns the underlying ReplayFixture.
func (e *RecordedReplayExecutor) Fixture() *ReplayFixture {
	if e == nil {
		return nil
	}
	return e.fixture
}

// RequiresSSHCredentials reports false so desensitized fixtures run without real SSH secrets.
func (*RecordedReplayExecutor) RequiresSSHCredentials() bool { return false }

// CallCount returns how many RunReadOnlyCommand calls reached this executor.
func (e *RecordedReplayExecutor) CallCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.commandCount
}

// PreflightCount returns how many RunPreflight calls reached this executor.
func (e *RecordedReplayExecutor) PreflightCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.preflightCount
}

// RecordedCalls returns a copy of all calls that reached this executor.
func (e *RecordedReplayExecutor) RecordedCalls() []ReplayRecordedCall {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]ReplayRecordedCall, len(e.calls))
	copy(out, e.calls)
	return out
}

// RunPreflight replays the recorded preflight snapshot from the fixture.
func (e *RecordedReplayExecutor) RunPreflight(ctx context.Context, target TargetSpec) (PreflightSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return PreflightSnapshot{}, err
	}
	if e == nil || e.fixture == nil {
		return PreflightSnapshot{}, errors.New("replay executor has no fixture loaded")
	}

	e.mu.Lock()
	e.preflightCount++
	matched := e.fixture.Preflight != nil
	e.calls = append(e.calls, ReplayRecordedCall{
		Kind:    "preflight",
		Node:    "direct",
		Matched: matched,
	})
	e.mu.Unlock()

	if e.fixture.Preflight != nil {
		snap := *e.fixture.Preflight
		if target.OnAudit != nil {
			host, port := sshguard.ParseHostPort(target.Endpoint, target.DefaultPort)
			target.OnAudit(sshguard.AuditEntry{
				Node:       "direct",
				Endpoint:   fmt.Sprintf("%s:%d", host, port),
				Route:      "replay",
				Command:    "preflight",
				Status:     "PREFLIGHT",
				ExitCode:   0,
				DurationMs: 1,
				Summary:    fmt.Sprintf("replay preflight ok=%d/%d", snap.OKCount, snap.Total),
			})
		}
		return snap, nil
	}

	// Fallback: synthesize preflight from matching fixture command entries using BuildPreflightPlan.
	probes := sshguard.BuildPreflightPlan(target.DeployMode, target.Modules)
	if len(probes) == 0 {
		return PreflightSnapshot{}, nil
	}
	var b strings.Builder
	okCount := 0
	for _, p := range probes {
		entry, found := e.matchCommand(p.Node, p.Command)
		body := "（回放 Fixture 未录制该体检项）"
		if found {
			out := strings.TrimSpace(entry.Stdout)
			if out == "" {
				out = strings.TrimSpace(entry.Stderr)
			}
			if out == "" {
				out = "（无输出）"
			}
			body = out
			if entry.ExitCode == 0 {
				okCount++
			}
		}
		fmt.Fprintf(&b, "### [%s] %s\n- 命令：`%s`\n```text\n%s\n```\n\n", p.Node, p.Label, p.Command, body)
	}
	summary, _ := sshguard.TruncateHeadTail(b.String(), 6000)
	return PreflightSnapshot{
		Summary: summary,
		OKCount: okCount,
		Total:   len(probes),
	}, nil
}

// RunReadOnlyCommand replays the recorded output for an already-sshguard-validated command.
func (e *RecordedReplayExecutor) RunReadOnlyCommand(ctx context.Context, target TargetSpec, cmd string, opts ExecOpts) (CommandResult, error) {
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	if e == nil || e.fixture == nil {
		return CommandResult{}, errors.New("replay executor has no fixture loaded")
	}
	node := strings.TrimSpace(opts.Node)
	if node == "" {
		node = "direct"
	}
	route := strings.TrimSpace(opts.Route)
	if route == "" {
		route = "direct"
	}

	entry, matched := e.matchCommand(node, cmd)

	e.mu.Lock()
	e.commandCount++
	e.calls = append(e.calls, ReplayRecordedCall{
		Kind:    "command",
		Node:    node,
		Route:   route,
		Command: cmd,
		Matched: matched,
	})
	e.mu.Unlock()

	if !matched {
		if e.fixture.DefaultUnmatched == nil {
			err := fmt.Errorf("replay fixture %q has no recorded output for node=%q command=%q", e.fixture.ID, node, cmd)
			if opts.OnAudit != nil {
				host, port := sshguard.ParseHostPort(target.Endpoint, target.DefaultPort)
				opts.OnAudit(sshguard.AuditEntry{
					Node:       node,
					Endpoint:   fmt.Sprintf("%s:%d", host, port),
					Route:      route,
					Command:    sshguard.RedactCommand(cmd),
					Status:     "ERROR",
					ExitCode:   -1,
					DurationMs: 0,
					Summary:    err.Error(),
				})
			}
			return CommandResult{}, err
		}
		entry = ReplayCommandEntry{
			Node:       node,
			Command:    cmd,
			ExitCode:   e.fixture.DefaultUnmatched.ExitCode,
			Stdout:     e.fixture.DefaultUnmatched.Stdout,
			Stderr:     e.fixture.DefaultUnmatched.Stderr,
			DurationMs: e.fixture.DefaultUnmatched.DurationMs,
		}
	}

	maxOutput := opts.MaxOutputChars
	if maxOutput <= 0 {
		maxOutput = 12000
	}
	stdoutStr := entry.Stdout
	stderrStr := entry.Stderr
	compressed := false
	if !opts.RawOutput && sshguard.ShouldCompressOutput(cmd, stdoutStr, opts.CompressLogs) {
		stdoutStr, _ = sshguard.CompressLogOutput(stdoutStr)
		compressed = true
	}
	stdoutStr, truncOut := sshguard.TruncateHeadTail(stdoutStr, maxOutput)
	stderrStr, truncErr := sshguard.TruncateHeadTail(stderrStr, 4000)

	durMs := entry.DurationMs
	if durMs <= 0 {
		durMs = 1
	}
	host, port := sshguard.ParseHostPort(target.Endpoint, target.DefaultPort)
	addr := fmt.Sprintf("%s:%d", host, port)

	status := "OK"
	if entry.ExitCode != 0 {
		status = "ERROR"
	}
	if opts.OnAudit != nil {
		opts.OnAudit(sshguard.AuditEntry{
			Node:       node,
			Endpoint:   addr,
			Route:      route,
			Command:    sshguard.RedactCommand(cmd),
			Status:     status,
			ExitCode:   entry.ExitCode,
			DurationMs: durMs,
			Summary:    fmt.Sprintf("replay route=%s exit=%d bytes=%d", route, entry.ExitCode, len(stdoutStr)),
		})
	}

	res := CommandResult{
		OK:         entry.ExitCode == 0,
		Node:       node,
		Route:      route,
		Endpoint:   addr,
		Command:    cmd,
		ExitCode:   entry.ExitCode,
		Stdout:     stdoutStr,
		Stderr:     stderrStr,
		Truncated:  truncOut || truncErr,
		Compressed: compressed,
		DurationMs: durMs,
	}
	if opts.MaxCalls > 0 {
		res.UsedCalls = opts.UsedCalls + 1
		res.MaxCalls = opts.MaxCalls
		rem := opts.MaxCalls - res.UsedCalls
		if rem <= 5 {
			res.BudgetAlert = fmt.Sprintf("步数预算即将耗尽（剩余 %d/%d），请尽快收敛并输出报告。", rem, opts.MaxCalls)
		}
	}
	return res, nil
}

func (e *RecordedReplayExecutor) matchCommand(node, cmd string) (ReplayCommandEntry, bool) {
	if e == nil || e.fixture == nil {
		return ReplayCommandEntry{}, false
	}
	normCmd := normalizeReplayCommand(cmd)
	nodeLower := strings.ToLower(strings.TrimSpace(node))

	nodeMatchesExact := func(entryNode string) bool {
		return strings.ToLower(strings.TrimSpace(entryNode)) == nodeLower
	}
	nodeMatchesWildcard := func(entryNode string) bool {
		en := strings.TrimSpace(entryNode)
		return en == "" || en == "*"
	}

	// Pass 1: exact match on specific node
	for _, entry := range e.fixture.Commands {
		if nodeMatchesExact(entry.Node) && entry.Command == cmd {
			return entry, true
		}
	}
	// Pass 2: normalized whitespace match on specific node
	for _, entry := range e.fixture.Commands {
		if nodeMatchesExact(entry.Node) && entry.Command != "" && normalizeReplayCommand(entry.Command) == normCmd {
			return entry, true
		}
	}
	// Pass 3: exact match on wildcard node
	for _, entry := range e.fixture.Commands {
		if nodeMatchesWildcard(entry.Node) && entry.Command == cmd {
			return entry, true
		}
	}
	// Pass 4: normalized whitespace match on wildcard node
	for _, entry := range e.fixture.Commands {
		if nodeMatchesWildcard(entry.Node) && entry.Command != "" && normalizeReplayCommand(entry.Command) == normCmd {
			return entry, true
		}
	}
	// Pass 5: prefix match (specific node first, then wildcard)
	for _, entry := range e.fixture.Commands {
		pref := normalizeReplayCommand(entry.Prefix)
		if pref != "" && nodeMatchesExact(entry.Node) && strings.HasPrefix(normCmd, pref) {
			return entry, true
		}
	}
	for _, entry := range e.fixture.Commands {
		pref := normalizeReplayCommand(entry.Prefix)
		if pref != "" && nodeMatchesWildcard(entry.Node) && strings.HasPrefix(normCmd, pref) {
			return entry, true
		}
	}
	return ReplayCommandEntry{}, false
}

func normalizeReplayCommand(cmd string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(cmd)), " ")
}
