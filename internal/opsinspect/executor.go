package opsinspect

import (
	"context"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/opsinspect/sshguard"
)

// TargetSpec describes the resolved remote host target, credentials, and
// guardrails passed to a RemoteCommandExecutor.
type TargetSpec struct {
	Endpoint         string
	Username         string
	Password         string
	CredentialSource string
	DefaultPort      int
	DeployMode       string
	Modules          []string
	DeviceOrPoint    string
	ExtraNotes       []string
	AllowedTargets   string
	CommandPolicy    sshguard.CommandPolicy
	MaxCalls         int
	OnAudit          func(sshguard.AuditEntry)
	CountUsedCalls   func() int
}

// PreflightSnapshot is the aggregated baseline triage output returned by RunPreflight.
type PreflightSnapshot struct {
	Summary string `json:"summary"`
	OKCount int    `json:"ok_count"`
	Total   int    `json:"total"`
}

// ExecOpts carries per-command execution options after sshguard validation has passed.
type ExecOpts struct {
	Node           string
	Hops           []string
	Route          string
	WrappedCommand string
	RawOutput      bool
	CompressLogs   bool
	MaxOutputChars int
	UsedCalls      int
	MaxCalls       int
	OnAudit        func(sshguard.AuditEntry)
	CountUsedCalls func() int
}

// CommandResult aliases sshguard.ExecuteResult so callers keep exact wire compatibility.
type CommandResult = sshguard.ExecuteResult

// RemoteCommandExecutor abstracts remote read-only SSH execution so production uses
// LiveSSHExecutor while offline evaluation and CI regression inject RecordedReplayExecutor.
//
// Security invariant: sshguard validation (target CIDR, read-only command whitelist,
// step budget, and multi-hop syntax) is ALWAYS enforced by opsinspect.Service BEFORE
// invoking any RemoteCommandExecutor implementation.
type RemoteCommandExecutor interface {
	RunPreflight(ctx context.Context, target TargetSpec) (PreflightSnapshot, error)
	RunReadOnlyCommand(ctx context.Context, target TargetSpec, cmd string, opts ExecOpts) (CommandResult, error)
}

// credentialAwareExecutor allows non-live executors (e.g. RecordedReplayExecutor)
// to run desensitized offline fixtures without requiring real SSH passwords.
type credentialAwareExecutor interface {
	RequiresSSHCredentials() bool
}

func executorRequiresCredentials(exec RemoteCommandExecutor) bool {
	if exec == nil {
		return true
	}
	if ca, ok := exec.(credentialAwareExecutor); ok {
		return ca.RequiresSSHCredentials()
	}
	return true
}

// LiveSSHExecutor is the production RemoteCommandExecutor backed by sshguard's SSH client.
type LiveSSHExecutor struct{}

// NewLiveSSHExecutor returns the default production SSH executor.
func NewLiveSSHExecutor() *LiveSSHExecutor {
	return &LiveSSHExecutor{}
}

// RequiresSSHCredentials reports true: live SSH always requires a configured password.
func (*LiveSSHExecutor) RequiresSSHCredentials() bool { return true }

// RunPreflight executes concurrent read-only preflight checks over live SSH.
func (*LiveSSHExecutor) RunPreflight(ctx context.Context, target TargetSpec) (PreflightSnapshot, error) {
	summary, okCount, total, err := sshguard.RunPreflightTriage(ctx, sshguard.PreflightOptions{
		Endpoint:         target.Endpoint,
		Username:         target.Username,
		Password:         target.Password,
		CredentialSource: target.CredentialSource,
		DefaultPort:      target.DefaultPort,
		DeployMode:       target.DeployMode,
		Modules:          target.Modules,
		DeviceOrPoint:    target.DeviceOrPoint,
		ExtraNotes:       target.ExtraNotes,
		AllowedTargets:   target.AllowedTargets,
		CommandPolicy:    target.CommandPolicy,
		OnAudit:          target.OnAudit,
	})
	if err != nil {
		return PreflightSnapshot{}, err
	}
	return PreflightSnapshot{
		Summary: summary,
		OKCount: okCount,
		Total:   total,
	}, nil
}

// RunReadOnlyCommand executes a single validated read-only command over live SSH.
func (*LiveSSHExecutor) RunReadOnlyCommand(ctx context.Context, target TargetSpec, cmd string, opts ExecOpts) (CommandResult, error) {
	onAudit := opts.OnAudit
	if onAudit == nil {
		onAudit = target.OnAudit
	}
	countUsed := opts.CountUsedCalls
	if countUsed == nil {
		countUsed = target.CountUsedCalls
	}
	maxCalls := opts.MaxCalls
	if maxCalls <= 0 {
		maxCalls = target.MaxCalls
	}
	compressLogs := opts.CompressLogs
	if !compressLogs && !opts.RawOutput {
		compressLogs = true
	}
	cli := sshguard.NewClient(sshguard.ClientOptions{
		Endpoint:         target.Endpoint,
		Username:         target.Username,
		Password:         target.Password,
		CredentialSource: target.CredentialSource,
		DefaultPort:      target.DefaultPort,
		DeployMode:       target.DeployMode,
		AllowedTargets:   target.AllowedTargets,
		CommandPolicy:    target.CommandPolicy,
		MaxOutputChars:   opts.MaxOutputChars,
		MaxCalls:         maxCalls,
		CompressLogs:     compressLogs,
		CountUsedCalls:   countUsed,
		OnAudit:          onAudit,
	})
	return cli.Execute(ctx, cmd, opts.Node, opts.Hops, opts.RawOutput)
}

type remoteCommandExecutorCtxKey struct{}

// WithRemoteCommandExecutor attaches a request/turn-scoped RemoteCommandExecutor to ctx.
// Used by offline evaluation and replay runs so concurrent evals never mutate the shared Service.
func WithRemoteCommandExecutor(ctx context.Context, exec RemoteCommandExecutor) context.Context {
	if ctx == nil || exec == nil {
		return ctx
	}
	return context.WithValue(ctx, remoteCommandExecutorCtxKey{}, exec)
}

// RemoteCommandExecutorFromContext retrieves a context-scoped RemoteCommandExecutor, if set.
func RemoteCommandExecutorFromContext(ctx context.Context) RemoteCommandExecutor {
	if ctx == nil {
		return nil
	}
	exec, _ := ctx.Value(remoteCommandExecutorCtxKey{}).(RemoteCommandExecutor)
	return exec
}

func emitBlockedAudit(onAudit func(sshguard.AuditEntry), target TargetSpec, node, route, cmd, reason string, start time.Time) {
	if onAudit == nil {
		return
	}
	host, port := sshguard.ParseHostPort(target.Endpoint, target.DefaultPort)
	endpoint := strings.TrimSpace(target.Endpoint)
	if host != "" {
		endpoint = host + ":" + itoa(port)
	}
	onAudit(sshguard.AuditEntry{
		Node:       node,
		Endpoint:   endpoint,
		Route:      route,
		Command:    sshguard.RedactCommand(cmd),
		Status:     "BLOCKED",
		ExitCode:   -1,
		DurationMs: time.Since(start).Milliseconds(),
		Summary:    reason,
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
