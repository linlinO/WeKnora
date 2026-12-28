package im

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/utils"
)

const (
	defaultDMFileIngestFolder  = "企微入库"
	defaultDMFileIngestTTL     = 5 * time.Minute
	maxDMPendingFilesPerUser   = 10
	dmFileIngestDownloadBudget = 60 * time.Second
)

type dmIngestAction int

const (
	dmIngestActionNone dmIngestAction = iota
	dmIngestActionStartOrFlush
	dmIngestActionStop
)

type dmPendingFile struct {
	fileName  string
	content   []byte
	expiresAt time.Time
}

type dmIngestWindow struct {
	folder    string
	expiresAt time.Time
}

type dmFileIngestManager struct {
	mu      sync.Mutex
	now     func() time.Time
	ttl     time.Duration
	pending map[string][]dmPendingFile
	windows map[string]dmIngestWindow
}

func newDMFileIngestManager() *dmFileIngestManager {
	return &dmFileIngestManager{
		now:     time.Now,
		ttl:     defaultDMFileIngestTTL,
		pending: make(map[string][]dmPendingFile),
		windows: make(map[string]dmIngestWindow),
	}
}

func (s *Service) fileIngestManager() *dmFileIngestManager {
	if s.dmFileIngest == nil {
		s.dmFileIngest = newDMFileIngestManager()
	}
	return s.dmFileIngest
}

func (m *dmFileIngestManager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *dmFileIngestManager) windowTTL() time.Duration {
	if m.ttl > 0 {
		return m.ttl
	}
	return defaultDMFileIngestTTL
}

func (m *dmFileIngestManager) addPending(key, fileName string, content []byte) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.currentTime()
	kept := m.prunePendingLocked(key, now)
	kept = append(kept, dmPendingFile{
		fileName:  fileName,
		content:   content,
		expiresAt: now.Add(m.windowTTL()),
	})
	if len(kept) > maxDMPendingFilesPerUser {
		kept = kept[len(kept)-maxDMPendingFilesPerUser:]
	}
	m.pending[key] = kept
	return len(kept)
}

func (m *dmFileIngestManager) popPending(key string) []dmPendingFile {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.currentTime()
	kept := m.prunePendingLocked(key, now)
	delete(m.pending, key)
	return kept
}

func (m *dmFileIngestManager) prunePendingLocked(key string, now time.Time) []dmPendingFile {
	items := m.pending[key]
	if len(items) == 0 {
		return nil
	}
	kept := make([]dmPendingFile, 0, len(items))
	for _, it := range items {
		if now.Before(it.expiresAt) {
			kept = append(kept, it)
		}
	}
	if len(kept) == 0 {
		delete(m.pending, key)
		return nil
	}
	m.pending[key] = kept
	return kept
}

func (m *dmFileIngestManager) openWindow(key, folder string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.windows[key] = dmIngestWindow{
		folder:    folder,
		expiresAt: m.currentTime().Add(m.windowTTL()),
	}
}

func (m *dmFileIngestManager) activeWindow(key string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.currentTime()
	win, ok := m.windows[key]
	if !ok || !now.Before(win.expiresAt) {
		delete(m.windows, key)
		return "", false
	}
	win.expiresAt = now.Add(m.windowTTL())
	m.windows[key] = win
	return win.folder, true
}

func (m *dmFileIngestManager) clearUser(key string) (hadState bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.windows[key]; ok {
		hadState = true
		delete(m.windows, key)
	}
	if len(m.pending[key]) > 0 {
		hadState = true
		delete(m.pending, key)
	}
	return hadState
}

func parseDMFileIngestCommand(raw string) (dmIngestAction, string) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return dmIngestActionNone, ""
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return dmIngestActionNone, ""
	}
	head := strings.ToLower(fields[0])
	arg := ""
	if len(fields) > 1 {
		arg = strings.TrimSpace(text[len(fields[0]):])
	}
	switch head {
	case "入库", "落库", "存入知识库", "保存到知识库", "上传知识库", "/ingest", "/save":
		return dmIngestActionStartOrFlush, arg
	case "结束入库", "取消入库", "退出入库", "/ingest-stop", "/save-stop":
		return dmIngestActionStop, ""
	default:
		return dmIngestActionNone, ""
	}
}

