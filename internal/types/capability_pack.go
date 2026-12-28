package types

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// Built-in CapabilityPack IDs (Phase 3).
	CapabilityPackOpsReadonlySSH     = "ops-readonly-ssh"
	CapabilityPackKBConflictFeedback = "kb-conflict-feedback"
	CapabilityPackDataAnalysis       = "data-analysis"

	ContextSwitchModeAuto        = "auto"
	ContextSwitchModeManualReset = "manual_reset"
)

// ContextGateSpec declares input slot extraction, required-slot gating, prompt slot rendering,
// and context-switch behavior for a CapabilityPack (replaces hard-coded RequireONES*/RequireNPC*).
type ContextGateSpec struct {
	ExtractorID          string   `yaml:"extractor_id" json:"extractor_id"`
	RequiredSlots        []string `yaml:"required_slots,omitempty" json:"required_slots,omitempty"`
	RenderSlots          []string `yaml:"render_slots,omitempty" json:"render_slots,omitempty"`
	SwitchMode           string   `yaml:"switch_mode,omitempty" json:"switch_mode,omitempty"` // "auto" | "manual_reset"
	PrimarySlot          string   `yaml:"primary_slot,omitempty" json:"primary_slot,omitempty"`
	MissingSlotsTemplate string   `yaml:"missing_slots_template,omitempty" json:"missing_slots_template,omitempty"`
	SwitchNoticeTemplate string   `yaml:"switch_notice_template,omitempty" json:"switch_notice_template,omitempty"`
}

// Clone returns a deep copy of ContextGateSpec.
func (s *ContextGateSpec) Clone() *ContextGateSpec {
	if s == nil {
		return nil
	}
	cp := *s
	if s.RequiredSlots != nil {
		cp.RequiredSlots = append([]string(nil), s.RequiredSlots...)
	}
	if s.RenderSlots != nil {
		cp.RenderSlots = append([]string(nil), s.RenderSlots...)
	}
	return &cp
}

// CapabilityPack bundles a reusable group of tools, optional ContextGate, ACI prompt template,
// workspace persistence, and execution engine requirements (L2-C).
type CapabilityPack struct {
	ID                  string           `json:"id"`
	Name                string           `json:"name"`
	Description         string           `json:"description,omitempty"`
	Tools               []string         `json:"tools"`
	RequiresContext     bool             `json:"requires_context"`
	ACIPromptTemplateID string           `json:"aci_prompt_template_id,omitempty"`
	ContextGate         *ContextGateSpec `json:"context_gate,omitempty"`
	WorkspacePersist    bool             `json:"workspace_persist"`
	ForcesReAct         bool             `json:"forces_react"`
	RequiresSingleKB    bool             `json:"requires_single_kb,omitempty"`
	SupportedFileTypes  []string         `json:"supported_file_types,omitempty"`
	Builtin             bool             `json:"builtin"`
}

// Clone returns a deep copy of CapabilityPack.
func (p *CapabilityPack) Clone() *CapabilityPack {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Tools != nil {
		cp.Tools = append([]string(nil), p.Tools...)
	}
	if p.SupportedFileTypes != nil {
		cp.SupportedFileTypes = append([]string(nil), p.SupportedFileTypes...)
	}
	cp.ContextGate = p.ContextGate.Clone()
	return &cp
}

