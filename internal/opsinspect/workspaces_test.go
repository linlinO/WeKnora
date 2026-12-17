package opsinspect

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

type stubWebSessionService struct {
	interfaces.SessionService
	sessions map[string]*types.Session
}

func (s *stubWebSessionService) CreateSession(_ context.Context, sess *types.Session) (*types.Session, error) {
	if sess.ID == "" {
		sess.ID = uuid.NewString()
	}
	cp := *sess
	s.sessions[sess.ID] = &cp
	return &cp, nil
}

func (s *stubWebSessionService) GetSession(_ context.Context, id string) (*types.Session, error) {
	sess, ok := s.sessions[id]
	if !ok {
		return nil, context.DeadlineExceeded
	}
	cp := *sess
	return &cp, nil
}

func (s *stubWebSessionService) UpdateSessionLastRequestState(_ context.Context, id string, state *types.SessionLastRequestState) error {
	if sess, ok := s.sessions[id]; ok {
		sess.LastRequestState = state
	}
	return nil
}

type stubWebMessageService struct {
	interfaces.MessageService
	messages []*types.Message
}

func (s *stubWebMessageService) CreateMessage(_ context.Context, msg *types.Message) (*types.Message, error) {
	cp := *msg
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	s.messages = append(s.messages, &cp)
	return &cp, nil
}