func resolveDMFileIngestFolder(arg string) (string, error) {
	base := strings.TrimSpace(os.Getenv("WEKNORA_IM_INGEST_FOLDER"))
	if base == "" {
		base = defaultDMFileIngestFolder
	}
	base = types.NormalizeKnowledgeFolderPath(base)
	if base == "" {
		base = defaultDMFileIngestFolder
	}

	sub := strings.TrimSpace(arg)
	if sub == "" {
		return base, nil
	}
	sub = strings.ReplaceAll(sub, "\\", "/")
	for _, seg := range strings.Split(sub, "/") {
		if strings.TrimSpace(seg) == ".." {
			return "", fmt.Errorf("目录路径不能包含 `..`")
		}
	}
	// Leading "/" targets a path directly from the KB root; otherwise nest under the default root folder.
	if strings.HasPrefix(sub, "/") {
		norm := types.NormalizeKnowledgeFolderPath(sub)
		if norm == "" {
			return base, nil
		}
		return norm, nil
	}
	normSub := types.NormalizeKnowledgeFolderPath(sub)
	if normSub == "" {
		return base, nil
	}
	if normSub == base || strings.HasPrefix(normSub, base+"/") {
		return normSub, nil
	}
	return types.NormalizeKnowledgeFolderPath(path.Join(base, normSub)), nil
}

func (s *Service) isFileIngestAdmin(msg *IncomingMessage) bool {
	if msg == nil {
		return false
	}
	if s.isCorrectionAdmin(msg) {
		return true
	}
	raw := strings.TrimSpace(os.Getenv("WEKNORA_IM_INGEST_ADMIN_IDS"))
	if raw == "" {
		return false
	}
	platformKey := string(msg.Platform) + ":" + msg.UserID
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" && (entry == msg.UserID || entry == platformKey) {
			return true
		}
	}
	return false
}

func (s *Service) resolveDMFileIngestKB(ctx context.Context, channel *IMChannel, customAgent *types.CustomAgent) (*types.KnowledgeBase, error) {
	if s.kbService == nil {
		return nil, fmt.Errorf("知识库服务未初始化")
	}
	if channel != nil && strings.TrimSpace(channel.KnowledgeBaseID) != "" {
		kb, err := s.kbService.GetKnowledgeBaseByID(ctx, strings.TrimSpace(channel.KnowledgeBaseID))
		if err == nil && kb != nil {
			return kb, nil
		}
	}
	targetName := strings.TrimSpace(os.Getenv("WEKNORA_IM_INGEST_KB_NAME"))
	if targetName == "" {
		targetName = strings.TrimSpace(os.Getenv("WEKNORA_IM_CORRECTION_KB_NAME"))
	}
	if targetName != "" {
		all, err := s.kbService.ListKnowledgeBases(ctx)
		if err != nil {
			return nil, fmt.Errorf("查询知识库列表失败: %w", err)
		}
		for _, kb := range all {
			if kb != nil && strings.EqualFold(strings.TrimSpace(kb.Name), targetName) && kb.Type == types.KnowledgeBaseTypeDocument {
				return kb, nil
			}
		}
	}
	if customAgent != nil {
		for _, kbID := range customAgent.Config.KnowledgeBases {
			kb, err := s.kbService.GetKnowledgeBaseByID(ctx, kbID)
			if err == nil && kb != nil && kb.Type == types.KnowledgeBaseTypeDocument {
				return kb, nil
			}
		}
	}
	return nil, fmt.Errorf("当前机器人未绑定可用的文档知识库")
}

