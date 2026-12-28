package opsinspect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Tencent/WeKnora/internal/opsinspect/sshguard"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/utils"
)

const (
	AuditActionOpsSettingsUpdated types.AuditAction = "ops_inspect.settings_updated"
	AuditActionOpsContextReset    types.AuditAction = "ops_inspect.context_reset"
	AuditActionOpsSSHExec         types.AuditAction = "ops_inspect.ssh_exec"
	AuditActionOpsKBConflict      types.AuditAction = "ops_inspect.kb_conflict"
)

// PrepareRequest captures the IM message and routing metadata before invoking WeKnora QA/Agent.
type PrepareRequest struct {
	TenantID        uint64
	ChatID          string
	ChatType        string // "group" | "direct"
	SessionID       string
	UserID          string
	SenderName      string
	ChannelID       string
	AgentID         string
	KnowledgeBaseID string
	OpsMode         string // qa_only | remote_debug | custom
	OpsPolicy       *types.OpsPolicy
	Content         string
	QuoteContent    string
	HistoryMessages []string // Optional recent user messages (oldest first) for backfilling missing SSH/NPC context
}

// PrepareResult tells the IM caller whether the message was fully handled (intercepted/command/prompt)
// or should proceed into WeKnora's QA/Agent pipeline with the attached TurnContext.
type PrepareResult struct {
	Handled         bool
	Reply           string
	RedactedContent string
	TurnCtx         *TurnContext
	FileAttachment  *OpsFileAttachment
}

// KBConflictInput is submitted by the ops_report_kb_conflict tool when live SSH evidence
// contradicts or invalidates retrieved knowledge-base content.
type KBConflictInput struct {
	ConflictSummary    string   `json:"conflict_summary"`
	KBClaim            string   `json:"kb_claim"`
	LiveEvidence       string   `json:"live_evidence"`
	SuggestedFix       string   `json:"suggested_fix"`
	KnowledgeBaseID    string   `json:"knowledge_base_id,omitempty"`
	SourceKnowledgeIDs []string `json:"source_knowledge_ids,omitempty"`
	CommandTrace       string   `json:"command_trace,omitempty"`
}

// Service manages tenant ops settings, shared per-group ONES/NPC incident contexts,
// local <project>/<ticket>/ persistence, read-only SSH execution, and KB conflict reporting.
type Service struct {
	db       *gorm.DB
	fs       *FSStore
	execMu   sync.RWMutex
	executor RemoteCommandExecutor
}

// NewService constructs a Service using OPS_WORKSPACE_ROOT (default ./data/ops-workspaces).
func NewService(db *gorm.DB) (*Service, error) {
	root := strings.TrimSpace(os.Getenv("OPS_WORKSPACE_ROOT"))
	if root == "" {
		root = "./data/ops-workspaces"
	}
	return NewServiceWithRoot(db, root)
}

// NewServiceWithRoot constructs a Service with an explicit workspace root (handy for tests).
func NewServiceWithRoot(db *gorm.DB, workspaceRoot string) (*Service, error) {
	fs, err := NewFSStore(workspaceRoot)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:       db,
		fs:       fs,
		executor: NewLiveSSHExecutor(),
	}, nil
}

// SetExecutor replaces the default RemoteCommandExecutor (defaults to LiveSSHExecutor).
// For concurrent offline evaluation runs, prefer opsinspect.WithRemoteCommandExecutor(ctx, exec).
func (s *Service) SetExecutor(exec RemoteCommandExecutor) {
	if s == nil {
		return
	}
	s.execMu.Lock()
	defer s.execMu.Unlock()
	if exec == nil {
		s.executor = NewLiveSSHExecutor()
		return
	}
	s.executor = exec
}

// Executor returns the currently configured default RemoteCommandExecutor.
func (s *Service) Executor() RemoteCommandExecutor {
	if s == nil {
		return NewLiveSSHExecutor()
	}
	s.execMu.RLock()
	defer s.execMu.RUnlock()
	if s.executor == nil {
		return NewLiveSSHExecutor()
	}
	return s.executor
}

func (s *Service) executorFor(ctx context.Context) RemoteCommandExecutor {
	if exec := RemoteCommandExecutorFromContext(ctx); exec != nil {
		return exec
	}
	return s.Executor()
}

// WorkspaceRoot returns the server-side local persistence root directory.
func (s *Service) WorkspaceRoot() string {
	if s == nil || s.fs == nil {
		return ""
	}
	return s.fs.Root()
}

func encryptSecret(plain string) string {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return ""
	}
	if key := utils.GetAESKey(); key != nil {
		if enc, err := utils.EncryptAESGCM(plain, key); err == nil {
			return enc
		}
	}
	return plain
}

func decryptSecret(stored string) string {
	if strings.TrimSpace(stored) == "" {
		return ""
	}
	if plain, ok := utils.DecryptStoredSecretLenient(stored); ok {
		return plain
	}
	return ""
}

func defaultTenantSettings(tenantID uint64) *OpsTenantSettings {
	return &OpsTenantSettings{
		TenantID:          tenantID,
		DefaultSSHUser:    "root",
		DefaultSSHPort:    22,
		MaxSSHCallsSingle: 16,
		MaxSSHCallsMulti:  24,
		NPCDocURL:         DefaultNPCDocURL,
	}
}

// GetSettings loads tenant-level ops settings with defaults applied.
func (s *Service) GetSettings(ctx context.Context, tenantID uint64) (*OpsTenantSettings, error) {
	cfg := defaultTenantSettings(tenantID)
	if s == nil || s.db == nil || tenantID == 0 {
		return cfg, nil
	}
	var row OpsTenantSettings
	err := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(row.DefaultSSHUser) == "" {
		row.DefaultSSHUser = cfg.DefaultSSHUser
	}
	if row.DefaultSSHPort <= 0 || row.DefaultSSHPort > 65535 {
		row.DefaultSSHPort = cfg.DefaultSSHPort
	}
	if row.MaxSSHCallsSingle <= 0 {
		row.MaxSSHCallsSingle = cfg.MaxSSHCallsSingle
	}
	if row.MaxSSHCallsMulti <= 0 {
		row.MaxSSHCallsMulti = cfg.MaxSSHCallsMulti
	}
	if strings.TrimSpace(row.NPCDocURL) == "" {
		row.NPCDocURL = cfg.NPCDocURL
	}
	return &row, nil
}

