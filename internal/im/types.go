package im

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// SlashCommandList stores a nullable JSON array of blocked IM slash commands.
// A nil pointer on IMChannel means "unset on channel (fall back to legacy Agent OpsPolicy)";
// a pointer to an empty slice means "explicitly configured to block no commands".
type SlashCommandList []string

// Value implements driver.Valuer.
func (s SlashCommandList) Value() (driver.Value, error) {
	if s == nil {
		return "[]", nil
	}
	b, err := json.Marshal([]string(s))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan implements sql.Scanner.
func (s *SlashCommandList) Scan(value interface{}) error {
	if value == nil {
		*s = nil
		return nil
	}
	var raw []byte
	switch v := value.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("unsupported SlashCommandList scan type %T", value)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		*s = nil
		return nil
	}
	var items []string
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return err
	}
	if items == nil {
		items = []string{}
	}
	*s = SlashCommandList(items)
	return nil
}

// IMChannel represents an IM channel configuration stored in the database.
// Each channel binds to an agent and contains platform-specific credentials.
type IMChannel struct {
	ID         string `json:"id"          gorm:"type:varchar(36);primaryKey;default:uuid_generate_v4()"`
	TenantID   uint64 `json:"tenant_id"   gorm:"not null;index:idx_im_channels_tenant"`
	AgentID    string `json:"agent_id"    gorm:"type:varchar(36);not null;index:idx_im_channels_agent"`
	Platform   string `json:"platform"    gorm:"type:varchar(20);not null"`
	Name       string `json:"name"        gorm:"type:varchar(255);not null;default:''"`
	Enabled    bool   `json:"enabled"     gorm:"not null;default:true"`
	Mode       string `json:"mode"        gorm:"type:varchar(20);not null;default:'websocket'"`
	OutputMode string `json:"output_mode"       gorm:"type:varchar(20);not null;default:'stream'"`
	Locale     string `json:"locale"            gorm:"type:varchar(16);not null;default:''"`
	// KnowledgeBaseID is the channel file-write target knowledge base ("渠道文件写入目标知识库"):
	// files sent in IM are automatically ingested here when AutoIngestFiles is enabled.
	// It does NOT govern QA retrieval scope (owned by CustomAgent.Config.KnowledgeBases)
	// and is NOT used as the KB conflict reporting target (D2).
	KnowledgeBaseID string `json:"knowledge_base_id" gorm:"type:varchar(36);default:''"`
	BotIdentity     string `json:"bot_identity"      gorm:"type:varchar(255);not null;default:'';uniqueIndex:idx_im_channels_bot_identity,where:deleted_at IS NULL AND bot_identity != ''"`
	SessionMode     string `json:"session_mode"      gorm:"type:varchar(20);not null;default:'user'"`
	// Channel-level interaction controls (L4). Nil pointer means unset -> fallback to legacy Agent OpsPolicy.
	AllowDM              *bool             `json:"allow_dm,omitempty"               gorm:"column:allow_dm"`
	DMBlockedMessage     string            `json:"dm_blocked_message,omitempty"     gorm:"column:dm_blocked_message;type:text;not null;default:''"`
	AutoIngestFiles      *bool             `json:"auto_ingest_files,omitempty"      gorm:"column:auto_ingest_files"`
	BlockedSlashCommands *SlashCommandList `json:"blocked_slash_commands,omitempty" gorm:"column:blocked_slash_commands;type:jsonb"`
	BlockedCommandReply  string            `json:"blocked_command_reply,omitempty"  gorm:"column:blocked_command_reply;type:text;not null;default:''"`
	Credentials          Credentials       `json:"-"                 gorm:"type:jsonb;not null;default:'{}'"`
	CreatedAt            time.Time         `json:"created_at"`
	UpdatedAt            time.Time         `json:"updated_at"`
	DeletedAt            gorm.DeletedAt    `json:"deleted_at"  gorm:"index"`
}

func (IMChannel) TableName() string {
	return "im_channels"
}

