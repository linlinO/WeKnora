package sshguard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// AuditEntry carries one audited SSH command execution (or rejection).
type AuditEntry struct {
	Node       string
	Endpoint   string
	Route      string
	Command    string
	Status     string // OK | ERROR | BLOCKED | PREFLIGHT
	ExitCode   int
	DurationMs int64
	Summary    string
}

type ExecuteResult struct {
	OK          bool   `json:"ok"`
	Node        string `json:"node"`
	Route       string `json:"route"`
	Endpoint    string `json:"endpoint"`
	Command     string `json:"command"`
	ExitCode    int    `json:"exit_code"`
	Stdout      string `json:"stdout"`
	Stderr      string `json:"stderr"`
	Truncated   bool   `json:"truncated"`
	Compressed  bool   `json:"compressed"`
	DurationMs  int64  `json:"duration_ms"`
	UsedCalls   int    `json:"used_calls,omitempty"`
	MaxCalls    int    `json:"max_calls,omitempty"`
	BudgetAlert string `json:"budget_alert,omitempty"`
}

type ClientOptions struct {
	Endpoint         string
	Username         string
	Password         string
	CredentialSource string // "context" | "default" (diagnostic label only; never includes secret)
	DefaultPort      int
	DeployMode       string
	AllowedTargets   string
	CommandPolicy    CommandPolicy
	ConnectTimeout   time.Duration
	CommandTimeout   time.Duration
	MaxOutputChars   int
	MaxCalls         int
	AuditStatus      string // defaults to OK/ERROR; preflight passes PREFLIGHT
	CompressLogs     bool
	CountUsedCalls   func() int
	OnAudit          func(AuditEntry)
}

type Client struct {
	opts ClientOptions
	host string
	port int
}

func ParseHostPort(endpoint string, defaultPort int) (string, int) {
	if defaultPort <= 0 {
		defaultPort = 22
	}
	text := strings.TrimSpace(endpoint)
	if idx := strings.LastIndex(text, ":"); idx > 0 {
		if p, err := strconv.Atoi(strings.TrimSpace(text[idx+1:])); err == nil && p >= 1 && p <= 65535 {
			return strings.TrimSpace(text[:idx]), p
		}
	}
	return text, defaultPort
}

func NewClient(opts ClientOptions) *Client {
	if opts.DefaultPort <= 0 {
		opts.DefaultPort = 22
	}
	if opts.ConnectTimeout <= 0 {
		opts.ConnectTimeout = 10 * time.Second
	}
	if opts.CommandTimeout <= 0 {
		opts.CommandTimeout = 60 * time.Second
	}
	if opts.MaxOutputChars <= 0 {
		opts.MaxOutputChars = 12000
	}
	if opts.DeployMode == "" {
		opts.DeployMode = "single"
	}
	host, port := ParseHostPort(opts.Endpoint, opts.DefaultPort)
	return &Client{opts: opts, host: host, port: port}
}

