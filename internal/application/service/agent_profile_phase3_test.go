package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
)

func openPhase3TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&types.ModelProfile{},
		&types.ModelProfileRevision{},
		&types.RetrievalProfile{},
		&types.RetrievalProfileRevision{},
		&types.ChannelContextState{},
		&types.EffectiveConfigSnapshotRecord{},
		&types.AgentEvalRun{},
		&types.AgentEvalCaseResult{},
	))
	return db
}

func TestAgentProfileService_AppendOnlyRevisionsAndDualRead(t *testing.T) {
	db := openPhase3TestDB(t)
	svc := NewAgentProfileService(db)

	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(11))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-u1")

	temp05 := 0.5
	mp1, err := svc.CreateModelProfile(ctx, &types.ModelProfilePayload{
		Name:                "mp-ops",
		Description:         "Ops default model profile",
		PrimaryModelID:      "model-v1",
		QueryModelID:        "query-v1",
		Temperature:         &temp05,
		MaxCompletionTokens: 4096,
		ReasoningEffort:     "medium",
		LLMCallTimeoutSec:   90,
		RoutingPolicy: &types.ModelRoutingPolicy{
			Enabled:           false,
			EscalationModelID: "model-xl",
		},
	})
	require.NoError(t, err)
	require.Equal(t, 1, mp1.CurrentRevision)
	require.NotNil(t, mp1.Current)
	require.Equal(t, "model-v1", mp1.Current.PrimaryModelID)
	v1SHA := mp1.Current.ContentSHA256
	require.NotEmpty(t, v1SHA)

	// Update MUST append revision 2 and NEVER mutate revision 1.
	temp02 := 0.2
	mp2, err := svc.UpdateModelProfile(ctx, mp1.ID, &types.ModelProfilePayload{
		Name:                "mp-ops-updated",
		PrimaryModelID:      "model-v2",
		Temperature:         &temp02,
		MaxCompletionTokens: 8192,
		ReasoningEffort:     "high",
		LLMCallTimeoutSec:   120,
	})
	require.NoError(t, err)
	require.Equal(t, 2, mp2.CurrentRevision)
	require.Equal(t, "model-v2", mp2.Current.PrimaryModelID)
	require.NotEqual(t, v1SHA, mp2.Current.ContentSHA256)

	revs, err := svc.ListModelProfileRevisions(ctx, mp1.ID)
	require.NoError(t, err)
	require.Len(t, revs, 2)
	require.Equal(t, 2, revs[0].Revision)
	require.Equal(t, "model-v2", revs[0].PrimaryModelID)
	// Revision 1 row is completely untouched!
	require.Equal(t, 1, revs[1].Revision)
	require.Equal(t, "model-v1", revs[1].PrimaryModelID)
	require.Equal(t, 0.5, revs[1].Temperature)
	require.Equal(t, v1SHA, revs[1].ContentSHA256)

	// Create & update RetrievalProfile (append-only).
	topK15 := 15
	faqOn := true
	rp1, err := svc.CreateRetrievalProfile(ctx, &types.RetrievalProfilePayload{
		Name:                     "rp-hybrid",
		Strategy:                 types.RetrievalStrategyHybridRAGWiki,
		RerankModelID:            "rerank-1",
		AllowSearchWithoutRerank: true,
		EmbeddingTopK:            &topK15,
		FAQPriorityEnabled:       &faqOn,
		BoundaryStrategy:         types.BoundaryStrategyHelpfulClues,
	})
	require.NoError(t, err)
	require.Equal(t, 1, rp1.CurrentRevision)
	rpV1SHA := rp1.Current.ContentSHA256

	topK25 := 25
	rp2, err := svc.UpdateRetrievalProfile(ctx, rp1.ID, &types.RetrievalProfilePayload{
		Name:                     "rp-hybrid",
		Strategy:                 types.RetrievalStrategyWiki,
		RerankModelID:            "rerank-2",
		AllowSearchWithoutRerank: true,
		EmbeddingTopK:            &topK25,
		FAQPriorityEnabled:       &faqOn,
		BoundaryStrategy:         types.BoundaryStrategyStrictRefuse,
	})
	require.NoError(t, err)
	require.Equal(t, 2, rp2.CurrentRevision)

	rpRevs, err := svc.ListRetrievalProfileRevisions(ctx, rp1.ID)
	require.NoError(t, err)
	require.Len(t, rpRevs, 2)
	require.Equal(t, 1, rpRevs[1].Revision)
	require.Equal(t, types.RetrievalStrategyHybridRAGWiki, rpRevs[1].Strategy)
	require.Equal(t, rpV1SHA, rpRevs[1].ContentSHA256)

	// Dual-Read with explicit zero-value pointer overrides.
	zeroTemp := 0.0
	falseVal := false
	agentWithProfiles := &types.CustomAgent{
		ID:       "agent-bound",
		TenantID: 11,
		Config: types.CustomAgentConfig{
			AgentMode:          types.AgentModeSmartReasoning,
			ModelProfileID:     mp1.ID,
			RetrievalProfileID: rp1.ID,
			ModelID:            "legacy-ignored",
			ModelOverride: &types.ModelOverride{
				Temperature: &zeroTemp,
			},
			RetrievalOverride: &types.RetrievalOverride{
				AllowSearchWithoutRerank: &falseVal,
				FAQPriorityEnabled:       &falseVal,
			},
		},
	}

	resolved, mRev, rRev, err := svc.ResolveAgentWithProfiles(ctx, 11, agentWithProfiles)
	require.NoError(t, err)
	require.NotNil(t, mRev)
	require.NotNil(t, rRev)
	require.Equal(t, 2, mRev.Revision)
	require.Equal(t, 2, rRev.Revision)
	require.Equal(t, "model-v2", resolved.Config.ModelID)
	require.Equal(t, 0.0, resolved.Config.Temperature)
	require.Equal(t, "rerank-2", resolved.Config.RerankModelID)
	require.Equal(t, 25, resolved.Config.EmbeddingTopK)
	require.False(t, resolved.Config.AllowSearchWithoutRerank)
	require.False(t, resolved.Config.FAQPriorityEnabled)
	// Original agent struct must NOT be mutated.
	require.Equal(t, "legacy-ignored", agentWithProfiles.Config.ModelID)

	// Legacy inline agent without profiles returns untouched.
	legacyAgent := &types.CustomAgent{
		ID:       "agent-inline",
		TenantID: 11,
		Config: types.CustomAgentConfig{
			AgentMode: types.AgentModeQuickAnswer,
			ModelID:   "inline-m1",
		},
	}
	resolvedLegacy, mRevNil, rRevNil, err := svc.ResolveAgentWithProfiles(ctx, 11, legacyAgent)
	require.NoError(t, err)
	require.Same(t, legacyAgent, resolvedLegacy)
	require.Nil(t, mRevNil)
	require.Nil(t, rRevNil)

	// Soft-delete pointer keeps historical revisions queryable.
	require.NoError(t, svc.DeleteModelProfile(ctx, mp1.ID))
	_, err = svc.GetModelProfile(ctx, mp1.ID)
	require.ErrorIs(t, err, ErrModelProfileNotFound)
	revsAfterDelete, err := svc.ListModelProfileRevisions(ctx, mp1.ID)
	require.NoError(t, err)
	require.Len(t, revsAfterDelete, 2)
}