// GetSettingsSummary returns the secret-safe settings payload for the Admin Settings UI.
func (s *Service) GetSettingsSummary(ctx context.Context, tenantID uint64) (*OpsSettingsSummary, error) {
	cfg, err := s.GetSettings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	updatedAt := ""
	if !cfg.UpdatedAt.IsZero() {
		updatedAt = cfg.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return &OpsSettingsSummary{
		DefaultSSHUser:           cfg.DefaultSSHUser,
		PasswordConfigured:       strings.TrimSpace(cfg.DefaultSSHPasswordEnc) != "",
		DefaultSSHPort:           cfg.DefaultSSHPort,
		AllowedCIDRs:             cfg.AllowedCIDRs,
		ExtraReadonlyCommands:    cfg.ExtraReadonlyCommands,
		DisabledReadonlyCommands: cfg.DisabledReadonlyCommands,
		BuiltinWhitelist:         sshguard.BuiltinWhitelistMetadata(),
		MaxSSHCallsSingle:        cfg.MaxSSHCallsSingle,
		MaxSSHCallsMulti:         cfg.MaxSSHCallsMulti,
		NPCDocURL:                cfg.NPCDocURL,
		WorkspaceRoot:            s.WorkspaceRoot(),
		UpdatedBy:                cfg.UpdatedBy,
		UpdatedAt:                updatedAt,
	}, nil
}

// TestReadOnlyCommand evaluates a candidate SSH command against draft or saved tenant whitelist rules.
func (s *Service) TestReadOnlyCommand(ctx context.Context, tenantID uint64, req OpsCommandTestRequest) (*OpsCommandTestResult, error) {
	policy := sshguard.CommandPolicy{}
	if req.ExtraReadonlyCommands != nil || req.DisabledReadonlyCommands != nil {
		if req.ExtraReadonlyCommands != nil {
			policy.ExtraRules = *req.ExtraReadonlyCommands
		}
		if req.DisabledReadonlyCommands != nil {
			policy.DisabledCommands = *req.DisabledReadonlyCommands
		}
	} else if s != nil {
		if cfg, err := s.GetSettings(ctx, tenantID); err == nil && cfg != nil {
			policy.ExtraRules = cfg.ExtraReadonlyCommands
			policy.DisabledCommands = cfg.DisabledReadonlyCommands
		}
	}
	if _, err := sshguard.ParseCommandPolicy(policy); err != nil {
		return &OpsCommandTestResult{
			Allowed:     false,
			PolicyError: err.Error(),
			Reason:      err.Error(),
		}, nil
	}
	validated, err := sshguard.ValidateReadOnlyCommandWithPolicy(req.Command, policy)
	if err != nil {
		return &OpsCommandTestResult{
			Allowed: false,
			Reason:  err.Error(),
		}, nil
	}
	return &OpsCommandTestResult{
		Allowed:           true,
		NormalizedCommand: validated,
	}, nil
}

// SaveSettings validates and persists tenant-level ops settings (encrypting SSH password).
func (s *Service) SaveSettings(ctx context.Context, tenantID uint64, actorUserID string, req OpsSettingsUpdateRequest) (*OpsSettingsSummary, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("ops inspect service not initialized")
	}
	if req.DefaultSSHPort == 0 {
		req.DefaultSSHPort = 22
	}
	if req.DefaultSSHPort < 1 || req.DefaultSSHPort > 65535 {
		return nil, errors.New("默认 SSH 端口必须在 1-65535 之间")
	}
	if req.MaxSSHCallsSingle <= 0 {
		req.MaxSSHCallsSingle = 16
	}
	if req.MaxSSHCallsSingle > 100 {
		return nil, errors.New("单机最大 SSH 步数不能超过 100")
	}
	if req.MaxSSHCallsMulti <= 0 {
		req.MaxSSHCallsMulti = 24
	}
	if req.MaxSSHCallsMulti > 100 {
		return nil, errors.New("多机/集群最大 SSH 步数不能超过 100")
	}
	user := strings.TrimSpace(req.DefaultSSHUser)
	if user == "" {
		user = "root"
	}

	existing, err := s.GetSettings(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	passwordEnc := existing.DefaultSSHPasswordEnc
	passwordChanged := false
	if req.ClearSSHPassword {
		passwordEnc = ""
		passwordChanged = true
	} else if strings.TrimSpace(req.DefaultSSHPassword) != "" {
		passwordEnc = encryptSecret(req.DefaultSSHPassword)
		passwordChanged = true
	}

	extraCmds := strings.TrimSpace(req.ExtraReadonlyCommands)
	disabledCmds := strings.TrimSpace(req.DisabledReadonlyCommands)
	if _, err := sshguard.ParseCommandPolicy(sshguard.CommandPolicy{
		ExtraRules:       extraCmds,
		DisabledCommands: disabledCmds,
	}); err != nil {
		return nil, err
	}

	now := time.Now()
	row := OpsTenantSettings{
		TenantID:                 tenantID,
		DefaultSSHUser:           user,
		DefaultSSHPasswordEnc:    passwordEnc,
		DefaultSSHPort:           req.DefaultSSHPort,
		AllowedCIDRs:             strings.TrimSpace(req.AllowedCIDRs),
		ExtraReadonlyCommands:    extraCmds,
		DisabledReadonlyCommands: disabledCmds,
		MaxSSHCallsSingle:        req.MaxSSHCallsSingle,
		MaxSSHCallsMulti:         req.MaxSSHCallsMulti,
		NPCDocURL:                strings.TrimSpace(req.NPCDocURL),
		UpdatedBy:                actorUserID,
		CreatedAt:                now,
		UpdatedAt:                now,
	}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"default_ssh_user",
			"default_ssh_password_enc",
			"default_ssh_port",
			"allowed_cidrs",
			"extra_readonly_commands",
			"disabled_readonly_commands",
			"max_ssh_calls_single",
			"max_ssh_calls_multi",
			"npc_doc_url",
			"updated_by",
			"updated_at",
		}),
	}).Create(&row).Error; err != nil {
		return nil, err
	}

	s.writeAuditLog(ctx, tenantID, actorUserID, AuditActionOpsSettingsUpdated, "ops_settings", fmt.Sprintf("%d", tenantID), types.AuditOutcomeSuccess, map[string]any{
		"default_ssh_user":           row.DefaultSSHUser,
		"default_ssh_port":           row.DefaultSSHPort,
		"password_changed":           passwordChanged,
		"password_configured":        row.DefaultSSHPasswordEnc != "",
		"allowed_cidrs_set":          row.AllowedCIDRs != "",
		"extra_readonly_commands":    row.ExtraReadonlyCommands,
		"disabled_readonly_commands": row.DisabledReadonlyCommands,
		"max_ssh_calls_single":       row.MaxSSHCallsSingle,
		"max_ssh_calls_multi":        row.MaxSSHCallsMulti,
	})

	return s.GetSettingsSummary(ctx, tenantID)
}

// GetContext retrieves the shared ONES/NPC incident context for a WeCom group.
func (s *Service) GetContext(ctx context.Context, tenantID uint64, chatID string) (*OpsIncidentContext, error) {
	if s == nil || s.db == nil || tenantID == 0 || strings.TrimSpace(chatID) == "" {
		return nil, nil
	}
	var row OpsIncidentContext
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND chat_id = ?", tenantID, strings.TrimSpace(chatID)).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row.DecodeFields()
	return &row, nil
}

// ListContexts returns recent bound group incident contexts for a tenant.
func (s *Service) ListContexts(ctx context.Context, tenantID uint64, limit int) ([]OpsIncidentContext, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows []OpsIncidentContext
	if err := s.db.WithContext(ctx).
		Where("tenant_id = ?", tenantID).
		Order("updated_at DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].DecodeFields()
	}
	return rows, nil
}

// ResetContext unbinds the current ONES/NPC context for (tenant_id, chat_id).
// The existing local directory under <root>/<project>/<ticket>/ is NEVER deleted.
func (s *Service) ResetContext(ctx context.Context, tenantID uint64, chatID, actorUserID string) (*OpsIncidentContext, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("ops inspect service not initialized")
	}
	prev, err := s.GetContext(ctx, tenantID, chatID)
	if err != nil {
		return nil, err
	}
	if prev == nil {
		return nil, nil
	}
	if err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND chat_id = ?", tenantID, strings.TrimSpace(chatID)).
		Delete(&OpsIncidentContext{}).Error; err != nil {
		return nil, err
	}
	s.writeAuditLog(ctx, tenantID, actorUserID, AuditActionOpsContextReset, "ops_context", chatID, types.AuditOutcomeSuccess, map[string]any{
		"chat_id":            chatID,
		"previous_project":   prev.ProjectName,
		"previous_ticket_no": prev.TicketNo,
		"workspace_rel_path": prev.WorkspaceRelPath,
	})
	return prev, nil
}

func (s *Service) upsertContext(ctx context.Context, inc *OpsIncidentContext) error {
	inc.EncodeFields()
	now := time.Now()
	if inc.ID == "" {
		inc.ID = uuid.NewString()
	}
	if inc.CreatedAt.IsZero() {
		inc.CreatedAt = now
	}
	inc.UpdatedAt = now
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "tenant_id"}, {Name: "chat_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"chat_type",
			"project_name",
			"ticket_no",
			"ones_info",
			"endpoint",
			"access_via_npc",
			"ssh_user",
			"ssh_password_enc",
			"deploy_mode",
			"modules",
			"device_or_point",
			"problem",
			"requirement",
			"extra_notes",
			"last_commands",
			"round_count",
			"workspace_rel_path",
			"status",
			"updated_at",
		}),
	}).Create(inc).Error
}

