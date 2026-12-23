package im

import (
	"context"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

type captureOpsAdapter struct {
	Adapter
	replies []string
}

func (a *captureOpsAdapter) SendReply(_ context.Context, _ *IncomingMessage, reply *ReplyMessage) error {
	a.replies = append(a.replies, reply.Content)
	return nil
}

func TestSessionResolutionGroupSharesAcrossUsers(t *testing.T) {
	s := newResolutionService(t)
	alice, err := s.resolveSession(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "alice", ChatID: "group-1", ChatType: ChatTypeGroup, Content: "hello",
	}, 1, "agent-qa", "ch-1", string(SessionModeGroup))
	require.NoError(t, err)

	bob, err := s.resolveSession(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "bob", ChatID: "group-1", ChatType: ChatTypeGroup, Content: "world",
	}, 1, "agent-qa", "ch-1", string(SessionModeGroup))
	require.NoError(t, err)
	require.Equal(t, alice.SessionID, bob.SessionID)
	require.Equal(t, groupSessionThreadSentinel, alice.ThreadID)

	// Different agent in same group keeps its own WeKnora session (while sharing ops_incident_contexts).
	rd, err := s.resolveSession(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "bob", ChatID: "group-1", ChatType: ChatTypeGroup, Content: "debug",
	}, 1, "agent-rd", "ch-2", string(SessionModeGroup))
	require.NoError(t, err)
	require.NotEqual(t, alice.SessionID, rd.SessionID)
}

func TestOpsInspectGateBlocksDMAndDirectKBWrite(t *testing.T) {
	s := newResolutionService(t)
	require.NoError(t, s.db.AutoMigrate(&opsinspect.OpsTenantSettings{}, &opsinspect.OpsIncidentContext{}))
	opsSvc, err := opsinspect.NewServiceWithRoot(s.db, t.TempDir())
	require.NoError(t, err)
	s.SetOpsInspectService(opsSvc)

	agent := &types.CustomAgent{
		ID:     "agent-rd",
		Config: types.CustomAgentConfig{OpsMode: opsinspect.OpsModeRemoteDebug},
	}
	ch := &IMChannel{ID: "ch-1", TenantID: 1, AgentID: "agent-rd", Platform: "wecom"}
	adapter := &captureOpsAdapter{}

	// 1. Direct message is intercepted for remote_debug
	_, handled, err := s.handleOpsInspectGate(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "u1", ChatID: "dm1", ChatType: ChatTypeDirect, Content: "hi",
	}, adapter, ch, "", agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, adapter.replies, 1)
	require.True(t, strings.Contains(adapter.replies[0], "私聊"))

	// 2. /correct direct KB write is blocked in ops groups
	_, handled, err = s.handleOpsInspectGate(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "u1", ChatID: "grp-1", ChatType: ChatTypeGroup, Content: "/correct 修改知识库",
	}, adapter, ch, "sess-1", agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, adapter.replies, 2)
	require.True(t, strings.Contains(adapter.replies[1], "直接保存"))

	// 3. /help passes through
	_, handled, err = s.handleOpsInspectGate(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "u1", ChatID: "grp-1", ChatType: ChatTypeGroup, Content: "/help",
	}, adapter, ch, "sess-1", agent)
	require.NoError(t, err)
	require.False(t, handled)

	// 4. Independent qa_only agent allows both DM and direct group Q&A without ONES/NPC gate
	qaAgent := &types.CustomAgent{
		ID:     "agent-qa",
		Config: types.CustomAgentConfig{OpsMode: opsinspect.OpsModeQAOnly},
	}
	_, handled, err = s.handleOpsInspectGate(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, UserID: "u1", ChatID: "dm2", ChatType: ChatTypeDirect, Content: "hi",
	}, adapter, ch, "", qaAgent)
	require.NoError(t, err)
	require.False(t, handled)
}