// ChannelContextState persists generic per-(tenant, channel, chat, agent, extractor) slots
// in channel_context_states, enabling new tool-bot types without adding new DB tables or
// altering CustomAgentConfig.
type ChannelContextState struct {
	ID          string    `gorm:"column:id;type:varchar(64);primaryKey" json:"id"`
	TenantID    uint64    `gorm:"column:tenant_id;not null;default:0;uniqueIndex:idx_channel_ctx_state_scope" json:"tenant_id"`
	ChannelID   string    `gorm:"column:channel_id;type:varchar(64);not null;default:'';uniqueIndex:idx_channel_ctx_state_scope" json:"channel_id"`
	ChatID      string    `gorm:"column:chat_id;type:varchar(128);not null;default:'';uniqueIndex:idx_channel_ctx_state_scope" json:"chat_id"`
	AgentID     string    `gorm:"column:agent_id;type:varchar(64);not null;default:'';uniqueIndex:idx_channel_ctx_state_scope" json:"agent_id"`
	ExtractorID string    `gorm:"column:extractor_id;type:varchar(64);not null;default:'';uniqueIndex:idx_channel_ctx_state_scope" json:"extractor_id"`
	SlotsJSON   string    `gorm:"column:slots_json;type:text;not null;default:'{}'" json:"-"`
	CreatedAt   time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at" json:"updated_at"`

	// Decoded convenience map.
	Slots map[string]any `gorm:"-" json:"slots"`
}

func (ChannelContextState) TableName() string { return "channel_context_states" }

// EncodeSlots serializes Slots into SlotsJSON.
func (s *ChannelContextState) EncodeSlots() {
	if s == nil {
		return
	}
	if s.Slots == nil {
		s.Slots = map[string]any{}
	}
	if b, err := json.Marshal(s.Slots); err == nil {
		s.SlotsJSON = string(b)
	}
	if strings.TrimSpace(s.SlotsJSON) == "" {
		s.SlotsJSON = "{}"
	}
}

// DecodeSlots hydrates Slots from SlotsJSON.
func (s *ChannelContextState) DecodeSlots() {
	if s == nil {
		return
	}
	s.Slots = map[string]any{}
	raw := strings.TrimSpace(s.SlotsJSON)
	if raw == "" || raw == "{}" || raw == "null" {
		return
	}
	_ = json.Unmarshal([]byte(raw), &s.Slots)
}

// CapabilityPackRegistry holds registered CapabilityPacks (built-in + dynamically registered).
type CapabilityPackRegistry struct {
	mu    sync.RWMutex
	order []string
	packs map[string]*CapabilityPack
}

// NewCapabilityPackRegistry constructs a registry seeded with the built-in capability packs.
func NewCapabilityPackRegistry() *CapabilityPackRegistry {
	reg := &CapabilityPackRegistry{
		packs: make(map[string]*CapabilityPack),
	}
	for _, pack := range builtinCapabilityPacks() {
		reg.Register(pack)
	}
	return reg
}

func builtinCapabilityPacks() []*CapabilityPack {
	return []*CapabilityPack{
		{
			ID:                  CapabilityPackOpsReadonlySSH,
			Name:                "只读 SSH 远程排查",
			Description:         "通过 ONES / NPC 上下文门禁绑定远程入口，提供只读 SSH 预检与诊断命令执行能力（sshguard 强制只读安全底线），并持久化本地排查目录。",
			Tools:               []string{"ops_preflight_triage", "ops_readonly_ssh"},
			RequiresContext:     true,
			ACIPromptTemplateID: "ops_remote_debug",
			ContextGate: &ContextGateSpec{
				ExtractorID:   "ones_npc_parser",
				RequiredSlots: []string{"project", "ticket_no", "npc_endpoint"},
				RenderSlots:   []string{"project", "ticket_no", "npc_endpoint", "last_commands"},
				SwitchMode:    ContextSwitchModeManualReset,
				PrimarySlot:   "ticket_no",
			},
			WorkspacePersist: true,
			ForcesReAct:      true,
			Builtin:          true,
		},
		{
			ID:               CapabilityPackKBConflictFeedback,
			Name:             "知识库冲突上报",
			Description:      "将现场排查证据与知识库内容冲突提交至「回答反馈 / 知识演进」待审队列（不直接写入知识库），要求恰好绑定 1 个指定知识库。",
			Tools:            []string{"ops_report_kb_conflict"},
			RequiresContext:  true,
			ForcesReAct:      true,
			RequiresSingleKB: true,
			Builtin:          true,
		},
		{
			ID:                  CapabilityPackDataAnalysis,
			Name:                "表格数据分析 (SQL)",
			Description:         "吸收原 data-analysis 智能体预设的工具能力：对知识库中的 CSV / Excel 表格文件执行结构探测与 DuckDB SQL 统计分析。",
			Tools:               []string{"data_schema", "data_analysis"},
			RequiresContext:     false,
			ACIPromptTemplateID: "data_analyst",
			WorkspacePersist:    false,
			ForcesReAct:         true,
			SupportedFileTypes:  []string{"csv", "xlsx", "xls"},
			Builtin:             true,
		},
	}
}