// PrepareIMTurn enforces per-agent OpsPolicy gates (DM interception, ops commands,
// ticket switching, shared per-group ONES/NPC parsing & guidance, and local directory persistence).
func (s *Service) PrepareIMTurn(ctx context.Context, req PrepareRequest) (*PrepareResult, error) {
	policy := ResolvePolicy(req.OpsMode, req.OpsPolicy)
	if !policy.Enabled {
		return &PrepareResult{Handled: false, RedactedContent: req.Content}, nil
	}
	mode := policy.EffectiveBotRole()

	// 1. Intercept WeCom DM when enabled by policy.
	isGroup := strings.EqualFold(strings.TrimSpace(req.ChatType), "group") && strings.TrimSpace(req.ChatID) != ""
	if policy.BlockIMDM && !isGroup {
		defaultDMReply := "⚠️ 当前知识库问答机器人仅支持在**企业微信群聊**中使用，已拦截私聊请求。\n\n请前往对应的企业微信群 `@机器人` 提问。"
		if policy.EnableReadonlySSH || policy.RequireNPCEndpoint {
			defaultDMReply = "⚠️ NPC 远程排查机器人仅支持在**企业微信项目群/工单群**中使用，已拦截私聊请求。\n\n请前往对应的项目排查群 `@机器人` 并携带 ONES 工单信息与 NPC 入口地址，以建立群共享会话与 `<项目>/<群会话>` 本地持久化目录。"
		}
		dmReply := nonEmpty(policy.DMBlockedMessage, defaultDMReply)
		return &PrepareResult{
			Handled: true,
			Reply:   dmReply,
		}, nil
	}

	// Independent lightweight QA bots (no ONES/NPC/workspace/SSH constraints enabled)
	// bypass ops_incident_contexts completely so they stay decoupled from remote_debug bots.
	if !policy.NeedsOpsContext() {
		return &PrepareResult{
			Handled:         false,
			RedactedContent: req.Content,
		}, nil
	}

	chatKey := nonEmpty(req.ChatID, "dm:"+nonEmpty(req.UserID, "anonymous"))

	settings, err := s.GetSettings(ctx, req.TenantID)
	if err != nil {
		return nil, err
	}

	effectiveContent := req.Content
	justReset := false
	var resetNotice string

	// 2. Check explicit ops commands before normal QA/Agent execution.
	if cmd, ok := ParseOpsCommand(req.Content); ok {
		switch cmd.Name {
		case "status":
			inc, err := s.GetContext(ctx, req.TenantID, chatKey)
			if err != nil {
				return nil, err
			}
			return &PrepareResult{Handled: true, Reply: formatStatusReply(inc, mode)}, nil

		case "detail":
			inc, err := s.GetContext(ctx, req.TenantID, chatKey)
			if err != nil {
				return nil, err
			}
			if inc == nil || !inc.HasDirectoryKeys() {
				return &PrepareResult{Handled: true, Reply: "当前群尚未绑定 ONES 工单或暂无排查报告。"}, nil
			}
			pKey, sKey := inc.WorkspaceDirKeys()
			report, err := s.fs.ReadLatestReport(pKey, sKey)
			if err != nil || strings.TrimSpace(report) == "" {
				return &PrepareResult{Handled: true, Reply: fmt.Sprintf("工单 `%s / %s` 暂无已落盘的完整排查报告。", inc.ProjectName, inc.SessionDisplayName())}, nil
			}
			return &PrepareResult{Handled: true, Reply: report}, nil

		case "download_doc":
			inc, err := s.GetContext(ctx, req.TenantID, chatKey)
			if err != nil {
				return nil, err
			}
			if inc == nil || !inc.HasDirectoryKeys() {
				return &PrepareResult{Handled: true, Reply: "当前群尚未绑定 ONES 工单或暂无可导出的排查报告。"}, nil
			}
			pKey, sKey := inc.WorkspaceDirKeys()
			report, err := s.fs.ReadLatestReport(pKey, sKey)
			if err != nil || strings.TrimSpace(report) == "" {
				return &PrepareResult{Handled: true, Reply: fmt.Sprintf("工单 `%s / %s` 暂无已落盘的完整排查报告，请先发起一次排查。", inc.ProjectName, inc.SessionDisplayName())}, nil
			}
			format := strings.ToLower(strings.TrimSpace(cmd.Arg))
			if format != "md" {
				format = "docx"
			}
			baseName := fmt.Sprintf("%s_%s_report", nonEmpty(SafeSlug(pKey), "ops"), nonEmpty(SafeSlug(sKey), "latest"))
			var data []byte
			fileName := baseName + ".md"
			if format == "docx" {
				fileName = baseName + ".docx"
				data, err = ExportMarkdownToDocx(report)
				if err != nil {
					return &PrepareResult{Handled: true, Reply: fmt.Sprintf("导出 Word 文档失败：%v\n可改发 **`下载文档 md`** 获取 Markdown 原文。", err)}, nil
				}
			} else {
				data = []byte(report)
			}
			return &PrepareResult{
				Handled: true,
				Reply:   fmt.Sprintf("✅ 离线完整报告 **`%s`** 已发送到当前对话，请直接点击预览或下载。", fileName),
				FileAttachment: &OpsFileAttachment{
					FileName: fileName,
					Data:     data,
				},
			}, nil

		case "review":
			inc, err := s.GetContext(ctx, req.TenantID, chatKey)
			if err != nil {
				return nil, err
			}
			if inc == nil || !inc.HasDirectoryKeys() {
				return &PrepareResult{Handled: true, Reply: "当前群尚未绑定 ONES 工单，无法读写复盘记录。请先提供 ONES 项目与单号。"}, nil
			}
			pKey, sKey := inc.WorkspaceDirKeys()
			if cmd.Arg == "" {
				rev, err := s.fs.ReadReview(pKey, sKey)
				if err != nil || strings.TrimSpace(rev) == "" {
					return &PrepareResult{Handled: true, Reply: fmt.Sprintf("工单 `%s / %s` 暂无复盘记录。\n发送 `@机器人 /review <复盘结论>` 即可追加记录。", inc.ProjectName, inc.SessionDisplayName())}, nil
				}
				return &PrepareResult{Handled: true, Reply: rev}, nil
			}
			if _, err := s.fs.AppendReview(pKey, sKey, nonEmpty(req.SenderName, req.UserID), cmd.Arg); err != nil {
				return nil, err
			}
			_ = s.fs.AppendMessage(pKey, sKey, MessageRecord{
				Role:    "user",
				BotRole: mode,
				Sender:  nonEmpty(req.SenderName, req.UserID),
				Kind:    "control",
				Content: "/review " + cmd.Arg,
			})
			return &PrepareResult{
				Handled: true,
				Reply:   fmt.Sprintf("已追加复盘记录到工单目录 `%s/review.md`。", nonEmpty(inc.WorkspaceRelPath, inc.ProjectName+"/"+sKey)),
			}, nil

		case "reset":
			prev, err := s.ResetContext(ctx, req.TenantID, chatKey, req.UserID)
			if err != nil {
				return nil, err
			}
			justReset = true
			if prev != nil && prev.TicketNo != "" {
				resetNotice = fmt.Sprintf("已解绑原工单 `%s / %s`（历史目录 `%s` 已完整保留）。", prev.ProjectName, prev.TicketNo, prev.WorkspaceRelPath)
			} else {
				resetNotice = "已重置当前群工单绑定。"
			}
			// If user didn't attach new ONES text or a quote alongside reset, reply immediately.
			if strings.TrimSpace(cmd.Arg) == "" && strings.TrimSpace(req.QuoteContent) == "" {
				return &PrepareResult{
					Handled: true,
					Reply:   resetNotice + "\n请发送新的 ONES 工单信息（或引用新的 ONES 通知并 `@机器人`）以绑定新工单。",
				}, nil
			}
			effectiveContent = cmd.Arg
		}
	}

	// 3. Parse incoming message + optional quoted message.
	parsed := ParseMessageWithQuote(effectiveContent, req.QuoteContent)

	var inc *OpsIncidentContext
	if !justReset {
		inc, err = s.GetContext(ctx, req.TenantID, chatKey)
		if err != nil {
			return nil, err
		}
	}

	// 4. Handle ticket switch policy (manual_reset vs auto) only when this bot tracks/requires tickets.
	if (policy.RequireONESTicket || policy.PersistWorkspace) && inc != nil && strings.TrimSpace(inc.TicketNo) != "" &&
		strings.TrimSpace(parsed.ONES.TicketNo) != "" &&
		!strings.EqualFold(strings.TrimSpace(inc.TicketNo), strings.TrimSpace(parsed.ONES.TicketNo)) {
		if policy.TicketSwitchMode == TicketSwitchAuto {
			prev, _ := s.ResetContext(ctx, req.TenantID, chatKey, req.UserID)
			inc = nil
			if prev != nil && prev.TicketNo != "" {
				resetNotice = fmt.Sprintf("已自动切换工单（原工单 `%s / %s` 历史目录已完整保留）。", prev.ProjectName, prev.TicketNo)
			}
		} else {
			return &PrepareResult{
				Handled: true,
				Reply:   BuildTicketSwitchBlockedReplyForPolicy(policy, inc.ProjectName, inc.TicketNo, parsed.ONES.Project, parsed.ONES.TicketNo),
			}, nil
		}
	}

	// 5. Merge parsed fields into the shared per-group context.
	if inc == nil {
		chatType := "group"
		if !isGroup {
			chatType = nonEmpty(req.ChatType, "direct")
		}
		inc = &OpsIncidentContext{
			ID:         uuid.NewString(),
			TenantID:   req.TenantID,
			ChatID:     chatKey,
			ChatType:   chatType,
			DeployMode: "single",
			Status:     "active",
		}
	}
	backfillIncidentFromHistory(inc, req.HistoryMessages)
	mergeParsedIntoIncident(inc, parsed)

	// Create local <project>/<session>/ workspace as soon as both directory keys are known.
	if policy.PersistWorkspace && inc.HasDirectoryKeys() {
		if _, relPath, dirErr := s.fs.EnsureTicketDir(inc); dirErr == nil {
			inc.WorkspaceRelPath = relPath
		}
	}

	// Persist partial or complete context so both QA and Remote Debug bots share it immediately.
	if inc.ONES.HasContext() || inc.Endpoint != "" || inc.Problem != "" || inc.SSHUser != "" || inc.SSHPasswordEnc != "" {
		if err := s.upsertContext(ctx, inc); err != nil {
			return nil, err
		}
	}

	// 6. Check required fields according to this agent's ResolvedPolicy.
	if missing := policy.MissingFields(inc); len(missing) > 0 {
		redacted := RedactInlineCredentials(effectiveContent)
		if policy.PersistWorkspace && inc.HasDirectoryKeys() && strings.TrimSpace(redacted) != "" {
			pKey, sKey := inc.WorkspaceDirKeys()
			_ = s.fs.AppendMessage(pKey, sKey, MessageRecord{
				Role:    "user",
				BotRole: mode,
				Sender:  nonEmpty(req.SenderName, req.UserID),
				Kind:    "chat",
				Content: redacted,
			})
		}
		reply := BuildMissingPromptForPolicy(policy, inc, settings.NPCDocURL)
		if resetNotice != "" {
			reply = resetNotice + "\n\n" + reply
		}
		return &PrepareResult{Handled: true, Reply: reply}, nil
	}

	// 7. All required fields present -> persist message & build TurnContext.
	if policy.PersistWorkspace && inc.HasDirectoryKeys() {
		if _, relPath, err := s.fs.EnsureTicketDir(inc); err == nil && relPath != "" && inc.WorkspaceRelPath != relPath {
			inc.WorkspaceRelPath = relPath
			_ = s.upsertContext(ctx, inc)
		}
	}

	redacted := strings.TrimSpace(RedactInlineCredentials(StripAtMentions(effectiveContent)))
	if redacted == "" {
		if policy.EnableReadonlySSH {
			redacted = "请结合知识库和当前 ONES 工单上下文，通过只读 SSH 对现场环境开展排查定位。"
		} else {
			redacted = "请结合知识库和当前 ONES 工单信息解答相关问题。"
		}
	}

	if policy.PersistWorkspace && inc.HasDirectoryKeys() {
		pKey, sKey := inc.WorkspaceDirKeys()
		_ = s.fs.AppendMessage(pKey, sKey, MessageRecord{
			Role:    "user",
			BotRole: mode,
			Sender:  nonEmpty(req.SenderName, req.UserID),
			Kind:    "chat",
			Content: redacted,
		})
		if strings.TrimSpace(req.SessionID) != "" {
			_ = s.fs.LinkSessionToTicket(pKey, sKey, TicketSessionLink{
				SessionID: req.SessionID,
				UserID:    req.UserID,
				AgentID:   req.AgentID,
				BotRole:   mode,
				Source:    "wecom",
				UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			})
		}
	}

	traceID := fmt.Sprintf("%s_%s", time.Now().Format("20060102_150405"), uuid.NewString()[:8])
	policyCopy := policy
	tc := &TurnContext{
		TenantID:        req.TenantID,
		ChatID:          chatKey,
		SessionID:       req.SessionID,
		UserID:          req.UserID,
		ChannelID:       req.ChannelID,
		AgentID:         req.AgentID,
		OpsMode:         mode,
		Policy:          &policyCopy,
		TraceID:         traceID,
		KnowledgeBaseID: req.KnowledgeBaseID,
		Context:         inc,
		StartedAt:       time.Now(),
	}
	return &PrepareResult{
		Handled:         false,
		RedactedContent: redacted,
		TurnCtx:         tc,
	}, nil
}