// handleDMFileIngest implements admin-only private-chat keyword file ingestion.
// Supports both flows:
//  1. File first -> reply "入库 [子目录]" (batch ingests cached files)
//  2. Keyword "入库 [子目录]" first -> send 1..N files (immediately ingests each file)
func (s *Service) handleDMFileIngest(
	ctx context.Context,
	msg *IncomingMessage,
	adapter Adapter,
	channel *IMChannel,
	customAgent *types.CustomAgent,
) (bool, error) {
	if msg == nil || msg.ChatType != ChatTypeDirect {
		return false, nil
	}
	if !effectiveAutoIngestFiles(channel, customAgent) {
		return false, nil
	}

	userKey := fmt.Sprintf("%s:%s:%s", channel.ID, msg.Platform, msg.UserID)
	mgr := s.fileIngestManager()

	// 1. Handle text keywords ("入库 [子目录]", "结束入库", etc.)
	if msg.MessageType == MessageTypeText {
		action, folderArg := parseDMFileIngestCommand(msg.Content)
		if action == dmIngestActionNone {
			return false, nil
		}
		if !s.isFileIngestAdmin(msg) {
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: "⚠️ 文档入库仅限已配置的管理员在私聊中使用。",
				IsFinal: true,
			})
			return true, nil
		}
		if action == dmIngestActionStop {
			mgr.clearUser(userKey)
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: "✅ 已退出知识库入库模式，暂存文件已清空。",
				IsFinal: true,
			})
			return true, nil
		}

		folder, err := resolveDMFileIngestFolder(folderArg)
		if err != nil {
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: fmt.Sprintf("❌ 目录格式无效：%v", err),
				IsFinal: true,
			})
			return true, nil
		}
		kb, err := s.resolveDMFileIngestKB(ctx, channel, customAgent)
		if err != nil {
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: fmt.Sprintf("❌ 无法定位目标知识库：%v", err),
				IsFinal: true,
			})
			return true, nil
		}

		// Flow A: admin already sent file(s) and now confirms with "入库 [子目录]".
		pending := mgr.popPending(userKey)
		if len(pending) > 0 {
			reply := s.ingestDMFilesBatch(ctx, msg, channel, kb, folder, pending)
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{Content: reply, IsFinal: true})
			return true, nil
		}

		// Flow B: no pending file yet -> open 5-minute ingest window.
		mgr.openWindow(userKey, folder)
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{
			Content: fmt.Sprintf(
				"📥 已开启知识库入库模式（5 分钟内有效）\n· 目标知识库：%s\n· 存储目录：%s\n\n请直接发送要入库的文档（支持连续发送多个 PDF/Word/Excel/Markdown/TXT 等文件），发送「结束入库」可提前退出。",
				kb.Name, folder,
			),
			IsFinal: true,
		})
		return true, nil
	}

	// 2. Handle file messages sent by an admin in private chat.
	if msg.MessageType != MessageTypeFile || !s.isFileIngestAdmin(msg) {
		return false, nil
	}

	fileName, content, err := s.downloadDMFileForIngest(ctx, msg, adapter)
	if err != nil {
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{
			Content: fmt.Sprintf("❌ 接收文件失败：%v", err),
			IsFinal: true,
		})
		return true, nil
	}

	ext := fileExtension(fileName)
	if !utils.IsSupportedImportExtension(ext) {
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{
			Content: fmt.Sprintf("⚠️ 文件「%s」格式（%s）暂不支持导入知识库。", fileName, ext),
			IsFinal: true,
		})
		return true, nil
	}

	// Flow B: active ingest window -> ingest immediately.
	if folder, ok := mgr.activeWindow(userKey); ok {
		kb, err := s.resolveDMFileIngestKB(ctx, channel, customAgent)
		if err != nil {
			_ = adapter.SendReply(ctx, msg, &ReplyMessage{
				Content: fmt.Sprintf("❌ 无法定位目标知识库：%v", err),
				IsFinal: true,
			})
			return true, nil
		}
		reply := s.ingestDMFilesBatch(ctx, msg, channel, kb, folder, []dmPendingFile{{fileName: fileName, content: content}})
		_ = adapter.SendReply(ctx, msg, &ReplyMessage{Content: reply, IsFinal: true})
		return true, nil
	}

	// Flow A: cache file and prompt admin to confirm with "入库 [子目录]".
	count := mgr.addPending(userKey, fileName, content)
	defaultFolder, _ := resolveDMFileIngestFolder("")
	kbName := "知识库"
	if kb, err := s.resolveDMFileIngestKB(ctx, channel, customAgent); err == nil && kb != nil {
		kbName = kb.Name
	}
	sizeKB := float64(len(content)) / 1024.0
	_ = adapter.SendReply(ctx, msg, &ReplyMessage{
		Content: fmt.Sprintf(
			"📎 已暂存文件「%s」（%.1f KB，当前待入库 %d 个，5 分钟内有效）\n· 回复「入库」→ 存入「%s / %s」\n· 回复「入库 子目录名」→ 存入指定子目录\n· 回复「取消入库」→ 清空暂存",
			fileName, sizeKB, count, kbName, defaultFolder,
		),
		IsFinal: true,
	})
	return true, nil
}

