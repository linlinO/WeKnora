package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/agent/policy"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

// OpsToolRisk returns the declared policy.Risk for built-in ops_inspect tools.
// All three ops tools are RiskProbe:
//   - ops_preflight_triage and ops_readonly_ssh connect to external hosts in strict read-only mode (sshguard enforced).
//   - ops_report_kb_conflict (D5) ONLY inserts a pending review item into answer_feedback (and local kb_conflicts.jsonl);
//     it NEVER modifies knowledges or chunks. Knowledge mutations require admin draft -> regression -> publish in the
//     Knowledge Evolution workbench. Because IM channels have no interactive tool-approval UI, RiskProbe keeps all three
//     offered and callable without approval under AccessLevel=read_only while blocking MCP/Wiki write tools.
func OpsToolRisk(name string) (policy.Risk, bool) {
	switch name {
	case ToolOpsPreflightTriage, ToolOpsReadonlySSH, ToolOpsReportKBConflict:
		return policy.RiskProbe, true
	default:
		return "", false
	}
}

var opsPreflightTriageTool = BaseTool{
	name: ToolOpsPreflightTriage,
	description: `Run a safe, read-only concurrent preflight health check on the bound NPC remote target (disk space, memory, recent /opt/log files, running containers in cluster mode, and target module processes/FATAL logs).

## When to Use
- Call this first at the start of a remote troubleshooting round to establish a fast baseline before targeted SSH queries.
- Requires the conversation to have a bound NPC endpoint (normally from the WeCom project group). All commands are strictly read-only and audited.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {},
  "additionalProperties": false
}`),
}

// OpsPreflightTriageTool runs concurrent read-only baseline checks against the bound NPC endpoint.
type OpsPreflightTriageTool struct {
	BaseTool
	svc *opsinspect.Service
}

func NewOpsPreflightTriageTool(svc *opsinspect.Service) *OpsPreflightTriageTool {
	return &OpsPreflightTriageTool{BaseTool: opsPreflightTriageTool, svc: svc}
}

// Risk declares policy.RiskProbe (external read-only inspection, no data mutation).
func (t *OpsPreflightTriageTool) Risk() policy.Risk { return policy.RiskProbe }

func (t *OpsPreflightTriageTool) Execute(ctx context.Context, _ json.RawMessage) (*types.ToolResult, error) {
	if t.svc == nil {
		return &types.ToolResult{Success: false, Error: "ops inspect service is not initialized"}, nil
	}
	tc := opsinspect.TurnContextFromContext(ctx)
	if tc == nil || tc.Context == nil || strings.TrimSpace(tc.Context.Endpoint) == "" {
		return &types.ToolResult{
			Success: false,
			Error:   "当前会话未绑定企微群 ONES/NPC 远程入口地址，无法执行远程只读体检。请前往项目企微群 @机器人并提供 ONES 与 NPC 信息；当前会话仍可检索知识库。",
		}, nil
	}
	snap, okCount, total, err := t.svc.ExecutePreflight(ctx, tc)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	return &types.ToolResult{
		Success: true,
		Output:  fmt.Sprintf("只读体检完成（成功 %d/%d 项）：\n\n%s", okCount, total, snap),
		Data: map[string]interface{}{
			"ok_count": okCount,
			"total":    total,
			"endpoint": tc.Context.Endpoint,
		},
	}, nil
}

var opsReadonlySSHTool = BaseTool{
	name: ToolOpsReadonlySSH,
	description: `Execute a single strictly read-only command on the bound NPC remote host over SSH.

## Safety Rules (Enforced in Go Code)
- Only allowlisted read-only commands are permitted (cat, head, tail, grep, ls, ps, df, free, ss, systemctl status, docker ps/logs/inspect, kubectl get/describe/logs, read-only mysql SELECT/SHOW, read-only redis-cli GET/INFO/SCAN, GET-only curl, etc.).
- Pipe (|) is allowed; command chaining (;, &&, ||), redirects (>, >>), subshells, and write commands are strictly blocked.
- SSH credentials and target host allowlists are managed securely on the server; never ask the user for passwords unless authentication fails.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {
      "type": "string",
      "description": "Single read-only shell command (pipes '|' allowed; no ';', '&&', '||', or output redirects)."
    },
    "node": {
      "type": "string",
      "description": "Target node: 'direct' (default for single/multi/cluster), or 'master' / 'slave' for dual-node deployments."
    },
    "hops": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Optional multi-hop route (up to 3 hops, allowed in dual/multi/cluster mode), e.g. ['master', 'docker:xanole'] or ['k8s:default/pod-0']."
    },
    "raw": {
      "type": "boolean",
      "description": "Set true to skip log deduplication compression when exact raw output is needed."
    }
  },
  "required": ["command"]
}`),
}