// RecordAssistantTurn persists the bot's reply to local messages.jsonl and, for remote_debug,
// saves the round report + audit trail and updates round_count / last_commands.
func (s *Service) RecordAssistantTurn(ctx context.Context, tc *TurnContext, assistantReply string) error {
	if s == nil || tc == nil || tc.Context == nil || !tc.Context.HasDirectoryKeys() {
		return nil
	}
	if tc.Policy != nil && !tc.Policy.PersistWorkspace {
		return nil
	}
	reply := strings.TrimSpace(RedactInlineCredentials(assistantReply))
	if reply == "" {
		return nil
	}

	isRemote := tc.OpsMode == OpsModeRemoteDebug || (tc.Policy != nil && tc.Policy.EnableReadonlySSH)
	kind := "chat"
	if isRemote {
		kind = "report"
	}
	pKey, sKey := tc.Context.WorkspaceDirKeys()
	_ = s.fs.AppendMessage(pKey, sKey, MessageRecord{
		Role:    "assistant",
		BotRole: tc.OpsMode,
		Kind:    kind,
		Content: reply,
	})

	if !isRemote {
		return nil
	}

	// Reload latest context only when the group is still actively bound to this exact ticket.
	// When continuing a historical ticket from Web UI after the group switched tickets,
	// we persist to the ticket's own local directory without overwriting the group's new DB binding.
	inc := tc.Context
	sameActiveBinding := false
	if tc.ChatID != "" {
		if active, err := s.GetContext(ctx, tc.TenantID, tc.ChatID); err == nil && active != nil &&
			strings.EqualFold(active.TicketNo, tc.Context.TicketNo) {
			inc = active
			sameActiveBinding = true
		}
	}
	inc.RoundCount++

	incPKey, incSKey := inc.WorkspaceDirKeys()
	audits := s.fs.ReadAuditRecords(incPKey, incSKey, tc.TraceID)
	for _, a := range audits {
		if a.Status != "BLOCKED" && a.Status != "PREFLIGHT" && a.Command != "" {
			inc.LastCommands = append(inc.LastCommands, a.Command)
		}
	}
	if len(inc.LastCommands) > 50 {
		inc.LastCommands = inc.LastCommands[len(inc.LastCommands)-50:]
	}

	fullReport := reply
	if len(audits) > 0 {
		var b strings.Builder
		b.WriteString(reply)
		b.WriteString("\n\n---\n## 附录：本轮只读 SSH 审计摘要\n")
		for _, a := range audits {
			fmt.Fprintf(&b, "- `[%s]` `%s` (`%s`, exit=%d, %dms): `%s`\n", a.Status, a.Node, a.Route, a.ExitCode, a.DurationMs, a.Command)
		}
		fullReport = b.String()
	}

	_, _ = s.fs.SaveReport(incPKey, incSKey, inc.RoundCount, tc.TraceID, fullReport)
	cfgSHA := tc.ConfigSHA256
	promptSHA := tc.PromptSHA256
	cfgRefs := tc.ConfigRefs
	if cfgSHA == "" {
		if snap := types.EffectiveConfigSnapshotFromContext(ctx); snap != nil {
			cfgSHA = snap.ConfigSHA256
			promptSHA = snap.PromptSHA256
			refsCopy := snap.Refs
			cfgRefs = &refsCopy
		}
	}
	_, _, _ = s.fs.EnsureTicketDirWithSnapshot(inc, cfgSHA, promptSHA, cfgRefs)
	if sameActiveBinding {
		return s.upsertContext(ctx, inc)
	}
	return nil
}