// Register adds or replaces a CapabilityPack in the registry.
func (r *CapabilityPackRegistry) Register(pack *CapabilityPack) {
	if r == nil || pack == nil {
		return
	}
	id := strings.TrimSpace(pack.ID)
	if id == "" {
		return
	}
	cp := pack.Clone()
	cp.ID = id
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.packs[id]; !exists {
		r.order = append(r.order, id)
	}
	r.packs[id] = cp
}

// Unregister removes a non-builtin (or test-registered) pack by ID.
func (r *CapabilityPackRegistry) Unregister(id string) {
	if r == nil {
		return
	}
	id = strings.TrimSpace(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.packs[id]; !exists {
		return
	}
	delete(r.packs, id)
	next := make([]string, 0, len(r.order))
	for _, existing := range r.order {
		if existing != id {
			next = append(next, existing)
		}
	}
	r.order = next
}

// Get returns a copy of the pack with the given ID, if registered.
func (r *CapabilityPackRegistry) Get(id string) (*CapabilityPack, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.packs[strings.TrimSpace(id)]
	if !ok || p == nil {
		return nil, false
	}
	return p.Clone(), true
}

// List returns copies of all registered CapabilityPacks in deterministic registration order.
func (r *CapabilityPackRegistry) List() []*CapabilityPack {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*CapabilityPack, 0, len(r.order))
	for _, id := range r.order {
		if p := r.packs[id]; p != nil {
			out = append(out, p.Clone())
		}
	}
	return out
}

var defaultCapabilityPackRegistry = NewCapabilityPackRegistry()

// DefaultCapabilityPackRegistry returns the process-wide CapabilityPackRegistry.
func DefaultCapabilityPackRegistry() *CapabilityPackRegistry {
	return defaultCapabilityPackRegistry
}

// RegisterCapabilityPack registers a pack in the default global registry.
func RegisterCapabilityPack(pack *CapabilityPack) {
	defaultCapabilityPackRegistry.Register(pack)
}

// UnregisterCapabilityPack removes a pack from the default global registry.
func UnregisterCapabilityPack(id string) {
	defaultCapabilityPackRegistry.Unregister(id)
}

// GetCapabilityPack looks up a pack by ID in the default global registry.
func GetCapabilityPack(id string) (*CapabilityPack, bool) {
	return defaultCapabilityPackRegistry.Get(id)
}

// ListCapabilityPacks returns all registered packs from the default global registry.
func ListCapabilityPacks() []*CapabilityPack {
	return defaultCapabilityPackRegistry.List()
}

// ResolveAgentCapabilityPackIDs computes the sorted, deduplicated effective CapabilityPack IDs
// for a CustomAgentConfig, merging explicit CapabilityPackIDs with legacy OpsMode/OpsPolicy
// and AgentType=data-analysis compatibility mappings.
func ResolveAgentCapabilityPackIDs(cfg CustomAgentConfig, legacyPackIDs ...string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range cfg.CapabilityPackIDs {
		add(id)
	}
	for _, id := range legacyPackIDs {
		add(id)
	}
	if strings.TrimSpace(cfg.AgentType) == AgentTypeDataAnalysis {
		add(CapabilityPackDataAnalysis)
	}
	sort.Strings(out)
	return out
}

