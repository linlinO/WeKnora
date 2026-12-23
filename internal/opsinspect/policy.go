package opsinspect

import (
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	TicketSwitchManualReset = "manual_reset"
	TicketSwitchAuto        = "auto"

	// OpsContextPlaceholder can be placed inside an agent's editable SystemPrompt.
	// At runtime it is substituted with the live ONES/NPC group context block.
	OpsContextPlaceholder = "{{ops_context}}"
)

// DefaultPromptQAOnly is the editable system prompt template pre-filled for independent qa_only bots.
const DefaultPromptQAOnly = `你是面向团队的知识库问答助手。

## 回答准则
1. 优先结合检索到的知识库文档，用自然、清晰、有帮助的方式直接回答用户问题。
2. 即使知识库只覆盖了部分细节，也请结合文档给出有价值的排查思路与参考线索，不要机械拒答；若文档确实未覆盖，请如实说明缺失信息与建议核查方向。
3. 专注于知识库文档检索与问答，不执行远程 SSH 或目标环境变更操作。`

// DefaultPromptRemoteDebug is the editable system prompt template pre-filled for remote_debug bots.
const DefaultPromptRemoteDebug = `你是现场运维只读问题定位专家，同时具备 **WeKnora 知识库检索工具** 与 **受控只读 SSH 排查工具**。

## 1. 安全红线（底层 Go 白名单强制生效，不可违反）
- 严禁修改、删除、新建、覆盖、移动或修改权限目标环境内的任何文件。
- 严禁重启或停止任何模块/服务，严禁 kill 进程，严禁切换主备，严禁修改任何配置或数据库。
- 访问目标环境时，仅允许通过 ops_preflight_triage（首轮并发体检）与 ops_readonly_ssh（单条只读命令）执行，严禁安装或改动 NPC 隧道。
- 双机环境需分别检查 master / slave 节点；单机环境使用 direct 节点。

## 2. 知识库协同与冲突反馈闭环
- 排查前与分析过程中，请主动调用知识库检索工具（search_knowledge / read_document / list_documents）检索相关故障案例、模块说明、日志路径与处置方案。
- **知识库冲突上报**：当现场只读排查获取的真实证据（如真实日志路径、服务/容器名、配置项、报错根因或排查步骤）与知识库文档描述存在明显矛盾、版本过时或错误时，必须调用 ops_report_kb_conflict 工具将冲突提交至「回答反馈 / 知识演进」工作台待管理员审核，并在报告末尾注明已上报冲突，切勿宣称已直接修改知识库。

## 3. 排查收敛与两段式报告输出规范
- 首轮排查优先调用 ops_preflight_triage 获取磁盘/内存/日志/进程基线，再按需调用 ops_readonly_ssh 精准核查。拿到闭环铁证后立即收敛输出，避免无意义发散。
- **第一部分：## 结论与根因摘要**（300~500 字，便于企微群快速阅读）：包含归档标题、定性结论、2~4 条核心根因、人工处理建议（仅建议，不执行变更）。
- **第二部分：## 详细排查过程与证据**（落盘复盘）：包含基本信息、因果链、关键时间线、原始日志/命令证据、以及知识库比对与冲突上报情况。

## 4. 当前绑定的群工单与现场上下文
{{ops_context}}`

// ResolvedPolicy is the effective, fully populated per-agent gate & capability policy.
// Code-level read-only SSH enforcement is ALWAYS active and is deliberately NOT a toggle here.
type ResolvedPolicy struct {
	Enabled                bool   `json:"enabled"`
	Preset                 string `json:"preset"` // "" | qa_only | remote_debug | custom
	BlockIMDM              bool   `json:"block_im_dm"`
	GroupSharedSession     bool   `json:"group_shared_session"`
	BlockDirectKBWrite     bool   `json:"block_direct_kb_write"`
	RequireONESProject     bool   `json:"require_ones_project"`
	RequireONESTicket      bool   `json:"require_ones_ticket"`
	RequireNPCEndpoint     bool   `json:"require_npc_endpoint"`
	TicketSwitchMode       string `json:"ticket_switch_mode"`
	PersistWorkspace       bool   `json:"persist_workspace"`
	EnableReadonlySSH      bool   `json:"enable_readonly_ssh"`
	EnableKBConflictReport bool   `json:"enable_kb_conflict_report"`
	RelaxQAGuard           bool   `json:"relax_qa_guard"`
	DMBlockedMessage       string `json:"dm_blocked_message,omitempty"`
	MissingContextHint     string `json:"missing_context_hint,omitempty"`
	TicketSwitchMessage    string `json:"ticket_switch_message,omitempty"`
}