// BuildSystemPrompt builds the fallback role-specific system prompt extension when an agent
// has not configured a custom editable SystemPrompt. Never includes SSH passwords.
func BuildSystemPrompt(tc *TurnContext) string {
	if tc == nil || tc.Context == nil {
		return ""
	}
	inc := tc.Context
	var b strings.Builder

	isRemote := tc.OpsMode == OpsModeRemoteDebug || (tc.Policy != nil && tc.Policy.EnableReadonlySSH)
	if !isRemote && (tc.OpsMode == OpsModeQAOnly || tc.OpsMode == OpsModeCustom) {
		b.WriteString("\n\n## 群工单知识库问答上下文\n")
		b.WriteString("你是面向现场项目的知识库问答助手。请优先结合已检索到的知识库文档，围绕当前 ONES 工单上下文用自然、清晰、有帮助的方式回答用户问题；即使文档只覆盖部分细节，也请尽量结合文档给出有用线索与排查思路，不要机械拒答。\n")
		b.WriteString("注意：你没有远程 SSH 权限；若需要登录现场检查实时日志或进程，可提示用户在群里 `@远程排查机器人`（两类机器人自动共享本群 ONES 上下文）。\n")
		writeContextBullets(&b, inc, false)
		return b.String()
	}

	if isRemote {
		b.WriteString("\n\n## 运维现场只读排查专家规范（Remote Debug）\n")
		b.WriteString("你是现场运维只读问题定位专家，同时具备 **WeKnora 知识库检索工具** 与 **受控只读 SSH 排查工具**。\n\n")
		b.WriteString("### 1. 绝对安全红线（不可违反）\n")
		b.WriteString("- 严禁修改、删除、新建、覆盖、移动或修改权限目标环境内的任何文件。\n")
		b.WriteString("- 严禁重启或停止任何模块/服务，严禁 kill 进程，严禁切换主备，严禁修改任何配置或数据库。\n")
		b.WriteString("- 访问目标环境时，仅允许通过 `ops_preflight_triage`（首轮体检）和 `ops_readonly_ssh`（单条只读命令）执行，严禁安装或改动 NPC 隧道。\n")
		b.WriteString("- 双机环境需分别检查 `master` / `slave` 节点；单机环境使用 `direct` 节点。\n\n")
		b.WriteString("### 2. 知识库协同与冲突反馈机制\n")
		b.WriteString("- 排查前与分析过程中，请主动调用知识库检索工具（如 `knowledge_search` / `grep_chunks` / `list_knowledge_chunks`）检索相关故障案例、模块说明、配置路径与处理方案。\n")
		b.WriteString("- **冲突检测与入库闭环**：如果现场只读排查获得的真实证据（如真实日志路径、配置项名称、服务/容器名、错误原因或处置步骤）与知识库文档描述存在明显矛盾、版本过时或错误，**必须调用 `ops_report_kb_conflict` 工具**提交冲突记录到知识库反馈工作台，并在报告末尾提示管理员在「回答反馈 / 知识演进」中审核更新知识库。\n")
		b.WriteString("- 不要宣称已直接修改知识库，知识库优化由管理员在后台审核入库。\n\n")
		b.WriteString("### 3. 排查收敛与输出规范（两段式 Markdown）\n")
		b.WriteString("- 首轮排查可先调用 `ops_preflight_triage` 获取磁盘/内存/日志/进程基线，再按需调用 `ops_readonly_ssh` 精准核查。拿到闭环铁证后立即收敛输出，避免无意义发散。\n")
		b.WriteString("- **第一部分 `## 结论与根因摘要`**（简洁明了，便于企微群直接阅读）：包含归档标题、结论、2~4 条核心根因、处理建议（仅建议，不执行变更）。\n")
		b.WriteString("- **第二部分 `## 详细排查过程与证据`**（用于落盘复盘）：包含基本信息、因果链、关键时间线、原始日志/命令证据、以及知识库比对情况（如有冲突须标明已提交反馈）。\n\n")
		b.WriteString("### 4. 当前绑定的群工单与现场上下文\n")
		writeContextBullets(&b, inc, true)
		if len(inc.LastCommands) > 0 {
			b.WriteString("- **前序已执行的只读命令（避免重复查询）**：\n")
			start := 0
			if len(inc.LastCommands) > 15 {
				start = len(inc.LastCommands) - 15
			}
			for _, c := range inc.LastCommands[start:] {
				fmt.Fprintf(&b, "  - `%s`\n", c)
			}
		}
		return b.String()
	}

	return ""
}

func writeContextBullets(b *strings.Builder, inc *OpsIncidentContext, includeNPC bool) {
	if inc.ProjectName != "" {
		fmt.Fprintf(b, "- **所属项目**：`%s`\n", inc.ProjectName)
	}
	if inc.TicketNo != "" {
		fmt.Fprintf(b, "- **ONES 单号**：`%s`\n", inc.TicketNo)
	}
	if inc.ONES.GroupName != "" {
		fmt.Fprintf(b, "- **企微群会话**：%s\n", inc.ONES.GroupName)
	}
	if inc.ONES.Title != "" && inc.ONES.Title != inc.ONES.GroupName {
		fmt.Fprintf(b, "- **工单标题**：%s\n", inc.ONES.Title)
	}
	if inc.ONES.Status != "" {
		fmt.Fprintf(b, "- **工单状态**：%s\n", inc.ONES.Status)
	}
	if inc.ONES.URL != "" {
		fmt.Fprintf(b, "- **工单链接**：%s\n", inc.ONES.URL)
	}
	if includeNPC {
		credNote := "上下文未识别到独立 SSH 密码，当前回退使用系统默认 SSH 凭据；若鉴权失败请提示用户核对或补充「账号/密码」"
		if strings.TrimSpace(inc.SSHPasswordEnc) != "" {
			userLabel := nonEmpty(inc.SSHUser, "默认账号")
			credNote = fmt.Sprintf("已加载上下文自定义 SSH 凭据（账号：`%s`，密码已加密托管，无需在对话中询问或输出密码）", userLabel)
		} else if strings.TrimSpace(inc.SSHUser) != "" {
			credNote = fmt.Sprintf("已加载上下文 SSH 账号 `%s`（密码回退使用系统默认凭据）", inc.SSHUser)
		}
		fmt.Fprintf(b, "- **NPC 入口地址**：`%s`（%s）\n", inc.Endpoint, credNote)
		fmt.Fprintf(b, "- **部署模式**：`%s`\n", nonEmpty(inc.DeployMode, "single"))
	}
	if len(inc.Modules) > 0 {
		fmt.Fprintf(b, "- **涉及模块**：%s\n", strings.Join(inc.Modules, ", "))
	}
	if inc.DeviceOrPoint != "" {
		fmt.Fprintf(b, "- **涉及设备/测点**：%s\n", inc.DeviceOrPoint)
	}
	if inc.Problem != "" {
		fmt.Fprintf(b, "- **问题描述**：%s\n", inc.Problem)
	}
	if inc.WorkspaceRelPath != "" {
		fmt.Fprintf(b, "- **本地工单目录**：`%s`\n", inc.WorkspaceRelPath)
	}
}

func (s *Service) resolveSSHParams(ctx context.Context, tc *TurnContext) (endpoint, user, pass, credSource string, defaultPort, maxCalls int, allowedCIDRs, deployMode string, modules []string, err error) {
	return s.resolveSSHParamsWithOpts(ctx, tc, true)
}

