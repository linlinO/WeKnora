package im

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/stretchr/testify/require"
)

type dmIngestKBStub struct {
	interfaces.KnowledgeBaseService
	kb *types.KnowledgeBase
}

func (s *dmIngestKBStub) GetKnowledgeBaseByID(_ context.Context, id string) (*types.KnowledgeBase, error) {
	if s.kb != nil && s.kb.ID == id {
		return s.kb, nil
	}
	return nil, nil
}

func (s *dmIngestKBStub) ListKnowledgeBases(_ context.Context) ([]*types.KnowledgeBase, error) {
	if s.kb == nil {
		return nil, nil
	}
	return []*types.KnowledgeBase{s.kb}, nil
}

type dmIngestKnowledgeCall struct {
	kbID           string
	fileName       string
	customFileName string
	channel        string
	content        []byte
	metadata       map[string]string
}

type dmIngestKnowledgeStub struct {
	interfaces.KnowledgeService
	calls []dmIngestKnowledgeCall
}

func (s *dmIngestKnowledgeStub) CreateKnowledgeFromFile(
	_ context.Context, kbID string, file *multipart.FileHeader,
	metadata map[string]string, _ *bool, customFileName string, _ []string, channel string, _ *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	r, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, _ := io.ReadAll(r)
	s.calls = append(s.calls, dmIngestKnowledgeCall{
		kbID:           kbID,
		fileName:       file.Filename,
		customFileName: customFileName,
		channel:        channel,
		content:        data,
		metadata:       metadata,
	})
	return &types.Knowledge{ID: "kn-12345678"}, nil
}

type dmIngestAdapterStub struct {
	Adapter
	replies  []string
	fileName string
	content  []byte
}

func (a *dmIngestAdapterStub) SendReply(_ context.Context, _ *IncomingMessage, reply *ReplyMessage) error {
	if reply != nil {
		a.replies = append(a.replies, reply.Content)
	}
	return nil
}

func (a *dmIngestAdapterStub) DownloadFile(_ context.Context, _ *IncomingMessage) (io.ReadCloser, string, error) {
	return io.NopCloser(bytes.NewReader(a.content)), a.fileName, nil
}

func TestHandleDMFileIngest_BothFlowsAndAdminGate(t *testing.T) {
	kb := &types.KnowledgeBase{ID: "kb-xbrother", Name: "XBROTHER", Type: types.KnowledgeBaseTypeDocument}
	ks := &dmIngestKnowledgeStub{}
	svc := &Service{
		tenantService:      &fileIngestionTenantService{},
		kbService:          &dmIngestKBStub{kb: kb},
		knowledgeService:   ks,
		correctionAdminIDs: map[string]struct{}{"admin-user": {}},
	}
	channel := &IMChannel{ID: "ch-1", TenantID: 10000, Platform: "wecom"}
	agent := &types.CustomAgent{Config: types.CustomAgentConfig{KnowledgeBases: []string{kb.ID}}}
	adapter := &dmIngestAdapterStub{fileName: "运维手册.pdf", content: []byte("%PDF-1.4 demo")}

	// 1. Non-admin sending "入库" in DM is rejected cleanly.
	handled, err := svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeText,
		UserID: "normal-user", Content: "入库",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Contains(t, adapter.replies[len(adapter.replies)-1], "仅限已配置的管理员")
	require.Empty(t, ks.calls)

	// 2. Non-admin sending file in DM is NOT intercepted (keeps normal file Q&A).
	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeFile,
		UserID: "normal-user", FileKey: "https://example/file",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.False(t, handled)

	// 3. Group chat is NEVER intercepted even for admin.
	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeGroup, ChatID: "grp-1", MessageType: MessageTypeText,
		UserID: "admin-user", Content: "入库",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.False(t, handled)

	// 4. Flow A: Admin sends file first -> cached -> replies "入库 监控模块" -> ingested under 企微入库/监控模块.
	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeFile,
		UserID: "admin-user", FileKey: "https://example/f1",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Contains(t, adapter.replies[len(adapter.replies)-1], "已暂存文件")
	require.Empty(t, ks.calls)

	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeText,
		UserID: "admin-user", Content: "入库 监控模块",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, ks.calls, 1)
	require.Equal(t, "kb-xbrother", ks.calls[0].kbID)
	require.Equal(t, "企微入库/监控模块/运维手册.pdf", ks.calls[0].customFileName)
	require.Contains(t, adapter.replies[len(adapter.replies)-1], "文档已入库")

	// 5. Flow B: Admin sends "入库" first -> opens window -> sends file -> immediately ingested under default 企微入库.
	adapter.fileName = "故障复盘.md"
	adapter.content = []byte("# 复盘")
	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeText,
		UserID: "admin-user", Content: "入库",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Contains(t, adapter.replies[len(adapter.replies)-1], "已开启知识库入库模式")

	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeFile,
		UserID: "admin-user", FileKey: "https://example/f2",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, ks.calls, 2)
	require.Equal(t, "企微入库/故障复盘.md", ks.calls[1].customFileName)

	// 6. Stop keyword exits window cleanly.
	handled, err = svc.handleDMFileIngest(context.Background(), &IncomingMessage{
		Platform: PlatformWeCom, ChatType: ChatTypeDirect, MessageType: MessageTypeText,
		UserID: "admin-user", Content: "结束入库",
	}, adapter, channel, agent)
	require.NoError(t, err)
	require.True(t, handled)
	require.Contains(t, adapter.replies[len(adapter.replies)-1], "已退出")

	// 7. Folder traversal rejected.
	_, err = resolveDMFileIngestFolder("../escape")
	require.Error(t, err)

	// 8. Pending expiry works.
	now := time.Now()
	svc.fileIngestManager().now = func() time.Time { return now }
	svc.fileIngestManager().addPending("k", "a.pdf", []byte("1"))
	svc.fileIngestManager().now = func() time.Time { return now.Add(6 * time.Minute) }
	require.Empty(t, svc.fileIngestManager().popPending("k"))
}