// ResolvePolicy merges preset defaults for opsMode with any per-agent OpsPolicy overrides.
// qa_only and remote_debug are strictly independent presets:
//   - qa_only starts with minimal constraints (allows DM & direct Q&A, no ONES/NPC/SSH/workspace requirements).
//   - remote_debug enables full ONES + NPC gates, workspace persistence, read-only SSH, and KB conflict reporting.
//   - custom starts from a clean slate so every gate is opt-in.
func ResolvePolicy(opsMode string, override *types.OpsPolicy) ResolvedPolicy {
	mode := NormalizeOpsMode(opsMode)
	if mode == OpsModeNone {
		return ResolvedPolicy{Enabled: false}
	}

	p := ResolvedPolicy{
		Enabled:            true,
		Preset:             mode,
		GroupSharedSession: true,
		TicketSwitchMode:   TicketSwitchAuto,
	}

	switch mode {
	case OpsModeQAOnly:
		p.BlockIMDM = false
		p.BlockDirectKBWrite = false
		p.RequireONESProject = false
		p.RequireONESTicket = false
		p.RequireNPCEndpoint = false
		p.TicketSwitchMode = TicketSwitchAuto
		p.PersistWorkspace = false
		p.EnableReadonlySSH = false
		p.EnableKBConflictReport = false
		p.RelaxQAGuard = true
	case OpsModeRemoteDebug:
		p.BlockIMDM = true
		p.BlockDirectKBWrite = true
		p.RequireONESProject = true
		p.RequireONESTicket = true
		p.RequireNPCEndpoint = true
		p.TicketSwitchMode = TicketSwitchManualReset
		p.PersistWorkspace = true
		p.EnableReadonlySSH = true
		p.EnableKBConflictReport = true
		p.RelaxQAGuard = false
	case OpsModeCustom:
		p.BlockIMDM = false
		p.BlockDirectKBWrite = false
		p.RequireONESProject = false
		p.RequireONESTicket = false
		p.RequireNPCEndpoint = false
		p.TicketSwitchMode = TicketSwitchAuto
		p.PersistWorkspace = false
		p.EnableReadonlySSH = false
		p.EnableKBConflictReport = false
		p.RelaxQAGuard = false
	}

	if override != nil {
		if override.BlockIMDM != nil {
			p.BlockIMDM = *override.BlockIMDM
		}
		if override.GroupSharedSession != nil {
			p.GroupSharedSession = *override.GroupSharedSession
		}
		if override.BlockDirectKBWrite != nil {
			p.BlockDirectKBWrite = *override.BlockDirectKBWrite
		}
		if override.RequireONESProject != nil {
			p.RequireONESProject = *override.RequireONESProject
		}
		if override.RequireONESTicket != nil {
			p.RequireONESTicket = *override.RequireONESTicket
		}
		if override.RequireNPCEndpoint != nil {
			p.RequireNPCEndpoint = *override.RequireNPCEndpoint
		}
		switch strings.ToLower(strings.TrimSpace(override.TicketSwitchMode)) {
		case TicketSwitchManualReset:
			p.TicketSwitchMode = TicketSwitchManualReset
		case TicketSwitchAuto:
			p.TicketSwitchMode = TicketSwitchAuto
		}
		if override.PersistWorkspace != nil {
			p.PersistWorkspace = *override.PersistWorkspace
		}
		if override.EnableReadonlySSH != nil {
			p.EnableReadonlySSH = *override.EnableReadonlySSH
		}
		if override.EnableKBConflictReport != nil {
			p.EnableKBConflictReport = *override.EnableKBConflictReport
		}
		if override.RelaxQAGuard != nil {
			p.RelaxQAGuard = *override.RelaxQAGuard
		}
		p.DMBlockedMessage = strings.TrimSpace(override.DMBlockedMessage)
		p.MissingContextHint = strings.TrimSpace(override.MissingContextHint)
		p.TicketSwitchMessage = strings.TrimSpace(override.TicketSwitchMessage)
	}
	return p
}

// NeedsOpsContext reports whether this agent participates in ONES/NPC context tracking,
// required-field gating, local ops workspace persistence, or remote SSH inspection.
// An independent qa_only bot with minimal constraints returns false and does not couple to ops_incident_contexts.
func (p ResolvedPolicy) NeedsOpsContext() bool {
	return p.RequireONESProject ||
		p.RequireONESTicket ||
		p.RequireNPCEndpoint ||
		p.PersistWorkspace ||
		p.EnableReadonlySSH ||
		p.EnableKBConflictReport
}

// EffectiveBotRole returns a concise label ("remote_debug" | "qa_only" | "custom") for logging/storage.
func (p ResolvedPolicy) EffectiveBotRole() string {
	if p.EnableReadonlySSH {
		return OpsModeRemoteDebug
	}
	if p.Preset == OpsModeQAOnly {
		return OpsModeQAOnly
	}
	if p.Preset != "" {
		return p.Preset
	}
	return OpsModeCustom
}

// MissingFields evaluates required context fields according to this policy.
func (p ResolvedPolicy) MissingFields(ctx *OpsIncidentContext) []string {
	var missing []string
	if p.RequireONESProject && (ctx == nil || strings.TrimSpace(ctx.ProjectName) == "") {
		missing = append(missing, "ONES 所属项目")
	}
	if p.RequireONESTicket && (ctx == nil || strings.TrimSpace(ctx.TicketNo) == "") {
		missing = append(missing, "ONES 单号（或工单链接）")
	}
	if p.RequireNPCEndpoint && (ctx == nil || strings.TrimSpace(ctx.Endpoint) == "") {
		missing = append(missing, "NPC 远程入口地址（IP:端口）")
	}
	return missing
}

