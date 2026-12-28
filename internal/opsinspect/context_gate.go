package opsinspect

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	// ExtractorIDONESNPCParser is the built-in SlotExtractor backing ops-readonly-ssh.
	ExtractorIDONESNPCParser = "ones_npc_parser"

	// ContextAllPlaceholder renders the full slot context block in prompts (Phase 3).
	ContextAllPlaceholder = "{{context.all}}"
)

var genericContextSlotRe = regexp.MustCompile(`\{\{context\.([a-zA-Z0-9_]+)\}\}`)

// SlotExtractInput bundles the text and prior state fed into a pluggable SlotExtractor.
type SlotExtractInput struct {
	Content         string
	QuoteContent    string
	HistoryMessages []string
	ExistingSlots   map[string]any
}

// SlotExtractor parses structured slots from incoming messages for any ContextGateSpec.
type SlotExtractor interface {
	ID() string
	Extract(input SlotExtractInput) (slots map[string]any, redactedContent string)
	FormatSlot(slot string, val any) string
}

// SlotExtractorRegistry stores built-in and dynamically registered SlotExtractors.
type SlotExtractorRegistry struct {
	mu         sync.RWMutex
	extractors map[string]SlotExtractor
}

// NewSlotExtractorRegistry creates a registry pre-seeded with the built-in ones_npc_parser extractor.
func NewSlotExtractorRegistry() *SlotExtractorRegistry {
	r := &SlotExtractorRegistry{
		extractors: make(map[string]SlotExtractor),
	}
	r.Register(&onesNPCSlotExtractor{})
	return r
}

func (r *SlotExtractorRegistry) Register(ext SlotExtractor) {
	if r == nil || ext == nil || strings.TrimSpace(ext.ID()) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.extractors[strings.TrimSpace(ext.ID())] = ext
}

func (r *SlotExtractorRegistry) Unregister(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.extractors, strings.TrimSpace(id))
}

func (r *SlotExtractorRegistry) Get(id string) (SlotExtractor, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ext, ok := r.extractors[strings.TrimSpace(id)]
	return ext, ok
}

func (r *SlotExtractorRegistry) List() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.extractors))
	for id := range r.extractors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

var defaultSlotExtractorRegistry = NewSlotExtractorRegistry()

func RegisterSlotExtractor(ext SlotExtractor)          { defaultSlotExtractorRegistry.Register(ext) }
func UnregisterSlotExtractor(id string)                { defaultSlotExtractorRegistry.Unregister(id) }
func GetSlotExtractor(id string) (SlotExtractor, bool) { return defaultSlotExtractorRegistry.Get(id) }
func ListSlotExtractors() []string                     { return defaultSlotExtractorRegistry.List() }

// onesNPCSlotExtractor wraps the legacy ONES + NPC parser as a pluggable SlotExtractor.
type onesNPCSlotExtractor struct{}

func (e *onesNPCSlotExtractor) ID() string { return ExtractorIDONESNPCParser }

func (e *onesNPCSlotExtractor) Extract(input SlotExtractInput) (map[string]any, string) {
	parsed := ParseMessageWithQuote(input.Content, input.QuoteContent)
	slots := make(map[string]any)
	if v := strings.TrimSpace(parsed.ONES.Project); v != "" {
		slots["project"] = v
	}
	if v := strings.TrimSpace(parsed.ONES.TicketNo); v != "" {
		slots["ticket_no"] = v
	}
	if v := strings.TrimSpace(parsed.ONES.Title); v != "" {
		slots["title"] = v
	}
	if v := strings.TrimSpace(parsed.ONES.GroupName); v != "" {
		slots["group_name"] = v
	}
	if v := strings.TrimSpace(parsed.Endpoint); v != "" {
		slots["npc_endpoint"] = v
	}
	if v := strings.TrimSpace(parsed.DeployMode); v != "" {
		slots["deploy_mode"] = v
	}
	if v := strings.TrimSpace(parsed.Problem); v != "" {
		slots["problem"] = v
	}
	if v := strings.TrimSpace(parsed.Requirement); v != "" {
		slots["requirement"] = v
	}
	redacted := RedactInlineCredentials(input.Content)
	return slots, redacted
}