func (s *Service) downloadDMFileForIngest(ctx context.Context, msg *IncomingMessage, adapter Adapter) (string, []byte, error) {
	if msg.FileSize > maxIMAttachmentBytes {
		return "", nil, fmt.Errorf("文件超过 %d MiB 大小限制", maxIMAttachmentBytes>>20)
	}
	downloader, ok := adapter.(FileDownloader)
	if !ok {
		return "", nil, fmt.Errorf("当前渠道暂不支持文件下载")
	}
	dlCtx, cancel := context.WithTimeout(ctx, dmFileIngestDownloadBudget)
	defer cancel()
	reader, fileName, err := downloader.DownloadFile(dlCtx, msg)
	if err != nil {
		return "", nil, err
	}
	defer reader.Close()
	content, err := io.ReadAll(io.LimitReader(reader, maxIMAttachmentBytes+1))
	if err != nil {
		return "", nil, err
	}
	if len(content) > maxIMAttachmentBytes {
		return "", nil, fmt.Errorf("文件超过 %d MiB 大小限制", maxIMAttachmentBytes>>20)
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = msg.FileName
	}
	fileName = filepath.Base(strings.ReplaceAll(strings.TrimSpace(fileName), "\\", "/"))
	if fileName == "" || fileName == "." || fileName == "/" {
		return "", nil, fmt.Errorf("未能识别文件名")
	}
	return fileName, content, nil
}

func (s *Service) ingestDMFilesBatch(
	ctx context.Context,
	msg *IncomingMessage,
	channel *IMChannel,
	kb *types.KnowledgeBase,
	folder string,
	files []dmPendingFile,
) string {
	if s.knowledgeService == nil {
		return "❌ 知识库写入服务未初始化。"
	}
	kbCtx := ctx
	if s.tenantService != nil {
		if tenant, err := s.tenantService.GetTenantByID(ctx, channel.TenantID); err == nil && tenant != nil {
			kbCtx = context.WithValue(kbCtx, types.TenantInfoContextKey, tenant)
		}
	}
	kbCtx = context.WithValue(kbCtx, types.TenantIDContextKey, channel.TenantID)

	var lines []string
	succeeded, duplicated, failed := 0, 0, 0
	for _, f := range files {
		baseName := filepath.Base(strings.ReplaceAll(strings.TrimSpace(f.fileName), "\\", "/"))
		customName := baseName
		if folder != "" {
			customName = folder + "/" + baseName
		}
		fh := newInMemoryFileHeader(baseName, f.content)
		meta := map[string]string{
			"im_uploader":   msg.UserID,
			"im_platform":   string(msg.Platform),
			"im_channel_id": channel.ID,
		}
		knowledge, err := s.knowledgeService.CreateKnowledgeFromFile(
			kbCtx, kb.ID, fh, meta, nil, customName, nil, imPlatformToChannel(channel.Platform), nil,
		)
		if err != nil {
			errLower := strings.ToLower(err.Error())
			if strings.Contains(errLower, "duplicate") || strings.Contains(errLower, "already exists") || strings.Contains(err.Error(), "已存在") {
				duplicated++
				lines = append(lines, fmt.Sprintf("· ℹ️ 「%s」已存在于知识库（已跳过）", baseName))
			} else {
				failed++
				logger.Errorf(ctx, "[IM] DM file ingest failed (file=%s kb=%s): %v", baseName, kb.ID, err)
				lines = append(lines, fmt.Sprintf("· ❌ 「%s」入库失败：%v", baseName, err))
			}
			continue
		}
		succeeded++
		idHint := ""
		if knowledge != nil && knowledge.ID != "" {
			idHint = fmt.Sprintf("（ID: %s）", shortID(knowledge.ID))
		}
		lines = append(lines, fmt.Sprintf("· ✅ 「%s」%s", baseName, idHint))
	}

	var sb strings.Builder
	switch {
	case len(files) == 1 && succeeded == 1:
		sb.WriteString(fmt.Sprintf("✅ 文档已入库到「%s / %s」\n", kb.Name, folder))
		sb.WriteString(lines[0] + "\n")
		sb.WriteString("后台正在自动解析与向量化，稍后即可检索。")
	case len(files) == 1:
		sb.WriteString(fmt.Sprintf("处理结果（目标：%s / %s）\n", kb.Name, folder))
		sb.WriteString(lines[0])
	default:
		sb.WriteString(fmt.Sprintf("📚 批量入库完成（目标：%s / %s）\n成功 %d / 已存在 %d / 失败 %d\n", kb.Name, folder, succeeded, duplicated, failed))
		sb.WriteString(strings.Join(lines, "\n"))
		if succeeded > 0 {
			sb.WriteString("\n后台正在自动解析与向量化，稍后即可检索。")
		}
	}
	return sb.String()
}
