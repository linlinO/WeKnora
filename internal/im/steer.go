package im

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/google/uuid"
)

const imSteerDeliveryInject = "inject"

// imSteerSink implements types.SteerSink for IM-triggered agent runs.
// When streamManager is configured it uses the shared StreamManager steer sub-list
// (supporting cross-instance /hint in Redis mode). When streamManager is nil (e.g.
// Lite/test mode) it falls back to an in-memory local queue.
type imSteerSink struct {
	sessionID      string
	requestID      string
	messageService interfaces.MessageService
	streamManager  interfaces.StreamManager
	channel        string

	mu          sync.Mutex
	injectedIDs map[string]struct{}
	localQueue  []map[string]interface{}
}

func newIMSteerSink(
	sessionID, requestID, channel string,
	messageService interfaces.MessageService,
	streamManager interfaces.StreamManager,
) *imSteerSink {
	if strings.TrimSpace(channel) == "" {
		channel = "im"
	}
	return &imSteerSink{
		sessionID:      sessionID,
		requestID:      requestID,
		channel:        channel,
		messageService: messageService,
		streamManager:  streamManager,
		injectedIDs:    make(map[string]struct{}),
	}
}

func (s *imSteerSink) AppendLocal(content string) string {
	id := "hint_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	s.mu.Lock()
	s.localQueue = append(s.localQueue, map[string]interface{}{
		"id":       id,
		"content":  content,
		"channel":  s.channel,
		"delivery": imSteerDeliveryInject,
	})
	s.mu.Unlock()
	return id
}

// PollSteer drains pending inject events for the running agent round boundary.
func (s *imSteerSink) PollSteer(
	ctx context.Context, sessionID, messageID string, lastOffset int,
) ([]map[string]interface{}, int, error) {
	_ = lastOffset
	if s.streamManager != nil {
		events, total, err := s.streamManager.GetSteerEvents(ctx, sessionID, messageID, 0)
		if err != nil {
			return nil, lastOffset, err
		}
		out := make([]map[string]interface{}, 0, len(events))
		for _, evt := range events {
			if d, _ := evt.Data["delivery"].(string); d == "after" {
				continue
			}
			if consumed, _ := evt.Data["consumed"].(bool); consumed {
				continue
			}
			if s.hasInjected(evt.ID) {
				continue
			}
			raw := map[string]interface{}{
				"id":       evt.ID,
				"content":  evt.Content,
				"channel":  s.channel,
				"delivery": imSteerDeliveryInject,
			}
			out = append(out, raw)
		}
		return out, total, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]interface{}, 0, len(s.localQueue))
	for _, raw := range s.localQueue {
		id, _ := raw["id"].(string)
		if _, done := s.injectedIDs[id]; done {
			continue
		}
		out = append(out, raw)
	}
	return out, len(s.localQueue), nil
}

// PersistSteerMessage records an injected /hint as a normal user message row
// under the active run's requestID and marks the steer event consumed.
func (s *imSteerSink) PersistSteerMessage(
	ctx context.Context, sessionID, messageID, steerID, content string,
	mentionedItems types.MentionedItems,
	channel string,
) string {
	if strings.TrimSpace(channel) == "" {
		channel = s.channel
	}
	userMsgID := steerID
	if s.messageService != nil {
		msg, err := s.messageService.CreateMessage(ctx, &types.Message{
			SessionID:      sessionID,
			Role:           "user",
			Content:        content,
			RequestID:      s.requestID,
			MentionedItems: mentionedItems,
			CreatedAt:      time.Now(),
			IsCompleted:    true,
			Channel:        channel,
		})
		if err != nil {
			logger.Warnf(ctx, "[IM][Hint] PersistSteerMessage failed: session=%s steer=%s err=%v", sessionID, steerID, err)
			return ""
		}
		userMsgID = msg.ID
	}
	s.markInjected(steerID)
	if s.streamManager != nil {
		_, _ = s.streamManager.UpdateSteerEventData(ctx, sessionID, messageID, steerID, map[string]interface{}{
			"consumed":        true,
			"user_message_id": userMsgID,
		})
	}
	return userMsgID
}

func (s *imSteerSink) hasInjected(id string) bool {
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.injectedIDs[id]
	return ok
}

func (s *imSteerSink) markInjected(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.injectedIDs == nil {
		s.injectedIDs = make(map[string]struct{})
	}
	s.injectedIDs[id] = struct{}{}
}

func makeGroupInflightKey(channelID, chatID string) string {
	return channelID + ":__group__:" + chatID
}

func identityChannelID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(types.QAIdentityContextKey).(types.QAIdentity); ok {
		return id.ChannelID
	}
	return ""
}

func (s *Service) enqueueHintForCommand(ctx context.Context, channel *IMChannel, msg *IncomingMessage, hintText string) bool {
	hintText = strings.TrimSpace(hintText)
	if hintText == "" || channel == nil || msg == nil {
		return false
	}
	threadID := ""
	if channel.SessionMode == string(SessionModeThread) {
		threadID = msg.ThreadID
	}
	userKey := makeUserKey(channel.ID, msg.UserID, msg.ChatID, threadID)
	keys := []string{userKey}
	if channel.SessionMode == string(SessionModeGroup) && msg.ChatType == ChatTypeGroup && strings.TrimSpace(msg.ChatID) != "" {
		keys = append(keys, makeGroupInflightKey(channel.ID, msg.ChatID))
	}

	var localEntry *inflightEntry
	for _, k := range keys {
		if raw, ok := s.inflight.Load(k); ok {
			if e, ok := raw.(*inflightEntry); ok && e != nil {
				localEntry = e
				break
			}
		}
	}

	if s.streamManager != nil {
		var sessionID, messageID string
		if localEntry != nil {
			sessionID = localEntry.sessionID
			messageID = localEntry.assistantMessageID
		}
		if sessionID == "" || messageID == "" {
			for _, k := range keys {
				if sid, mid, ok := s.loadInflightMapping(ctx, k); ok {
					sessionID, messageID = sid, mid
					break
				}
			}
		}
		if sessionID != "" && messageID != "" {
			evt := interfaces.StreamEvent{
				ID:        "hint_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
				Type:      types.ResponseType("user_message"),
				Content:   hintText,
				Timestamp: time.Now(),
				Data: map[string]interface{}{
					"delivery": imSteerDeliveryInject,
					"channel":  string(msg.Platform),
					"source":   "im_hint",
				},
			}
			if err := s.streamManager.AppendSteerEvents(ctx, sessionID, messageID, []interfaces.StreamEvent{evt}); err != nil {
				logger.Warnf(ctx, "[IM][Hint] AppendSteerEvents failed: session=%s message=%s err=%v", sessionID, messageID, err)
				return false
			}
			logger.Infof(ctx, "[IM][Hint] Queued inject steer event: session=%s message=%s id=%s", sessionID, messageID, evt.ID)
			return true
		}
	}

	if localEntry != nil && localEntry.steerSink != nil {
		id := localEntry.steerSink.AppendLocal(hintText)
		logger.Infof(ctx, "[IM][Hint] Queued local steer event: key=%s id=%s", userKey, id)
		return true
	}
	return false
}
