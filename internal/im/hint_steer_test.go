package im

import (
	"context"
	"testing"

	"github.com/Tencent/WeKnora/internal/stream"
)

func TestHintCommandAndPassthrough(t *testing.T) {
	cmd := newHintCommand()
	res, err := cmd.Execute(context.Background(), &CommandContext{}, nil)
	if err != nil || res.Action != ActionNone {
		t.Fatalf("empty /hint expected ActionNone, got %+v err=%v", res, err)
	}
	res, err = cmd.Execute(context.Background(), &CommandContext{}, []string{"重点查", "xbroker.v2"})
	if err != nil || res.Action != ActionHint || res.HintText != "重点查 xbroker.v2" {
		t.Fatalf("unexpected /hint result: %+v err=%v", res, err)
	}
	if !isOpsPassthroughCommand("/hint 检查备机") {
		t.Fatal("expected /hint to pass through ops gate")
	}
}

func TestEnqueueHintLocalAndStreamManager(t *testing.T) {
	ch := &IMChannel{ID: "ch1", SessionMode: string(SessionModeGroup)}
	msg := &IncomingMessage{Platform: PlatformWeCom, UserID: "u2", ChatID: "grp1", ChatType: ChatTypeGroup}

	// 1. Local fallback (no StreamManager) using group inflight key so another member can /hint.
	sLocal := &Service{}
	sink := newIMSteerSink("sess1", "req1", "wecom", nil, nil)
	gKey := makeGroupInflightKey("ch1", "grp1")
	sLocal.inflight.Store(gKey, &inflightEntry{
		sessionID:          "sess1",
		assistantMessageID: "msg1",
		steerSink:          sink,
	})
	if !sLocal.enqueueHintForCommand(context.Background(), ch, msg, "查备机日志") {
		t.Fatal("expected local group /hint to enqueue")
	}
	events, _, err := sink.PollSteer(context.Background(), "sess1", "msg1", 0)
	if err != nil || len(events) != 1 || events[0]["content"] != "查备机日志" {
		t.Fatalf("unexpected polled local events: %+v err=%v", events, err)
	}
	steerID, _ := events[0]["id"].(string)
	if got := sink.PersistSteerMessage(context.Background(), "sess1", "msg1", steerID, "查备机日志", nil, "wecom"); got == "" {
		t.Fatal("expected non-empty persisted steer ID")
	}
	eventsAfter, _, _ := sink.PollSteer(context.Background(), "sess1", "msg1", 0)
	if len(eventsAfter) != 0 {
		t.Fatalf("expected consumed local steer event to be filtered, got %+v", eventsAfter)
	}

	// 2. Shared StreamManager path.
	sm := stream.NewMemoryStreamManager()
	sSM := &Service{streamManager: sm}
	smSink := newIMSteerSink("sess2", "req2", "wecom", nil, sm)
	sSM.inflight.Store(gKey, &inflightEntry{
		sessionID:          "sess2",
		assistantMessageID: "msg2",
		steerSink:          smSink,
	})
	if !sSM.enqueueHintForCommand(context.Background(), ch, msg, "重点查队列积压") {
		t.Fatal("expected StreamManager /hint to enqueue")
	}
	smEvents, _, err := smSink.PollSteer(context.Background(), "sess2", "msg2", 0)
	if err != nil || len(smEvents) != 1 || smEvents[0]["content"] != "重点查队列积压" {
		t.Fatalf("unexpected StreamManager polled events: %+v err=%v", smEvents, err)
	}
}
