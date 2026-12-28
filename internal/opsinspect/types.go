package opsinspect

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/opsinspect/sshguard"
	"github.com/Tencent/WeKnora/internal/types"
)

const (
	OpsModeNone        = ""
	OpsModeQAOnly      = "qa_only"
	OpsModeRemoteDebug = "remote_debug"
	OpsModeCustom      = "custom"

	DefaultNPCDocURL = "https://doc.weixin.qq.com/doc/w3_AIYA4AaJABECNuk6ScWo6RReCYiGw?scode=AGEAIQdLAA0TURpERXAIgANQaKABE"
)

// NormalizeOpsMode canonicalizes an agent's ops_mode value.
func NormalizeOpsMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case OpsModeQAOnly:
		return OpsModeQAOnly
	case OpsModeRemoteDebug:
		return OpsModeRemoteDebug
	case OpsModeCustom:
		return OpsModeCustom
	default:
		return OpsModeNone
	}
}

// ONESInfo holds structured ticket metadata extracted from group chat messages or quotes.
type ONESInfo struct {
	TicketNo  string `json:"ticket_no,omitempty"`
	Title     string `json:"title,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	Project   string `json:"project,omitempty"`
	Status    string `json:"status,omitempty"`
	Assignee  string `json:"assignee,omitempty"`
	Reporter  string `json:"reporter,omitempty"`
	URL       string `json:"url,omitempty"`
}

func (o ONESInfo) HasContext() bool {
	return o.TicketNo != "" || o.Title != "" || o.GroupName != "" || o.Project != "" || o.URL != ""
}

func (o ONESInfo) SessionDirKey() string {
	if g := strings.TrimSpace(o.GroupName); g != "" {
		return g
	}
	if t := strings.TrimSpace(o.Title); t != "" && IsOpaqueTicketNo(o.TicketNo) {
		return t
	}
	if tk := strings.TrimSpace(o.TicketNo); tk != "" {
		return tk
	}
	return strings.TrimSpace(o.Title)
}

func (o ONESInfo) HasDirectoryKeys() bool {
	return strings.TrimSpace(o.Project) != "" && o.SessionDirKey() != ""
}

func (o ONESInfo) SummaryLines() []string {
	var lines []string
	if o.TicketNo != "" {
		lines = append(lines, "编号："+o.TicketNo)
	}
	if o.GroupName != "" {
		lines = append(lines, "群名称："+o.GroupName)
	}
	if o.Title != "" && o.Title != o.GroupName {
		lines = append(lines, "标题："+o.Title)
	}
	if o.Project != "" {
		lines = append(lines, "项目："+o.Project)
	}
	if o.Status != "" {
		lines = append(lines, "状态："+o.Status)
	}
	if o.Assignee != "" {
		lines = append(lines, "负责人："+o.Assignee)
	}
	if o.Reporter != "" {
		lines = append(lines, "提单人："+o.Reporter)
	}
	if o.URL != "" {
		lines = append(lines, "工单链接："+o.URL)
	}
	return lines
}

// OpsTenantSettings stores tenant-level ops inspection defaults (configured via Settings UI).
type OpsTenantSettings struct {
	TenantID                 uint64    `gorm:"column:tenant_id;primaryKey" json:"tenant_id"`
	DefaultSSHUser           string    `gorm:"column:default_ssh_user;type:varchar(128);not null;default:'root'" json:"default_ssh_user"`
	DefaultSSHPasswordEnc    string    `gorm:"column:default_ssh_password_enc;type:text;not null;default:''" json:"-"`
	DefaultSSHPort           int       `gorm:"column:default_ssh_port;not null;default:22" json:"default_ssh_port"`
	AllowedCIDRs             string    `gorm:"column:allowed_cidrs;type:text;not null;default:''" json:"allowed_cidrs"`
	ExtraReadonlyCommands    string    `gorm:"column:extra_readonly_commands;type:text;not null;default:''" json:"extra_readonly_commands"`
	DisabledReadonlyCommands string    `gorm:"column:disabled_readonly_commands;type:text;not null;default:''" json:"disabled_readonly_commands"`
	MaxSSHCallsSingle        int       `gorm:"column:max_ssh_calls_single;not null;default:16" json:"max_ssh_calls_single"`
	MaxSSHCallsMulti         int       `gorm:"column:max_ssh_calls_multi;not null;default:24" json:"max_ssh_calls_multi"`
	NPCDocURL                string    `gorm:"column:npc_doc_url;type:text;not null;default:''" json:"npc_doc_url"`
	UpdatedBy                string    `gorm:"column:updated_by;type:varchar(64);not null;default:''" json:"updated_by"`
	CreatedAt                time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt                time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (OpsTenantSettings) TableName() string { return "ops_tenant_settings" }

// OpsSettingsSummary is the HTTP-safe representation returned to administrators.
// Passwords are never sent back in plaintext.
type OpsSettingsSummary struct {
	DefaultSSHUser           string                        `json:"default_ssh_user"`
	PasswordConfigured       bool                          `json:"password_configured"`
	DefaultSSHPort           int                           `json:"default_ssh_port"`
	AllowedCIDRs             string                        `json:"allowed_cidrs"`
	ExtraReadonlyCommands    string                        `json:"extra_readonly_commands"`
	DisabledReadonlyCommands string                        `json:"disabled_readonly_commands"`
	BuiltinWhitelist         sshguard.BuiltinWhitelistInfo `json:"builtin_whitelist"`
	MaxSSHCallsSingle        int                           `json:"max_ssh_calls_single"`
	MaxSSHCallsMulti         int                           `json:"max_ssh_calls_multi"`
	NPCDocURL                string                        `json:"npc_doc_url"`
	WorkspaceRoot            string                        `json:"workspace_root"`
	UpdatedBy                string                        `json:"updated_by,omitempty"`
	UpdatedAt                string                        `json:"updated_at,omitempty"`
}

// OpsSettingsUpdateRequest is the payload accepted by PUT /api/v1/admin/ops-inspect/settings.
type OpsSettingsUpdateRequest struct {
	DefaultSSHUser           string `json:"default_ssh_user"`
	DefaultSSHPassword       string `json:"default_ssh_password,omitempty"`
	ClearSSHPassword         bool   `json:"clear_ssh_password,omitempty"`
	DefaultSSHPort           int    `json:"default_ssh_port"`
	AllowedCIDRs             string `json:"allowed_cidrs"`
	ExtraReadonlyCommands    string `json:"extra_readonly_commands"`
	DisabledReadonlyCommands string `json:"disabled_readonly_commands"`
	MaxSSHCallsSingle        int    `json:"max_ssh_calls_single"`
	MaxSSHCallsMulti         int    `json:"max_ssh_calls_multi"`
	NPCDocURL                string `json:"npc_doc_url"`
}

// OpsCommandTestRequest is accepted by POST /api/v1/admin/ops-inspect/test-command.
type OpsCommandTestRequest struct {
	Command                  string  `json:"command"`
	ExtraReadonlyCommands    *string `json:"extra_readonly_commands,omitempty"`
	DisabledReadonlyCommands *string `json:"disabled_readonly_commands,omitempty"`
}

// OpsCommandTestResult reports whether a command passes the effective read-only policy.
type OpsCommandTestResult struct {
	Allowed           bool   `json:"allowed"`
	NormalizedCommand string `json:"normalized_command,omitempty"`
	Reason            string `json:"reason,omitempty"`
	PolicyError       string `json:"policy_error,omitempty"`
}

// OpsIncidentContext persists the shared ONES + NPC troubleshooting context for one WeCom group.
// Both the QA bot and the Remote Debug bot in the same group share this single record.
type OpsIncidentContext struct {
	ID               string    `gorm:"column:id;type:varchar(36);primaryKey" json:"id"`
	TenantID         uint64    `gorm:"column:tenant_id;not null;index:uq_ops_incident_tenant_chat,unique" json:"tenant_id"`
	ChatID           string    `gorm:"column:chat_id;type:varchar(128);not null;index:uq_ops_incident_tenant_chat,unique" json:"chat_id"`
	ChatType         string    `gorm:"column:chat_type;type:varchar(20);not null;default:'group'" json:"chat_type"`
	ProjectName      string    `gorm:"column:project_name;type:varchar(255);not null;default:''" json:"project_name"`
	TicketNo         string    `gorm:"column:ticket_no;type:varchar(128);not null;default:''" json:"ticket_no"`
	ONESInfoJSON     string    `gorm:"column:ones_info;type:text;not null;default:'{}'" json:"-"`
	Endpoint         string    `gorm:"column:endpoint;type:varchar(255);not null;default:''" json:"endpoint"`
	AccessViaNPC     bool      `gorm:"column:access_via_npc;not null;default:false" json:"access_via_npc"`
	SSHUser          string    `gorm:"column:ssh_user;type:varchar(128);not null;default:''" json:"ssh_user,omitempty"`
	SSHPasswordEnc   string    `gorm:"column:ssh_password_enc;type:text;not null;default:''" json:"-"`
	DeployMode       string    `gorm:"column:deploy_mode;type:varchar(32);not null;default:'single'" json:"deploy_mode"`
	ModulesJSON      string    `gorm:"column:modules;type:text;not null;default:'[]'" json:"-"`
	DeviceOrPoint    string    `gorm:"column:device_or_point;type:varchar(255);not null;default:''" json:"device_or_point,omitempty"`
	Problem          string    `gorm:"column:problem;type:text;not null;default:''" json:"problem,omitempty"`
	Requirement      string    `gorm:"column:requirement;type:text;not null;default:''" json:"requirement,omitempty"`
	ExtraNotesJSON   string    `gorm:"column:extra_notes;type:text;not null;default:'[]'" json:"-"`
	LastCommandsJSON string    `gorm:"column:last_commands;type:text;not null;default:'[]'" json:"-"`
	RoundCount       int       `gorm:"column:round_count;not null;default:0" json:"round_count"`
	WorkspaceRelPath string    `gorm:"column:workspace_rel_path;type:varchar(512);not null;default:''" json:"workspace_rel_path"`
	Status           string    `gorm:"column:status;type:varchar(20);not null;default:'active'" json:"status"`
	CreatedAt        time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt        time.Time `gorm:"column:updated_at" json:"updated_at"`

	// Decoded convenience fields (not persisted directly as columns)
	ONES             ONESInfo `gorm:"-" json:"ones"`
	Modules          []string `gorm:"-" json:"modules,omitempty"`
	ExtraNotes       []string `gorm:"-" json:"extra_notes,omitempty"`
	LastCommands     []string `gorm:"-" json:"last_commands,omitempty"`
	CustomSSHPassSet bool     `gorm:"-" json:"custom_ssh_password_set,omitempty"`
}

func (OpsIncidentContext) TableName() string { return "ops_incident_contexts" }

func (c *OpsIncidentContext) DecodeFields() {
	if c == nil {
		return
	}
	c.ONES = ONESInfo{}
	if strings.TrimSpace(c.ONESInfoJSON) != "" {
		_ = json.Unmarshal([]byte(c.ONESInfoJSON), &c.ONES)
	}
	if c.ONES.Project == "" {
		c.ONES.Project = c.ProjectName
	}
	if c.ONES.TicketNo == "" {
		c.ONES.TicketNo = c.TicketNo
	}
	c.Modules = nil
	if strings.TrimSpace(c.ModulesJSON) != "" {
		_ = json.Unmarshal([]byte(c.ModulesJSON), &c.Modules)
	}
	c.ExtraNotes = nil
	if strings.TrimSpace(c.ExtraNotesJSON) != "" {
		_ = json.Unmarshal([]byte(c.ExtraNotesJSON), &c.ExtraNotes)
	}
	c.LastCommands = nil
	if strings.TrimSpace(c.LastCommandsJSON) != "" {
		_ = json.Unmarshal([]byte(c.LastCommandsJSON), &c.LastCommands)
	}
	c.CustomSSHPassSet = strings.TrimSpace(c.SSHPasswordEnc) != ""
}

func (c *OpsIncidentContext) EncodeFields() {
	if c == nil {
		return
	}
	if c.ProjectName != "" {
		c.ONES.Project = c.ProjectName
	} else if c.ONES.Project != "" {
		c.ProjectName = c.ONES.Project
	}
	if c.TicketNo != "" {
		c.ONES.TicketNo = c.TicketNo
	} else if c.ONES.TicketNo != "" {
		c.TicketNo = c.ONES.TicketNo
	}
	if b, err := json.Marshal(c.ONES); err == nil {
		c.ONESInfoJSON = string(b)
	}
	if c.Modules == nil {
		c.Modules = []string{}
	}
	if b, err := json.Marshal(c.Modules); err == nil {
		c.ModulesJSON = string(b)
	}
	if c.ExtraNotes == nil {
		c.ExtraNotes = []string{}
	}
	if b, err := json.Marshal(c.ExtraNotes); err == nil {
		c.ExtraNotesJSON = string(b)
	}
	if c.LastCommands == nil {
		c.LastCommands = []string{}
	}
	if b, err := json.Marshal(c.LastCommands); err == nil {
		c.LastCommandsJSON = string(b)
	}
	c.CustomSSHPassSet = strings.TrimSpace(c.SSHPasswordEnc) != ""
}

// SessionDisplayName returns the human-friendly session title (group name -> ticket title -> ticket no).
func (c *OpsIncidentContext) SessionDisplayName() string {
	if c == nil {
		return ""
	}
	if g := strings.TrimSpace(c.ONES.GroupName); g != "" {
		return g
	}
	if t := strings.TrimSpace(c.ONES.Title); t != "" {
		return t
	}
	return strings.TrimSpace(c.TicketNo)
}

// SessionDirKey returns the directory segment under <project>/ for this group/ticket session.
func (c *OpsIncidentContext) SessionDirKey() string {
	if c == nil {
		return ""
	}
	if g := strings.TrimSpace(c.ONES.GroupName); g != "" {
		return g
	}
	if t := strings.TrimSpace(c.ONES.Title); t != "" && IsOpaqueTicketNo(c.TicketNo) {
		return t
	}
	if tk := strings.TrimSpace(c.TicketNo); tk != "" {
		return tk
	}
	return strings.TrimSpace(c.ONES.Title)
}

// WorkspaceDirKeys returns (projectDirKey, sessionDirKey) used for local persistence under <root>/<project>/<session>/.
func (c *OpsIncidentContext) WorkspaceDirKeys() (string, string) {
	if c == nil {
		return "", ""
	}
	project := strings.TrimSpace(c.ProjectName)
	if project == "" {
		project = strings.TrimSpace(c.ONES.Project)
	}
	return project, c.SessionDirKey()
}

// HasDirectoryKeys reports whether both project and session directory keys are available.
func (c *OpsIncidentContext) HasDirectoryKeys() bool {
	p, s := c.WorkspaceDirKeys()
	return p != "" && s != ""
}

// MessageRecord is appended to <root>/<project>/<ticket>/messages.jsonl.
type MessageRecord struct {
	Timestamp string `json:"timestamp"`
	Role      string `json:"role"`     // user | assistant | system
	BotRole   string `json:"bot_role"` // qa_only | remote_debug | system
	Sender    string `json:"sender,omitempty"`
	Kind      string `json:"kind,omitempty"` // chat | report | control | conflict
	Content   string `json:"content"`
}

// AuditRecord is appended to <root>/<project>/<ticket>/audits/audit_<trace>.jsonl
// and mirrored into WeKnora's audit_logs table.
type AuditRecord struct {
	Timestamp  string `json:"timestamp"`
	Node       string `json:"node"`
	Endpoint   string `json:"endpoint"`
	Route      string `json:"route,omitempty"`
	Command    string `json:"command"`
	Status     string `json:"status"` // OK | ERROR | BLOCKED | PREFLIGHT
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms"`
	Summary    string `json:"summary,omitempty"`
}