func BuildMultiHopRemoteCommand(validatedCmd string, hops []string, deployMode string) (string, string, error) {
	if len(hops) == 0 {
		return validatedCmd, "direct", nil
	}
	mode := strings.ToLower(strings.TrimSpace(deployMode))
	if mode != "dual" && mode != "multi" && mode != "cluster" {
		return "", "", &ReadOnlyError{Reason: fmt.Sprintf("当前为 %s 模式，未开放多级跳转（仅 dual/multi/cluster 支持 hops）", mode)}
	}
	if len(hops) > 3 {
		return "", "", &ReadOnlyError{Reason: "多级跳转最多允许 3 跳"}
	}
	wrapped := validatedCmd
	for i := len(hops) - 1; i >= 0; i-- {
		hop := strings.TrimSpace(hops[i])
		if hop == "" {
			return "", "", &ReadOnlyError{Reason: "跳转节点不能为空"}
		}
		switch {
		case strings.HasPrefix(hop, "docker:"):
			target := strings.TrimPrefix(hop, "docker:")
			if !safeContainerRe.MatchString(target) {
				return "", "", &ReadOnlyError{Reason: fmt.Sprintf("非法容器名 `%s`", target)}
			}
			wrapped = fmt.Sprintf("docker exec -i %s sh -c %s", target, ShellQuote(wrapped))
		case strings.HasPrefix(hop, "k8s:"):
			spec := strings.TrimPrefix(hop, "k8s:")
			parts := strings.Split(spec, "/")
			if len(parts) != 2 || !safeK8sNameRe.MatchString(parts[0]) || !safeK8sNameRe.MatchString(parts[1]) {
				return "", "", &ReadOnlyError{Reason: fmt.Sprintf("非法 k8s 跳转目标 `%s`（需为 k8s:<ns>/<pod>）", hop)}
			}
			wrapped = fmt.Sprintf("kubectl exec -n %s %s -- sh -c %s", parts[0], parts[1], ShellQuote(wrapped))
		default:
			m := safeSSHHostRe.FindStringSubmatch(hop)
			if len(m) == 0 {
				return "", "", &ReadOnlyError{Reason: fmt.Sprintf("非法 SSH 跳转目标 `%s`", hop)}
			}
			user, host, portStr := m[1], m[2], m[3]
			portArg := ""
			if portStr != "" {
				p, err := strconv.Atoi(portStr)
				if err != nil || p < 1 || p > 65535 {
					return "", "", &ReadOnlyError{Reason: fmt.Sprintf("非法 SSH 端口 `%s`", portStr)}
				}
				portArg = fmt.Sprintf("-p %d ", p)
			}
			target := host
			if user != "" {
				target = user + "@" + host
			}
			wrapped = fmt.Sprintf("ssh -o BatchMode=yes -o StrictHostKeyChecking=no -o ConnectTimeout=8 %s%s %s",
				portArg, ShellQuote(target), ShellQuote(wrapped))
		}
	}
	return wrapped, strings.Join(hops, " -> "), nil
}

func (c *Client) recordAudit(node, route, cmd, status string, exitCode int, durMs int64, summary string) {
	if c.opts.OnAudit == nil {
		return
	}
	c.opts.OnAudit(AuditEntry{
		Node:       node,
		Endpoint:   fmt.Sprintf("%s:%d", c.host, c.port),
		Route:      route,
		Command:    RedactCommand(cmd),
		Status:     status,
		ExitCode:   exitCode,
		DurationMs: durMs,
		Summary:    summary,
	})
}

const minSlowScanTimeout = 180 * time.Second

var slowScanBaseCommands = map[string]bool{
	"zgrep": true, "zcat": true, "xzcat": true, "bzcat": true,
	"tar": true, "unzip": true, "gzip": true,
}

// EffectiveCommandTimeout extends the execution timeout to at least 180s for
// archive/compressed-log scanning commands (unwrapping a leading timeout wrapper).
func EffectiveCommandTimeout(command string, base time.Duration) time.Duration {
	if base <= 0 {
		base = 60 * time.Second
	}
	eff := base
	for _, seg := range splitPipeline(command) {
		tokens, err := splitPOSIXArgs(seg)
		if err != nil {
			tokens = strings.Fields(seg)
		}
		if len(tokens) == 0 {
			continue
		}
		cmdName := tokens[0]
		if idx := strings.LastIndex(cmdName, "/"); idx >= 0 {
			cmdName = cmdName[idx+1:]
		}
		if cmdName == "timeout" {
			idx := 1
			for idx < len(tokens) && strings.HasPrefix(tokens[idx], "-") {
				if tokens[idx] == "-k" || tokens[idx] == "-s" || tokens[idx] == "--kill-after" || tokens[idx] == "--signal" {
					idx += 2
				} else {
					idx++
				}
			}
			if idx+1 < len(tokens) {
				cmdName = tokens[idx+1]
				if slash := strings.LastIndex(cmdName, "/"); slash >= 0 {
					cmdName = cmdName[slash+1:]
				}
			}
		}
		if slowScanBaseCommands[cmdName] && eff < minSlowScanTimeout {
			eff = minSlowScanTimeout
		}
	}
	return eff
}

