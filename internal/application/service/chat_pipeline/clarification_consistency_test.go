package chatpipeline

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Tencent/WeKnora/internal/clarification"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestRepeatedIncidentReusesFactsButNewFactsAreAssessed(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "repeat.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&clarification.State{}))
	model := &evidenceSequenceChat{responses: []*types.ChatResponse{
		{Content: `{"mode":"incident","relation":"new","facts":{"component":"KE","symptom":"7500端口不通"}}`},
		{Content: `{"mode":"incident","relation":"continue","facts":{"version":"5.0"}}`},
	}}
	p := &PluginClarificationGuard{models: &stubModelService{model: model}, store: clarification.Store{DB: db}}
	ctx := types.WithPrincipal(context.Background(), types.Principal{Type: types.PrincipalWebUser, ID: "repeat-user"})
	makeCM := func(q string) *types.ChatManage {
		return &types.ChatManage{PipelineRequest: types.PipelineRequest{Query: q, KnowledgeOnly: true, TenantID: 1, SessionID: "repeat", AgentID: "agent"}, PipelineContext: types.PipelineContext{UserMessageID: "message"}}
	}
	query := "KE双机切换后7500端口不通"
	for i := 0; i < 5; i++ {
		cm := makeCM(query + "  ")
		require.Nil(t, p.OnEvent(ctx, types.QUESTION_READINESS, cm, func() *PluginError { return nil }))
		require.Equal(t, query, cm.RewriteQuery)
		require.Equal(t, "KE", cm.IncidentFacts["component"])
		require.Equal(t, i > 0, cm.IncidentRepeated)
	}
	require.Len(t, model.inputs, 1, "identical turns must not re-extract facts")
	cm := makeCM("版本5.0")
	require.Nil(t, p.OnEvent(ctx, types.QUESTION_READINESS, cm, func() *PluginError { return nil }))
	require.Len(t, model.inputs, 2)
	require.Equal(t, "5.0", cm.IncidentFacts["version"])
	require.Equal(t, query+"\n补充：版本5.0", cm.RewriteQuery)
	require.False(t, cm.IncidentRepeated)
	_, options, err := prepareChatModel(ctx, &stubModelService{model: model}, cm)
	require.NoError(t, err)
	require.True(t, options.TemperatureSet)
	require.Zero(t, options.Temperature)
}

func TestRepeatedClarificationDoesNotPrematurelyHandOff(t *testing.T) {
	p := &PluginClarificationGuard{}
	cm := &types.ChatManage{PipelineState: types.PipelineState{IncidentRepeated: true, IncidentRounds: 1}}
	for i := 0; i < 5; i++ {
		require.NotNil(t, p.ask(context.Background(), cm, []string{"version"}, true))
		require.Equal(t, 1, cm.IncidentRounds)
		require.Equal(t, "clarification", cm.ReadinessKind)
	}
}
