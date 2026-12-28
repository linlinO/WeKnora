package im

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool { return &v }

// TestWeComBehaviorParityBeforeAndAfterBackfill verifies that qa_only and remote_debug
// WeCom channels behave identically before (nil channel fields falling back to legacy OpsPolicy)
// and after Phase 1 backfill (explicit channel fields as single source of truth).
func TestWeComBehaviorParityBeforeAndAfterBackfill(t *testing.T) {
	qaAgent := &types.CustomAgent{
		ID: "ag-qa",
		Config: types.CustomAgentConfig{
			AgentMode: types.AgentModeQuickAnswer,
			OpsMode:   opsinspect.OpsModeQAOnly,
		},
	}
	rdAgent := &types.CustomAgent{
		ID: "ag-rd",
		Config: types.CustomAgentConfig{
			AgentMode:       types.AgentModeSmartReasoning,
			OpsMode:         opsinspect.OpsModeRemoteDebug,
			AccessLevel:     types.AssistantAccessReadOnly,
			KBSelectionMode: "selected",
			KnowledgeBases:  []string{"kb-rd"},
		},
	}

	emptyCmds := SlashCommandList{}
	blockedCmds := SlashCommandList(opsinspect.DefaultBlockedKBWriteCommands)

	// --- qa_only WeCom channel ---
	qaBefore := &IMChannel{ID: "ch-qa", Platform: "wecom", SessionMode: "group", KnowledgeBaseID: "kb-files"}
	qaAfter := &IMChannel{
		ID:                   "ch-qa",
		Platform:             "wecom",
		SessionMode:          "group",
		KnowledgeBaseID:      "kb-files",
		AllowDM:              boolPtr(true),
		AutoIngestFiles:      boolPtr(true),
		BlockedSlashCommands: &emptyCmds,
	}

	allowBefore, _ := effectiveAllowDM(qaBefore, qaAgent)
	allowAfter, _ := effectiveAllowDM(qaAfter, qaAgent)
	require.Equal(t, allowBefore, allowAfter)
	require.True(t, allowAfter)

	ingestBefore := effectiveAutoIngestFiles(qaBefore, qaAgent)
	ingestAfter := effectiveAutoIngestFiles(qaAfter, qaAgent)
	require.Equal(t, ingestBefore, ingestAfter)
	require.True(t, ingestAfter)

	cmdsBefore, _ := effectiveBlockedSlashCommands(qaBefore, qaAgent)
	cmdsAfter, _ := effectiveBlockedSlashCommands(qaAfter, qaAgent)
	require.Equal(t, matchBlockedSlashCommand("/correct fix", cmdsBefore), matchBlockedSlashCommand("/correct fix", cmdsAfter))
	require.False(t, matchBlockedSlashCommand("/correct fix", cmdsAfter))

	// --- remote_debug WeCom channel ---
	rdBefore := &IMChannel{ID: "ch-rd", Platform: "wecom", SessionMode: "group", KnowledgeBaseID: "kb-files"}
	rdAfter := &IMChannel{
		ID:                   "ch-rd",
		Platform:             "wecom",
		SessionMode:          "group",
		KnowledgeBaseID:      "kb-files",
		AllowDM:              boolPtr(false),
		AutoIngestFiles:      boolPtr(false),
		BlockedSlashCommands: &blockedCmds,
	}

	rdAllowBefore, rdReplyBefore := effectiveAllowDM(rdBefore, rdAgent)
	rdAllowAfter, rdReplyAfter := effectiveAllowDM(rdAfter, rdAgent)
	require.Equal(t, rdAllowBefore, rdAllowAfter)
	require.False(t, rdAllowAfter)
	require.NotEmpty(t, rdReplyBefore)
	require.NotEmpty(t, rdReplyAfter)

	rdIngestBefore := effectiveAutoIngestFiles(rdBefore, rdAgent)
	rdIngestAfter := effectiveAutoIngestFiles(rdAfter, rdAgent)
	require.Equal(t, rdIngestBefore, rdIngestAfter)
	require.False(t, rdIngestAfter)

	rdCmdsBefore, _ := effectiveBlockedSlashCommands(rdBefore, rdAgent)
	rdCmdsAfter, _ := effectiveBlockedSlashCommands(rdAfter, rdAgent)
	for _, sample := range []string{"/correct 修改", "/archive 归档", "/save 保存", "/help"} {
		require.Equal(t,
			matchBlockedSlashCommand(sample, rdCmdsBefore),
			matchBlockedSlashCommand(sample, rdCmdsAfter),
			"command parity mismatch for %q", sample,
		)
	}
	require.True(t, matchBlockedSlashCommand("/correct 修改", rdCmdsAfter))
	require.True(t, matchBlockedSlashCommand("/archive 归档", rdCmdsAfter))
	require.True(t, matchBlockedSlashCommand("/save 保存", rdCmdsAfter))
	require.False(t, matchBlockedSlashCommand("/help", rdCmdsAfter))
}

func TestChannelExplicitSettingsOverrideLegacyOpsPolicyAndWorkForPlainAgents(t *testing.T) {
	// Ordinary non-ops agent on a channel that explicitly blocks DM and /customcmd.
	plainAgent := &types.CustomAgent{
		ID:     "ag-plain",
		Config: types.CustomAgentConfig{AgentMode: types.AgentModeQuickAnswer},
	}
	customBlocked := SlashCommandList{"/secret", "/save"}
	ch := &IMChannel{
		ID:                   "ch-plain",
		Platform:             "wecom",
		SessionMode:          "group",
		AllowDM:              boolPtr(false),
		DMBlockedMessage:     "本渠道仅支持群聊",
		AutoIngestFiles:      boolPtr(false),
		BlockedSlashCommands: &customBlocked,
		BlockedCommandReply:  "该命令已在渠道关闭",
	}

	adapter := &captureOpsAdapter{}
	svc := &Service{}

	// DM blocked on plain agent via channel config
	_, handled, err := svc.handleOpsInspectGate(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "u1", ChatID: "dm1", ChatType: ChatTypeDirect, Content: "hello",
	}, adapter, ch, "", plainAgent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "本渠道仅支持群聊", adapter.replies[0])

	// Custom blocked slash command intercepted on plain agent
	_, handled, err = svc.handleOpsInspectGate(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "u1", ChatID: "grp1", ChatType: ChatTypeGroup, Content: "/secret run",
	}, adapter, ch, "sess-1", plainAgent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, "该命令已在渠道关闭", adapter.replies[1])

	// Auto ingest respects channel override
	require.False(t, effectiveAutoIngestFiles(ch, plainAgent))

	// Channel summary preserves explicit empty slice vs populated slice
	summary := SummarizeIMChannel(*ch)
	require.NotNil(t, summary.AllowDM)
	require.False(t, *summary.AllowDM)
	require.NotNil(t, summary.AutoIngestFiles)
	require.False(t, *summary.AutoIngestFiles)
	require.NotNil(t, summary.BlockedSlashCommands)
	require.Equal(t, []string{"/secret", "/save"}, *summary.BlockedSlashCommands)
	raw, err := json.Marshal(summary)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"blocked_slash_commands":["/secret","/save"]`)
}