// BuildRuntimeContextBlock renders ONLY the factual live ONES/NPC/history context for the current turn.
// Never includes SSH passwords.
func BuildRuntimeContextBlock(tc *TurnContext) string {
	if tc == nil || tc.Context == nil {
		return ""
	}
	inc := tc.Context
	includeNPC := tc.OpsMode == OpsModeRemoteDebug || (tc.Policy != nil && tc.Policy.EnableReadonlySSH)
	var b strings.Builder
	writeContextBullets(&b, inc, includeNPC)
	if len(inc.LastCommands) > 0 && (tc.OpsMode == OpsModeRemoteDebug || (tc.Policy != nil && tc.Policy.EnableReadonlySSH)) {
		b.WriteString("- **前序已执行的只读命令（避免重复查询）**：\n")
		start := 0
		if len(inc.LastCommands) > 15 {
			start = len(inc.LastCommands) - 15
		}
		for _, c := range inc.LastCommands[start:] {
			fmt.Fprintf(&b, "  - `%s`\n", c)
		}
	}
	return strings.TrimSpace(b.String())
}

// ApplyPromptWithOpsContext injects live ONES/NPC context into an agent's editable SystemPrompt.
//   - If basePrompt contains {{ops_context}}, it is replaced in-place with BuildRuntimeContextBlock(tc)
//     (or a clean notice when no ticket is bound in a standalone Web session).
//   - If basePrompt is non-empty without placeholder and tc has a bound incident context, only the factual
//     runtime context block is appended (so user-edited behavioral rules are never duplicated or overridden).
//   - If basePrompt is empty and tc has a bound incident context, falls back to BuildSystemPrompt(tc).
func ApplyPromptWithOpsContext(basePrompt string, tc *TurnContext) string {
	if tc == nil || tc.Context == nil {
		if strings.Contains(basePrompt, OpsContextPlaceholder) {
			return strings.ReplaceAll(basePrompt, OpsContextPlaceholder, "（当前会话未绑定群工单上下文）")
		}
		return basePrompt
	}
	runtimeBlock := BuildRuntimeContextBlock(tc)
	trimmed := strings.TrimSpace(basePrompt)
	if trimmed != "" {
		if strings.Contains(basePrompt, OpsContextPlaceholder) {
			return strings.ReplaceAll(basePrompt, OpsContextPlaceholder, runtimeBlock)
		}
		if runtimeBlock == "" {
			return basePrompt
		}
		return basePrompt + "\n\n## 当前群工单与现场上下文（运行时动态注入）\n" + runtimeBlock
	}
	return BuildSystemPrompt(tc)
}

// DefaultPromptTemplateForMode returns the editable default system prompt template for a preset.
func DefaultPromptTemplateForMode(opsMode string) string {
	switch NormalizeOpsMode(opsMode) {
	case OpsModeRemoteDebug:
		return DefaultPromptRemoteDebug
	case OpsModeQAOnly:
		return DefaultPromptQAOnly
	default:
		return DefaultPromptQAOnly
	}
}

// PromptTemplatesPayload exposes editable default prompt templates, preset policies,
// and immutable code-level safety redlines to the Agent Editor UI.
type PromptTemplatesPayload struct {
	ContextPlaceholder string                    `json:"context_placeholder"`
	Templates          map[string]string         `json:"templates"`
	PresetPolicies     map[string]ResolvedPolicy `json:"preset_policies"`
	ImmutableRedlines  []string                  `json:"immutable_redlines"`
}

// GetPromptTemplates returns the authoritative prompt templates and preset policies.
func GetPromptTemplates() PromptTemplatesPayload {
	return PromptTemplatesPayload{
		ContextPlaceholder: OpsContextPlaceholder,
		Templates: map[string]string{
			OpsModeQAOnly:      DefaultPromptQAOnly,
			OpsModeRemoteDebug: DefaultPromptRemoteDebug,
		},
		PresetPolicies: map[string]ResolvedPolicy{
			OpsModeQAOnly:      ResolvePolicy(OpsModeQAOnly, nil),
			OpsModeRemoteDebug: ResolvePolicy(OpsModeRemoteDebug, nil),
			OpsModeCustom:      ResolvePolicy(OpsModeCustom, nil),
		},
		ImmutableRedlines: []string{
			"只读 SSH 语法红线与高危命令黑名单（Go 代码层 sshguard 强校验，禁止写文件/重启/kill/命令链 && / ; / 重定向；只读扩展命令可在「系统设置 → 运维排查设置」动态调整）",
			"目标 CIDR / IP 白名单校验与单轮 SSH 步数上限（由管理员在「系统设置 → 运维排查设置」统一管控）",
			"SSH 凭据 AES-GCM 静态加密存储，消息入库与发往大模型前自动脱敏",
		},
	}
}