func (s *Service) resolveSSHParamsWithOpts(ctx context.Context, tc *TurnContext, requireCreds bool) (endpoint, user, pass, credSource string, defaultPort, maxCalls int, allowedCIDRs, deployMode string, modules []string, err error) {
	if tc == nil || tc.Context == nil {
		return "", "", "", "", 0, 0, "", "", nil, errors.New("当前会话未绑定群工单/NPC 上下文，无法执行远程只读排查")
	}
	if tc.OpsMode != OpsModeRemoteDebug && (tc.Policy == nil || !tc.Policy.EnableReadonlySSH) {
		return "", "", "", "", 0, 0, "", "", nil, errors.New("当前机器人未开启远程只读排查模式")
	}
	inc := tc.Context
	if strings.TrimSpace(inc.Endpoint) == "" {
		return "", "", "", "", 0, 0, "", "", nil, errors.New("当前工单上下文缺少 NPC 入口地址，请先在群内提供 NPC 地址")
	}
	settings, err := s.GetSettings(ctx, tc.TenantID)
	if err != nil {
		return "", "", "", "", 0, 0, "", "", nil, err
	}
	user = strings.TrimSpace(inc.SSHUser)
	if user == "" {
		user = settings.DefaultSSHUser
	}
	if strings.TrimSpace(inc.SSHPasswordEnc) != "" {
		pass = decryptSecret(inc.SSHPasswordEnc)
		if pass == "" && requireCreds {
			return "", "", "", "", 0, 0, "", "", nil, errors.New("上下文中的自定义 SSH 密码解密失败（可能 SYSTEM_AES_KEY 已变更），请重新在对话中发送 SSH 账号与密码")
		}
		credSource = "context"
	} else {
		pass = decryptSecret(settings.DefaultSSHPasswordEnc)
		credSource = "default"
	}
	if pass == "" && requireCreds {
		return "", "", "", "", 0, 0, "", "", nil, errors.New("未配置 SSH 密码：请管理员在「系统设置 → 运维排查设置」配置默认 SSH 密码，或在群消息中临时提供 SSH 凭据")
	}
	deployMode = nonEmpty(inc.DeployMode, "single")
	maxCalls = settings.MaxSSHCallsSingle
	if deployMode == "dual" || deployMode == "multi" || deployMode == "cluster" {
		maxCalls = settings.MaxSSHCallsMulti
	}
	return inc.Endpoint, user, pass, credSource, settings.DefaultSSHPort, maxCalls, settings.AllowedCIDRs, deployMode, inc.Modules, nil
}

func (s *Service) loadCommandPolicy(ctx context.Context, tenantID uint64) sshguard.CommandPolicy {
	if s == nil {
		return sshguard.CommandPolicy{}
	}
	cfg, err := s.GetSettings(ctx, tenantID)
	if err != nil || cfg == nil {
		return sshguard.CommandPolicy{}
	}
	return sshguard.CommandPolicy{
		ExtraRules:       cfg.ExtraReadonlyCommands,
		DisabledCommands: cfg.DisabledReadonlyCommands,
	}
}

func (s *Service) buildTargetSpec(ctx context.Context, tc *TurnContext, exec RemoteCommandExecutor) (TargetSpec, error) {
	requireCreds := executorRequiresCredentials(exec)
	endpoint, user, pass, credSource, port, maxCalls, allowed, deployMode, modules, err := s.resolveSSHParamsWithOpts(ctx, tc, requireCreds)
	if err != nil {
		return TargetSpec{}, err
	}
	onAudit := s.makeAuditCallback(ctx, tc)
	countUsed := func() int {
		if s != nil && s.fs != nil && tc != nil && tc.Context != nil && tc.Context.HasDirectoryKeys() {
			pKey, sKey := tc.Context.WorkspaceDirKeys()
			return s.fs.ReadAuditCount(pKey, sKey, tc.TraceID)
		}
		return 0
	}
	var deviceOrPoint string
	var extraNotes []string
	if tc != nil && tc.Context != nil {
		deviceOrPoint = tc.Context.DeviceOrPoint
		extraNotes = append([]string(nil), tc.Context.ExtraNotes...)
	}
	return TargetSpec{
		Endpoint:         endpoint,
		Username:         user,
		Password:         pass,
		CredentialSource: credSource,
		DefaultPort:      port,
		DeployMode:       deployMode,
		Modules:          modules,
		DeviceOrPoint:    deviceOrPoint,
		ExtraNotes:       extraNotes,
		AllowedTargets:   allowed,
		CommandPolicy:    s.loadCommandPolicy(ctx, tc.TenantID),
		MaxCalls:         maxCalls,
		OnAudit:          onAudit,
		CountUsedCalls:   countUsed,
	}, nil
}

// ExecutePreflight runs concurrent read-only preflight checks against the bound NPC endpoint.
// Security invariant: sshguard target validation runs BEFORE delegating to RemoteCommandExecutor.
func (s *Service) ExecutePreflight(ctx context.Context, tc *TurnContext) (string, int, int, error) {
	exec := s.executorFor(ctx)
	target, err := s.buildTargetSpec(ctx, tc, exec)
	if err != nil {
		return "", 0, 0, err
	}
	host, _ := sshguard.ParseHostPort(target.Endpoint, target.DefaultPort)
	if err := sshguard.ValidateAllowedTarget(host, target.AllowedTargets); err != nil {
		emitBlockedAudit(target.OnAudit, target, "direct", "direct", "preflight", err.Error(), time.Now())
		return "", 0, 0, err
	}
	snap, err := exec.RunPreflight(ctx, target)
	if err != nil {
		return "", 0, 0, err
	}
	return snap.Summary, snap.OKCount, snap.Total, nil
}

// ExecuteReadOnlySSH validates and executes a single read-only command via the configured RemoteCommandExecutor.
// Security invariant: sshguard target allowlist, read-only command validation, call budget, and
// multi-hop route validation ALWAYS run BEFORE invoking RemoteCommandExecutor (never bypassed in replay mode).
func (s *Service) ExecuteReadOnlySSH(ctx context.Context, tc *TurnContext, command, node string, hops []string, rawOutput bool) (sshguard.ExecuteResult, error) {
	exec := s.executorFor(ctx)
	target, err := s.buildTargetSpec(ctx, tc, exec)
	if err != nil {
		return sshguard.ExecuteResult{}, err
	}
	if strings.TrimSpace(node) == "" {
		node = "direct"
	}
	start := time.Now()

	// 1. Target CIDR allowlist guard (pre-executor)
	host, _ := sshguard.ParseHostPort(target.Endpoint, target.DefaultPort)
	if err := sshguard.ValidateAllowedTarget(host, target.AllowedTargets); err != nil {
		emitBlockedAudit(target.OnAudit, target, node, "direct", command, err.Error(), start)
		return sshguard.ExecuteResult{}, err
	}

	// 2. Read-only command whitelist & shell-injection guard (pre-executor)
	validated, err := sshguard.ValidateReadOnlyCommandWithPolicy(command, target.CommandPolicy)
	if err != nil {
		emitBlockedAudit(target.OnAudit, target, node, "direct", command, err.Error(), start)
		return sshguard.ExecuteResult{}, err
	}

	// 3. Per-turn step budget guard (pre-executor)
	var usedCalls int
	if target.MaxCalls > 0 && target.CountUsedCalls != nil {
		usedCalls = target.CountUsedCalls()
		if usedCalls >= target.MaxCalls {
			msg := fmt.Sprintf("本轮只读查询步数预算已用完（%d/%d），请立即收敛并基于现有证据输出阶段结论与候选方向。", usedCalls, target.MaxCalls)
			emitBlockedAudit(target.OnAudit, target, node, "direct", validated, msg, start)
			return sshguard.ExecuteResult{}, &sshguard.ReadOnlyError{Reason: msg}
		}
	}

	// 4. Multi-hop route syntax guard (pre-executor)
	effectiveHops := hops
	if len(effectiveHops) == 0 && (node == "master" || node == "slave") {
		effectiveHops = []string{node}
	}
	remoteCmd, route, err := sshguard.BuildMultiHopRemoteCommand(validated, effectiveHops, target.DeployMode)
	if err != nil {
		emitBlockedAudit(target.OnAudit, target, node, "direct", validated, err.Error(), start)
		return sshguard.ExecuteResult{}, err
	}

	return exec.RunReadOnlyCommand(ctx, target, validated, ExecOpts{
		Node:           node,
		Hops:           effectiveHops,
		Route:          route,
		WrappedCommand: remoteCmd,
		RawOutput:      rawOutput,
		CompressLogs:   true,
		UsedCalls:      usedCalls,
		MaxCalls:       target.MaxCalls,
		OnAudit:        target.OnAudit,
		CountUsedCalls: target.CountUsedCalls,
	})
}

