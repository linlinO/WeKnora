package opsinspect

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	appconfig "github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/types"
	"gopkg.in/yaml.v3"
)

const (
	TicketSwitchManualReset = "manual_reset"
	TicketSwitchAuto        = "auto"

	// OpsContextPlaceholder can be placed inside an agent's editable SystemPrompt.
	// At runtime it is substituted with the live ONES/NPC group context block.
	OpsContextPlaceholder = "{{ops_context}}"
	// GenericOpsContextPlaceholder is the Phase 1 forward-compatible slot alias.
	GenericOpsContextPlaceholder = "{{context.ops}}"

	// OpsPromptTemplateIDQAOnly and OpsPromptTemplateIDRemoteDebug are the template IDs
	// defined in config/prompt_templates/ops_prompts.yaml.
	OpsPromptTemplateIDQAOnly      = "ops_qa_only"
	OpsPromptTemplateIDRemoteDebug = "ops_remote_debug"

	strictKnowledgeOnlyClause = "\n仅依据本轮检索到的知识库内容给出处理步骤。历史回答、图片和附件仅用于理解问题，不是解决方案的权威依据。不得沿用未经本轮文档验证的旧建议；依据不足时明确说明，禁止编造报错、命令或操作步骤。"
)

var (
	opsPromptMu        sync.RWMutex
	opsPromptTemplates []appconfig.PromptTemplate
	opsPromptLoaded    bool
)

// SetPromptTemplates injects ops prompt templates loaded by internal/config (e.g. from
// config/prompt_templates/ops_prompts.yaml at server startup).
func SetPromptTemplates(templates []appconfig.PromptTemplate) {
	opsPromptMu.Lock()
	defer opsPromptMu.Unlock()
	opsPromptTemplates = append([]appconfig.PromptTemplate(nil), templates...)
	opsPromptLoaded = len(opsPromptTemplates) > 0
}

type opsPromptTemplateFile struct {
	Templates []appconfig.PromptTemplate `yaml:"templates"`
}