// ExpandCapabilityPackTools returns all tool names contributed by the given CapabilityPack IDs.
func ExpandCapabilityPackTools(packIDs []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, id := range packIDs {
		pack, ok := GetCapabilityPack(id)
		if !ok || pack == nil {
			continue
		}
		for _, tool := range pack.Tools {
			tool = strings.TrimSpace(tool)
			if tool == "" {
				continue
			}
			if _, exists := seen[tool]; exists {
				continue
			}
			seen[tool] = struct{}{}
			out = append(out, tool)
		}
	}
	return out
}

// EffectiveContextGate resolves the active ContextGateSpec for an agent's packs plus
// any per-agent ContextGateOverride. Returns nil if no pack declares a ContextGate
// and no override specifies an ExtractorID.
func EffectiveContextGate(packIDs []string, override *ContextGateSpec) *ContextGateSpec {
	var base *ContextGateSpec
	for _, id := range packIDs {
		pack, ok := GetCapabilityPack(id)
		if !ok || pack == nil || pack.ContextGate == nil {
			continue
		}
		if base == nil {
			base = pack.ContextGate.Clone()
			break
		}
	}
	if override == nil {
		return base
	}
	if base == nil {
		if strings.TrimSpace(override.ExtractorID) == "" {
			return nil
		}
		return override.Clone()
	}
	merged := base.Clone()
	if strings.TrimSpace(override.ExtractorID) != "" {
		merged.ExtractorID = strings.TrimSpace(override.ExtractorID)
	}
	if override.RequiredSlots != nil {
		merged.RequiredSlots = append([]string(nil), override.RequiredSlots...)
	}
	if override.RenderSlots != nil {
		merged.RenderSlots = append([]string(nil), override.RenderSlots...)
	}
	if strings.TrimSpace(override.SwitchMode) != "" {
		merged.SwitchMode = strings.TrimSpace(override.SwitchMode)
	}
	if strings.TrimSpace(override.PrimarySlot) != "" {
		merged.PrimarySlot = strings.TrimSpace(override.PrimarySlot)
	}
	if strings.TrimSpace(override.MissingSlotsTemplate) != "" {
		merged.MissingSlotsTemplate = override.MissingSlotsTemplate
	}
	if strings.TrimSpace(override.SwitchNoticeTemplate) != "" {
		merged.SwitchNoticeTemplate = override.SwitchNoticeTemplate
	}
	return merged
}

// ValidateCapabilityPacks enforces Phase 3 CapabilityPack invariants on save:
//   - Every referenced ID in CapabilityPackIDs must exist in the CapabilityPackRegistry.
//   - ForcesReAct: packs with ForcesReAct=true cannot be combined with AgentMode=quick-answer.
//   - RequiresSingleKB: packs with RequiresSingleKB=true enforce the D2 single selected KB constraint.
func ValidateCapabilityPacks(cfg CustomAgentConfig) error {
	if len(cfg.CapabilityPackIDs) == 0 {
		return nil
	}
	for _, rawID := range cfg.CapabilityPackIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		pack, ok := GetCapabilityPack(id)
		if !ok || pack == nil {
			return fmt.Errorf("未知的能力包 %q", id)
		}
		if pack.ForcesReAct && strings.TrimSpace(cfg.AgentMode) == AgentModeQuickAnswer {
			return fmt.Errorf("能力包「%s (%s)」要求使用「智能推理 (smart-reasoning)」执行引擎，不能与快速问答模式同时保存", pack.Name, pack.ID)
		}
		if pack.RequiresSingleKB {
			if !hasSingleSelectedKB(cfg) {
				return fmt.Errorf("能力包「%s (%s)」要求将知识库范围设为「指定知识库」且恰好绑定 1 个知识库", pack.Name, pack.ID)
			}
		}
	}
	return nil
}

func hasSingleSelectedKB(cfg CustomAgentConfig) bool {
	if strings.TrimSpace(cfg.KBSelectionMode) != "selected" {
		return false
	}
	seen := make(map[string]struct{}, len(cfg.KnowledgeBases))
	for _, raw := range cfg.KnowledgeBases {
		id := strings.TrimSpace(raw)
		if id != "" {
			seen[id] = struct{}{}
		}
	}
	return len(seen) == 1
}