func (s *Service) makeAuditCallback(ctx context.Context, tc *TurnContext) func(sshguard.AuditEntry) {
	return func(entry sshguard.AuditEntry) {
		rec := AuditRecord{
			Timestamp:  time.Now().UTC().Format(time.RFC3339),
			Node:       entry.Node,
			Endpoint:   entry.Endpoint,
			Route:      entry.Route,
			Command:    entry.Command,
			Status:     entry.Status,
			ExitCode:   entry.ExitCode,
			DurationMs: entry.DurationMs,
			Summary:    entry.Summary,
		}
		if tc != nil && tc.Context != nil && tc.Context.HasDirectoryKeys() {
			pKey, sKey := tc.Context.WorkspaceDirKeys()
			_ = s.fs.AppendAudit(pKey, sKey, tc.TraceID, rec)
		}
		if tc != nil && s.db != nil {
			outcome := types.AuditOutcomeSuccess
			switch entry.Status {
			case "BLOCKED":
				outcome = types.AuditOutcomeDenied
			case "ERROR":
				outcome = types.AuditOutcomeFailed
			}
			scopeID := ""
			if tc.Context != nil {
				scopeID = tc.Context.TicketNo
			}
			s.writeAuditLog(ctx, tc.TenantID, tc.UserID, AuditActionOpsSSHExec, "ops_ssh", scopeID, outcome, map[string]any{
				"chat_id":     tc.ChatID,
				"trace_id":    tc.TraceID,
				"node":        entry.Node,
				"route":       entry.Route,
				"endpoint":    entry.Endpoint,
				"command":     entry.Command,
				"status":      entry.Status,
				"exit_code":   entry.ExitCode,
				"duration_ms": entry.DurationMs,
				"summary":     entry.Summary,
			})
		}
	}
}

