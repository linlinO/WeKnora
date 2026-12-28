// WeCom Intelligent Bot long connection client.
//
// Protocol reference: https://developer.work.weixin.qq.com/document/path/101463
// Node.js SDK reference: https://github.com/WecomTeam/aibot-node-sdk
//
// Flow:
//  1. Connect to wss://openws.work.weixin.qq.com
//  2. Send aibot_subscribe with bot_id + secret
//  3. Receive aibot_msg_callback / aibot_event_callback frames
//  4. Reply via aibot_respond_msg on the same WebSocket
//  5. Heartbeat via ping/pong every 30s
package wecom

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/im"
	"github.com/Tencent/WeKnora/internal/logger"
	secutils "github.com/Tencent/WeKnora/internal/utils"
	"github.com/google/uuid"
	ws "github.com/gorilla/websocket"
)

const (
	defaultWSEndpoint = "wss://openws.work.weixin.qq.com"

	cmdSubscribe         = "aibot_subscribe"
	cmdPing              = "ping"
	cmdMsgCallback       = "aibot_msg_callback"
	cmdEventCallback     = "aibot_event_callback"
	cmdResponse          = "aibot_respond_msg"
	cmdWelcome           = "aibot_respond_welcome_msg"
	cmdSendMsg           = "aibot_send_msg"
	cmdUploadMediaInit   = "aibot_upload_media_init"
	cmdUploadMediaChunk  = "aibot_upload_media_chunk"
	cmdUploadMediaFinish = "aibot_upload_media_finish"

	defaultHeartbeatInterval    = 30 * time.Second
	defaultReconnectBaseDelay   = 1 * time.Second
	defaultReconnectMaxDelay    = 30 * time.Second
	defaultMaxReconnectAttempts = -1 // infinite

	// WeCom enforces a 10-minute hard limit on a single streaming reply bubble.
	// Seal proactively at 9 minutes and deliver the final report via aibot_send_msg.
	defaultStreamMaxAge    = 540 * time.Second
	proactiveMaxChunkBytes = 16000
	uploadMediaChunkSize   = 512 * 1024
	streamSealNotice       = "\n\n---\n> ⏳ 本次排查较深入，已接近企微单气泡 10 分钟刷新上限；排查仍在后台继续，完成后将自动发送新消息推送最终结论。"

	// readTimeout is how long the receive loop waits for any message (including
	// heartbeat pong) before treating the connection as dead. Set to 3× heartbeat
	// interval so a single missed pong does not cause a spurious reconnect.
	readTimeout = 3 * defaultHeartbeatInterval

	// writeTimeout bounds a single frame write. Without it a stalled peer can
	// block a write while holding c.mu, which in turn blocks Stop() and — since
	// the IM service tears channels down while holding its own channel-map lock
	// — every other channel operation in the process.
	writeTimeout = 10 * time.Second
)