func (e *onesNPCSlotExtractor) FormatSlot(slot string, val any) string {
	s := formatSlotScalar(val)
	if s == "" {
		return ""
	}
	switch slot {
	case "project":
		return fmt.Sprintf("- **所属项目**：%s", s)
	case "ticket_no":
		return fmt.Sprintf("- **ONES 单号**：%s", s)
	case "title":
		return fmt.Sprintf("- **工单标题**：%s", s)
	case "group_name":
		return fmt.Sprintf("- **群名称**：%s", s)
	case "npc_endpoint":
		return fmt.Sprintf("- **NPC 远程入口**：`%s`", s)
	case "deploy_mode":
		return fmt.Sprintf("- **部署形态**：%s", s)
	case "last_commands":
		cmds := toStringSlice(val)
		if len(cmds) == 0 {
			return ""
		}
		var b strings.Builder
		b.WriteString("- **前序已执行的只读命令（避免重复查询）**：\n")
		start := 0
		if len(cmds) > 15 {
			start = len(cmds) - 15
		}
		for _, c := range cmds[start:] {
			fmt.Fprintf(&b, "  - `%s`\n", c)
		}
		return strings.TrimRight(b.String(), "\n")
	default:
		return fmt.Sprintf("- **%s**：%s", slot, s)
	}
}

// ContextGateEvalRequest is the input to EvaluateContextGate.
type ContextGateEvalRequest struct {
	TenantID            uint64
	ChannelID           string
	ChatID              string
	SessionID           string
	UserID              string
	AgentID             string
	CapabilityPackIDs   []string
	ContextGateOverride *types.ContextGateSpec
	Gate                *types.ContextGateSpec // Optional explicit gate (overrides pack resolution)
	Content             string
	QuoteContent        string
	HistoryMessages     []string
}

// ContextGateEvalResult reports whether the gate intercepted the turn (missing required slots
// or manual-reset switch) or produced a populated TurnContext for downstream execution.
type ContextGateEvalResult struct {
	Handled         bool
	Reply           string
	RedactedContent string
	MissingSlots    []string
	Slots           map[string]any
	RenderSlots     []string
	TurnCtx         *TurnContext
}