// ReportKBConflict records a discrepancy between live SSH evidence and retrieved KB content
// into WeKnora's answer_feedback table (for Knowledge Evolution review) AND local kb_conflicts.jsonl.
func (s *Service) ReportKBConflict(ctx context.Context, tc *TurnContext, input KBConflictInput) (string, error) {
	if s == nil || s.db == nil {
		return "", errors.New("ops inspect service not initialized")
	}
	summary := strings.TrimSpace(input.ConflictSummary)
	kbClaim := strings.TrimSpace(input.KBClaim)
	liveEvidence := strings.TrimSpace(input.LiveEvidence)
	suggestedFix := strings.TrimSpace(input.SuggestedFix)
	if summary == "" || liveEvidence == "" {
		return "", errors.New("conflict_summary 和 live_evidence 为必填项")
	}

	var tenantID uint64
	var userID, sessionID, channelID, agentID, kbID, projectName, ticketNo, sessionDirKey, traceID, configSHA256 string
	if tc != nil {
		tenantID = tc.TenantID
		userID = tc.UserID
		sessionID = tc.SessionID
		channelID = tc.ChannelID
		agentID = tc.AgentID
		kbID = strings.TrimSpace(tc.KnowledgeBaseID)
		traceID = tc.TraceID
		configSHA256 = strings.TrimSpace(tc.ConfigSHA256)
		if tc.Context != nil {
			projectName, sessionDirKey = tc.Context.WorkspaceDirKeys()
			ticketNo = tc.Context.TicketNo
		}
	}
	if configSHA256 == "" {
		if snap := types.EffectiveConfigSnapshotFromContext(ctx); snap != nil {
			configSHA256 = strings.TrimSpace(snap.ConfigSHA256)
		}
	}
	// D2 (§3.9): Conflict reporting target KB is fixed to the agent's single bound KB
	// (passed via tc.KnowledgeBaseID). Any model-supplied input.KnowledgeBaseID is ignored.
	if len(sessionID) > 36 {
		sessionID = sessionID[:36]
	}
	if sessionID == "" {
		sessionID = "ops-remote-debug"
	}
	if userID == "" {
		userID = "ops-remote-debug"
	}

	questionTitle := fmt.Sprintf("[运维排查知识冲突] %s", summary)
	if projectName != "" || ticketNo != "" {
		questionTitle = fmt.Sprintf("[运维排查知识冲突][%s / %s] %s", nonEmpty(projectName, "-"), nonEmpty(ticketNo, "-"), summary)
	}

	var reasonBuf strings.Builder
	fmt.Fprintf(&reasonBuf, "【现场实测证据】\n%s\n", RedactInlineCredentials(liveEvidence))
	if suggestedFix != "" {
		fmt.Fprintf(&reasonBuf, "\n【建议知识库修订】\n%s\n", RedactInlineCredentials(suggestedFix))
	}
	if len(input.SourceKnowledgeIDs) > 0 {
		fmt.Fprintf(&reasonBuf, "\n【关联文档 ID】%s\n", strings.Join(input.SourceKnowledgeIDs, ", "))
	}
	if strings.TrimSpace(input.CommandTrace) != "" {
		fmt.Fprintf(&reasonBuf, "\n【执行命令】%s\n", RedactInlineCredentials(input.CommandTrace))
	}
	if traceID != "" {
		fmt.Fprintf(&reasonBuf, "\n【排查 TraceID】%s\n", traceID)
	}

	feedbackID := uuid.NewString()
	now := time.Now()
	fb := types.AnswerFeedback{
		ID:              feedbackID,
		TenantID:        tenantID,
		UserID:          userID,
		Source:          "ops_conflict",
		ChannelID:       channelID,
		SessionID:       sessionID,
		MessageID:       uuid.NewString(),
		AgentID:         agentID,
		KnowledgeBaseID: kbID,
		Rating:          types.AnswerFeedbackNotUseful,
		Question:        questionTitle,
		Answer:          RedactInlineCredentials(kbClaim),
		Reason:          reasonBuf.String(),
		Status:          types.AnswerFeedbackPending,
		ConfigSHA256:    configSHA256,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.db.WithContext(ctx).Create(&fb).Error; err != nil {
		return "", fmt.Errorf("create answer_feedback for kb conflict: %w", err)
	}

	if projectName != "" && sessionDirKey != "" {
		rec := KBConflictRecord{
			Timestamp:          now.UTC().Format(time.RFC3339),
			FeedbackID:         feedbackID,
			KnowledgeBaseID:    kbID,
			SourceKnowledgeIDs: input.SourceKnowledgeIDs,
			ConflictSummary:    summary,
			KBClaim:            RedactInlineCredentials(kbClaim),
			LiveEvidence:       RedactInlineCredentials(liveEvidence),
			SuggestedFix:       RedactInlineCredentials(suggestedFix),
			CommandTrace:       RedactInlineCredentials(input.CommandTrace),
		}
		_ = s.fs.AppendKBConflict(projectName, sessionDirKey, rec)
		_ = s.fs.AppendMessage(projectName, sessionDirKey, MessageRecord{
			Role:    "system",
			BotRole: OpsModeRemoteDebug,
			Kind:    "conflict",
			Content: fmt.Sprintf("已上报知识库冲突（FeedbackID=%s）：%s", feedbackID, summary),
		})
	}

	s.writeAuditLog(ctx, tenantID, userID, AuditActionOpsKBConflict, "ops_kb_conflict", feedbackID, types.AuditOutcomeSuccess, map[string]any{
		"feedback_id":       feedbackID,
		"project_name":      projectName,
		"ticket_no":         ticketNo,
		"knowledge_base_id": kbID,
		"config_sha256":     configSHA256,
		"conflict_summary":  summary,
	})

	return feedbackID, nil
}

func (s *Service) writeAuditLog(ctx context.Context, tenantID uint64, actorUserID string, action types.AuditAction, scopeType, scopeID string, outcome types.AuditOutcome, details map[string]any) {
	if s == nil || s.db == nil {
		return
	}
	raw, _ := json.Marshal(details)
	row := types.AuditLog{
		TenantID:    tenantID,
		ActorUserID: truncateStr(actorUserID, 64),
		Action:      action,
		ScopeType:   truncateStr(scopeType, 32),
		ScopeID:     truncateStr(scopeID, 64),
		TargetType:  truncateStr(scopeType, 32),
		TargetID:    truncateStr(scopeID, 64),
		Outcome:     outcome,
		Details:     types.JSON(raw),
		CreatedAt:   time.Now(),
	}
	// Best-effort insert; some minimal unit test schemas may not have audit_logs table.
	_ = s.db.WithContext(ctx).Create(&row).Error
}

func formatStatusReply(inc *OpsIncidentContext, mode string) string {
	if inc == nil || (!inc.ONES.HasContext() && inc.Endpoint == "") {
		return "当前群尚未绑定 ONES 工单或 NPC 远程信息。\n请发送 ONES 建群通知（或项目+单号）以绑定工单上下文。"
	}
	var b strings.Builder
	b.WriteString("### 当前群共享工单上下文\n")
	if inc.ProjectName != "" {
		fmt.Fprintf(&b, "- **所属项目**：`%s`\n", inc.ProjectName)
	}
	if inc.TicketNo != "" {
		fmt.Fprintf(&b, "- **ONES 单号**：`%s`\n", inc.TicketNo)
	}
	if inc.ONES.Title != "" {
		fmt.Fprintf(&b, "- **工单标题**：%s\n", inc.ONES.Title)
	}
	if inc.Endpoint != "" {
		fmt.Fprintf(&b, "- **NPC 入口**：`%s`（%s）\n", inc.Endpoint, nonEmpty(inc.DeployMode, "single"))
		if strings.TrimSpace(inc.SSHPasswordEnc) != "" {
			fmt.Fprintf(&b, "- **SSH 凭据**：上下文自定义（账号：`%s`，密码已加密）\n", nonEmpty(inc.SSHUser, "默认账号"))
		} else if strings.TrimSpace(inc.SSHUser) != "" {
			fmt.Fprintf(&b, "- **SSH 凭据**：账号 `%s`（使用系统默认密码）\n", inc.SSHUser)
		} else {
			b.WriteString("- **SSH 凭据**：系统默认凭据\n")
		}
	} else {
		b.WriteString("- **NPC 入口**：未绑定（纯知识库问答可直接提问；远程排查请补充 `NPC：<地址:端口>`）\n")
	}
	if len(inc.Modules) > 0 {
		fmt.Fprintf(&b, "- **涉及模块**：%s\n", strings.Join(inc.Modules, ", "))
	}
	if inc.WorkspaceRelPath != "" {
		fmt.Fprintf(&b, "- **本地持久化目录**：`%s`\n", inc.WorkspaceRelPath)
	}
	fmt.Fprintf(&b, "- **远程排查轮次**：%d\n", inc.RoundCount)
	fmt.Fprintf(&b, "- **当前机器人模式**：`%s`\n", mode)
	b.WriteString("\n> 发送 `@机器人 /ops reset`（或 `切换工单`）可手动解绑并切换新工单，历史工单目录将完整保留。")
	return b.String()
}

func mergeParsedIntoIncident(inc *OpsIncidentContext, parsed ParsedInput) (changed bool, nonSecretChanged bool) {
	if inc == nil {
		return false, false
	}
	prevONES := inc.ONES
	MergeONES(&inc.ONES, parsed.ONES)
	if inc.ONES != prevONES {
		changed = true
		nonSecretChanged = true
	}
	if inc.ONES.Project != "" && inc.ProjectName != inc.ONES.Project {
		inc.ProjectName = inc.ONES.Project
		changed = true
		nonSecretChanged = true
	}
	if inc.ONES.TicketNo != "" && inc.TicketNo != inc.ONES.TicketNo {
		inc.TicketNo = inc.ONES.TicketNo
		changed = true
		nonSecretChanged = true
	}
	if parsed.Endpoint != "" {
		nextEndpoint := inc.Endpoint
		// Upgrade bare IP to IP:port when possible, and allow explicit new endpoint with port to replace old one.
		if endpointIPPortRe.MatchString(parsed.Endpoint) || hostPortRe.MatchString(parsed.Endpoint) || inc.Endpoint == "" {
			nextEndpoint = parsed.Endpoint
		} else {
			nextEndpoint = preferEndpointWithPort(inc.Endpoint, parsed.Endpoint)
		}
		if nextEndpoint != inc.Endpoint {
			inc.Endpoint = nextEndpoint
			changed = true
			nonSecretChanged = true
		}
	}
	if parsed.AccessViaNPC && !inc.AccessViaNPC {
		inc.AccessViaNPC = true
		changed = true
		nonSecretChanged = true
	}
	if parsed.SSHUser != "" && inc.SSHUser != parsed.SSHUser {
		inc.SSHUser = parsed.SSHUser
		changed = true
	}
	if parsed.SSHPassword != "" {
		inc.SSHPasswordEnc = encryptSecret(parsed.SSHPassword)
		changed = true
	}
	if parsed.DeployMode != "" && (inc.DeployMode == "" || inc.DeployMode == "single" || parsed.DeployMode != "single") && inc.DeployMode != parsed.DeployMode {
		inc.DeployMode = parsed.DeployMode
		changed = true
		nonSecretChanged = true
	}
	if len(parsed.Modules) > 0 {
		merged := mergeUniqueStrings(inc.Modules, parsed.Modules)
		if len(merged) != len(inc.Modules) {
			inc.Modules = merged
			changed = true
			nonSecretChanged = true
		}
	}
	if parsed.DeviceOrPoint != "" && inc.DeviceOrPoint != parsed.DeviceOrPoint {
		inc.DeviceOrPoint = parsed.DeviceOrPoint
		changed = true
		nonSecretChanged = true
	}
	if parsed.Problem != "" && inc.Problem != parsed.Problem {
		inc.Problem = parsed.Problem
		changed = true
		nonSecretChanged = true
	}
	if parsed.Requirement != "" && inc.Requirement != parsed.Requirement {
		inc.Requirement = parsed.Requirement
		changed = true
		nonSecretChanged = true
	}
	if len(parsed.ExtraNotes) > 0 {
		merged := mergeUniqueStrings(inc.ExtraNotes, parsed.ExtraNotes)
		if len(merged) != len(inc.ExtraNotes) {
			inc.ExtraNotes = merged
			changed = true
			nonSecretChanged = true
		}
	}
	return changed, nonSecretChanged
}

// backfillIncidentFromHistory scans recent session user messages (oldest first)
// to recover NPC endpoint and SSH credentials that were provided earlier in chat
// when they are not yet populated in OpsIncidentContext.
func backfillIncidentFromHistory(inc *OpsIncidentContext, history []string) (changed bool, nonSecretChanged bool) {
	if inc == nil || len(history) == 0 {
		return false, false
	}
	hasPort := endpointIPPortRe.MatchString(inc.Endpoint) || hostPortRe.MatchString(inc.Endpoint)
	if hasPort && strings.TrimSpace(inc.SSHUser) != "" && strings.TrimSpace(inc.SSHPasswordEnc) != "" {
		return false, false
	}
	var histEndpoint, histUser, histPass string
	var histAccessViaNPC bool
	for _, raw := range history {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		hp := ParseMessage(raw)
		if hp.Endpoint != "" {
			if endpointIPPortRe.MatchString(hp.Endpoint) || hostPortRe.MatchString(hp.Endpoint) || histEndpoint == "" {
				histEndpoint = hp.Endpoint
			} else {
				histEndpoint = preferEndpointWithPort(histEndpoint, hp.Endpoint)
			}
		}
		if hp.AccessViaNPC {
			histAccessViaNPC = true
		}
		if hp.SSHUser != "" {
			histUser = hp.SSHUser
		}
		if hp.SSHPassword != "" {
			histPass = hp.SSHPassword
		}
	}
	if histEndpoint != "" {
		if inc.Endpoint == "" || (!hasPort && (endpointIPPortRe.MatchString(histEndpoint) || hostPortRe.MatchString(histEndpoint))) {
			inc.Endpoint = histEndpoint
			changed = true
			nonSecretChanged = true
		}
	}
	if histAccessViaNPC && !inc.AccessViaNPC {
		inc.AccessViaNPC = true
		changed = true
		nonSecretChanged = true
	}
	if strings.TrimSpace(inc.SSHUser) == "" && histUser != "" {
		inc.SSHUser = histUser
		changed = true
	}
	if strings.TrimSpace(inc.SSHPasswordEnc) == "" && histPass != "" {
		inc.SSHPasswordEnc = encryptSecret(histPass)
		changed = true
	}
	return changed, nonSecretChanged
}

func mergeUniqueStrings(base, extra []string) []string {
	out := append([]string(nil), base...)
	for _, s := range extra {
		s = strings.TrimSpace(s)
		if s == "" || containsString(out, s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func nonEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