type opsReadonlySSHInput struct {
	Command string   `json:"command"`
	Node    string   `json:"node,omitempty"`
	Hops    []string `json:"hops,omitempty"`
	Raw     bool     `json:"raw,omitempty"`
}

// OpsReadonlySSHTool executes validated read-only SSH commands via opsinspect.Service.
type OpsReadonlySSHTool struct {
	BaseTool
	svc *opsinspect.Service
}

func NewOpsReadonlySSHTool(svc *opsinspect.Service) *OpsReadonlySSHTool {
	return &OpsReadonlySSHTool{BaseTool: opsReadonlySSHTool, svc: svc}
}

// Risk declares policy.RiskProbe (external read-only SSH enforced by Go-level sshguard).
func (t *OpsReadonlySSHTool) Risk() policy.Risk { return policy.RiskProbe }

func (t *OpsReadonlySSHTool) Execute(ctx context.Context, args json.RawMessage) (*types.ToolResult, error) {
	if t.svc == nil {
		return &types.ToolResult{Success: false, Error: "ops inspect service is not initialized"}, nil
	}
	var in opsReadonlySSHInput
	if err := json.Unmarshal(args, &in); err != nil {
		return &types.ToolResult{Success: false, Error: fmt.Sprintf("invalid args: %v", err)}, nil
	}
	tc := opsinspect.TurnContextFromContext(ctx)
	if tc == nil || tc.Context == nil || strings.TrimSpace(tc.Context.Endpoint) == "" {
		return &types.ToolResult{
			Success: false,
			Error:   "当前会话未绑定企微群 ONES/NPC 远程入口地址，无法执行远程只读 SSH。请前往项目企微群 @机器人并提供 ONES 与 NPC 信息。",
		}, nil
	}
	res, err := t.svc.ExecuteReadOnlySSH(ctx, tc, in.Command, in.Node, in.Hops, in.Raw)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}

	var out strings.Builder
	fmt.Fprintf(&out, "[%s] endpoint=%s route=%s exit=%d duration=%dms", res.Node, res.Endpoint, res.Route, res.ExitCode, res.DurationMs)
	if res.MaxCalls > 0 {
		fmt.Fprintf(&out, " calls=%d/%d", res.UsedCalls, res.MaxCalls)
	}
	out.WriteString("\n")
	if res.BudgetAlert != "" {
		fmt.Fprintf(&out, "⚠️ %s\n", res.BudgetAlert)
	}
	if strings.TrimSpace(res.Stdout) != "" {
		out.WriteString("--- STDOUT ---\n")
		out.WriteString(res.Stdout)
		out.WriteString("\n")
	}
	if strings.TrimSpace(res.Stderr) != "" {
		out.WriteString("--- STDERR ---\n")
		out.WriteString(res.Stderr)
		out.WriteString("\n")
	}
	if strings.TrimSpace(res.Stdout) == "" && strings.TrimSpace(res.Stderr) == "" {
		out.WriteString("（命令执行完成，无输出）\n")
	}
	return &types.ToolResult{
		Success: true,
		Output:  out.String(),
		Data: map[string]interface{}{
			"ok":          res.OK,
			"node":        res.Node,
			"route":       res.Route,
			"exit_code":   res.ExitCode,
			"duration_ms": res.DurationMs,
			"used_calls":  res.UsedCalls,
			"max_calls":   res.MaxCalls,
		},
	}, nil
}

