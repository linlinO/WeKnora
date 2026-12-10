package chatpipeline

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/models/chat"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

type evidenceSequenceChat struct {
	visionProbeChat
	responses []*types.ChatResponse
	inputs    []map[string]json.RawMessage
	deadlines []time.Time
	cancel    context.CancelFunc
}

func (m *evidenceSequenceChat) Chat(ctx context.Context, messages []chat.Message, _ *chat.ChatOptions) (*types.ChatResponse, error) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(messages[1].Content), &input); err != nil {
		return nil, err
	}
	m.inputs = append(m.inputs, input)
	deadline, _ := ctx.Deadline()
	m.deadlines = append(m.deadlines, deadline)
	if m.cancel != nil {
		m.cancel()
	}
	if m.err != nil {
		return nil, m.err
	}
	i := len(m.inputs) - 1
	if i >= len(m.responses) {
		return nil, errors.New("unexpected additional model call")
	}
	return m.responses[i], nil
}

func vipIncident() *types.ChatManage {
	return &types.ChatManage{
		PipelineRequest: types.PipelineRequest{KnowledgeOnly: true, SessionID: "vip-repair"},
		PipelineState: types.PipelineState{
			IncidentActive: true,
			IncidentInput:  "KE快切版本部署配置后，手动切换主备机，出现VIP所在7500端口访问不了\n补充：现象是切换后VIP正常绑定，界面访问ip:7500/ui不通，telnet 7500端口不通，直接进入服务器查看7500端口是正常绑定的",
			IncidentFacts:  map[string]string{"component": "KE快切", "symptom": "telnet 7500端口不通", "phase": "手动切换主备机"},
			MergeResult:    []*types.SearchResult{{ID: "applicable", Content: "KE双机部署适用：核对VIP是否绑定，检查服务监听地址。"}, {ID: "other", Content: "数据库升级故障的处理方案。"}},
		},
	}
}

func TestClarificationEvidenceRepairPreservesVIPFactsAndSources(t *testing.T) {
	for _, tc := range []struct {
		name, first, code, finish string
	}{
		{"known product", `{"decision":"clarify","matches":[],"conditions":[{"field":"component","source":1,"quote":"KE双机部署适用"}]}`, "condition_already_known", "stop"},
		{"invented quote", `{"decision":"clarify","matches":[],"conditions":[{"field":"version","source":1,"quote":"仅适用于版本5.0"}]}`, "condition_quote_not_found", "stop"},
		{"broken JSON", `{"decision":`, "invalid_json", "stop"},
		{"wrong JSON type", `{"decision":"answer","matches":"1"}`, "invalid_json", "stop"},
		{"truncated response", `{"decision":"answer","matches":[1]}`, "incomplete_output", "length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &evidenceSequenceChat{responses: []*types.ChatResponse{
				{Content: tc.first, FinishReason: tc.finish},
				{Content: `{"decision":"answer","matches":[1],"conditions":[]}`},
			}}
			p := &PluginClarificationGuard{models: &stubModelService{model: model}}
			cm := vipIncident()
			reached := false
			require.Nil(t, p.OnEvent(context.Background(), types.EVIDENCE_READINESS, cm, func() *PluginError { reached = true; return nil }))
			require.True(t, reached)
			require.Len(t, model.inputs, 2)
			require.NotContains(t, model.inputs[0], "validation_feedback")
			require.Contains(t, string(model.inputs[1]["validation_feedback"]), tc.code)
			for _, key := range []string{"incident", "facts", "sources"} {
				require.JSONEq(t, string(model.inputs[0][key]), string(model.inputs[1][key]))
			}
			require.Equal(t, model.deadlines[0], model.deadlines[1], "repair must share the original time budget")
			require.Equal(t, "KE快切", cm.IncidentFacts["component"])
			require.Len(t, cm.MergeResult, 1)
			require.Equal(t, "applicable", cm.MergeResult[0].ID)
			require.Empty(t, cm.ReadinessReply)
		})
	}
}

func TestClarificationEvidenceRepairKeepsFailureAndNoMatchDistinct(t *testing.T) {
	invalid := `{"decision":"clarify","matches":[],"conditions":[{"field":"version","source":1,"quote":"编造的适用条件"}]}`
	for _, tc := range []struct{ name, second, kind string }{
		{"repair still invalid", invalid, "unavailable"},
		{"no supporting documents", `{"decision":"no_match","matches":[],"conditions":[]}`, "no_match"},
		{"documented condition", `{"decision":"clarify","matches":[],"conditions":[{"field":"deployment","source":1,"quote":"KE双机部署适用"}]}`, "clarification"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &evidenceSequenceChat{responses: []*types.ChatResponse{{Content: invalid}, {Content: tc.second}}}
			p := &PluginClarificationGuard{models: &stubModelService{model: model}}
			cm := vipIncident()
			err := p.OnEvent(context.Background(), types.EVIDENCE_READINESS, cm, func() *PluginError { t.Fatal("must stop before generation"); return nil })
			require.Equal(t, "readiness_stop", err.ErrorType)
			require.Len(t, model.inputs, 2)
			require.Equal(t, tc.kind, cm.ReadinessKind)
			if tc.kind == "unavailable" {
				require.Contains(t, cm.ReadinessReply, "系统检查出现异常")
				require.NotContains(t, cm.ReadinessReply, "补充")
			}
		})
	}
}

func TestClarificationEvidenceDoesNotRetryProviderFailureOrCancellation(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		model := &evidenceSequenceChat{}
		if canceled {
			model.cancel = cancel
			model.responses = []*types.ChatResponse{{Content: `{"decision":"invalid"}`}}
		} else {
			model.err = errors.New("provider unavailable")
		}
		p := &PluginClarificationGuard{models: &stubModelService{model: model}}
		cm := vipIncident()
		err := p.OnEvent(ctx, types.EVIDENCE_READINESS, cm, func() *PluginError { t.Fatal("must stop before generation"); return nil })
		require.Equal(t, "readiness_stop", err.ErrorType)
		require.Equal(t, "unavailable", cm.ReadinessKind)
		require.Len(t, model.inputs, 1)
		cancel()
	}
}