// BuildBudgetAlert emits tiered convergence guidance at 50%, 80%, and <=3 remaining calls.
func BuildBudgetAlert(usedCalls, maxCalls int) string {
	if maxCalls <= 0 {
		return ""
	}
	rem := maxCalls - usedCalls
	if rem < 0 {
		rem = 0
	}
	if rem <= 3 {
		return fmt.Sprintf("步数预算即将耗尽（剩余 %d/%d），请立即收尾总结当前证据与下一步候选方向。", rem, maxCalls)
	}
	if maxCalls >= 10 {
		highMark := int(float64(maxCalls) * 0.8)
		if highMark < 1 {
			highMark = 1
		}
		midMark := int(float64(maxCalls) * 0.5)
		if midMark < 1 {
			midMark = 1
		}
		if usedCalls == highMark {
			return fmt.Sprintf("高水位收敛提醒：已执行 %d/%d 条只读命令（80%%）。如已定位根因请立即输出报告；若仍无突破请停止发散并汇总候选方向。", usedCalls, maxCalls)
		}
		if usedCalls == midMark {
			return fmt.Sprintf("中段收敛提醒：已执行 %d/%d 条只读命令（50%%）。请自查是否已拿到可闭环证据；如已拿到请及时收尾，避免过度排查。", usedCalls, maxCalls)
		}
	}
	return ""
}