// EvaluateContextGate runs a generic CapabilityPack ContextGate backed by channel_context_states
// and any registered SlotExtractor. Adding a 3rd tool-bot type only requires registering a
// CapabilityPack + SlotExtractor — zero changes to CustomAgentConfig or IM routing.
func EvaluateContextGate(
	ctx context.Context,
	db *gorm.DB,
	req ContextGateEvalRequest,
) (*ContextGateEvalResult, error) {
	gate := req.Gate
	if gate == nil {
		gate = types.EffectiveContextGate(req.CapabilityPackIDs, req.ContextGateOverride)
	}
	if gate == nil || strings.TrimSpace(gate.ExtractorID) == "" {
		return &ContextGateEvalResult{Handled: false, RedactedContent: req.Content}, nil
	}

	extractorID := strings.TrimSpace(gate.ExtractorID)
	ext, ok := GetSlotExtractor(extractorID)
	if !ok || ext == nil {
		return nil, fmt.Errorf("slot extractor %q is not registered", extractorID)
	}

	// 1. Load existing channel context state if DB is available.
	existingSlots := make(map[string]any)
	var stateRow *types.ChannelContextState
	if db != nil && strings.TrimSpace(req.ChatID) != "" {
		var row types.ChannelContextState
		err := db.WithContext(ctx).
			Where("tenant_id = ? AND channel_id = ? AND chat_id = ? AND agent_id = ? AND extractor_id = ?",
				req.TenantID, strings.TrimSpace(req.ChannelID), strings.TrimSpace(req.ChatID),
				strings.TrimSpace(req.AgentID), extractorID).
			First(&row).Error
		if err == nil {
			row.DecodeSlots()
			stateRow = &row
			for k, v := range row.Slots {
				existingSlots[k] = v
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	// 2. Run pluggable SlotExtractor.
	extracted, redacted := ext.Extract(SlotExtractInput{
		Content:         req.Content,
		QuoteContent:    req.QuoteContent,
		HistoryMessages: req.HistoryMessages,
		ExistingSlots:   existingSlots,
	})
	if redacted == "" {
		redacted = req.Content
	}

	// 3. Evaluate context switch policy when primary slot changes.
	primarySlot := strings.TrimSpace(gate.PrimarySlot)
	if primarySlot == "" && len(gate.RequiredSlots) > 0 {
		primarySlot = strings.TrimSpace(gate.RequiredSlots[0])
	}
	if primarySlot != "" {
		prevVal := formatSlotScalar(existingSlots[primarySlot])
		nextVal := formatSlotScalar(extracted[primarySlot])
		if prevVal != "" && nextVal != "" && !strings.EqualFold(prevVal, nextVal) {
			switchMode := strings.ToLower(strings.TrimSpace(gate.SwitchMode))
			if switchMode == types.ContextSwitchModeManualReset {
				tpl := strings.TrimSpace(gate.SwitchNoticeTemplate)
				if tpl == "" {
					tpl = "当前会话已绑定 {{current}}，检测到新上下文 {{new}}，请先重置后再切换。"
				}
				reply := strings.ReplaceAll(tpl, "{{current}}", prevVal)
				reply = strings.ReplaceAll(reply, "{{new}}", nextVal)
				reply = strings.ReplaceAll(reply, "{{current_ticket}}", prevVal)
				reply = strings.ReplaceAll(reply, "{{new_ticket}}", nextVal)
				return &ContextGateEvalResult{
					Handled:         true,
					Reply:           reply,
					RedactedContent: redacted,
					Slots:           existingSlots,
					RenderSlots:     append([]string(nil), gate.RenderSlots...),
				}, nil
			}
			// Auto-switch clears prior slots before applying the newly extracted ones.
			existingSlots = make(map[string]any)
		}
	}

	// 4. Merge extracted slots into active state.
	merged := make(map[string]any, len(existingSlots)+len(extracted))
	for k, v := range existingSlots {
		merged[k] = v
	}
	for k, v := range extracted {
		if !isSlotEmpty(v) {
			merged[k] = v
		}
	}

	// 5. Persist merged slots into channel_context_states (if DB is wired).
	if db != nil && strings.TrimSpace(req.ChatID) != "" {
		now := time.Now().UTC()
		row := types.ChannelContextState{
			ID:          uuid.NewString(),
			TenantID:    req.TenantID,
			ChannelID:   strings.TrimSpace(req.ChannelID),
			ChatID:      strings.TrimSpace(req.ChatID),
			AgentID:     strings.TrimSpace(req.AgentID),
			ExtractorID: extractorID,
			Slots:       merged,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if stateRow != nil && stateRow.ID != "" {
			row.ID = stateRow.ID
			row.CreatedAt = stateRow.CreatedAt
		}
		row.EncodeSlots()
		if err := db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "tenant_id"},
				{Name: "channel_id"},
				{Name: "chat_id"},
				{Name: "agent_id"},
				{Name: "extractor_id"},
			},
			DoUpdates: clause.AssignmentColumns([]string{"slots_json", "updated_at"}),
		}).Create(&row).Error; err != nil {
			return nil, err
		}
	}

	// 6. Check required slots.
	var missing []string
	for _, slot := range gate.RequiredSlots {
		slot = strings.TrimSpace(slot)
		if slot == "" {
			continue
		}
		if isSlotEmpty(merged[slot]) {
			missing = append(missing, slot)
		}
	}
	if len(missing) > 0 {
		tpl := strings.TrimSpace(gate.MissingSlotsTemplate)
		if tpl == "" {
			tpl = "当前会话还缺少必要信息：{{missing}}，请补充后再继续。"
		}
		reply := strings.ReplaceAll(tpl, "{{missing}}", strings.Join(missing, "、"))
		return &ContextGateEvalResult{
			Handled:         true,
			Reply:           reply,
			RedactedContent: redacted,
			MissingSlots:    missing,
			Slots:           merged,
			RenderSlots:     append([]string(nil), gate.RenderSlots...),
		}, nil
	}

	tc := &TurnContext{
		TenantID:    req.TenantID,
		ChatID:      req.ChatID,
		SessionID:   req.SessionID,
		UserID:      req.UserID,
		ChannelID:   req.ChannelID,
		AgentID:     req.AgentID,
		ExtractorID: extractorID,
		Slots:       merged,
		RenderSlots: append([]string(nil), gate.RenderSlots...),
	}
	return &ContextGateEvalResult{
		Handled:         false,
		RedactedContent: redacted,
		Slots:           merged,
		RenderSlots:     tc.RenderSlots,
		TurnCtx:         tc,
	}, nil
}