func loadOpsPromptTemplatesFromDisk() []appconfig.PromptTemplate {
	candidates := []string{}
	if configDir := strings.TrimSpace(os.Getenv("WEKNORA_CONFIG_DIR")); configDir != "" {
		candidates = append(candidates, filepath.Join(configDir, "prompt_templates", "ops_prompts.yaml"))
	}
	if wd, err := os.Getwd(); err == nil {
		dir := wd
		for i := 0; i < 6; i++ {
			candidates = append(candidates, filepath.Join(dir, "config", "prompt_templates", "ops_prompts.yaml"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		// internal/opsinspect/policy.go -> repo root
		repoRoot := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
		candidates = append(candidates, filepath.Join(repoRoot, "config", "prompt_templates", "ops_prompts.yaml"))
	}
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var parsed opsPromptTemplateFile
		if err := yaml.Unmarshal(data, &parsed); err != nil {
			continue
		}
		if len(parsed.Templates) > 0 {
			return parsed.Templates
		}
	}
	return nil
}

func getOpsPromptTemplates() []appconfig.PromptTemplate {
	opsPromptMu.RLock()
	if opsPromptLoaded && len(opsPromptTemplates) > 0 {
		out := append([]appconfig.PromptTemplate(nil), opsPromptTemplates...)
		opsPromptMu.RUnlock()
		return out
	}
	opsPromptMu.RUnlock()

	loaded := loadOpsPromptTemplatesFromDisk()
	if len(loaded) > 0 {
		opsPromptMu.Lock()
		if !opsPromptLoaded || len(opsPromptTemplates) == 0 {
			opsPromptTemplates = loaded
			opsPromptLoaded = true
		}
		out := append([]appconfig.PromptTemplate(nil), opsPromptTemplates...)
		opsPromptMu.Unlock()
		return out
	}
	return nil
}

func lookupOpsPromptTemplate(mode string) string {
	normalized := NormalizeOpsMode(mode)
	targetID := OpsPromptTemplateIDQAOnly
	if normalized == OpsModeRemoteDebug {
		targetID = OpsPromptTemplateIDRemoteDebug
	}
	templates := getOpsPromptTemplates()
	for _, tmpl := range templates {
		if tmpl.ID == targetID && strings.TrimSpace(tmpl.Content) != "" {
			return strings.TrimSpace(tmpl.Content)
		}
	}
	for _, tmpl := range templates {
		if tmpl.Mode == normalized && strings.TrimSpace(tmpl.Content) != "" {
			return strings.TrimSpace(tmpl.Content)
		}
	}
	return ""
}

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

// BuildRuntimeContextBlock renders ONLY the factual live runtime context for the current turn.
// Supports both legacy OpsIncidentContext and generalized Phase 3 RenderSlots / Slots.
// Never includes SSH passwords.
func BuildRuntimeContextBlock(tc *TurnContext) string {
	if tc == nil {
		return ""
	}
	if len(tc.RenderSlots) > 0 || (tc.Context == nil && len(tc.Slots) > 0) {
		return renderSlotsBlock(tc, collectTurnSlots(tc))
	}
	if tc.Context == nil {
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

// PromptAssembleRequest is the unified input for assembling a turn's system prompt
// across both ReAct (AgentQA) and quick-answer (ChatManage) execution paths.
type PromptAssembleRequest struct {
	BasePrompt            string
	FallbackBasePrompt    string
	TurnContext           *TurnContext
	AppendStrictGrounding bool
}

// PromptAssembleResult holds the assembled prompt and its deterministic SHA-256 hash.
type PromptAssembleResult struct {
	Prompt       string
	PromptSHA256 string
}

// AssemblePrompt is the single prompt assembly function shared by ReAct (AgentQA) and
// quick-answer (SummaryConfig.Prompt) paths. It layers base role instructions, optional
// strict grounding clauses, and live runtime context slots:
//   - {{ops_context}} / {{context.ops}} / {{context.all}} -> full runtime context block
//   - {{context.<slot>}} -> individual extracted slot value (Phase 3)
func AssemblePrompt(req PromptAssembleRequest) PromptAssembleResult {
	base := req.BasePrompt
	if req.AppendStrictGrounding {
		base += strictKnowledgeOnlyClause
	}

	hasBlockPlaceholder := strings.Contains(base, OpsContextPlaceholder) ||
		strings.Contains(base, GenericOpsContextPlaceholder) ||
		strings.Contains(base, ContextAllPlaceholder)
	hasSlotPlaceholder := genericContextSlotRe.MatchString(base)
	hasAnyPlaceholder := hasBlockPlaceholder || hasSlotPlaceholder

	replaceAllSlots := func(src, blockVal string, slots map[string]any) string {
		out := strings.ReplaceAll(src, OpsContextPlaceholder, blockVal)
		out = strings.ReplaceAll(out, GenericOpsContextPlaceholder, blockVal)
		out = strings.ReplaceAll(out, ContextAllPlaceholder, blockVal)
		if genericContextSlotRe.MatchString(out) {
			out = genericContextSlotRe.ReplaceAllStringFunc(out, func(match string) string {
				m := genericContextSlotRe.FindStringSubmatch(match)
				if len(m) != 2 {
					return match
				}
				slotName := m[1]
				if slotName == "ops" || slotName == "all" {
					return blockVal
				}
				if slots == nil {
					return ""
				}
				return formatSlotScalar(slots[slotName])
			})
		}
		return out
	}

	var finalPrompt string
	tc := req.TurnContext
	hasRuntimeData := tc != nil && (tc.Context != nil || len(tc.Slots) > 0)
	if !hasRuntimeData {
		if hasAnyPlaceholder {
			finalPrompt = replaceAllSlots(base, "（当前会话未绑定群工单上下文）", nil)
		} else {
			finalPrompt = base
		}
	} else {
		runtimeBlock := BuildRuntimeContextBlock(tc)
		slots := collectTurnSlots(tc)
		if strings.TrimSpace(base) != "" {
			if hasAnyPlaceholder {
				finalPrompt = replaceAllSlots(base, runtimeBlock, slots)
			} else if runtimeBlock == "" {
				finalPrompt = base
			} else {
				finalPrompt = base + "\n\n## 当前群工单与现场上下文（运行时动态注入）\n" + runtimeBlock
			}
		} else if strings.TrimSpace(req.FallbackBasePrompt) != "" {
			if tc.Context != nil {
				finalPrompt = req.FallbackBasePrompt + BuildSystemPrompt(tc)
			} else if runtimeBlock != "" {
				finalPrompt = req.FallbackBasePrompt + "\n\n## 运行时上下文\n" + runtimeBlock
			} else {
				finalPrompt = req.FallbackBasePrompt
			}
		} else if tc.Context != nil {
			finalPrompt = BuildSystemPrompt(tc)
		} else {
			finalPrompt = runtimeBlock
		}
	}

	return PromptAssembleResult{
		Prompt:       finalPrompt,
		PromptSHA256: types.SHA256Hex(finalPrompt),
	}
}

// ApplyPromptWithOpsContext injects live ONES/NPC context into an agent's editable SystemPrompt.
// Kept as a thin wrapper over AssemblePrompt for backwards compatibility.
func ApplyPromptWithOpsContext(basePrompt string, tc *TurnContext) string {
	return AssemblePrompt(PromptAssembleRequest{
		BasePrompt:  basePrompt,
		TurnContext: tc,
	}).Prompt
}

// DefaultPromptTemplateForMode returns the editable default system prompt template for a preset,
// loaded from config/prompt_templates/ops_prompts.yaml.
func DefaultPromptTemplateForMode(opsMode string) string {
	switch NormalizeOpsMode(opsMode) {
	case OpsModeRemoteDebug:
		return lookupOpsPromptTemplate(OpsModeRemoteDebug)
	case OpsModeQAOnly:
		return lookupOpsPromptTemplate(OpsModeQAOnly)
	default:
		return lookupOpsPromptTemplate(OpsModeQAOnly)
	}
}

// SingleConflictTargetKBID returns the single bound knowledge base ID when an agent
// satisfies the D2 single-KB constraint (KBSelectionMode == "selected" and exactly 1 KB).
func SingleConflictTargetKBID(cfg types.CustomAgentConfig) (string, bool) {
	if strings.TrimSpace(cfg.KBSelectionMode) != "selected" {
		return "", false
	}
	seen := make(map[string]struct{}, len(cfg.KnowledgeBases))
	var unique []string
	for _, raw := range cfg.KnowledgeBases {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) != 1 {
		return "", false
	}
	return unique[0], true
}

// CapabilityPackRefs derives logical capability pack identifiers for EffectiveConfigSnapshot (Phase 1).
func CapabilityPackRefs(opsMode string, override *types.OpsPolicy) []string {
	pol := ResolvePolicy(opsMode, override)
	if !pol.Enabled {
		return nil
	}
	var packs []string
	if pol.EnableReadonlySSH {
		packs = append(packs, "ops-readonly-ssh")
	}
	if pol.EnableKBConflictReport {
		packs = append(packs, "kb-conflict-feedback")
	}
	return packs
}

// CapabilityPackRefsForConfig derives all effective capability pack IDs for an agent config,
// combining explicit CapabilityPackIDs, legacy OpsMode/OpsPolicy, and AgentType=data-analysis.
func CapabilityPackRefsForConfig(cfg types.CustomAgentConfig) []string {
	legacy := CapabilityPackRefs(cfg.OpsMode, cfg.OpsPolicy)
	return types.ResolveAgentCapabilityPackIDs(cfg, legacy...)
}

// ValidateAgentConfig enforces Phase 1 + Phase 3 platformization invariants on save:
//   - BoundaryStrategy must be valid if set.
//   - CapabilityPackIDs must be known; ForcesReAct packs cannot use quick-answer mode;
//     RequiresSingleKB packs enforce the D2 single selected KB constraint.
//   - Legacy OpsMode/OpsPolicy checks remain enforced for backwards compatibility.
func ValidateAgentConfig(cfg types.CustomAgentConfig) error {
	if err := cfg.ValidateBoundaryStrategy(); err != nil {
		return err
	}
	if err := types.ValidateCapabilityPacks(cfg); err != nil {
		return err
	}
	pol := ResolvePolicy(cfg.OpsMode, cfg.OpsPolicy)
	if !pol.Enabled {
		return nil
	}
	if (pol.EnableReadonlySSH || pol.EnableKBConflictReport) && strings.TrimSpace(cfg.AgentMode) == types.AgentModeQuickAnswer {
		return errors.New("启用远程只读排查或知识库冲突上报工具时，执行引擎必须选择「智能推理 (smart-reasoning)」模式")
	}
	if pol.EnableKBConflictReport {
		if _, ok := SingleConflictTargetKBID(cfg); !ok {
			return errors.New("启用知识库冲突上报的智能体必须将知识库范围设为「指定知识库」且恰好绑定 1 个知识库")
		}
	}
	return nil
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
			OpsModeQAOnly:      DefaultPromptTemplateForMode(OpsModeQAOnly),
			OpsModeRemoteDebug: DefaultPromptTemplateForMode(OpsModeRemoteDebug),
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