func (c *Client) Execute(ctx context.Context, command, node string, hops []string, rawOutput bool) (ExecuteResult, error) {
	if node == "" {
		node = "direct"
	}
	start := time.Now()
	if err := ValidateAllowedTarget(c.host, c.opts.AllowedTargets); err != nil {
		c.recordAudit(node, "direct", command, "BLOCKED", -1, time.Since(start).Milliseconds(), err.Error())
		return ExecuteResult{}, err
	}
	validated, err := ValidateReadOnlyCommandWithPolicy(command, c.opts.CommandPolicy)
	if err != nil {
		c.recordAudit(node, "direct", command, "BLOCKED", -1, time.Since(start).Milliseconds(), err.Error())
		return ExecuteResult{}, err
	}

	var usedCalls int
	if c.opts.MaxCalls > 0 && c.opts.AuditStatus != "PREFLIGHT" && c.opts.CountUsedCalls != nil {
		usedCalls = c.opts.CountUsedCalls()
		if usedCalls >= c.opts.MaxCalls {
			msg := fmt.Sprintf("本轮只读查询步数预算已用完（%d/%d），请立即收敛并基于现有证据输出阶段结论与候选方向。", usedCalls, c.opts.MaxCalls)
			c.recordAudit(node, "direct", validated, "BLOCKED", -1, time.Since(start).Milliseconds(), msg)
			return ExecuteResult{}, &ReadOnlyError{Reason: msg}
		}
	}

	effectiveHops := hops
	if len(effectiveHops) == 0 && (node == "master" || node == "slave") {
		effectiveHops = []string{node}
	}
	remoteCmd, route, err := BuildMultiHopRemoteCommand(validated, effectiveHops, c.opts.DeployMode)
	if err != nil {
		c.recordAudit(node, "direct", validated, "BLOCKED", -1, time.Since(start).Milliseconds(), err.Error())
		return ExecuteResult{}, err
	}

	sshCfg := &ssh.ClientConfig{
		User: c.opts.Username,
		Auth: []ssh.AuthMethod{
			ssh.Password(c.opts.Password),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				ans := make([]string, len(questions))
				for i := range questions {
					ans[i] = c.opts.Password
				}
				return ans, nil
			}),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         c.opts.ConnectTimeout,
	}

	addr := net.JoinHostPort(c.host, strconv.Itoa(c.port))
	dialer := net.Dialer{Timeout: c.opts.ConnectTimeout}
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		c.recordAudit(node, route, validated, "ERROR", -1, time.Since(start).Milliseconds(), err.Error())
		return ExecuteResult{}, fmt.Errorf("SSH 连接 %s 失败: %w", addr, err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, addr, sshCfg)
	if err != nil {
		_ = rawConn.Close()
		authHint := formatAuthHint(c.opts.Username, c.opts.CredentialSource)
		c.recordAudit(node, route, validated, "ERROR", -1, time.Since(start).Milliseconds(), authHint+": "+err.Error())
		return ExecuteResult{}, fmt.Errorf("SSH 鉴权 %s 失败（%s）: %w", addr, authHint, err)
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		c.recordAudit(node, route, validated, "ERROR", -1, time.Since(start).Milliseconds(), err.Error())
		return ExecuteResult{}, err
	}
	defer sess.Close()

	var stdoutBuf, stderrBuf bytes.Buffer
	sess.Stdout = &stdoutBuf
	sess.Stderr = &stderrBuf

	effTimeout := EffectiveCommandTimeout(validated, c.opts.CommandTimeout)
	cmdCtx, cancel := context.WithTimeout(ctx, effTimeout)
	defer cancel()

	doneCh := make(chan error, 1)
	go func() {
		doneCh <- sess.Run(remoteCmd)
	}()

	var runErr error
	select {
	case <-cmdCtx.Done():
		_ = sess.Close()
		runErr = fmt.Errorf("命令执行超时（>%s）", effTimeout)
	case runErr = <-doneCh:
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *ssh.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitStatus()
		} else {
			durMs := time.Since(start).Milliseconds()
			c.recordAudit(node, route, validated, "ERROR", -1, durMs, runErr.Error())
			return ExecuteResult{}, runErr
		}
	}

	stdoutStr := stdoutBuf.String()
	stderrStr := stderrBuf.String()
	compressed := false
	if !rawOutput && ShouldCompressOutput(validated, stdoutStr, c.opts.CompressLogs) {
		stdoutStr, _ = CompressLogOutput(stdoutStr)
		compressed = true
	}
	stdoutStr, truncOut := TruncateHeadTail(stdoutStr, c.opts.MaxOutputChars)
	stderrStr, truncErr := TruncateHeadTail(stderrStr, 4000)

	durMs := time.Since(start).Milliseconds()
	status := c.opts.AuditStatus
	if status == "" {
		if exitCode == 0 {
			status = "OK"
		} else {
			status = "ERROR"
		}
	}
	c.recordAudit(node, route, validated, status, exitCode, durMs, fmt.Sprintf("route=%s exit=%d bytes=%d", route, exitCode, len(stdoutStr)))

	res := ExecuteResult{
		OK:         exitCode == 0,
		Node:       node,
		Route:      route,
		Endpoint:   addr,
		Command:    validated,
		ExitCode:   exitCode,
		Stdout:     stdoutStr,
		Stderr:     stderrStr,
		Truncated:  truncOut || truncErr,
		Compressed: compressed,
		DurationMs: durMs,
	}
	if c.opts.MaxCalls > 0 && c.opts.AuditStatus != "PREFLIGHT" {
		res.UsedCalls = usedCalls + 1
		res.MaxCalls = c.opts.MaxCalls
		res.BudgetAlert = BuildBudgetAlert(res.UsedCalls, c.opts.MaxCalls)
	}
	return res, nil
}

func formatAuthHint(username, source string) string {
	user := strings.TrimSpace(username)
	if user == "" {
		user = "unknown"
	}
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "context":
		return fmt.Sprintf("账号=%s，凭据来源=上下文自定义凭据", user)
	case "default":
		return fmt.Sprintf("账号=%s，凭据来源=系统默认凭据；如现场使用独立密码请在对话中补充「账号：xxx 密码：xxx」", user)
	default:
		return fmt.Sprintf("账号=%s", user)
	}
}