var opsReportKBConflictTool = BaseTool{
	name: ToolOpsReportKBConflict,
	description: `Report a factual conflict, outdated instruction, or discrepancy between retrieved WeKnora knowledge-base content and verified live remote SSH evidence.

## When to Use
- Call this whenever live read-only inspection contradicts what the knowledge base states (e.g., wrong log file path, changed service/container name, outdated configuration key, wrong root cause or remediation step).
- Creates a pending review item in WeKnora's Answer Feedback / Knowledge Evolution workbench and appends a record to the local ticket directory so administrators can verify and update the knowledge base. Never modifies the knowledge base directly.`,
	schema: json.RawMessage(`{
  "type": "object",
  "properties": {
    "conflict_summary": {
      "type": "string",
      "description": "Concise one-line summary of the conflict between the KB and live environment."
    },
    "kb_claim": {
      "type": "string",
      "description": "What the knowledge base document currently claims."
    },
    "live_evidence": {
      "type": "string",
      "description": "Exact live evidence observed via read-only SSH commands."
    },
    "suggested_fix": {
      "type": "string",
      "description": "Recommended update to make the knowledge base accurate."
    },
    "source_knowledge_ids": {
      "type": "array",
      "items": {"type": "string"},
      "description": "Optional list of conflicting document/knowledge IDs returned by search_knowledge or read_document."
    },
    "command_trace": {
      "type": "string",
      "description": "Optional read-only command(s) that produced the live evidence."
    }
  },
  "required": ["conflict_summary", "kb_claim", "live_evidence", "suggested_fix"]
}`),
}

// OpsReportKBConflictTool submits live-vs-KB discrepancies into answer_feedback + local kb_conflicts.jsonl.
// Target KB is pinned to the agent's single bound KB (D2 / §3.9) and cannot be overridden by model arguments.
type OpsReportKBConflictTool struct {
	BaseTool
	svc        *opsinspect.Service
	targetKBID string
}

func NewOpsReportKBConflictTool(svc *opsinspect.Service, targetKBID ...string) *OpsReportKBConflictTool {
	kb := ""
	if len(targetKBID) > 0 {
		kb = strings.TrimSpace(targetKBID[0])
	}
	return &OpsReportKBConflictTool{BaseTool: opsReportKBConflictTool, svc: svc, targetKBID: kb}
}

// Risk declares policy.RiskProbe (D5): conflict reporting ONLY creates a pending
// answer_feedback review item and NEVER mutates knowledge base documents or chunks.
// Keeping it at RiskProbe lets remote_debug agents run with AccessLevel=read_only
// (blocking MCP/Wiki write tools) while still reporting KB conflicts in IM without approval prompts.
func (t *OpsReportKBConflictTool) Risk() policy.Risk { return policy.RiskProbe }

func (t *OpsReportKBConflictTool) Execute(ctx context.Context, args json.RawMessage) (*types.ToolResult, error) {
	if t.svc == nil {
		return &types.ToolResult{Success: false, Error: "ops inspect service is not initialized"}, nil
	}
	var in opsinspect.KBConflictInput
	if err := json.Unmarshal(args, &in); err != nil {
		return &types.ToolResult{Success: false, Error: fmt.Sprintf("invalid args: %v", err)}, nil
	}
	// D2 (§3.9): ignore any model-supplied knowledge_base_id; target KB is fixed to the agent's single KB.
	in.KnowledgeBaseID = ""
	tc := opsinspect.TurnContextFromContext(ctx)
	if tc == nil {
		tenantID, _ := types.TenantIDFromContext(ctx)
		sessionID, _ := types.SessionIDFromContext(ctx)
		tc = &opsinspect.TurnContext{
			TenantID:        tenantID,
			SessionID:       sessionID,
			UserID:          types.SessionOwnerIDFromContext(ctx),
			OpsMode:         opsinspect.OpsModeRemoteDebug,
			KnowledgeBaseID: t.targetKBID,
		}
	} else if t.targetKBID != "" {
		tcCopy := *tc
		tcCopy.KnowledgeBaseID = t.targetKBID
		tc = &tcCopy
	}
	fbID, err := t.svc.ReportKBConflict(ctx, tc, in)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	return &types.ToolResult{
		Success: true,
		Output: fmt.Sprintf(
			"已成功将知识库冲突提交至「回答反馈 / 知识演进」工作台待人工审核（反馈 ID: %s），并已记录到当前工单目录。",
			fbID,
		),
		Data: map[string]interface{}{
			"feedback_id":      fbID,
			"conflict_summary": in.ConflictSummary,
		},
	}, nil
}
