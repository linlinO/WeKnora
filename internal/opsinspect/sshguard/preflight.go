package sshguard

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	safeModRe = regexp.MustCompile(`^[A-Za-z0-9._\-]{2,40}$`)
	idTokenRe = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_.\-]{2,64}`)
	pureDigRe = regexp.MustCompile(`^\d+$`)
	ipv4TokRe = regexp.MustCompile(`^\d{1,3}(?:\.\d{1,3}){3}$`)
)

type PreflightProbe struct {
	Label    string
	Node     string
	Command  string
	MaxChars int
}

type PreflightOptions struct {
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
	CommandPolicy    CommandPolicy
	OnAudit          func(AuditEntry)
}

// ExtractSearchTokens extracts high-signal identifier tokens (device/point IDs, plan IDs, etc.)
// from incident metadata for targeted first-round log probes.
func ExtractSearchTokens(deviceOrPoint string, extraNotes []string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	seen := map[string]bool{}
	var candidates []string
	add := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" || seen[tok] {
			return
		}
		if pureDigRe.MatchString(tok) && len(tok) < 4 {
			return
		}
		if ipv4TokRe.MatchString(tok) {
			return
		}
		seen[tok] = true
		candidates = append(candidates, tok)
	}
	if strings.TrimSpace(deviceOrPoint) != "" {
		for _, tok := range idTokenRe.FindAllString(deviceOrPoint, -1) {
			add(tok)
		}
	}
	for _, note := range extraNotes {
		val := note
		if idx := strings.IndexAny(note, ":："); idx >= 0 {
			val = strings.TrimSpace(note[idx+1:])
		}
		for _, tok := range idTokenRe.FindAllString(val, -1) {
			add(tok)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		hi := strings.ContainsAny(candidates[i], "_-")
		hj := strings.ContainsAny(candidates[j], "_-")
		if hi != hj {
			return hi
		}
		return len(candidates[i]) > len(candidates[j])
	})
	if len(candidates) > limit {
		return candidates[:limit]
	}
	return candidates
}

func BuildPreflightPlan(deployMode string, modules []string, searchTokens ...string) []PreflightProbe {
	nodes := []string{"direct"}
	if strings.EqualFold(strings.TrimSpace(deployMode), "dual") {
		nodes = []string{"master", "slave"}
	}
	var mods []string
	for _, m := range modules {
		m = strings.TrimSpace(m)
		if safeModRe.MatchString(m) {
			mods = append(mods, m)
			if len(mods) >= 2 {
				break
			}
		}
	}

	var probes []PreflightProbe
	for _, node := range nodes {
		probes = append(probes,
			PreflightProbe{Label: "磁盘空间", Node: node, Command: "df -h / /opt", MaxChars: 500},
			PreflightProbe{Label: "内存使用", Node: node, Command: "free -m", MaxChars: 400},
			PreflightProbe{Label: "日志目录近期更新", Node: node, Command: "ls -lt /opt/log | head -n 15", MaxChars: 900},
		)
		if strings.EqualFold(strings.TrimSpace(deployMode), "cluster") {
			probes = append(probes, PreflightProbe{
				Label:    "运行中容器概览",
				Node:     node,
				Command:  "docker ps --format '{{.Names}}\\t{{.Status}}' 2>/dev/null | head -n 30",
				MaxChars: 1000,
			})
		}
		if len(mods) > 0 {
			pat := strings.Join(mods, "|")
			probes = append(probes, PreflightProbe{
				Label:    fmt.Sprintf("目标模块进程 (%s)", strings.Join(mods, ",")),
				Node:     node,
				Command:  fmt.Sprintf("ps -ef | grep -Ei %s | grep -v grep", ShellQuote(pat)),
				MaxChars: 900,
			})
		}
		for idx, mod := range mods {
			logPath := "/opt/log/" + mod + ".log"
			probes = append(probes,
				PreflightProbe{
					Label:    mod + " FATAL/panic 速扫",
					Node:     node,
					Command:  fmt.Sprintf("grep -aEi 'FATAL|panic' %s | tail -n 30", ShellQuote(logPath)),
					MaxChars: 1200,
				},
				PreflightProbe{
					Label:    mod + " 最新日志摘要",
					Node:     node,
					Command:  fmt.Sprintf("tail -n 100 %s", ShellQuote(logPath)),
					MaxChars: 1200,
				},
			)
			if idx == 0 {
				added := 0
				for _, tok := range searchTokens {
					tok = strings.TrimSpace(tok)
					if tok == "" {
						continue
					}
					probes = append(probes, PreflightProbe{
						Label:    fmt.Sprintf("%s 定向线索 `%s`", mod, tok),
						Node:     node,
						Command:  fmt.Sprintf("grep -aF %s %s | tail -n 25", ShellQuote(tok), ShellQuote(logPath)),
						MaxChars: 1200,
					})
					added++
					if added >= 2 {
						break
					}
				}
			}
		}
	}
	return probes
}

func RunPreflightTriage(ctx context.Context, opts PreflightOptions) (string, int, int, error) {
	if strings.TrimSpace(opts.Endpoint) == "" {
		return "", 0, 0, &ReadOnlyError{Reason: "缺少 NPC 远程入口地址，无法执行只读体检"}
	}
	host, _ := ParseHostPort(opts.Endpoint, opts.DefaultPort)
	if err := ValidateAllowedTarget(host, opts.AllowedTargets); err != nil {
		return "", 0, 0, err
	}
	tokens := ExtractSearchTokens(opts.DeviceOrPoint, opts.ExtraNotes, 2)
	probes := BuildPreflightPlan(opts.DeployMode, opts.Modules, tokens...)
	if len(probes) == 0 {
		return "", 0, 0, nil
	}

	tCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	type item struct {
		probe PreflightProbe
		ok    bool
		body  string
	}
	results := make([]item, len(probes))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup

	for i, p := range probes {
		wg.Add(1)
		go func(idx int, pr PreflightProbe) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-tCtx.Done():
				results[idx] = item{probe: pr, ok: false, body: "（体检超时跳过）"}
				return
			}
			cli := NewClient(ClientOptions{
				Endpoint:         opts.Endpoint,
				Username:         opts.Username,
				Password:         opts.Password,
				CredentialSource: opts.CredentialSource,
				DefaultPort:      opts.DefaultPort,
				DeployMode:       opts.DeployMode,
				AllowedTargets:   opts.AllowedTargets,
				CommandPolicy:    opts.CommandPolicy,
				ConnectTimeout:   8 * time.Second,
				CommandTimeout:   10 * time.Second,
				MaxOutputChars:   pr.MaxChars,
				AuditStatus:      "PREFLIGHT",
				CompressLogs:     true,
				OnAudit:          opts.OnAudit,
			})
			res, err := cli.Execute(tCtx, pr.Command, pr.Node, nil, false)
			if err != nil {
				results[idx] = item{probe: pr, ok: false, body: "错误: " + err.Error()}
				return
			}
			out := strings.TrimSpace(res.Stdout)
			if out == "" {
				out = strings.TrimSpace(res.Stderr)
			}
			if out == "" {
				out = "（无输出）"
			}
			results[idx] = item{probe: pr, ok: res.OK, body: out}
		}(i, p)
	}
	wg.Wait()

	var b strings.Builder
	okCount := 0
	for _, r := range results {
		if r.ok {
			okCount++
		}
		b.WriteString(fmt.Sprintf("### [%s] %s\n- 命令：`%s`\n```text\n%s\n```\n\n", r.probe.Node, r.probe.Label, r.probe.Command, r.body))
	}
	snap, _ := TruncateHeadTail(b.String(), 6000)
	return snap, okCount, len(results), nil
}
