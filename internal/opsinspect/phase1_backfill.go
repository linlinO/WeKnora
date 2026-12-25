package opsinspect

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

// DefaultBlockedKBWriteCommands is the canonical list of IM slash commands blocked
// when direct KB writes are disallowed (replacing hardcoded checks in im/ops_inspect.go).
var DefaultBlockedKBWriteCommands = []string{"/correct", "/archive", "/save"}

// BackfillPhase1Options controls Phase 1 data backfill execution.
type BackfillPhase1Options struct {
	DryRun bool
}

// BackfillChannelChange records a planned or applied IMChannel backfill change.
type BackfillChannelChange struct {
	ChannelID            string   `json:"channel_id"`
	TenantID             uint64   `json:"tenant_id"`
	AgentID              string   `json:"agent_id"`
	Platform             string   `json:"platform"`
	SessionModeFrom      string   `json:"session_mode_from,omitempty"`
	SessionModeTo        string   `json:"session_mode_to,omitempty"`
	AllowDM              *bool    `json:"allow_dm,omitempty"`
	AutoIngestFiles      *bool    `json:"auto_ingest_files,omitempty"`
	BlockedSlashCommands []string `json:"blocked_slash_commands,omitempty"`
	DMBlockedMessage     string   `json:"dm_blocked_message,omitempty"`
}

// BackfillAgentChange records a planned or applied CustomAgent backfill change.
type BackfillAgentChange struct {
	AgentID         string `json:"agent_id"`
	TenantID        uint64 `json:"tenant_id"`
	AgentModeFrom   string `json:"agent_mode_from,omitempty"`
	AgentModeTo     string `json:"agent_mode_to,omitempty"`
	AccessLevelFrom string `json:"access_level_from,omitempty"`
	AccessLevelTo   string `json:"access_level_to,omitempty"`
}

// BackfillPhase1Report summarizes all planned/applied changes and audit warnings.
type BackfillPhase1Report struct {
	DryRun                bool                    `json:"dry_run"`
	ChannelChanges        []BackfillChannelChange `json:"channel_changes"`
	AgentChanges          []BackfillAgentChange   `json:"agent_changes"`
	InvalidConflictAgents []string                `json:"invalid_conflict_agents"`
	Warnings              []string                `json:"warnings"`
}

type backfillChannelRow struct {
	ID                   string  `gorm:"column:id"`
	TenantID             uint64  `gorm:"column:tenant_id"`
	AgentID              string  `gorm:"column:agent_id"`
	Platform             string  `gorm:"column:platform"`
	SessionMode          string  `gorm:"column:session_mode"`
	AllowDM              *bool   `gorm:"column:allow_dm"`
	DMBlockedMessage     string  `gorm:"column:dm_blocked_message"`
	AutoIngestFiles      *bool   `gorm:"column:auto_ingest_files"`
	BlockedSlashCommands *string `gorm:"column:blocked_slash_commands"`
}