// KBConflictRecord captures live-evidence vs knowledge-base discrepancies
// discovered by the remote debug bot.
type KBConflictRecord struct {
	Timestamp          string   `json:"timestamp"`
	FeedbackID         string   `json:"feedback_id,omitempty"`
	KnowledgeBaseID    string   `json:"knowledge_base_id,omitempty"`
	SourceKnowledgeIDs []string `json:"source_knowledge_ids,omitempty"`
	ConflictSummary    string   `json:"conflict_summary"`
	KBClaim            string   `json:"kb_claim"`
	LiveEvidence       string   `json:"live_evidence"`
	SuggestedFix       string   `json:"suggested_fix"`
	CommandTrace       string   `json:"command_trace,omitempty"`
}

// TurnContext travels on context.Context from IM/Session into Agent tools and prompt assembly.
type TurnContext struct {
	TenantID        uint64
	ChatID          string
	SessionID       string
	UserID          string
	ChannelID       string
	AgentID         string
	OpsMode         string
	Policy          *ResolvedPolicy
	TraceID         string
	KnowledgeBaseID string
	ConfigSHA256    string
	PromptSHA256    string
	ConfigRefs      *types.EffectiveConfigRefs
	Context         *OpsIncidentContext
	// Phase 3 generalized ContextGate slots & render order.
	ExtractorID string
	Slots       map[string]any
	RenderSlots []string
	StartedAt   time.Time
}

// OpsFileAttachment carries an offline report generated on demand (e.g. .docx / .md)
// for IM adapters implementing FileSender.
type OpsFileAttachment struct {
	FileName string
	Data     []byte
}

type turnContextKey struct{}

// WithTurnContext binds the current ops troubleshooting turn metadata to ctx.
func WithTurnContext(ctx context.Context, tc *TurnContext) context.Context {
	if tc == nil {
		return ctx
	}
	return context.WithValue(ctx, turnContextKey{}, tc)
}

// TurnContextFromContext retrieves the active ops turn metadata, if any.
func TurnContextFromContext(ctx context.Context) *TurnContext {
	if ctx == nil {
		return nil
	}
	tc, _ := ctx.Value(turnContextKey{}).(*TurnContext)
	return tc
}