// wsFrame is the JSON frame exchanged over the WeCom bot WebSocket.
type wsFrame struct {
	Cmd     string            `json:"cmd,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
	ErrCode int               `json:"errcode,omitempty"`
	ErrMsg  string            `json:"errmsg,omitempty"`
}

// botMessage is the body of an aibot_msg_callback frame.
// Supports text, image, file, voice, and mixed message types.
// Reference: https://developer.work.weixin.qq.com/document/path/100719
type botMessage struct {
	MsgID      string `json:"msgid"`
	AiBotID    string `json:"aibotid"`
	ChatID     string `json:"chatid"`
	ChatType   string `json:"chattype"` // "single" or "group"
	MsgType    string `json:"msgtype"`  // "text", "image", "file", "voice", "video", "mixed", "stream"
	CreateTime int64  `json:"create_time"`
	From       struct {
		UserID string `json:"userid"`
	} `json:"from"`
	Text struct {
		Content string `json:"content"`
	} `json:"text"`
	Image struct {
		URL    string `json:"url"`    // encrypted download URL, valid for 5 minutes
		AESKey string `json:"aeskey"` // per-message AES key for decrypting downloaded content
	} `json:"image"`
	File struct {
		URL    string `json:"url"`    // encrypted download URL, valid for 5 minutes
		AESKey string `json:"aeskey"` // per-message AES key for decrypting downloaded content
	} `json:"file"`
	Voice struct {
		Content string `json:"content"` // speech-to-text result
	} `json:"voice"`
	Video struct {
		URL    string `json:"url"`    // encrypted download URL, valid for 5 minutes
		AESKey string `json:"aeskey"` // per-message AES key for decrypting downloaded content
	} `json:"video"`
	Mixed struct {
		MsgItem []botMixedItem `json:"msg_item"`
	} `json:"mixed"`
	Quote *botMessage `json:"quote,omitempty"` // quoted message (optional)
	Event struct {
		EventType string                  `json:"eventtype"`
		Feedback  *im.AnswerFeedbackEvent `json:"feedback_event,omitempty"`
	} `json:"event"`
}

// botMixedItem is one element in a mixed (text+image) message.
type botMixedItem struct {
	MsgType string `json:"msgtype"` // "text" or "image"
	Text    struct {
		Content string `json:"content"`
	} `json:"text"`
	Image struct {
		URL    string `json:"url"`
		AESKey string `json:"aeskey"`
	} `json:"image"`
}

// streamReplyBody is the body for a streaming text reply.
type streamReplyBody struct {
	MsgType string `json:"msgtype"`
	Stream  struct {
		ID       string         `json:"id"`
		Finish   bool           `json:"finish"`
		Content  string         `json:"content"`
		Feedback *replyFeedback `json:"feedback,omitempty"`
	} `json:"stream"`
}

type replyFeedback struct {
	ID string `json:"id"`
}

func feedbackForReply(incoming *im.IncomingMessage) *replyFeedback {
	if incoming.Extra["feedback_id"] == "" {
		return nil
	}
	return &replyFeedback{ID: incoming.Extra["feedback_id"]}
}

// MessageHandler is called when an IM message is received via long connection.
type MessageHandler func(ctx context.Context, msg *im.IncomingMessage) error

type streamSession struct {
	buf       strings.Builder
	startedAt time.Time
	sealed    bool
}

// LongConnClient manages a WeCom intelligent bot WebSocket long connection.
type LongConnClient struct {
	botID            string
	secret           string
	endpoint         string
	extraAllowedHost string // hostname from custom endpoint for SSRF allowlist
	handler          MessageHandler

	conn   *ws.Conn
	mu     sync.Mutex
	closed atomic.Bool

	// streamBufs tracks accumulated content and lifecycle per stream ID.
	// WeCom stream protocol is replace-based: each frame's content replaces
	// the previously displayed text, so we must send the full accumulated text.
	streamBufsMu sync.Mutex
	streamBufs   map[string]*streamSession

	streamMaxAge        time.Duration
	proactiveChunkDelay time.Duration
	proactiveMu         sync.Mutex

	pendingMu   sync.Mutex
	pendingAcks map[string]chan wsFrame

	welcomeMu       sync.RWMutex
	welcomeProvider func(ctx context.Context) string

	// botDisplayName caches the bot's display name for @mention stripping.
	// Set from credentials "bot_name", or learned from double-space messages.
	botDisplayName atomic.Value // string
}

// NewLongConnClient creates a WeCom long connection client.
// wsEndpoint overrides the default WebSocket URL; empty uses the public cloud endpoint.
// botName is the bot's display name for @mention stripping; empty to auto-detect.
func NewLongConnClient(botID, secret, wsEndpoint, botName string, handler MessageHandler) (*LongConnClient, error) {
	if wsEndpoint == "" {
		wsEndpoint = defaultWSEndpoint
	}
	wsEndpoint = strings.TrimRight(wsEndpoint, "/")
	if err := validateEndpointURL(wsEndpoint, defaultWSEndpoint, "wss"); err != nil {
		return nil, fmt.Errorf("invalid ws_endpoint: %w", err)
	}
	c := &LongConnClient{
		botID:               botID,
		secret:              secret,
		endpoint:            wsEndpoint,
		extraAllowedHost:    extraHostFromEndpoint(wsEndpoint, defaultWSEndpoint),
		handler:             handler,
		streamMaxAge:        defaultStreamMaxAge,
		proactiveChunkDelay: time.Second,
		pendingAcks:         make(map[string]chan wsFrame),
	}
	if botName != "" {
		c.botDisplayName.Store(botName)
	}
	return c, nil
}

// Start connects and runs the long connection loop. It reconnects automatically on failure.
func (c *LongConnClient) Start(ctx context.Context) error {
	logger.Infof(ctx, "[IM] WeCom WebSocket connecting (bot_id=%s)...", c.botID)

	attempts := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		connectedAt := time.Now()
		err := c.connectAndRun(ctx)
		if c.closed.Load() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// If the connection was up for longer than the max backoff window,
		// the disconnect is likely transient — reset so we retry quickly.
		if time.Since(connectedAt) > defaultReconnectMaxDelay {
			attempts = 0
		}

		attempts++
		if defaultMaxReconnectAttempts >= 0 && attempts >= defaultMaxReconnectAttempts {
			return fmt.Errorf("max reconnect attempts reached: %w", err)
		}

		delay := reconnectDelay(attempts)
		logger.Warnf(ctx, "[WeCom] Connection lost (%v), reconnecting in %v (attempt %d)...", err, delay, attempts)

		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Stop gracefully closes the connection.
func (c *LongConnClient) Stop() {
	c.closed.Store(true)
	c.closeConn()
}

// SendReply sends a text reply through the WebSocket connection.
// This is used by the IM service to reply to messages in long connection mode.
func (c *LongConnClient) SendReply(ctx context.Context, incoming *im.IncomingMessage, reply *im.ReplyMessage) error {
	var reqID string
	if incoming.Extra != nil {
		reqID = incoming.Extra["req_id"]
	}
	if reqID == "" {
		return fmt.Errorf("missing req_id in incoming message extra")
	}

	// Generate a unique stream ID for this reply
	streamID := "stream_" + uuid.NewString()

	body := streamReplyBody{MsgType: "stream"}
	body.Stream.ID = streamID
	body.Stream.Finish = true
	body.Stream.Content = reply.Content
	body.Stream.Feedback = feedbackForReply(incoming)

	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal reply body: %w", err)
	}

	frame := wsFrame{
		Cmd:     cmdResponse,
		Headers: map[string]string{"req_id": reqID},
		Body:    bodyBytes,
	}

	err = c.writeJSON(frame)
	logger.Infof(ctx, "[WeCom] Reply frame: chat_type=%s req_id=%s stream_id=%s finish=true feedback=%t bytes=%d sent=%t", incoming.ChatType, reqID, streamID, body.Stream.Feedback != nil, len(reply.Content), err == nil)
	return err
}

const defaultWelcomeContent = "你好！我是知识库问答助手，直接发消息即可提问（支持最近 10 轮多轮对话）。\n\n" +
	"常用指令：\n" +
	"· /clear — 清空对话上下文，开启全新话题\n" +
	"· /stop — 中止当前正在生成的回答\n" +
	"· /search <关键词> — 直接检索知识库原文片段\n" +
	"· /info — 查看当前智能体与挂载的知识库\n" +
	"· /help — 查看完整使用说明\n\n" +
	"提示：群聊中请 @我 提问（发「@我 /clear」清空群上下文）；管理员私聊发送「入库」再发文件（或先发文件再回复「入库」）可将文档存入知识库。"

type welcomeTextBody struct {
	MsgType string `json:"msgtype"`
	Text    struct {
		Content string `json:"content"`
	} `json:"text"`
}

// SetWelcomeProvider installs an optional callback to customize enter_chat
// welcome text per channel / bound agent role.
func (c *LongConnClient) SetWelcomeProvider(fn func(ctx context.Context) string) {
	c.welcomeMu.Lock()
	defer c.welcomeMu.Unlock()
	c.welcomeProvider = fn
}

func (c *LongConnClient) resolveWelcomeContent(ctx context.Context) string {
	c.welcomeMu.RLock()
	fn := c.welcomeProvider
	c.welcomeMu.RUnlock()
	if fn != nil {
		if text := strings.TrimSpace(fn(ctx)); text != "" {
			return text
		}
	}
	return defaultWelcomeContent
}

func (c *LongConnClient) sendWelcomeMsg(ctx context.Context, reqID string) error {
	body := welcomeTextBody{MsgType: "text"}
	body.Text.Content = c.resolveWelcomeContent(ctx)
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal welcome body: %w", err)
	}
	frame := wsFrame{
		Cmd:     cmdWelcome,
		Headers: map[string]string{"req_id": reqID},
		Body:    bodyBytes,
	}
	err = c.writeJSON(frame)
	logger.Infof(ctx, "[WeCom] Welcome frame: req_id=%s bytes=%d sent=%t", reqID, len(body.Text.Content), err == nil)
	return err
}

func (c *LongConnClient) effectiveStreamMaxAge() time.Duration {
	if c.streamMaxAge > 0 {
		return c.streamMaxAge
	}
	return defaultStreamMaxAge
}

func targetChatIDForIncoming(incoming *im.IncomingMessage) string {
	if incoming == nil {
		return ""
	}
	if incoming.ChatType == im.ChatTypeGroup && incoming.ChatID != "" {
		return incoming.ChatID
	}
	return incoming.UserID
}

func wecomChatTypeInt(chatType im.ChatType) int {
	if chatType == im.ChatTypeGroup {
		return 2
	}
	return 1
}

// sendAndWaitAck sends a WebSocket frame carrying req_id and waits for the
// gateway ACK frame matching that req_id.
func (c *LongConnClient) sendAndWaitAck(ctx context.Context, frame wsFrame, timeout time.Duration) (wsFrame, error) {
	if frame.Headers == nil {
		frame.Headers = map[string]string{}
	}
	reqID := frame.Headers["req_id"]
	if reqID == "" {
		reqID = "req_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		frame.Headers["req_id"] = reqID
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ch := make(chan wsFrame, 1)
	c.pendingMu.Lock()
	if c.pendingAcks == nil {
		c.pendingAcks = make(map[string]chan wsFrame)
	}
	c.pendingAcks[reqID] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pendingAcks, reqID)
		c.pendingMu.Unlock()
	}()

	if err := c.writeJSON(frame); err != nil {
		return wsFrame{}, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.ErrCode != 0 {
			return resp, fmt.Errorf("WeCom API error: code=%d msg=%s", resp.ErrCode, resp.ErrMsg)
		}
		return resp, nil
	case <-ctx.Done():
		return wsFrame{}, ctx.Err()
	case <-timer.C:
		return wsFrame{}, fmt.Errorf("timeout waiting for WeCom ack req_id=%s", reqID)
	}
}

func (c *LongConnClient) resolvePendingAck(frame wsFrame) bool {
	if frame.Headers == nil {
		return false
	}
	reqID := frame.Headers["req_id"]
	if reqID == "" {
		return false
	}
	c.pendingMu.Lock()
	ch, ok := c.pendingAcks[reqID]
	c.pendingMu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- frame:
	default:
	}
	return true
}

// splitUTF8ByBytes splits text into UTF-8 chunks each at most maxBytes bytes,
// preferring line boundaries and falling back to rune boundaries for long lines.
func splitUTF8ByBytes(text string, maxBytes int) []string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return []string{text}
	}
	var parts []string
	var buf strings.Builder
	flushBuf := func() {
		if buf.Len() > 0 {
			parts = append(parts, buf.String())
			buf.Reset()
		}
	}
	for len(text) > 0 {
		lineEnd := strings.IndexByte(text, '\n')
		var line string
		if lineEnd >= 0 {
			line = text[:lineEnd+1]
			text = text[lineEnd+1:]
		} else {
			line = text
			text = ""
		}
		if len(line) <= maxBytes {
			if buf.Len() > 0 && buf.Len()+len(line) > maxBytes {
				flushBuf()
			}
			buf.WriteString(line)
			continue
		}
		// Single line exceeds maxBytes: split on UTF-8 rune boundaries.
		flushBuf()
		for len(line) > 0 {
			if len(line) <= maxBytes {
				buf.WriteString(line)
				break
			}
			cut := maxBytes
			for cut > 0 && !utf8.RuneStart(line[cut]) {
				cut--
			}
			if cut == 0 {
				_, size := utf8.DecodeRuneInString(line)
				cut = size
			}
			parts = append(parts, line[:cut])
			line = line[cut:]
		}
	}
	flushBuf()
	if len(parts) == 0 {
		return []string{""}
	}
	return parts
}

// SendProactiveMarkdown pushes a Markdown message via aibot_send_msg, splitting
// content cleanly at UTF-8 byte boundaries when it exceeds 16KB.
func (c *LongConnClient) SendProactiveMarkdown(ctx context.Context, chatID string, chatType im.ChatType, content string) error {
	if strings.TrimSpace(chatID) == "" {
		return fmt.Errorf("missing target chatid for proactive markdown send")
	}
	chunks := splitUTF8ByBytes(content, proactiveMaxChunkBytes)
	chatTypeInt := wecomChatTypeInt(chatType)

	c.proactiveMu.Lock()
	defer c.proactiveMu.Unlock()

	for idx, part := range chunks {
		if idx > 0 && c.proactiveChunkDelay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.proactiveChunkDelay):
			}
		}
		payload := map[string]any{
			"chatid":    chatID,
			"chat_type": chatTypeInt,
			"msgtype":   "markdown",
			"markdown":  map[string]string{"content": part},
		}
		bodyBytes, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("marshal proactive markdown: %w", err)
		}
		reqID := "push_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		frame := wsFrame{
			Cmd:     cmdSendMsg,
			Headers: map[string]string{"req_id": reqID},
			Body:    bodyBytes,
		}
		if err := c.writeJSON(frame); err != nil {
			return fmt.Errorf("send proactive markdown chunk %d/%d: %w", idx+1, len(chunks), err)
		}
		logger.Infof(ctx, "[WeCom] Proactive markdown sent: chat=%s type=%s chunk=%d/%d bytes=%d",
			chatID, chatType, idx+1, len(chunks), len(part))
	}
	return nil
}

// UploadMediaFile uploads binary media using WeCom's 3-stage chunked long-connection
// protocol (init -> chunk -> finish) and returns the temporary media_id.
func (c *LongConnClient) UploadMediaFile(ctx context.Context, fileName string, data []byte, mediaType string) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("cannot upload empty media file")
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = "report.md"
	}
	if strings.TrimSpace(mediaType) == "" {
		mediaType = "file"
	}
	totalSize := len(data)
	totalChunks := (totalSize + uploadMediaChunkSize - 1) / uploadMediaChunkSize
	sum := md5.Sum(data)
	md5Hex := hex.EncodeToString(sum[:])

	c.proactiveMu.Lock()
	defer c.proactiveMu.Unlock()

	initBody, _ := json.Marshal(map[string]any{
		"type":         mediaType,
		"filename":     fileName,
		"total_size":   totalSize,
		"total_chunks": totalChunks,
		"md5":          md5Hex,
	})
	initResp, err := c.sendAndWaitAck(ctx, wsFrame{
		Cmd:     cmdUploadMediaInit,
		Headers: map[string]string{"req_id": "up_init_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]},
		Body:    initBody,
	}, 30*time.Second)
	if err != nil {
		return "", fmt.Errorf("upload media init: %w", err)
	}
	uploadID := extractStringField(initResp.Body, "upload_id")
	if uploadID == "" {
		return "", fmt.Errorf("upload media init missing upload_id: %s", string(initResp.Body))
	}

	for idx := 0; idx < totalChunks; idx++ {
		start := idx * uploadMediaChunkSize
		end := start + uploadMediaChunkSize
		if end > totalSize {
			end = totalSize
		}
		chunkBody, _ := json.Marshal(map[string]any{
			"upload_id":   uploadID,
			"chunk_index": idx,
			"base64_data": base64.StdEncoding.EncodeToString(data[start:end]),
		})
		if _, err := c.sendAndWaitAck(ctx, wsFrame{
			Cmd:     cmdUploadMediaChunk,
			Headers: map[string]string{"req_id": fmt.Sprintf("up_chk_%d_%s", idx, strings.ReplaceAll(uuid.NewString(), "-", "")[:8])},
			Body:    chunkBody,
		}, 30*time.Second); err != nil {
			return "", fmt.Errorf("upload media chunk %d/%d: %w", idx+1, totalChunks, err)
		}
	}

	finBody, _ := json.Marshal(map[string]any{"upload_id": uploadID})
	finResp, err := c.sendAndWaitAck(ctx, wsFrame{
		Cmd:     cmdUploadMediaFinish,
		Headers: map[string]string{"req_id": "up_fin_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]},
		Body:    finBody,
	}, 30*time.Second)
	if err != nil {
		return "", fmt.Errorf("upload media finish: %w", err)
	}
	mediaID := extractStringField(finResp.Body, "media_id")
	if mediaID == "" {
		return "", fmt.Errorf("upload media finish missing media_id: %s", string(finResp.Body))
	}
	logger.Infof(ctx, "[WeCom] Uploaded media file: name=%s bytes=%d chunks=%d", fileName, totalSize, totalChunks)
	return mediaID, nil
}

func extractStringField(raw json.RawMessage, key string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	if v, ok := m[key].(string); ok && v != "" {
		return v
	}
	if body, ok := m["body"].(map[string]any); ok {
		if v, ok := body[key].(string); ok {
			return v
		}
	}
	return ""
}

// SendProactiveFile uploads a file and delivers it via aibot_send_msg (msgtype=file).
func (c *LongConnClient) SendProactiveFile(ctx context.Context, chatID string, chatType im.ChatType, fileName string, data []byte) error {
	if strings.TrimSpace(chatID) == "" {
		return fmt.Errorf("missing target chatid for proactive file send")
	}
	mediaID, err := c.UploadMediaFile(ctx, fileName, data, "file")
	if err != nil {
		return err
	}
	c.proactiveMu.Lock()
	defer c.proactiveMu.Unlock()

	body, err := json.Marshal(map[string]any{
		"chatid":    chatID,
		"chat_type": wecomChatTypeInt(chatType),
		"msgtype":   "file",
		"file":      map[string]string{"media_id": mediaID},
	})
	if err != nil {
		return fmt.Errorf("marshal proactive file: %w", err)
	}
	_, err = c.sendAndWaitAck(ctx, wsFrame{
		Cmd:     cmdSendMsg,
		Headers: map[string]string{"req_id": "file_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]},
		Body:    body,
	}, 20*time.Second)
	if err != nil {
		return fmt.Errorf("send proactive file: %w", err)
	}
	logger.Infof(ctx, "[WeCom] Proactive file sent: chat=%s type=%s name=%s bytes=%d", chatID, chatType, fileName, len(data))
	return nil
}

// ──────────────────────────────────────────────────────────────────────
// Streaming support: send answer chunks over WebSocket in real-time
// ──────────────────────────────────────────────────────────────────────

// StartStream begins a streaming reply session.
// Returns a stream ID that must be used in subsequent chunk/end calls.
func (c *LongConnClient) StartStream(ctx context.Context, incoming *im.IncomingMessage) (string, error) {
	if incoming.Extra == nil || incoming.Extra["req_id"] == "" {
		return "", fmt.Errorf("missing req_id in incoming message extra")
	}
	streamID := "stream_" + uuid.NewString()

	// Initialize the accumulation buffer for this stream
	c.streamBufsMu.Lock()
	if c.streamBufs == nil {
		c.streamBufs = make(map[string]*streamSession)
	}
	c.streamBufs[streamID] = &streamSession{startedAt: time.Now()}
	c.streamBufsMu.Unlock()

	// Establish the reply immediately: WeCom only accepts feedback metadata on
	// the first reply. IDs must also remain unique across reconnects/restarts.
	if err := c.sendStreamFrame(incoming, streamID, "正在处理，请稍候…", false); err != nil {
		c.streamBufsMu.Lock()
		delete(c.streamBufs, streamID)
		c.streamBufsMu.Unlock()
		return "", err
	}
	logger.Infof(ctx, "[WeCom] Stream opened: chat_type=%s req_id=%s stream_id=%s feedback=%t", incoming.ChatType, incoming.Extra["req_id"], streamID, feedbackForReply(incoming) != nil)
	return streamID, nil
}

// UpdateStreamContent replaces the user-visible stream text (WeCom replace protocol).
// Near WeCom's 10-minute bubble ceiling (default 9 min), it proactively seals the
// bubble with finish=true so EndStream delivers the final result via aibot_send_msg.
func (c *LongConnClient) UpdateStreamContent(ctx context.Context, incoming *im.IncomingMessage, streamID string, fullContent string) error {
	if fullContent == "" {
		return nil
	}

	c.streamBufsMu.Lock()
	sess, ok := c.streamBufs[streamID]
	if !ok {
		c.streamBufsMu.Unlock()
		return fmt.Errorf("unknown stream ID: %s", streamID)
	}
	sess.buf.Reset()
	sess.buf.WriteString(fullContent)
	if sess.sealed {
		c.streamBufsMu.Unlock()
		return nil
	}
	if time.Since(sess.startedAt) >= c.effectiveStreamMaxAge() {
		sess.sealed = true
		c.streamBufsMu.Unlock()
		logger.Infof(ctx, "[WeCom] Sealing stream %s at %v; final reply will use proactive push", streamID, c.effectiveStreamMaxAge())
		return c.sendStreamFrame(incoming, streamID, fullContent+streamSealNotice, true)
	}
	c.streamBufsMu.Unlock()

	return c.sendStreamFrame(incoming, streamID, fullContent, false)
}

// FinalizeStream replaces the display with answer-only content before the stream ends.
// If the stream is already sealed or past the 9-minute threshold, it defers delivery
// to EndStream's proactive push path.
func (c *LongConnClient) FinalizeStream(ctx context.Context, incoming *im.IncomingMessage, streamID string, finalContent string) error {
	if finalContent == "" {
		return nil
	}

	c.streamBufsMu.Lock()
	sess, ok := c.streamBufs[streamID]
	if !ok {
		c.streamBufsMu.Unlock()
		return fmt.Errorf("unknown stream ID: %s", streamID)
	}
	sess.buf.Reset()
	sess.buf.WriteString(finalContent)
	if sess.sealed || time.Since(sess.startedAt) >= c.effectiveStreamMaxAge() {
		sess.sealed = true
		c.streamBufsMu.Unlock()
		return nil
	}
	c.streamBufsMu.Unlock()

	return c.sendStreamFrame(incoming, streamID, finalContent, false)
}

// SendStreamChunk is deprecated; kept as an alias for UpdateStreamContent.
func (c *LongConnClient) SendStreamChunk(ctx context.Context, incoming *im.IncomingMessage, streamID string, content string) error {
	return c.UpdateStreamContent(ctx, incoming, streamID, content)
}

// EndStream sends the final frame with the full accumulated content and cleans up.
// If the stream exceeded the 9-minute seal threshold or final frame retries fail,
// it delivers the final content proactively via aibot_send_msg.
func (c *LongConnClient) EndStream(ctx context.Context, incoming *im.IncomingMessage, streamID string) error {
	c.streamBufsMu.Lock()
	sess, ok := c.streamBufs[streamID]
	var fullContent string
	var needProactive bool
	if ok {
		fullContent = sess.buf.String()
		needProactive = sess.sealed || time.Since(sess.startedAt) >= c.effectiveStreamMaxAge()
		delete(c.streamBufs, streamID)
	}
	c.streamBufsMu.Unlock()

	if needProactive {
		target := targetChatIDForIncoming(incoming)
		if target != "" {
			return c.SendProactiveMarkdown(ctx, target, incoming.ChatType, fullContent)
		}
		return fmt.Errorf("stream %s sealed without target chatid for proactive push", streamID)
	}

	err := c.sendStreamFrame(incoming, streamID, fullContent, true)
	if err == nil {
		return nil
	}

	// Retry up to 3 times with short delays to ride out a reconnection window.
	for i := 0; i < 3; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if retryErr := c.sendStreamFrame(incoming, streamID, fullContent, true); retryErr == nil {
			return nil
		}
	}

	// Last-resort fallback: push the final answer proactively so it is never lost.
	if target := targetChatIDForIncoming(incoming); target != "" && fullContent != "" {
		if pushErr := c.SendProactiveMarkdown(ctx, target, incoming.ChatType, fullContent); pushErr == nil {
			logger.Infof(ctx, "[WeCom] EndStream fell back to proactive push successfully: stream_id=%s", streamID)
			return nil
		}
	}
	return err
}

func (c *LongConnClient) sendStreamFrame(incoming *im.IncomingMessage, streamID, content string, finish bool) error {
	var reqID string
	if incoming.Extra != nil {
		reqID = incoming.Extra["req_id"]
	}
	if reqID == "" {
		return fmt.Errorf("missing req_id in incoming message extra")
	}

	body := streamReplyBody{MsgType: "stream"}
	body.Stream.ID = streamID
	body.Stream.Finish = finish
	body.Stream.Content = content
	// The first frame must carry the ID. Keep it stable on all replacements.
	body.Stream.Feedback = feedbackForReply(incoming)

	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal stream body: %w", err)
	}

	frame := wsFrame{
		Cmd:     cmdResponse,
		Headers: map[string]string{"req_id": reqID},
		Body:    bodyBytes,
	}

	err = c.writeJSON(frame)
	if finish {
		logger.Infof(context.Background(), "[WeCom] Stream finished: chat_type=%s req_id=%s stream_id=%s feedback=%t bytes=%d sent=%t", incoming.ChatType, reqID, streamID, body.Stream.Feedback != nil, len(content), err == nil)
	}
	return err
}

func (c *LongConnClient) connectAndRun(ctx context.Context) error {
	dialer := *ws.DefaultDialer
	dialer.NetDialContext = secutils.SSRFSafeDialContext
	conn, _, err := dialer.DialContext(ctx, c.endpoint, nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()

	defer func() {
		c.closeConnIf(conn)
		// NOTE: streamBufs is intentionally NOT cleared on reconnect.
		// Active streams survive reconnections — the WeCom replace-based
		// protocol means the next UpdateStreamContent will resend the full
		// accumulated content on the new connection. EndStream always
		// cleans up the buffer, so there is no memory leak.
	}()

	// A Stop() that lands between the dial and the assignment above finds no
	// connection to close, so re-check here to avoid running a receive loop
	// that nobody will tear down until the read deadline expires.
	if c.closed.Load() {
		return fmt.Errorf("client stopped")
	}

	// Authenticate
	if err := c.authenticate(ctx); err != nil {
		return fmt.Errorf("authenticate: %w", err)
	}

	logger.Infof(ctx, "[IM] WeCom WebSocket connected successfully (bot_id=%s)", c.botID)

	// Start heartbeat
	heartbeatCtx, heartbeatCancel := context.WithCancel(ctx)
	defer heartbeatCancel()
	go c.heartbeatLoop(heartbeatCtx, conn)

	// Message receive loop with read deadline.
	// The deadline is reset on every successful read; if no message arrives
	// within readTimeout (including heartbeat pong frames), the connection
	// is considered dead and we fall through to reconnect.
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		_, message, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("read message: %w", err)
		}

		var frame wsFrame
		if err := json.Unmarshal(message, &frame); err != nil {
			logger.Warnf(ctx, "[WeCom] Failed to unmarshal frame: %v", err)
			continue
		}

		switch frame.Cmd {
		case cmdMsgCallback, cmdEventCallback:
			// Detach from connection ctx so in-flight messages survive reconnects.
			go c.handleCallback(context.WithoutCancel(ctx), conn, frame)
		default:
			if c.resolvePendingAck(frame) {
				continue
			}
			// A successful socket write is not a successful platform delivery.
			// Keep platform rejections visible without logging answer bodies.
			if frame.ErrCode != 0 {
				logger.Warnf(ctx, "[WeCom] Platform rejected frame: cmd=%s req_id=%s code=%d error=%s", frame.Cmd, frame.Headers["req_id"], frame.ErrCode, frame.ErrMsg)
			} else if reqID := frame.Headers["req_id"]; reqID != "" && !strings.HasPrefix(reqID, cmdPing+"_") {
				logger.Infof(ctx, "[WeCom] Platform response: cmd=%s req_id=%s code=0", frame.Cmd, reqID)
			}
		}
	}
}

func (c *LongConnClient) authenticate(ctx context.Context) error {
	authBody, _ := json.Marshal(map[string]string{
		"bot_id": c.botID,
		"secret": c.secret,
	})

	reqID := fmt.Sprintf("%s_%d", cmdSubscribe, time.Now().UnixNano())
	frame := wsFrame{
		Cmd:     cmdSubscribe,
		Headers: map[string]string{"req_id": reqID},
		Body:    authBody,
	}

	if err := c.writeJSON(frame); err != nil {
		return fmt.Errorf("send subscribe: %w", err)
	}

	// Read auth response
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("connection closed")
	}

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, msg, err := conn.ReadMessage()
	_ = conn.SetReadDeadline(time.Time{}) // clear deadline
	if err != nil {
		return fmt.Errorf("read auth response: %w", err)
	}

	var resp wsFrame
	if err := json.Unmarshal(msg, &resp); err != nil {
		return fmt.Errorf("unmarshal auth response: %w", err)
	}

	if resp.ErrCode != 0 {
		return fmt.Errorf("auth failed: code=%d msg=%s", resp.ErrCode, resp.ErrMsg)
	}

	return nil
}

func (c *LongConnClient) heartbeatLoop(ctx context.Context, conn *ws.Conn) {
	ticker := time.NewTicker(defaultHeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reqID := fmt.Sprintf("%s_%d", cmdPing, time.Now().UnixNano())
			frame := wsFrame{
				Cmd:     cmdPing,
				Headers: map[string]string{"req_id": reqID},
			}
			if err := c.writeJSON(frame); err != nil {
				logger.Warnf(ctx, "[WeCom] Heartbeat failed: %v, closing connection to trigger reconnect", err)
				c.closeConnIf(conn)
				return
			}
		}
	}
}

func (c *LongConnClient) handleCallback(ctx context.Context, conn *ws.Conn, frame wsFrame) {
	var msg botMessage
	if err := json.Unmarshal(frame.Body, &msg); err != nil {
		logger.Warnf(ctx, "[WeCom] Failed to unmarshal callback body: %v", err)
		return
	}

	logger.Debugf(ctx, "[WeCom] Parsed message: msgid=%s msgtype=%s from=%s chattype=%s text_len=%d has_image=%t has_file=%t voice_len=%d mixed_items=%d",
		msg.MsgID, msg.MsgType, msg.From.UserID, msg.ChatType,
		len(msg.Text.Content), msg.Image.URL != "", msg.File.URL != "", len(msg.Voice.Content), len(msg.Mixed.MsgItem))

	// Handle server-side events (e.g. disconnected_event) before normal messages.
	if msg.MsgType == "event" {
		switch msg.Event.EventType {
		case "disconnected_event":
			logger.Warnf(ctx, "[WeCom] Server sent disconnected_event, closing connection to trigger reconnect")
			c.closeConnIf(conn)
		case "feedback_event":
			if msg.Event.Feedback == nil || c.handler == nil || (msg.AiBotID != "" && msg.AiBotID != c.botID) {
				logger.Warnf(ctx, "[WeCom] Invalid feedback callback")
				return
			}
			msg.Event.Feedback.CreatedAt = msg.CreateTime
			incoming := &im.IncomingMessage{
				Platform: im.PlatformWeCom, MessageID: msg.MsgID, UserID: msg.From.UserID,
				ChatID: msg.ChatID, Feedback: msg.Event.Feedback,
			}
			// Feedback events have no visible response; never enter the QA pipeline.
			if err := c.handler(ctx, incoming); err != nil {
				logger.Errorf(ctx, "[WeCom] Feedback callback failed: %v", err)
			}
		case "enter_chat":
			reqID := ""
			if frame.Headers != nil {
				reqID = frame.Headers["req_id"]
			}
			if reqID == "" {
				logger.Warnf(ctx, "[WeCom] enter_chat event missing req_id")
				return
			}
			if err := c.sendWelcomeMsg(ctx, reqID); err != nil {
				logger.Warnf(ctx, "[WeCom] Failed to send welcome message: %v", err)
			}
		default:
			logger.Infof(ctx, "[WeCom] Ignoring event type: %s", msg.Event.EventType)
		}
		return
	}

	chatType := im.ChatTypeDirect
	chatID := ""
	isGroup := msg.ChatType == "group"
	if isGroup {
		chatType = im.ChatTypeGroup
		chatID = msg.ChatID
	}

	// Preserve req_id in Extra for reply routing
	reqID := ""
	if frame.Headers != nil {
		reqID = frame.Headers["req_id"]
	}

	var incoming *im.IncomingMessage

	switch msg.MsgType {
	case "text":
		// WeCom does not strip @mention in group chat; strip it so slash
		// commands (/stop, /clear) are recognized.
		textContent := msg.Text.Content
		if isGroup {
			textContent = c.stripAtMention(textContent)
		}
		incoming = &im.IncomingMessage{
			Platform:    im.PlatformWeCom,
			MessageType: im.MessageTypeText,
			UserID:      msg.From.UserID,
			UserName:    msg.From.UserID,
			ChatID:      chatID,
			ChatType:    chatType,
			Content:     strings.TrimSpace(textContent),
			MessageID:   msg.MsgID,
			Extra:       map[string]string{"req_id": reqID},
		}

	case "voice":
		// WeCom returns speech-to-text content directly — treat as text query
		if msg.Voice.Content == "" {
			logger.Infof(ctx, "[WeCom] Ignoring voice message with empty content")
			return
		}
		incoming = &im.IncomingMessage{
			Platform:    im.PlatformWeCom,
			MessageType: im.MessageTypeText,
			UserID:      msg.From.UserID,
			UserName:    msg.From.UserID,
			ChatID:      chatID,
			ChatType:    chatType,
			Content:     strings.TrimSpace(msg.Voice.Content),
			MessageID:   msg.MsgID,
			Extra:       map[string]string{"req_id": reqID},
		}

	case "image":
		if msg.Image.URL == "" {
			logger.Infof(ctx, "[WeCom] Ignoring image message with empty URL")
			return
		}
		incoming = &im.IncomingMessage{
			Platform:    im.PlatformWeCom,
			MessageType: im.MessageTypeImage,
			UserID:      msg.From.UserID,
			UserName:    msg.From.UserID,
			ChatID:      chatID,
			ChatType:    chatType,
			MessageID:   msg.MsgID,
			FileKey:     msg.Image.URL, // store encrypted URL in FileKey
			FileName:    msg.MsgID + ".png",
			Extra:       map[string]string{"req_id": reqID, "aes_key": msg.Image.AESKey},
		}

	case "file":
		if msg.File.URL == "" {
			logger.Infof(ctx, "[WeCom] Ignoring file message with empty URL")
			return
		}
		incoming = &im.IncomingMessage{
			Platform:    im.PlatformWeCom,
			MessageType: im.MessageTypeFile,
			UserID:      msg.From.UserID,
			UserName:    msg.From.UserID,
			ChatID:      chatID,
			ChatType:    chatType,
			MessageID:   msg.MsgID,
			FileKey:     msg.File.URL, // store encrypted URL in FileKey
			FileName:    msg.MsgID,    // WeCom doesn't provide file name directly
			Extra:       map[string]string{"req_id": reqID, "aes_key": msg.File.AESKey},
		}

	case "mixed":
		// Extract text parts for QA content, and detect if any images are present
		incoming = c.convertMixedMessage(&msg, chatID, chatType, reqID)
		if incoming == nil {
			logger.Infof(ctx, "[WeCom] Ignoring empty mixed message")
			return
		}

	default:
		logger.Infof(ctx, "[WeCom] Ignoring unsupported message type: %s", msg.MsgType)
		return
	}

	// Populate quote context if the incoming message has a quoted/replied message.
	if incoming != nil && msg.Quote != nil {
		incoming.Quote = buildQuotedMessage(msg.Quote, msg.AiBotID)
		if incoming.Quote != nil {
			logger.Infof(ctx, "[WeCom] Quote detected: msgid=%s sender=%s is_bot=%v content_len=%d non_text_type=%s",
				msg.Quote.MsgID, msg.Quote.From.UserID, incoming.Quote.IsBotMessage, len(incoming.Quote.Content), incoming.Quote.NonTextType)
			// Debug: log raw IDs for bot identity verification during initial rollout
			logger.Debugf(ctx, "[WeCom] Quote identity debug: quote.from.userid=%q quote.aibotid=%q msg.aibotid=%q",
				msg.Quote.From.UserID, msg.Quote.AiBotID, msg.AiBotID)
		}
	}

	if err := c.handler(ctx, incoming); err != nil {
		logger.Errorf(ctx, "[WeCom] Handle message error: %v", err)
	}
}

// convertMixedMessage converts a WeCom mixed (text+image) message.
// When the message contains both text and images, the first image is kept as
// the QA attachment and the text is preserved as its caption — the IM service
// treats a captioned image exactly like a standalone image message, so the
// model sees the image and the user's question together. Text-only and
// image-only messages keep their previous behavior.
func (c *LongConnClient) convertMixedMessage(msg *botMessage, chatID string, chatType im.ChatType, reqID string) *im.IncomingMessage {
	isGroup := chatType == im.ChatTypeGroup
	var textParts []string
	var firstImageURL string
	var firstImageAESKey string
	imageCount := 0

	for _, item := range msg.Mixed.MsgItem {
		switch item.MsgType {
		case "text":
			t := strings.TrimSpace(item.Text.Content)
			if isGroup {
				t = c.stripAtMention(t)
			}
			if t != "" {
				textParts = append(textParts, t)
			}
		case "image":
			imageCount++
			if firstImageURL == "" && item.Image.URL != "" {
				firstImageURL = item.Image.URL
				firstImageAESKey = item.Image.AESKey
			}
		}
	}

	// Text plus image(s): image as attachment, text as caption. Downstream,
	// prepareIMAttachments downloads the image and fileMessageQAContent keeps
	// msg.Content as the query, so dropping the image here would silently
	// blind the model for the most common mixed-message shape ("这是什么？" + screenshot).
	if firstImageURL != "" || (imageCount > 0 && len(textParts) > 0) {
		incoming := &im.IncomingMessage{
			Platform:    im.PlatformWeCom,
			MessageType: im.MessageTypeImage,
			UserID:      msg.From.UserID,
			UserName:    msg.From.UserID,
			ChatID:      chatID,
			ChatType:    chatType,
			MessageID:   msg.MsgID,
			FileKey:     firstImageURL,
			FileName:    msg.MsgID + ".png",
			Extra:       map[string]string{"req_id": reqID, "aes_key": firstImageAESKey, "image_count": fmt.Sprint(imageCount)},
		}
		if len(textParts) > 0 {
			incoming.Content = strings.Join(textParts, "\n")
		}
		return incoming
	}

	// Text only, treat as text message (QA query)
	if len(textParts) > 0 {
		return &im.IncomingMessage{
			Platform:    im.PlatformWeCom,
			MessageType: im.MessageTypeText,
			UserID:      msg.From.UserID,
			UserName:    msg.From.UserID,
			ChatID:      chatID,
			ChatType:    chatType,
			Content:     strings.Join(textParts, "\n"),
			MessageID:   msg.MsgID,
			Extra:       map[string]string{"req_id": reqID},
		}
	}
	return nil
}

// closeConn forcibly closes the active WebSocket, which unblocks any pending
// ReadMessage call in the receive loop and triggers a reconnection.
//
// c.mu is released before Close because closing a TLS connection writes a
// close_notify alert and can block for seconds on a stalled peer. Holding c.mu
// across that write stalls Stop(), and the IM service tears channels down while
// holding its own channel-map lock, so the delay spreads to every other channel
// operation in the process.
func (c *LongConnClient) closeConn() {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// closeConnIf closes conn only while it is still the active connection.
// Callers bound to a single connection generation — the heartbeat loop and the
// detached callback handlers — must use this instead of closeConn: their
// goroutines can outlive the connection that spawned them, and an unconditional
// close would tear down a healthy connection opened by a later reconnect.
func (c *LongConnClient) closeConnIf(conn *ws.Conn) {
	if conn == nil {
		return
	}
	c.mu.Lock()
	active := c.conn == conn
	if active {
		c.conn = nil
	}
	c.mu.Unlock()
	if active {
		_ = conn.Close()
	}
}

// stripAtMentionBasic removes a leading "@Name" prefix from group chat content.
// Strategies: double-space split → heuristic (space + "/" or CJK) → first @word.
// Used directly by the webhook adapter (stateless) and as the base for
// LongConnClient.stripAtMention (stateful).
func stripAtMentionBasic(content string) string {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "@") {
		return content
	}
	// Some WeCom clients insert two spaces between @mention and user text.
	if idx := strings.Index(content, "  "); idx > 0 {
		return strings.TrimSpace(content[idx+2:])
	}
	// If the first @token already contains non-ASCII characters (e.g. Chinese
	// bot name "@小济 R5设备路径 怎么刷新?"), stop at the first space/U+2005 so an
	// ASCII-prefixed query ("R5...") is never swallowed as part of the bot name.
	if firstSpace := strings.IndexAny(content, " \u2005"); firstSpace > 1 {
		token := content[1:firstSpace]
		for i := 0; i < len(token); i++ {
			if token[i] >= 0x80 {
				_, size := utf8.DecodeRuneInString(content[firstSpace:])
				return strings.TrimSpace(content[firstSpace+size:])
			}
		}
	}
	// Heuristic: bot names are ASCII words; user content starts with "/"
	// or non-ASCII (CJK). Scan for the transition.
	for i := 1; i < len(content); i++ {
		if content[i] == ' ' && i+1 < len(content) {
			if next := content[i+1]; next == '/' || next >= 0x80 {
				return strings.TrimSpace(content[i+1:])
			}
		}
	}
	// Fallback: strip first @word.
	if idx := strings.IndexAny(content, " \u2005"); idx > 0 {
		_, size := utf8.DecodeRuneInString(content[idx:])
		return strings.TrimSpace(content[idx+size:])
	}
	return content
}

// stripAtMention removes the leading "@BotName" prefix from group chat messages.
// Bot names may contain spaces (e.g., "WeKnora Bot"), so this adds two strategies
// on top of stripAtMentionBasic: (1) double-space split with bot-name learning,
// (2) cached/configured bot name prefix match.
// Concurrent calls are safe; atomic.Value races are benign (same bot name).
func (c *LongConnClient) stripAtMention(content string) string {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "@") {
		return content
	}

	// Strategy 1: double-space separator. Learn bot name on first occurrence
	// (skip if already cached to avoid false positives from user double-spaces).
	if idx := strings.Index(content, "  "); idx > 0 {
		botName := content[1:idx] // between "@" and "  "
		if cached, _ := c.botDisplayName.Load().(string); cached == "" && botName != "" {
			c.botDisplayName.Store(botName)
		}
		return strings.TrimSpace(content[idx+2:])
	}

	// Strategy 2: cached/configured bot name with word-boundary check.
	if name, _ := c.botDisplayName.Load().(string); name != "" {
		prefix := "@" + name
		if strings.HasPrefix(content, prefix) {
			rest := content[len(prefix):]
			if rest == "" || rest[0] == ' ' || strings.HasPrefix(rest, "\u2005") {
				return strings.TrimSpace(strings.TrimPrefix(rest, "\u2005"))
			}
		}
	}

	// Strategy 3: delegate to stateless helper (heuristic scan + first-@word fallback).
	return stripAtMentionBasic(content)
}

func (c *LongConnClient) writeJSON(v interface{}) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return fmt.Errorf("connection closed")
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return c.conn.WriteJSON(v)
}

func reconnectDelay(attempt int) time.Duration {
	if attempt < 1 {
		return defaultReconnectBaseDelay
	}
	// Cap the exponent to avoid int64 overflow: base (1e9 ns) * 2^shift
	// overflows when shift ≥ 34, producing a negative duration that would
	// bypass the max-delay check and cause a busy reconnect loop.
	// Any shift ≥ 5 already exceeds the 30s max, so 30 is a safe ceiling.
	shift := attempt - 1
	if shift > 30 {
		return defaultReconnectMaxDelay
	}
	delay := defaultReconnectBaseDelay * (1 << shift)
	if delay > defaultReconnectMaxDelay {
		delay = defaultReconnectMaxDelay
	}
	return delay
}