// collectTurnSlots merges legacy OpsIncidentContext fields with generic TurnContext.Slots.
// Never includes SSH passwords.
func collectTurnSlots(tc *TurnContext) map[string]any {
	slots := make(map[string]any)
	if tc == nil {
		return slots
	}
	if inc := tc.Context; inc != nil {
		if v := strings.TrimSpace(inc.ProjectName); v != "" {
			slots["project"] = v
		} else if v := strings.TrimSpace(inc.ONES.Project); v != "" {
			slots["project"] = v
		}
		if v := strings.TrimSpace(inc.TicketNo); v != "" {
			slots["ticket_no"] = v
		} else if v := strings.TrimSpace(inc.ONES.TicketNo); v != "" {
			slots["ticket_no"] = v
		}
		if v := strings.TrimSpace(inc.ONES.Title); v != "" {
			slots["title"] = v
		}
		if v := strings.TrimSpace(inc.ONES.GroupName); v != "" {
			slots["group_name"] = v
		}
		if v := strings.TrimSpace(inc.Endpoint); v != "" {
			slots["npc_endpoint"] = v
		}
		if v := strings.TrimSpace(inc.DeployMode); v != "" {
			slots["deploy_mode"] = v
		}
		if v := strings.TrimSpace(inc.Problem); v != "" {
			slots["problem"] = v
		}
		if v := strings.TrimSpace(inc.Requirement); v != "" {
			slots["requirement"] = v
		}
		if len(inc.LastCommands) > 0 {
			slots["last_commands"] = append([]string(nil), inc.LastCommands...)
		}
	}
	for k, v := range tc.Slots {
		// Defensive: never expose secret-like slot keys to prompts.
		lower := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			continue
		}
		slots[k] = v
	}
	return slots
}

func renderSlotsBlock(tc *TurnContext, slots map[string]any) string {
	if tc == nil || len(slots) == 0 {
		return ""
	}
	var ext SlotExtractor
	if strings.TrimSpace(tc.ExtractorID) != "" {
		ext, _ = GetSlotExtractor(tc.ExtractorID)
	}
	keys := tc.RenderSlots
	if len(keys) == 0 {
		keys = make([]string, 0, len(slots))
		for k := range slots {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}
	var lines []string
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		val, exists := slots[k]
		if !exists || isSlotEmpty(val) {
			continue
		}
		var line string
		if ext != nil {
			line = strings.TrimSpace(ext.FormatSlot(k, val))
		}
		if line == "" {
			if s := formatSlotScalar(val); s != "" {
				line = fmt.Sprintf("- **%s**：%s", k, s)
			}
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func isSlotEmpty(val any) bool {
	if val == nil {
		return true
	}
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v) == ""
	case []string:
		return len(v) == 0
	case []any:
		return len(v) == 0
	default:
		return strings.TrimSpace(fmt.Sprint(v)) == ""
	}
}

func formatSlotScalar(val any) string {
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v)
	case []string:
		return strings.Join(v, ", ")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func toStringSlice(val any) []string {
	switch v := val.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{strings.TrimSpace(v)}
	default:
		return nil
	}
}