// BackfillPhase1 performs the idempotent Phase 1 data backfill described in
// docs/design/agent-platformization-refactor.md §3.4, §3.9, and §6 Phase 1:
//  1. Backfills IMChannel fields (session_mode wecom user->group only, allow_dm,
//     dm_blocked_message, auto_ingest_files, blocked_slash_commands) for agents with
//     resolved OpsPolicy enabled; skips non-wecom or thread channels with warnings (D4).
//  2. Backfills remote_debug agents with empty AccessLevel to read_only; warns without
//     overwriting agents that explicitly configured another AccessLevel (D5).
//  3. Backfills ops-tool-enabled agents' AgentMode to smart-reasoning (Item 6).
//  4. Audits agents enabling KB conflict reporting against the D2 single-KB constraint
//     without modifying their KB bindings (§3.9).
func BackfillPhase1(ctx context.Context, db *gorm.DB, opts BackfillPhase1Options) (*BackfillPhase1Report, error) {
	if db == nil {
		return nil, fmt.Errorf("db is required")
	}
	report := &BackfillPhase1Report{DryRun: opts.DryRun}

	var agents []types.CustomAgent
	if err := db.WithContext(ctx).Where("deleted_at IS NULL").Find(&agents).Error; err != nil {
		return nil, fmt.Errorf("load custom_agents: %w", err)
	}

	agentByKey := make(map[string]*types.CustomAgent, len(agents))
	for i := range agents {
		ag := &agents[i]
		key := fmt.Sprintf("%d:%s", ag.TenantID, ag.ID)
		agentByKey[key] = ag

		pol := ResolvePolicy(ag.Config.OpsMode, ag.Config.OpsPolicy)
		if !pol.Enabled {
			continue
		}

		// Audit D2 single-KB constraint for conflict-reporting agents without mutating KB config.
		if pol.EnableKBConflictReport {
			if _, ok := SingleConflictTargetKBID(ag.Config); !ok {
				report.InvalidConflictAgents = append(report.InvalidConflictAgents, ag.ID)
				report.Warnings = append(report.Warnings, fmt.Sprintf(
					"agent %s (tenant=%d) enables kb conflict report but has kb_selection_mode=%q and %d kb(s); ops_report_kb_conflict will not register at runtime until fixed",
					ag.ID, ag.TenantID, ag.Config.KBSelectionMode, len(ag.Config.KnowledgeBases),
				))
			}
		}

		var change BackfillAgentChange
		agentModified := false

		// D5: Backfill remote_debug empty AccessLevel -> read_only; warn if explicitly set to another value.
		if NormalizeOpsMode(ag.Config.OpsMode) == OpsModeRemoteDebug {
			curLevel := strings.TrimSpace(string(ag.Config.AccessLevel))
			if curLevel == "" {
				change.AccessLevelFrom = ""
				change.AccessLevelTo = string(types.AssistantAccessReadOnly)
				ag.Config.AccessLevel = types.AssistantAccessReadOnly
				agentModified = true
			} else if curLevel != string(types.AssistantAccessReadOnly) {
				report.Warnings = append(report.Warnings, fmt.Sprintf(
					"agent %s (tenant=%d) is remote_debug with explicit access_level=%q; preserved without overwrite",
					ag.ID, ag.TenantID, curLevel,
				))
			}
		}

		// Item 6: Backfill ops-tool-enabled agents to explicit smart-reasoning.
		if (pol.EnableReadonlySSH || pol.EnableKBConflictReport) &&
			strings.TrimSpace(ag.Config.AgentMode) != types.AgentModeSmartReasoning {
			change.AgentModeFrom = ag.Config.AgentMode
			change.AgentModeTo = types.AgentModeSmartReasoning
			ag.Config.AgentMode = types.AgentModeSmartReasoning
			agentModified = true
		}

		if agentModified {
			change.AgentID = ag.ID
			change.TenantID = ag.TenantID
			report.AgentChanges = append(report.AgentChanges, change)
			if !opts.DryRun {
				if err := db.WithContext(ctx).
					Model(&types.CustomAgent{}).
					Where("id = ? AND tenant_id = ?", ag.ID, ag.TenantID).
					Update("config", ag.Config).Error; err != nil {
					return nil, fmt.Errorf("update agent %s: %w", ag.ID, err)
				}
			}
		}
	}

	var channels []backfillChannelRow
	if err := db.WithContext(ctx).
		Table("im_channels").
		Select("id, tenant_id, agent_id, platform, session_mode, allow_dm, dm_blocked_message, auto_ingest_files, blocked_slash_commands").
		Where("deleted_at IS NULL").
		Find(&channels).Error; err != nil {
		return nil, fmt.Errorf("load im_channels: %w", err)
	}

	for _, ch := range channels {
		ag := agentByKey[fmt.Sprintf("%d:%s", ch.TenantID, ch.AgentID)]
		if ag == nil {
			continue
		}
		pol := ResolvePolicy(ag.Config.OpsMode, ag.Config.OpsPolicy)
		if !pol.Enabled {
			continue
		}

		updates := map[string]any{}
		change := BackfillChannelChange{
			ChannelID: ch.ID,
			TenantID:  ch.TenantID,
			AgentID:   ch.AgentID,
			Platform:  ch.Platform,
		}

		// §3.4 & D4: Only rewrite wecom user -> group; warn and skip non-wecom or thread channels.
		if pol.GroupSharedSession {
			if strings.EqualFold(ch.Platform, "wecom") {
				if ch.SessionMode == "user" {
					updates["session_mode"] = "group"
					change.SessionModeFrom = ch.SessionMode
					change.SessionModeTo = "group"
				} else if ch.SessionMode == "thread" {
					report.Warnings = append(report.Warnings, fmt.Sprintf(
						"channel %s (tenant=%d, platform=%s) has session_mode=thread; skipped session_mode backfill",
						ch.ID, ch.TenantID, ch.Platform,
					))
				}
			} else if ch.SessionMode != "group" {
				report.Warnings = append(report.Warnings, fmt.Sprintf(
					"channel %s (tenant=%d, platform=%s, session_mode=%s) is non-wecom; skipped session_mode backfill",
					ch.ID, ch.TenantID, ch.Platform, ch.SessionMode,
				))
			}
		}

		if ch.AllowDM == nil {
			allow := !pol.BlockIMDM
			updates["allow_dm"] = allow
			change.AllowDM = &allow
		}
		if strings.TrimSpace(ch.DMBlockedMessage) == "" && strings.TrimSpace(pol.DMBlockedMessage) != "" {
			updates["dm_blocked_message"] = strings.TrimSpace(pol.DMBlockedMessage)
			change.DMBlockedMessage = strings.TrimSpace(pol.DMBlockedMessage)
		}
		if ch.AutoIngestFiles == nil {
			autoIngest := !pol.BlockDirectKBWrite
			updates["auto_ingest_files"] = autoIngest
			change.AutoIngestFiles = &autoIngest
		}
		if ch.BlockedSlashCommands == nil {
			cmds := []string{}
			if pol.BlockDirectKBWrite {
				cmds = append([]string(nil), DefaultBlockedKBWriteCommands...)
			}
			rawCmds, _ := json.Marshal(cmds)
			updates["blocked_slash_commands"] = string(rawCmds)
			change.BlockedSlashCommands = cmds
		}

		if len(updates) > 0 {
			report.ChannelChanges = append(report.ChannelChanges, change)
			if !opts.DryRun {
				if err := db.WithContext(ctx).
					Table("im_channels").
					Where("id = ? AND tenant_id = ?", ch.ID, ch.TenantID).
					Updates(updates).Error; err != nil {
					return nil, fmt.Errorf("update im_channel %s: %w", ch.ID, err)
				}
			}
		}
	}

	return report, nil
}