func TestAgentEvalRunner_OverrideModelAndRetrievalProfiles(t *testing.T) {
	db := openPhase3TestDB(t)
	profileSvc := NewAgentProfileService(db)

	ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(42))
	ctx = context.WithValue(ctx, types.UserIDContextKey, "admin-eval")

	tLow := 0.1
	mpFast, err := profileSvc.CreateModelProfile(ctx, &types.ModelProfilePayload{
		Name:           "mp-fast",
		PrimaryModelID: "model-fast",
		Temperature:    &tLow,
	})
	require.NoError(t, err)

	mpFlagship, err := profileSvc.CreateModelProfile(ctx, &types.ModelProfilePayload{
		Name:           "mp-flagship",
		PrimaryModelID: "model-flagship",
		Temperature:    &tLow,
	})
	require.NoError(t, err)

	topK15 := 15
	rpWiki, err := profileSvc.CreateRetrievalProfile(ctx, &types.RetrievalProfilePayload{
		Name:             "rp-wiki",
		Strategy:         types.RetrievalStrategyWiki,
		RerankModelID:    "rerank-wiki",
		EmbeddingTopK:    &topK15,
		BoundaryStrategy: types.BoundaryStrategyHelpfulClues,
	})
	require.NoError(t, err)

	baseAgent := &types.CustomAgent{
		ID:       "agent-eval-profile",
		TenantID: 42,
		Name:     "Profile Eval Bot",
		Config: types.CustomAgentConfig{
			AgentMode:       types.AgentModeQuickAnswer,
			ModelProfileID:  mpFast.ID,
			KBSelectionMode: "selected",
			KnowledgeBases:  []string{"kb-1"},
			SystemPrompt:    "回答用户问题",
		},
	}

	runner := NewAgentEvalRunner(db, nil, &stubCustomAgentService{
		agents: map[string]*types.CustomAgent{baseAgent.ID: baseAgent},
	}, nil, nil)
	runner.SetAgentProfileService(profileSvc)
	runner.SetTurnExecutor(func(_ context.Context, in AgentEvalTurnInput) (AgentEvalTurnOutput, error) {
		if in.Agent.Config.ModelID == "model-flagship" && in.Agent.Config.RerankModelID == "rerank-wiki" {
			return AgentEvalTurnOutput{Answer: "命中 /opt/log/app.log", LatencyMs: 180, TotalTokens: 200}, nil
		}
		return AgentEvalTurnOutput{Answer: "未知路径", LatencyMs: 120, TotalTokens: 150}, nil
	})

	cases := []types.AgentEvalCaseInput{
		{CaseID: "c1", Query: "日志在哪里？", ExpectSubstrings: []string{"/opt/log/app.log"}},
	}

	baseRun, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID: baseAgent.ID,
		Cases:   cases,
		Sync:    true,
	})
	require.NoError(t, err)
	require.Equal(t, mpFast.ID+"@1", baseRun.Snapshot.Refs.ModelProfile)
	require.Equal(t, "model-fast", baseRun.Snapshot.Effective.Model.ModelID)

	mpFlagshipID := mpFlagship.ID
	rpWikiID := rpWiki.ID
	expRun, err := runner.RunSync(ctx, &types.AgentEvalRunRequest{
		AgentID: baseAgent.ID,
		Cases:   cases,
		Overrides: &types.AgentEvalOverrides{
			OverrideModelProfileID:     &mpFlagshipID,
			OverrideRetrievalProfileID: &rpWikiID,
		},
		Sync: true,
	})
	require.NoError(t, err)
	require.Equal(t, mpFlagship.ID+"@1", expRun.Snapshot.Refs.ModelProfile)
	require.Equal(t, rpWiki.ID+"@1", expRun.Snapshot.Refs.RetrievalProfile)
	require.Equal(t, types.RetrievalStrategyWiki, expRun.Snapshot.Effective.Retrieval.Strategy)
	require.Equal(t, 1.0, expRun.Run.Summary.PassRate)
	require.NotEqual(t, baseRun.Run.ConfigSHA256, expRun.Run.ConfigSHA256)

	// CompareRuns detects profile ref and strategy diffs.
	cmpResp, err := runner.CompareRuns(ctx, []string{baseRun.Run.ID, expRun.Run.ID})
	require.NoError(t, err)
	require.Len(t, cmpResp.ConfigDiffs, 1)
	diffFields := map[string]bool{}
	for _, item := range cmpResp.ConfigDiffs[0].Changes {
		diffFields[item.Field] = true
	}
	require.True(t, diffFields["refs.model_profile"])
	require.True(t, diffFields["refs.retrieval_profile"])
	require.True(t, diffFields["retrieval.strategy"])
	require.True(t, diffFields["model.model_id"])
}