func TestWorkspacesBrowseAndContinueInWebSession(t *testing.T) {
	db := openTestOpsDB(t)
	svc, err := NewServiceWithRoot(db, t.TempDir())
	if err != nil {
		t.Fatalf("NewServiceWithRoot: %v", err)
	}
	ctx := context.Background()

	// 1. Simulate a WeCom group troubleshooting turn
	prep, err := svc.PrepareIMTurn(ctx, PrepareRequest{
		TenantID:   1,
		ChatID:     "grp-ops-1",
		ChatType:   "group",
		SessionID:  "im-sess-1",
		UserID:     "u-wecom",
		SenderName: "王工",
		AgentID:    "agent-rd-1",
		OpsMode:    OpsModeRemoteDebug,
		Content:    "项目：北京核心机房\n编号：T-7788\n标题：采集服务频繁重启\nNPC：192.168.20.157:20010\n请排查一下",
	})
	if err != nil || prep.Handled || prep.TurnCtx == nil {
		t.Fatalf("PrepareIMTurn failed: prep=%+v err=%v", prep, err)
	}
	if err := svc.RecordAssistantTurn(ctx, prep.TurnCtx, "## 结论与根因摘要\nOOM 导致重启。"); err != nil {
		t.Fatalf("RecordAssistantTurn: %v", err)
	}
	if _, err := svc.AppendWorkspaceReview(ctx, 1, "北京核心机房", "T-7788", "张工", "已扩大容器内存上限"); err != nil {
		t.Fatalf("AppendWorkspaceReview: %v", err)
	}

	// 2. List project workspaces & enforce tenant isolation
	tree, err := svc.ListWorkspaces(ctx, 1, "北京")
	if err != nil || len(tree) != 1 || len(tree[0].Tickets) != 1 {
		t.Fatalf("expected 1 project/ticket, got %+v err=%v", tree, err)
	}
	otherTenantTree, err := svc.ListWorkspaces(ctx, 2, "")
	if err != nil || len(otherTenantTree) != 0 {
		t.Fatalf("tenant isolation violated: %+v err=%v", otherTenantTree, err)
	}

	// 3. Load detail & report
	detail, err := svc.GetWorkspaceDetail(ctx, 1, tree[0].ProjectSlug, tree[0].Tickets[0].TicketSlug)
	if err != nil {
		t.Fatalf("GetWorkspaceDetail: %v", err)
	}
	if len(detail.Messages) < 2 || !strings.Contains(detail.LatestReport, "OOM") || !strings.Contains(detail.Review, "内存上限") {
		t.Fatalf("unexpected detail: msgs=%d latest=%q review=%q", len(detail.Messages), detail.LatestReport, detail.Review)
	}

	// 4. Continue in Web session -> creates Web session & seeds WeCom history
	sessSvc := &stubWebSessionService{sessions: map[string]*types.Session{}}
	msgSvc := &stubWebMessageService{}
	cont, err := svc.ContinueInWebSession(ctx, 1, "web-user-1", detail.ProjectSlug, detail.TicketSlug, "", sessSvc, msgSvc, nil)
	if err != nil || cont.SessionID == "" || cont.Reused || cont.SeededCount < 2 {
		t.Fatalf("ContinueInWebSession first call: %+v err=%v", cont, err)
	}

	// Repeating for the same Web user reuses the same session
	cont2, err := svc.ContinueInWebSession(ctx, 1, "web-user-1", detail.ProjectSlug, detail.TicketSlug, "", sessSvc, msgSvc, nil)
	if err != nil || !cont2.Reused || cont2.SessionID != cont.SessionID {
		t.Fatalf("ContinueInWebSession reuse call: %+v err=%v", cont2, err)
	}

	// 5. Simulate a follow-up Web turn -> binds ONES/NPC TurnContext & appends to messages.jsonl
	webSess := sessSvc.sessions[cont.SessionID]
	webTC, err := svc.PrepareWebTurn(ctx, WebTurnRequest{
		TenantID:     1,
		SessionID:    webSess.ID,
		SessionDesc:  webSess.Description,
		UserID:       "web-user-1",
		AgentOpsMode: OpsModeRemoteDebug,
		IsAgentMode:  true,
		Query:        "再帮我看一下最近10分钟内存趋势",
	})
	if err != nil || webTC == nil || webTC.Context.Endpoint != "192.168.20.157:20010" {
		t.Fatalf("PrepareWebTurn failed: tc=%+v err=%v", webTC, err)
	}
	if err := svc.RecordAssistantTurn(ctx, webTC, "## 结论与根因摘要\n近10分钟内存稳定在 65%。"); err != nil {
		t.Fatalf("RecordAssistantTurn web: %v", err)
	}

	detailAfter, err := svc.GetWorkspaceDetail(ctx, 1, detail.ProjectSlug, detail.TicketSlug)
	if err != nil {
		t.Fatalf("GetWorkspaceDetail after web turn: %v", err)
	}
	if len(detailAfter.Messages) < 4 || detailAfter.Snapshot.RoundCount != 2 {
		t.Fatalf("expected web turn persisted to workspace, msgs=%d rounds=%d", len(detailAfter.Messages), detailAfter.Snapshot.RoundCount)
	}

	// 6. Web turn providing custom SSH credentials overrides default password & persists for follow-up turns
	t.Setenv("SYSTEM_AES_KEY", "12345678901234567890123456789012")
	_, _ = svc.SaveSettings(ctx, 1, "admin", OpsSettingsUpdateRequest{
		DefaultSSHUser:     "defaultuser",
		DefaultSSHPassword: "DefaultOnlyPass!",
	})
	webCredTC, err := svc.PrepareWebTurn(ctx, WebTurnRequest{
		TenantID:     1,
		SessionID:    webSess.ID,
		SessionDesc:  webSess.Description,
		UserID:       "web-user-1",
		AgentOpsMode: OpsModeRemoteDebug,
		IsAgentMode:  true,
		Query:        "1）SSH（徐-3816） 现场设备 182.201.228.130:22\n连接命令：ssh -p 3816 root@192.168.20.157\n地址端口：192.168.20.157:3816\n账号：root\n密码：Shebei123!",
	})
	if err != nil || webCredTC == nil {
		t.Fatalf("PrepareWebTurn with creds failed: tc=%+v err=%v", webCredTC, err)
	}
	ep, user, pass, source, _, _, _, _, _, err := svc.resolveSSHParams(ctx, webCredTC)
	if err != nil || ep != "192.168.20.157:3816" || user != "root" || pass != "Shebei123!" || source != "context" {
		t.Fatalf("expected context SSH creds from Web turn, got ep=%q user=%q pass=%q source=%q err=%v", ep, user, pass, source, err)
	}

	// Follow-up Web turn without credentials still inherits the saved custom SSH credentials
	webFollowTC, err := svc.PrepareWebTurn(ctx, WebTurnRequest{
		TenantID:     1,
		SessionID:    webSess.ID,
		SessionDesc:  webSess.Description,
		UserID:       "web-user-1",
		AgentOpsMode: OpsModeRemoteDebug,
		IsAgentMode:  true,
		Query:        "再看下磁盘空间",
	})
	if err != nil || webFollowTC == nil {
		t.Fatalf("PrepareWebTurn follow-up failed: tc=%+v err=%v", webFollowTC, err)
	}
	ep, user, pass, source, _, _, _, _, _, err = svc.resolveSSHParams(ctx, webFollowTC)
	if err != nil || ep != "192.168.20.157:3816" || user != "root" || pass != "Shebei123!" || source != "context" {
		t.Fatalf("expected follow-up Web turn to keep context SSH creds, got ep=%q user=%q pass=%q source=%q err=%v", ep, user, pass, source, err)
	}
}