// IMChannelSummary is the HTTP-safe response shape for IM channels.
// Credentials are never returned by list or mutation endpoints; callers observe
// presence via CredentialsConfigured.
type IMChannelSummary struct {
	ID                    string    `json:"id"`
	TenantID              uint64    `json:"tenant_id"`
	AgentID               string    `json:"agent_id"`
	Platform              string    `json:"platform"`
	Name                  string    `json:"name"`
	Enabled               bool      `json:"enabled"`
	Mode                  string    `json:"mode"`
	OutputMode            string    `json:"output_mode"`
	Locale                string    `json:"locale"`
	KnowledgeBaseID       string    `json:"knowledge_base_id"`
	BotIdentity           string    `json:"bot_identity"`
	SessionMode           string    `json:"session_mode"`
	AllowDM               *bool     `json:"allow_dm,omitempty"`
	DMBlockedMessage      string    `json:"dm_blocked_message,omitempty"`
	AutoIngestFiles       *bool     `json:"auto_ingest_files,omitempty"`
	BlockedSlashCommands  *[]string `json:"blocked_slash_commands,omitempty"`
	BlockedCommandReply   string    `json:"blocked_command_reply,omitempty"`
	CredentialsConfigured bool      `json:"credentials_configured"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// SummarizeIMChannel converts a stored channel into its list response shape.
func SummarizeIMChannel(ch IMChannel) IMChannelSummary {
	var blocked *[]string
	if ch.BlockedSlashCommands != nil {
		cp := append([]string(nil), (*ch.BlockedSlashCommands)...)
		if cp == nil {
			cp = []string{}
		}
		blocked = &cp
	}
	return IMChannelSummary{
		ID:                    ch.ID,
		TenantID:              ch.TenantID,
		AgentID:               ch.AgentID,
		Platform:              ch.Platform,
		Name:                  ch.Name,
		Enabled:               ch.Enabled,
		Mode:                  ch.Mode,
		OutputMode:            ch.OutputMode,
		Locale:                ch.Locale,
		KnowledgeBaseID:       ch.KnowledgeBaseID,
		BotIdentity:           sanitizeBotIdentityForResponse(ch.BotIdentity),
		SessionMode:           ch.SessionMode,
		AllowDM:               ch.AllowDM,
		DMBlockedMessage:      ch.DMBlockedMessage,
		AutoIngestFiles:       ch.AutoIngestFiles,
		BlockedSlashCommands:  blocked,
		BlockedCommandReply:   ch.BlockedCommandReply,
		CredentialsConfigured: imCredentialsConfigured(ch.Credentials),
		CreatedAt:             ch.CreatedAt,
		UpdatedAt:             ch.UpdatedAt,
	}
}

// SummarizeIMChannels converts stored channels into list response shapes.
func SummarizeIMChannels(channels []IMChannel) []IMChannelSummary {
	out := make([]IMChannelSummary, 0, len(channels))
	for _, ch := range channels {
		out = append(out, SummarizeIMChannel(ch))
	}
	return out
}

func imCredentialsConfigured(cred Credentials) bool {
	if IsEmptyOrNullCredentials(cred) {
		return false
	}
	var raw map[string]any
	if err := json.Unmarshal(cred, &raw); err != nil {
		return false
	}
	return hasConfiguredCredentialValue(raw)
}

func hasConfiguredCredentialValue(v any) bool {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val) != ""
	case map[string]any:
		for _, child := range val {
			if hasConfiguredCredentialValue(child) {
				return true
			}
		}
	case []any:
		for _, elem := range val {
			if hasConfiguredCredentialValue(elem) {
				return true
			}
		}
	}
	return false
}

func (ch *IMChannel) BeforeCreate(tx *gorm.DB) error {
	if ch.ID == "" {
		ch.ID = uuid.New().String()
	}
	if ch.Mode == "" {
		if ch.Platform == "mattermost" || ch.Platform == "yunzhijia" {
			ch.Mode = "webhook"
		} else {
			ch.Mode = "websocket"
		}
	}
	if ch.OutputMode == "" {
		ch.OutputMode = "stream"
	}
	if ch.SessionMode == "" {
		ch.SessionMode = string(SessionModeUser)
	}
	if err := ch.validateSessionMode(); err != nil {
		return err
	}
	if err := ch.normalizeAndValidateLocale(); err != nil {
		return err
	}
	ch.BotIdentity = ch.computeBotIdentity()
	return nil
}

// BeforeSave ensures bot_identity is recomputed and session_mode is validated
// on every save (create + update).
func (ch *IMChannel) BeforeSave(tx *gorm.DB) error {
	if ch.SessionMode == "" {
		ch.SessionMode = string(SessionModeUser)
	}
	if err := ch.validateSessionMode(); err != nil {
		return err
	}
	if err := ch.normalizeAndValidateLocale(); err != nil {
		return err
	}
	ch.BotIdentity = ch.computeBotIdentity()
	return nil
}

func (ch *IMChannel) normalizeAndValidateLocale() error {
	locale := strings.TrimSpace(ch.Locale)
	if locale == "" {
		ch.Locale = ""
		return nil
	}
	if normalized := types.NormalizeSupportedLocale(locale); normalized != "" {
		ch.Locale = normalized
		return nil
	}
	return fmt.Errorf("invalid locale: %s", locale)
}

// validateSessionMode checks that SessionMode holds a supported value.
func (ch *IMChannel) validateSessionMode() error {
	switch SessionMode(ch.SessionMode) {
	case SessionModeUser, SessionModeThread, SessionModeGroup:
		return nil
	default:
		return fmt.Errorf("invalid session_mode: %s", ch.SessionMode)
	}
}

// computeBotIdentity derives a unique bot identity string from the channel's
// platform, mode, and credentials. Returns "" if no identity can be extracted.
func (ch *IMChannel) computeBotIdentity() string {
	creds := make(map[string]interface{})
	if err := json.Unmarshal([]byte(ch.Credentials), &creds); err != nil {
		return ""
	}

	str := func(key string) string {
		if v, ok := creds[key]; ok {
			switch val := v.(type) {
			case string:
				return val
			case float64:
				return fmt.Sprintf("%.0f", val)
			}
		}
		return ""
	}

	switch ch.Platform {
	case "wecom":
		switch ch.Mode {
		case "websocket":
			if botID := str("bot_id"); botID != "" {
				return "wecom:ws:" + botID
			}
		case "webhook":
			corpID := str("corp_id")
			agentID := str("corp_agent_id")
			if corpID != "" && agentID != "" {
				return "wecom:wh:" + corpID + ":" + agentID
			}
		}
	// Feishu and Lark app_ids live in separate clouds and never collide, so the
	// platform prefix keeps the same app_id on both from looking like one bot.
	case "feishu", "lark":
		if appID := str("app_id"); appID != "" {
			return ch.Platform + ":" + appID
		}
	case "telegram":
		if botToken := str("bot_token"); botToken != "" {
			// Use only the public numeric bot ID (before the colon) as identity;
			// never store a raw token when the delimiter is absent.
			if idx := strings.Index(botToken, ":"); idx > 0 {
				return "telegram:" + botToken[:idx]
			}
		}
	case "dingtalk":
		if clientID := str("client_id"); clientID != "" {
			return "dingtalk:" + clientID
		}
	case "mattermost":
		if tok := str("outgoing_token"); tok != "" {
			return hashMattermostBotIdentity(tok)
		}
	case "wechat":
		if botID := str("ilink_bot_id"); botID != "" {
			return "wechat:" + botID
		}
	case "qqbot":
		if appID := str("app_id"); appID != "" {
			return "qqbot:" + appID
		}
	case "yunzhijia":
		if sendMsgURL := str("send_msg_url"); sendMsgURL != "" {
			parsed, err := url.Parse(sendMsgURL)
			if err != nil {
				return ""
			}
			if token := strings.TrimSpace(parsed.Query().Get("yzjtoken")); token != "" {
				return fmt.Sprintf("yunzhijia:%x", sha256.Sum256([]byte(token)))
			}
		}
	}
	return ""
}

const (
	mattermostLegacyBotIdentityPrefix = "mattermost:wh:"
	mattermostHashedBotIdentityPrefix = "mattermost:wh:sha256:"
)

func hashMattermostBotIdentity(tok string) string {
	return fmt.Sprintf("%s%x", mattermostHashedBotIdentityPrefix, sha256.Sum256([]byte(tok)))
}

// candidateBotIdentities returns the canonical bot_identity along with any
// legacy pre-hash representation so duplicate detection still matches rows
// created before Mattermost tokens were hashed.
func (ch *IMChannel) candidateBotIdentities() []string {
	primary := ch.computeBotIdentity()
	if primary == "" {
		return nil
	}
	out := []string{primary}
	if ch.Platform == "mattermost" {
		creds := make(map[string]interface{})
		if err := json.Unmarshal(ch.Credentials, &creds); err == nil {
			if tok, ok := creds["outgoing_token"].(string); ok && tok != "" {
				legacy := mattermostLegacyBotIdentityPrefix + tok
				if legacy != primary {
					out = append(out, legacy)
				}
			}
		}
	}
	return out
}

// sanitizeBotIdentityForResponse ensures legacy unhashed Mattermost or
// malformed Telegram bot_identity rows cannot leak raw tokens in HTTP responses.
func sanitizeBotIdentityForResponse(identity string) string {
	if strings.HasPrefix(identity, mattermostHashedBotIdentityPrefix) {
		return identity
	}
	if strings.HasPrefix(identity, mattermostLegacyBotIdentityPrefix) {
		suffix := strings.TrimPrefix(identity, mattermostLegacyBotIdentityPrefix)
		return hashMattermostBotIdentity(suffix)
	}
	const telegramPrefix = "telegram:"
	if strings.HasPrefix(identity, telegramPrefix) {
		suffix := strings.TrimPrefix(identity, telegramPrefix)
		if suffix == "" || isASCIIDigits(suffix) {
			return identity
		}
		return ""
	}
	return identity
}

func isASCIIDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// ChannelSession maps an IM channel (user+chat combination) to a WeKnora session.
// This allows the IM integration to maintain conversation continuity.
type ChannelSession struct {
	ID          string         `json:"id"            gorm:"type:varchar(36);primaryKey;default:uuid_generate_v4()"`
	Platform    string         `json:"platform"      gorm:"type:varchar(20);not null"`
	UserID      string         `json:"user_id"       gorm:"type:varchar(128);not null"`
	ChatID      string         `json:"chat_id"       gorm:"type:varchar(128);not null;default:''"`
	ThreadID    string         `json:"thread_id"     gorm:"type:varchar(128);not null;default:''"`
	SessionID   string         `json:"session_id"    gorm:"type:varchar(36);not null;index"`
	TenantID    uint64         `json:"tenant_id"     gorm:"not null;index"`
	AgentID     string         `json:"agent_id"      gorm:"type:varchar(36);default:''"`
	IMChannelID string         `json:"im_channel_id" gorm:"type:varchar(36);default:''"`
	Status      string         `json:"status"        gorm:"type:varchar(20);not null;default:'active'"`
	Metadata    types.JSON     `json:"metadata"      gorm:"type:jsonb;default:'{}'"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DeletedAt   gorm.DeletedAt `json:"deleted_at"    gorm:"index"`
}

func (ChannelSession) TableName() string {
	return "im_channel_sessions"
}

func (cs *ChannelSession) BeforeCreate(tx *gorm.DB) error {
	if cs.ID == "" {
		cs.ID = uuid.New().String()
	}
	if cs.Status == "" {
		cs.Status = "active"
	}
	return nil
}