func TestChannelContextState_PersistsSlotsAcrossTurns(t *testing.T) {
	db := openPhase3TestDB(t)
	ctx := context.Background()

	gate := &types.ContextGateSpec{
		ExtractorID:   opsinspect.ExtractorIDONESNPCParser,
		RequiredSlots: []string{"project", "ticket_no"},
		RenderSlots:   []string{"project", "ticket_no"},
		PrimarySlot:   "ticket_no",
		SwitchMode:    types.ContextSwitchModeManualReset,
	}

	// Turn 1: provides project only -> persisted to channel_context_states, intercepted for missing ticket_no.
	res1, err := opsinspect.EvaluateContextGate(ctx, db, opsinspect.ContextGateEvalRequest{
		TenantID:  9,
		ChannelID: "ch-wecom",
		ChatID:    "grp-100",
		AgentID:   "agent-x",
		Gate:      gate,
		Content:   "所属项目：Z22018443",
	})
	require.NoError(t, err)
	require.True(t, res1.Handled)
	require.Equal(t, []string{"ticket_no"}, res1.MissingSlots)

	// Turn 2: provides ticket_no only -> merges with persisted project from channel_context_states!
	res2, err := opsinspect.EvaluateContextGate(ctx, db, opsinspect.ContextGateEvalRequest{
		TenantID:  9,
		ChannelID: "ch-wecom",
		ChatID:    "grp-100",
		AgentID:   "agent-x",
		Gate:      gate,
		Content:   "ONES单号：YF-99881",
	})
	require.NoError(t, err)
	require.False(t, res2.Handled)
	require.NotNil(t, res2.TurnCtx)
	require.Equal(t, "Z22018443", res2.TurnCtx.Slots["project"])
	require.Equal(t, "YF-99881", res2.TurnCtx.Slots["ticket_no"])

	// Verify DB row in channel_context_states holds JSON slots.
	var stored types.ChannelContextState
	require.NoError(t, db.Where("tenant_id = ? AND chat_id = ?", 9, "grp-100").First(&stored).Error)
	var rawMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(stored.SlotsJSON), &rawMap))
	require.Equal(t, "Z22018443", rawMap["project"])
	require.Equal(t, "YF-99881", rawMap["ticket_no"])

	// Turn 3: new ticket under manual_reset is blocked.
	res3, err := opsinspect.EvaluateContextGate(ctx, db, opsinspect.ContextGateEvalRequest{
		TenantID:  9,
		ChannelID: "ch-wecom",
		ChatID:    "grp-100",
		AgentID:   "agent-x",
		Gate:      gate,
		Content:   "ONES单号：YF-11111",
	})
	require.NoError(t, err)
	require.True(t, res3.Handled)
	require.Contains(t, res3.Reply, "YF-99881")
	require.Contains(t, res3.Reply, "YF-11111")
}
