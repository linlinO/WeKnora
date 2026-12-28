package wecom

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/im"
	ws "github.com/gorilla/websocket"
)

func setupTestWSClient(t *testing.T, handler func(conn *ws.Conn, frame wsFrame)) (*LongConnClient, func()) {
	t.Helper()
	upgrader := ws.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var f wsFrame
			if json.Unmarshal(raw, &f) != nil {
				continue
			}
			if handler != nil {
				handler(conn, f)
			}
		}
	}))
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialConn, _, err := ws.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("dial test ws: %v", err)
	}
	cli := &LongConnClient{
		botID:               "bot1",
		secret:              "sec1",
		endpoint:            wsURL,
		conn:                dialConn,
		streamMaxAge:        defaultStreamMaxAge,
		proactiveChunkDelay: 0,
		pendingAcks:         make(map[string]chan wsFrame),
	}
	// Run a lightweight reader loop matching connectAndRun's ACK dispatch.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, raw, err := dialConn.ReadMessage()
			if err != nil {
				return
			}
			var f wsFrame
			if json.Unmarshal(raw, &f) == nil {
				cli.resolvePendingAck(f)
			}
		}
	}()
	cleanup := func() {
		_ = dialConn.Close()
		<-done
		srv.Close()
	}
	return cli, cleanup
}

func TestStreamSealAndProactivePush(t *testing.T) {
	var mu sync.Mutex
	var frames []wsFrame
	cli, cleanup := setupTestWSClient(t, func(_ *ws.Conn, f wsFrame) {
		mu.Lock()
		frames = append(frames, f)
		mu.Unlock()
	})
	defer cleanup()

	cli.streamMaxAge = 20 * time.Millisecond
	incoming := &im.IncomingMessage{
		Platform: im.PlatformWeCom,
		ChatType: im.ChatTypeGroup,
		ChatID:   "grp_123",
		UserID:   "u1",
		Extra:    map[string]string{"req_id": "req_1"},
	}

	sid, err := cli.StartStream(context.Background(), incoming)
	if err != nil {
		t.Fatalf("StartStream: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	if err := cli.UpdateStreamContent(context.Background(), incoming, sid, "部分进度"); err != nil {
		t.Fatalf("UpdateStreamContent seal: %v", err)
	}
	if err := cli.FinalizeStream(context.Background(), incoming, sid, "最终排查结论"); err != nil {
		t.Fatalf("FinalizeStream after seal: %v", err)
	}
	if err := cli.EndStream(context.Background(), incoming, sid); err != nil {
		t.Fatalf("EndStream proactive: %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()

	var sawSeal, sawProactive bool
	for _, f := range frames {
		if f.Cmd == cmdResponse {
			var b streamReplyBody
			_ = json.Unmarshal(f.Body, &b)
			if b.Stream.Finish && strings.Contains(b.Stream.Content, "10 分钟刷新上限") {
				sawSeal = true
			}
		}
		if f.Cmd == cmdSendMsg {
			var b map[string]any
			_ = json.Unmarshal(f.Body, &b)
			if b["chatid"] == "grp_123" && b["chat_type"] == float64(2) && b["msgtype"] == "markdown" {
				md := b["markdown"].(map[string]any)
				if md["content"] == "最终排查结论" {
					sawProactive = true
				}
			}
		}
	}
	if !sawSeal {
		t.Fatalf("expected seal frame with finish=true, got frames=%+v", frames)
	}
	if !sawProactive {
		t.Fatalf("expected proactive aibot_send_msg markdown frame, got frames=%+v", frames)
	}
}

func TestUploadMediaAndSendProactiveFile(t *testing.T) {
	var mu sync.Mutex
	var cmds []string
	var chunkCount int
	cli, cleanup := setupTestWSClient(t, func(conn *ws.Conn, f wsFrame) {
		mu.Lock()
		cmds = append(cmds, f.Cmd)
		if f.Cmd == cmdUploadMediaChunk {
			chunkCount++
		}
		mu.Unlock()
		resp := wsFrame{Cmd: f.Cmd, Headers: map[string]string{"req_id": f.Headers["req_id"]}, ErrCode: 0}
		switch f.Cmd {
		case cmdUploadMediaInit:
			resp.Body = json.RawMessage(`{"upload_id":"up_001"}`)
		case cmdUploadMediaFinish:
			resp.Body = json.RawMessage(`{"media_id":"media_999"}`)
		}
		_ = conn.WriteJSON(resp)
	})
	defer cleanup()

	// >512KB payload triggers 2 chunks.
	payload := make([]byte, uploadMediaChunkSize+128)
	for i := range payload {
		payload[i] = 'a'
	}
	if err := cli.SendProactiveFile(context.Background(), "grp_file", im.ChatTypeGroup, "report.docx", payload); err != nil {
		t.Fatalf("SendProactiveFile: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if chunkCount != 2 {
		t.Fatalf("expected 2 uploaded chunks, got %d", chunkCount)
	}
	if len(cmds) != 5 || cmds[0] != cmdUploadMediaInit || cmds[3] != cmdUploadMediaFinish || cmds[4] != cmdSendMsg {
		t.Fatalf("unexpected command sequence: %v", cmds)
	}
}

func TestSplitUTF8ByBytesAndWelcomeProvider(t *testing.T) {
	// Ensure multi-byte Chinese characters are never split mid-rune.
	text := strings.Repeat("排查日志异常行\n", 100)
	chunks := splitUTF8ByBytes(text, 200)
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	if strings.Join(chunks, "") != text {
		t.Fatal("rejoined chunks do not match original text")
	}
	for i, c := range chunks {
		if len(c) > 200 {
			t.Fatalf("chunk %d exceeds limit: %d", i, len(c))
		}
	}

	cli := &LongConnClient{}
	if got := cli.resolveWelcomeContent(context.Background()); got != defaultWelcomeContent {
		t.Fatalf("expected default welcome content when provider unset")
	}
	cli.SetWelcomeProvider(func(context.Context) string { return "欢迎使用远程只读排查机器人" })
	if got := cli.resolveWelcomeContent(context.Background()); got != "欢迎使用远程只读排查机器人" {
		t.Fatalf("unexpected custom welcome content: %q", got)
	}
}
