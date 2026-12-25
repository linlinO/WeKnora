package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Tencent/WeKnora/internal/agent/tools"
	"github.com/Tencent/WeKnora/internal/config"
	"github.com/Tencent/WeKnora/internal/event"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/opsinspect"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const (
	maxAgentEvalRunsPerCase = 20
	defaultAgentEvalLimit   = 50
	maxAgentEvalLimit       = 200
)

// AgentEvalTurnInput bundles everything needed to execute a single trial of an evaluation case.
type AgentEvalTurnInput struct {
	Agent          *types.CustomAgent
	Case           types.AgentEvalCaseInput
	TrialIndex     int
	OracleContexts []string
	ReplayExecutor *opsinspect.RecordedReplayExecutor
	TurnContext    *opsinspect.TurnContext
	Snapshot       *types.EffectiveConfigSnapshot
}

// AgentEvalTurnOutput captures the observable result of one agent trial.
type AgentEvalTurnOutput struct {
	Answer           string
	ToolCalls        []types.AgentEvalToolCall
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	LatencyMs        int64
}

// AgentEvalTurnExecutor executes one evaluation trial (defaults to real SessionService.KnowledgeQA / AgentQA).
type AgentEvalTurnExecutor func(ctx context.Context, in AgentEvalTurnInput) (AgentEvalTurnOutput, error)

// AgentEvalRunner runs controlled Agent-level evaluations with orthogonal overrides
// (Stage A: KB, Stage B: Model, Retrieval tuning, Phase 0: Oracle contexts, and offline remote_debug replay)
// without ever mutating the persisted CustomAgent record.
type AgentEvalRunner struct {
	db                 *gorm.DB
	cfg                *config.Config
	customAgentService interfaces.CustomAgentService
	datasetService     interfaces.DatasetService
	sessionService     interfaces.SessionService
	profileService     interfaces.AgentProfileService
	turnExecutor       AgentEvalTurnExecutor
}

// NewAgentEvalRunner constructs an AgentEvalRunner wired to the real WeKnora services.
func NewAgentEvalRunner(
	db *gorm.DB,
	cfg *config.Config,
	customAgentService interfaces.CustomAgentService,
	datasetService interfaces.DatasetService,
	sessionService interfaces.SessionService,
) *AgentEvalRunner {
	return &AgentEvalRunner{
		db:                 db,
		cfg:                cfg,
		customAgentService: customAgentService,
		datasetService:     datasetService,
		sessionService:     sessionService,
	}
}

// NewAgentEvalService provides AgentEvalRunner as interfaces.AgentEvalService for DI.
func NewAgentEvalService(runner *AgentEvalRunner) interfaces.AgentEvalService {
	return runner
}

// SetTurnExecutor injects a custom trial executor (used in deterministic offline tests).
func (r *AgentEvalRunner) SetTurnExecutor(fn AgentEvalTurnExecutor) {
	if r == nil {
		return
	}
	r.turnExecutor = fn
}

// SetAgentProfileService injects the Phase 3 AgentProfileService so evaluation runs can
// resolve bound profiles and override_model_profile_id / override_retrieval_profile_id.
func (r *AgentEvalRunner) SetAgentProfileService(svc interfaces.AgentProfileService) {
	if r == nil {
		return
	}
	r.profileService = svc
}

// StartRun validates and creates an evaluation run, persists its EffectiveConfigSnapshot,
// and executes all trials asynchronously in the background.
func (r *AgentEvalRunner) StartRun(ctx context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRun, error) {
	prep, err := r.prepareRun(ctx, req)
	if err != nil {
		return nil, err
	}

	bgCtx := logger.CloneContext(ctx)
	go func() {
		if _, execErr := r.executePreparedRun(bgCtx, prep); execErr != nil {
			logger.Errorf(bgCtx, "Agent evaluation run %s failed: %v", prep.run.ID, execErr)
		}
	}()

	return prep.run, nil
}

// RunSync validates, executes all trials synchronously, persists results, and returns the full detail.
func (r *AgentEvalRunner) RunSync(ctx context.Context, req *types.AgentEvalRunRequest) (*types.AgentEvalRunDetail, error) {
	prep, err := r.prepareRun(ctx, req)
	if err != nil {
		return nil, err
	}
	return r.executePreparedRun(ctx, prep)
}

// ListRuns returns persisted agent evaluation runs for the caller's tenant.
func (r *AgentEvalRunner) ListRuns(ctx context.Context, filter types.AgentEvalListFilter) ([]*types.AgentEvalRun, int64, error) {
	if r == nil || r.db == nil {
		return nil, 0, errors.New("agent evaluation storage is not initialized")
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		return nil, 0, errors.New("unauthorized: missing tenant context")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultAgentEvalLimit
	}
	if limit > maxAgentEvalLimit {
		limit = maxAgentEvalLimit
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	q := r.db.WithContext(ctx).Model(&types.AgentEvalRun{}).Where("tenant_id = ?", tenantID)
	if aid := strings.TrimSpace(filter.AgentID); aid != "" {
		q = q.Where("agent_id = ?", aid)
	}
	if sha := strings.TrimSpace(filter.ConfigSHA256); sha != "" {
		q = q.Where("config_sha256 = ?", sha)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []*types.AgentEvalRun
	if err := q.Order("created_at DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	for _, row := range rows {
		row.DecodeFields()
	}
	return rows, total, nil
}

// GetRunDetail returns one persisted run, its content-addressed EffectiveConfigSnapshot, and all trial results.
func (r *AgentEvalRunner) GetRunDetail(ctx context.Context, runID string) (*types.AgentEvalRunDetail, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("agent evaluation storage is not initialized")
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		return nil, errors.New("unauthorized: missing tenant context")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, errors.New("run_id is required")
	}

	var run types.AgentEvalRun
	if err := r.db.WithContext(ctx).Where("id = ? AND tenant_id = ?", runID, tenantID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("agent evaluation run %q not found", runID)
		}
		return nil, err
	}
	run.DecodeFields()

	var cases []*types.AgentEvalCaseResult
	if err := r.db.WithContext(ctx).
		Where("run_id = ? AND tenant_id = ?", runID, tenantID).
		Order("case_id ASC, trial_index ASC").
		Find(&cases).Error; err != nil {
		return nil, err
	}
	for _, c := range cases {
		c.DecodeFields()
	}

	snap := r.loadSnapshotBySHA(ctx, run.ConfigSHA256)
	return &types.AgentEvalRunDetail{
		Run:      &run,
		Snapshot: snap,
		Cases:    cases,
	}, nil
}

// CompareRuns builds a Pareto comparison table and effective config diff across multiple runs.
func (r *AgentEvalRunner) CompareRuns(ctx context.Context, runIDs []string) (*types.AgentEvalCompareResponse, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("agent evaluation storage is not initialized")
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		return nil, errors.New("unauthorized: missing tenant context")
	}
	cleaned := make([]string, 0, len(runIDs))
	for _, id := range runIDs {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(cleaned, id) {
			cleaned = append(cleaned, id)
		}
	}
	if len(cleaned) < 2 {
		return nil, errors.New("at least 2 unique run_ids are required for comparison")
	}

	var rows []*types.AgentEvalRun
	if err := r.db.WithContext(ctx).
		Where("tenant_id = ? AND id IN ?", tenantID, cleaned).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]*types.AgentEvalRun, len(rows))
	for _, row := range rows {
		row.DecodeFields()
		byID[row.ID] = row
	}

	entries := make([]types.AgentEvalCompareEntry, 0, len(cleaned))
	for _, id := range cleaned {
		row, exists := byID[id]
		if !exists {
			return nil, fmt.Errorf("agent evaluation run %q not found", id)
		}
		snap := r.loadSnapshotBySHA(ctx, row.ConfigSHA256)
		entries = append(entries, types.AgentEvalCompareEntry{
			RunID:        row.ID,
			AgentID:      row.AgentID,
			DatasetID:    row.DatasetID,
			ConfigSHA256: row.ConfigSHA256,
			PromptSHA256: row.PromptSHA256,
			Status:       row.Status,
			RunsPerCase:  row.RunsPerCase,
			Summary:      row.Summary,
			Overrides:    row.Overrides,
			Snapshot:     snap,
			CreatedAt:    row.CreatedAt,
		})
	}

	// Mark Pareto-optimal runs (higher pass rate / pass@k, lower average latency, lower total tokens).
	frontier := markParetoFrontier(entries)

	// Build effective configuration diffs relative to entries[0].
	diffs := make([]types.AgentEvalConfigDiff, 0, len(entries)-1)
	base := entries[0]
	for i := 1; i < len(entries); i++ {
		diffs = append(diffs, types.AgentEvalConfigDiff{
			RunID:         entries[i].RunID,
			BaselineRunID: base.RunID,
			Changes:       diffEffectiveSnapshots(base.Snapshot, entries[i].Snapshot),
		})
	}

	return &types.AgentEvalCompareResponse{
		Runs:           entries,
		ConfigDiffs:    diffs,
		ParetoFrontier: frontier,
	}, nil
}

type preparedAgentEvalRun struct {
	run        *types.AgentEvalRun
	evalAgent  *types.CustomAgent
	snapshot   *types.EffectiveConfigSnapshot
	cases      []types.AgentEvalCaseInput
	overrides  *types.AgentEvalOverrides
	runFixture *opsinspect.ReplayFixture
}

func (r *AgentEvalRunner) prepareRun(ctx context.Context, req *types.AgentEvalRunRequest) (*preparedAgentEvalRun, error) {
	if r == nil {
		return nil, errors.New("agent eval runner is nil")
	}
	if req == nil || strings.TrimSpace(req.AgentID) == "" {
		return nil, errors.New("agent_id is required")
	}
	tenantID, ok := types.TenantIDFromContext(ctx)
	if !ok {
		return nil, errors.New("unauthorized: missing tenant context")
	}
	if r.customAgentService == nil {
		return nil, errors.New("custom agent service is not initialized")
	}

	runsPerCase := req.RunsPerCase
	if runsPerCase <= 0 {
		runsPerCase = 1
	}
	if runsPerCase > maxAgentEvalRunsPerCase {
		runsPerCase = maxAgentEvalRunsPerCase
	}

	// Validate overrides before touching anything.
	if req.Overrides != nil && req.Overrides.OverrideRetrieval != nil && req.Overrides.OverrideRetrieval.BoundaryStrategy != nil {
		tmpCfg := types.CustomAgentConfig{BoundaryStrategy: *req.Overrides.OverrideRetrieval.BoundaryStrategy}
		if err := tmpCfg.ValidateBoundaryStrategy(); err != nil {
			return nil, err
		}
	}

	var runFixture *opsinspect.ReplayFixture
	if len(strings.TrimSpace(string(req.ReplayFixture))) > 0 {
		f, err := opsinspect.ParseReplayFixture(req.ReplayFixture)
		if err != nil {
			return nil, fmt.Errorf("invalid replay_fixture: %w", err)
		}
		runFixture = f
	}

	cases, err := r.resolveCases(ctx, req)
	if err != nil {
		return nil, err
	}
	for i := range cases {
		if len(strings.TrimSpace(string(cases[i].ReplayFixture))) > 0 {
			if _, parseErr := opsinspect.ParseReplayFixture(cases[i].ReplayFixture); parseErr != nil {
				return nil, fmt.Errorf("case %q has invalid replay_fixture: %w", cases[i].CaseID, parseErr)
			}
		}
	}

	baseAgent, err := r.customAgentService.GetAgentByID(ctx, strings.TrimSpace(req.AgentID))
	if err != nil {
		return nil, fmt.Errorf("load agent %q: %w", req.AgentID, err)
	}
	if baseAgent == nil {
		return nil, fmt.Errorf("agent %q not found", req.AgentID)
	}

	// Clone baseAgent so overrides NEVER mutate the caller/cached struct or DB record.
	evalAgent, err := cloneCustomAgent(baseAgent)
	if err != nil {
		return nil, fmt.Errorf("clone agent: %w", err)
	}

	// Phase 3: resolve ModelProfile / RetrievalProfile (evaluation overrides take precedence over agent refs).
	effectiveModelProfileID := strings.TrimSpace(evalAgent.Config.ModelProfileID)
	effectiveRetrievalProfileID := strings.TrimSpace(evalAgent.Config.RetrievalProfileID)
	if req.Overrides != nil {
		if req.Overrides.OverrideModelProfileID != nil {
			effectiveModelProfileID = strings.TrimSpace(*req.Overrides.OverrideModelProfileID)
			evalAgent.Config.ModelProfileID = effectiveModelProfileID
		}
		if req.Overrides.OverrideRetrievalProfileID != nil {
			effectiveRetrievalProfileID = strings.TrimSpace(*req.Overrides.OverrideRetrievalProfileID)
			evalAgent.Config.RetrievalProfileID = effectiveRetrievalProfileID
		}
	}
	var (
		modelRev     *types.ModelProfileRevision
		retrievalRev *types.RetrievalProfileRevision
	)
	if effectiveModelProfileID != "" || effectiveRetrievalProfileID != "" {
		if r.profileService == nil {
			return nil, errors.New("agent profile service is not initialized for profile-based evaluation")
		}
		if effectiveModelProfileID != "" {
			modelRev, err = r.profileService.GetModelProfileCurrentRevision(ctx, tenantID, effectiveModelProfileID)
			if err != nil {
				return nil, fmt.Errorf("load model_profile %q: %w", effectiveModelProfileID, err)
			}
		}
		if effectiveRetrievalProfileID != "" {
			retrievalRev, err = r.profileService.GetRetrievalProfileCurrentRevision(ctx, tenantID, effectiveRetrievalProfileID)
			if err != nil {
				return nil, fmt.Errorf("load retrieval_profile %q: %w", effectiveRetrievalProfileID, err)
			}
		}
		evalAgent.Config = types.MergeAgentConfigWithProfiles(evalAgent.Config, modelRev, retrievalRev)
	} else if evalAgent.Config.ModelOverride != nil || evalAgent.Config.RetrievalOverride != nil {
		evalAgent.Config = types.MergeAgentConfigWithProfiles(evalAgent.Config, nil, nil)
	}

	// Fine-grained evaluation overrides (OverrideModel / OverrideRetrieval / OverrideKBIDs) win on top.
	ApplyAgentEvalOverrides(evalAgent, req.Overrides)
	evalAgent.EnsureDefaults()

	oracleMode := hasOracleContexts(req.Overrides, cases)
	var sampleTurnCtx *opsinspect.TurnContext
	if runFixture != nil {
		sampleTurnCtx = runFixture.BuildTurnContext(tenantID, evalAgent.ID, singleKBIfAny(evalAgent.Config.KnowledgeBases))
	} else if len(cases) > 0 && len(strings.TrimSpace(string(cases[0].ReplayFixture))) > 0 {
		if f, err := opsinspect.ParseReplayFixture(cases[0].ReplayFixture); err == nil {
			sampleTurnCtx = f.BuildTurnContext(tenantID, evalAgent.ID, singleKBIfAny(evalAgent.Config.KnowledgeBases))
		}
	}

	snap := r.buildEffectiveSnapshot(evalAgent, oracleMode, sampleTurnCtx, modelRev, retrievalRev)
	if r.db != nil {
		if err := PersistEffectiveConfigSnapshot(ctx, r.db, tenantID, snap); err != nil {
			logger.Warnf(ctx, "Persist effective_config_snapshot %s for eval failed: %v", snap.ConfigSHA256, err)
		}
	}

	createdBy, _ := types.UserIDFromContext(ctx)
	now := time.Now().UTC()
	run := &types.AgentEvalRun{
		ID:           "eval-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16],
		TenantID:     tenantID,
		AgentID:      evalAgent.ID,
		DatasetID:    strings.TrimSpace(req.DatasetID),
		ConfigSHA256: snap.ConfigSHA256,
		PromptSHA256: snap.PromptSHA256,
		Status:       types.AgentEvalStatusPending,
		RunsPerCase:  runsPerCase,
		Overrides:    req.Overrides,
		CreatedBy:    createdBy,
		CreatedAt:    now,
	}
	run.EncodeFields()

	if r.db != nil {
		if err := r.db.WithContext(ctx).Create(run).Error; err != nil {
			return nil, fmt.Errorf("create agent_eval_runs row: %w", err)
		}
	}

	return &preparedAgentEvalRun{
		run:        run,
		evalAgent:  evalAgent,
		snapshot:   snap,
		cases:      cases,
		overrides:  req.Overrides,
		runFixture: runFixture,
	}, nil
}

func (r *AgentEvalRunner) executePreparedRun(ctx context.Context, prep *preparedAgentEvalRun) (*types.AgentEvalRunDetail, error) {
	run := prep.run
	run.Status = types.AgentEvalStatusRunning
	r.updateRunStatus(ctx, run)

	results := make([]*types.AgentEvalCaseResult, 0, len(prep.cases)*run.RunsPerCase)
	for _, tcCase := range prep.cases {
		for trial := 0; trial < run.RunsPerCase; trial++ {
			res := r.runSingleTrial(ctx, prep, tcCase, trial)
			results = append(results, res)
			if r.db != nil {
				res.EncodeFields()
				if err := r.db.WithContext(ctx).Create(res).Error; err != nil {
					logger.Warnf(ctx, "Failed to persist eval case result %s: %v", res.ID, err)
				}
			}
		}
	}

	summary := types.ComputeAgentEvalSummary(results, run.RunsPerCase)
	now := time.Now().UTC()
	run.Summary = &summary
	run.CompletedAt = &now
	if summary.TotalTrials > 0 && summary.ErrorTrials == summary.TotalTrials {
		run.Status = types.AgentEvalStatusFailed
		if len(results) > 0 {
			run.ErrorMessage = results[0].ErrorMessage
		}
	} else {
		run.Status = types.AgentEvalStatusSuccess
	}
	run.EncodeFields()
	r.updateRunStatus(ctx, run)

	return &types.AgentEvalRunDetail{
		Run:      run,
		Snapshot: prep.snapshot,
		Cases:    results,
	}, nil
}

func (r *AgentEvalRunner) runSingleTrial(
	ctx context.Context,
	prep *preparedAgentEvalRun,
	evalCase types.AgentEvalCaseInput,
	trialIdx int,
) *types.AgentEvalCaseResult {
	trialCtx := types.WithEffectiveConfigSnapshot(ctx, prep.snapshot)

	// Resolve per-case or run-level oracle contexts (Phase 0).
	oracleContexts := evalCase.OracleContexts
	if len(oracleContexts) == 0 && prep.overrides != nil {
		oracleContexts = prep.overrides.OverrideOracleContexts
	}

	// Resolve per-case or run-level offline replay fixture for remote_debug.
	var replayExec *opsinspect.RecordedReplayExecutor
	var turnCtx *opsinspect.TurnContext
	fixture := prep.runFixture
	if len(strings.TrimSpace(string(evalCase.ReplayFixture))) > 0 {
		if parsed, err := opsinspect.ParseReplayFixture(evalCase.ReplayFixture); err == nil {
			fixture = parsed
		}
	}
	if fixture != nil {
		replayExec = opsinspect.NewRecordedReplayExecutor(fixture)
		turnCtx = fixture.BuildTurnContext(prep.run.TenantID, prep.evalAgent.ID, singleKBIfAny(prep.evalAgent.Config.KnowledgeBases))
		if prep.snapshot != nil {
			turnCtx.ConfigSHA256 = prep.snapshot.ConfigSHA256
			turnCtx.PromptSHA256 = prep.snapshot.PromptSHA256
			refsCopy := prep.snapshot.Refs
			turnCtx.ConfigRefs = &refsCopy
		}
		trialCtx = opsinspect.WithTurnContext(trialCtx, turnCtx)
		trialCtx = opsinspect.WithRemoteCommandExecutor(trialCtx, replayExec)
	}

	start := time.Now()
	var out AgentEvalTurnOutput
	var execErr error
	in := AgentEvalTurnInput{
		Agent:          prep.evalAgent,
		Case:           evalCase,
		TrialIndex:     trialIdx,
		OracleContexts: oracleContexts,
		ReplayExecutor: replayExec,
		TurnContext:    turnCtx,
		Snapshot:       prep.snapshot,
	}
	if r.turnExecutor != nil {
		out, execErr = r.turnExecutor(trialCtx, in)
	} else {
		out, execErr = r.executeRealAgentTurn(trialCtx, in)
	}
	latencyMs := out.LatencyMs
	if latencyMs <= 0 {
		latencyMs = time.Since(start).Milliseconds()
	}

	passed, score, failures := gradeAgentEvalCase(evalCase, out.Answer, execErr)
	errMsg := ""
	if execErr != nil {
		errMsg = execErr.Error()
	}
	res := &types.AgentEvalCaseResult{
		ID:               "evc-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16],
		RunID:            prep.run.ID,
		TenantID:         prep.run.TenantID,
		CaseID:           evalCase.CaseID,
		TrialIndex:       trialIdx,
		Query:            evalCase.Query,
		ExpectedAnswer:   evalCase.ExpectedAnswer,
		ActualAnswer:     out.Answer,
		Passed:           passed,
		Score:            score,
		FailureReasons:   failures,
		ToolCalls:        out.ToolCalls,
		LatencyMs:        latencyMs,
		PromptTokens:     out.PromptTokens,
		CompletionTokens: out.CompletionTokens,
		TotalTokens:      out.TotalTokens,
		ErrorMessage:     errMsg,
		CreatedAt:        time.Now().UTC(),
	}
	res.EncodeFields()
	return res
}

func (r *AgentEvalRunner) executeRealAgentTurn(ctx context.Context, in AgentEvalTurnInput) (AgentEvalTurnOutput, error) {
	if r.sessionService == nil {
		return AgentEvalTurnOutput{}, errors.New("session service is not initialized")
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	ephemeralSession := &types.Session{
		ID:       "eval-sess-" + uuid.NewString(),
		TenantID: tenantID,
		Title:    "Agent Eval",
	}

	eb := event.NewEventBus()
	var (
		mu          sync.Mutex
		answerBuf   strings.Builder
		finalAnswer string
		toolCalls   []types.AgentEvalToolCall
		toolIndex   = map[string]int{}
		usage       *types.TokenUsage
		eventErr    error
	)

	eb.On(event.EventAgentFinalAnswer, func(_ context.Context, ev event.Event) error {
		data, ok := ev.Data.(event.AgentFinalAnswerData)
		if !ok {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if data.Replace {
			answerBuf.Reset()
		}
		answerBuf.WriteString(data.Content)
		if u, ok := data.Usage.(*types.TokenUsage); ok && u != nil {
			usage = u
		}
		return nil
	})
	eb.On(event.EventAgentComplete, func(_ context.Context, ev event.Event) error {
		data, ok := ev.Data.(event.AgentCompleteData)
		if !ok {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if strings.TrimSpace(data.FinalAnswer) != "" {
			finalAnswer = data.FinalAnswer
		}
		if u, ok := data.Usage.(*types.TokenUsage); ok && u != nil {
			usage = u
		}
		return nil
	})
	eb.On(event.EventAgentToolCall, func(_ context.Context, ev event.Event) error {
		data, ok := ev.Data.(event.AgentToolCallData)
		if !ok {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		toolIndex[data.ToolCallID] = len(toolCalls)
		toolCalls = append(toolCalls, types.AgentEvalToolCall{
			ToolName:  data.ToolName,
			Arguments: data.Arguments,
		})
		return nil
	})
	eb.On(event.EventAgentToolResult, func(_ context.Context, ev event.Event) error {
		data, ok := ev.Data.(event.AgentToolResultData)
		if !ok {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if idx, ok := toolIndex[data.ToolCallID]; ok && idx < len(toolCalls) {
			toolCalls[idx].Success = data.Success
			toolCalls[idx].Error = data.Error
			toolCalls[idx].DurationMs = data.Duration
		} else {
			toolCalls = append(toolCalls, types.AgentEvalToolCall{
				ToolName:   data.ToolName,
				Success:    data.Success,
				Error:      data.Error,
				DurationMs: data.Duration,
			})
		}
		return nil
	})
	eb.On(event.EventError, func(_ context.Context, ev event.Event) error {
		if data, ok := ev.Data.(event.ErrorData); ok && strings.TrimSpace(data.Error) != "" {
			mu.Lock()
			eventErr = errors.New(data.Error)
			mu.Unlock()
		}
		return nil
	})

	qaReq := &types.QARequest{
		Session:            ephemeralSession,
		Query:              in.Case.Query,
		AssistantMessageID: "eval-msg-" + uuid.NewString(),
		CustomAgent:        in.Agent,
		SummaryModelID:     in.Agent.Config.ModelID,
		ReasoningEffort:    in.Agent.Config.ReasoningEffort,
		OracleContexts:     in.OracleContexts,
		TurnLeaseHeld:      true,
	}
	if len(in.OracleContexts) == 0 && in.Agent.Config.KBSelectionMode == "selected" {
		qaReq.KnowledgeBaseIDs = append([]string(nil), in.Agent.Config.KnowledgeBases...)
	}

	start := time.Now()
	var err error
	if in.Agent.IsAgentMode() {
		err = r.sessionService.AgentQA(ctx, qaReq, eb)
	} else {
		err = r.sessionService.KnowledgeQA(ctx, qaReq, eb)
	}
	dur := time.Since(start).Milliseconds()

	mu.Lock()
	defer mu.Unlock()
	if err == nil && eventErr != nil {
		err = eventErr
	}
	ans := strings.TrimSpace(finalAnswer)
	if ans == "" {
		ans = strings.TrimSpace(answerBuf.String())
	}
	out := AgentEvalTurnOutput{
		Answer:    ans,
		ToolCalls: toolCalls,
		LatencyMs: dur,
	}
	if usage != nil {
		out.PromptTokens = usage.PromptTokens
		out.CompletionTokens = usage.CompletionTokens
		out.TotalTokens = usage.TotalTokens
		if out.TotalTokens == 0 {
			out.TotalTokens = out.PromptTokens + out.CompletionTokens
		}
	}
	return out, err
}

func (r *AgentEvalRunner) resolveCases(ctx context.Context, req *types.AgentEvalRunRequest) ([]types.AgentEvalCaseInput, error) {
	if len(req.Cases) > 0 {
		out := make([]types.AgentEvalCaseInput, 0, len(req.Cases))
		for i, c := range req.Cases {
			if strings.TrimSpace(c.Query) == "" {
				return nil, fmt.Errorf("cases[%d].query is required", i)
			}
			if strings.TrimSpace(c.CaseID) == "" {
				c.CaseID = fmt.Sprintf("case-%03d", i+1)
			}
			out = append(out, c)
		}
		return out, nil
	}

	datasetID := strings.TrimSpace(req.DatasetID)
	if datasetID == "" {
		return nil, errors.New("either dataset_id or non-empty cases is required")
	}
	if r.datasetService == nil {
		return nil, errors.New("dataset service is not initialized")
	}
	pairs, err := r.datasetService.GetDatasetByID(ctx, datasetID)
	if err != nil {
		return nil, fmt.Errorf("load dataset %q: %w", datasetID, err)
	}
	if len(pairs) == 0 {
		return nil, fmt.Errorf("dataset %q contains no QA pairs", datasetID)
	}
	out := make([]types.AgentEvalCaseInput, 0, len(pairs))
	for i, p := range pairs {
		if p == nil {
			continue
		}
		cid := fmt.Sprintf("q-%d", p.QID)
		if p.QID == 0 {
			cid = fmt.Sprintf("case-%03d", i+1)
		}
		out = append(out, types.AgentEvalCaseInput{
			CaseID:         cid,
			Query:          p.Question,
			ExpectedAnswer: p.Answer,
		})
	}
	return out, nil
}

func (r *AgentEvalRunner) buildEffectiveSnapshot(
	evalAgent *types.CustomAgent,
	oracleMode bool,
	turnCtx *opsinspect.TurnContext,
	modelRev *types.ModelProfileRevision,
	retrievalRev *types.RetrievalProfileRevision,
) *types.EffectiveConfigSnapshot {
	opsPol := opsinspect.ResolvePolicy(evalAgent.Config.OpsMode, evalAgent.Config.OpsPolicy)
	boundary := evalAgent.Config.EffectiveBoundaryStrategy(opsPol.RelaxQAGuard)

	var basePrompt string
	if r.cfg != nil {
		basePrompt, _ = r.cfg.ResolveCustomAgentPrompts(evalAgent)
	}
	if strings.TrimSpace(basePrompt) == "" {
		basePrompt = evalAgent.Config.SystemPrompt
	}
	assembled := opsinspect.AssemblePrompt(opsinspect.PromptAssembleRequest{
		BasePrompt:  basePrompt,
		TurnContext: turnCtx,
	})

	packIDs := opsinspect.CapabilityPackRefsForConfig(evalAgent.Config)

	var resolvedTools []string
	if evalAgent.IsAgentMode() {
		resolvedTools = tools.EffectiveAllowedTools(evalAgent.Config.AllowedTools)
		for _, tn := range types.ExpandCapabilityPackTools(packIDs) {
			if !slices.Contains(resolvedTools, tn) {
				resolvedTools = append(resolvedTools, tn)
			}
		}
		if opsPol.EnableReadonlySSH {
			for _, tn := range []string{tools.ToolOpsPreflightTriage, tools.ToolOpsReadonlySSH} {
				if !slices.Contains(resolvedTools, tn) {
					resolvedTools = append(resolvedTools, tn)
				}
			}
		}
		if opsPol.EnableKBConflictReport {
			if !slices.Contains(resolvedTools, tools.ToolOpsReportKBConflict) {
				resolvedTools = append(resolvedTools, tools.ToolOpsReportKBConflict)
			}
		}
	}

	var kbIDs []string
	if !oracleMode && evalAgent.Config.KBSelectionMode != "none" {
		kbIDs = append([]string(nil), evalAgent.Config.KnowledgeBases...)
	}

	// Build an effective view for snapshotting without re-applying profile base over
	// fine-grained ApplyAgentEvalOverrides mutations.
	snapAgent := *evalAgent
	snapAgent.Config.ModelOverride = nil
	snapAgent.Config.RetrievalOverride = nil

	snap := types.ResolveEffectiveConfigWithProfiles(types.EffectiveConfigInput{
		Agent:                    &snapAgent,
		EffectiveModelID:         evalAgent.Config.ModelID,
		RerankModelID:            evalAgent.Config.RerankModelID,
		KBIDs:                    kbIDs,
		Tools:                    resolvedTools,
		AssembledPrompt:          assembled.Prompt,
		AccessLevel:              evalAgent.Config.AccessLevel,
		CapabilityPacks:          packIDs,
		AllowSearchWithoutRerank: evalAgent.Config.EffectiveAllowSearchWithoutRerank(opsPol.Enabled),
		BoundaryStrategy:         boundary,
		OracleContextMode:        oracleMode,
	}, nil, nil)

	// Stamp immutable profile refs and strategy while preserving fine-grained eval overrides.
	if modelRev != nil || retrievalRev != nil {
		if modelRev != nil && strings.TrimSpace(modelRev.ProfileID) != "" {
			snap.Refs.ModelProfile = fmt.Sprintf("%s@%d", strings.TrimSpace(modelRev.ProfileID), modelRev.Revision)
		}
		if retrievalRev != nil && strings.TrimSpace(retrievalRev.ProfileID) != "" {
			snap.Refs.RetrievalProfile = fmt.Sprintf("%s@%d", strings.TrimSpace(retrievalRev.ProfileID), retrievalRev.Revision)
			if snap.Effective.Retrieval.Strategy == "" {
				snap.Effective.Retrieval.Strategy = strings.TrimSpace(retrievalRev.Strategy)
			}
		}
		// Recompute canonical config_sha256 after stamping refs/strategy.
		canonical := struct {
			AgentID   string                       `json:"agent_id"`
			Refs      types.EffectiveConfigRefs    `json:"refs"`
			Effective types.EffectiveConfigPayload `json:"effective"`
		}{
			AgentID:   snap.AgentID,
			Refs:      snap.Refs,
			Effective: snap.Effective,
		}
		raw, _ := json.Marshal(canonical)
		snap.ConfigSHA256 = types.SHA256Hex(string(raw))
	}
	return snap
}

func (r *AgentEvalRunner) updateRunStatus(ctx context.Context, run *types.AgentEvalRun) {
	if r == nil || r.db == nil || run == nil {
		return
	}
	run.EncodeFields()
	if err := r.db.WithContext(ctx).Model(&types.AgentEvalRun{}).
		Where("id = ?", run.ID).
		Updates(map[string]any{
			"status":        run.Status,
			"summary_json":  run.SummaryJSON,
			"error_message": run.ErrorMessage,
			"completed_at":  run.CompletedAt,
		}).Error; err != nil {
		logger.Warnf(ctx, "Failed to update agent_eval_runs %s: %v", run.ID, err)
	}
}

func (r *AgentEvalRunner) loadSnapshotBySHA(ctx context.Context, sha string) *types.EffectiveConfigSnapshot {
	if r == nil || r.db == nil || strings.TrimSpace(sha) == "" {
		return nil
	}
	var rec types.EffectiveConfigSnapshotRecord
	if err := r.db.WithContext(ctx).Where("config_sha256 = ?", sha).First(&rec).Error; err != nil {
		return nil
	}
	var snap types.EffectiveConfigSnapshot
	if err := json.Unmarshal([]byte(rec.SnapshotJSON), &snap); err != nil {
		return nil
	}
	return &snap
}

// ApplyAgentEvalOverrides mutates only the provided in-memory clone according to §5.3 override rules.
// Every override field uses pointer semantics (nil = inherit from agent).
func ApplyAgentEvalOverrides(agent *types.CustomAgent, ov *types.AgentEvalOverrides) {
	if agent == nil || ov == nil {
		return
	}
	// Stage A: override KB scope
	if ov.OverrideKBIDs != nil {
		kbs := make([]string, 0, len(ov.OverrideKBIDs))
		for _, id := range ov.OverrideKBIDs {
			if id = strings.TrimSpace(id); id != "" {
				kbs = append(kbs, id)
			}
		}
		if len(kbs) == 0 {
			agent.Config.KBSelectionMode = "none"
			agent.Config.KnowledgeBases = nil
		} else {
			agent.Config.KBSelectionMode = "selected"
			agent.Config.KnowledgeBases = kbs
		}
	}

	// Stage B: override model parameters
	if m := ov.OverrideModel; m != nil {
		if m.ModelID != nil {
			agent.Config.ModelID = strings.TrimSpace(*m.ModelID)
		}
		if m.QueryUnderstandModelID != nil {
			agent.Config.QueryUnderstandModelID = strings.TrimSpace(*m.QueryUnderstandModelID)
		}
		if m.Temperature != nil {
			agent.Config.Temperature = *m.Temperature
		}
		if m.MaxCompletionTokens != nil {
			agent.Config.MaxCompletionTokens = *m.MaxCompletionTokens
		}
		if m.Thinking != nil {
			v := *m.Thinking
			agent.Config.Thinking = &v
		}
		if m.ReasoningEffort != nil {
			agent.Config.ReasoningEffort = strings.TrimSpace(*m.ReasoningEffort)
		}
		if m.LLMCallTimeout != nil {
			agent.Config.LLMCallTimeout = *m.LLMCallTimeout
		}
	}

	// Retrieval overrides
	if ret := ov.OverrideRetrieval; ret != nil {
		if ret.RerankModelID != nil {
			agent.Config.RerankModelID = strings.TrimSpace(*ret.RerankModelID)
		}
		if ret.AllowSearchWithoutRerank != nil {
			agent.Config.AllowSearchWithoutRerank = *ret.AllowSearchWithoutRerank
		}
		if ret.EmbeddingTopK != nil {
			agent.Config.EmbeddingTopK = *ret.EmbeddingTopK
		}
		if ret.KeywordThreshold != nil {
			agent.Config.KeywordThreshold = *ret.KeywordThreshold
		}
		if ret.VectorThreshold != nil {
			agent.Config.VectorThreshold = *ret.VectorThreshold
		}
		if ret.RerankTopK != nil {
			agent.Config.RerankTopK = *ret.RerankTopK
		}
		if ret.RerankThreshold != nil {
			agent.Config.RerankThreshold = *ret.RerankThreshold
		}
		if ret.FAQPriorityEnabled != nil {
			agent.Config.FAQPriorityEnabled = *ret.FAQPriorityEnabled
		}
		if ret.FAQDirectAnswerThreshold != nil {
			agent.Config.FAQDirectAnswerThreshold = *ret.FAQDirectAnswerThreshold
		}
		if ret.FAQScoreBoost != nil {
			agent.Config.FAQScoreBoost = *ret.FAQScoreBoost
		}
		if ret.EnableQueryExpansion != nil {
			agent.Config.EnableQueryExpansion = *ret.EnableQueryExpansion
		}
		if ret.EnableRewrite != nil {
			agent.Config.EnableRewrite = *ret.EnableRewrite
		}
		if ret.KnowledgeOnly != nil {
			agent.Config.KnowledgeOnly = *ret.KnowledgeOnly
		}
		if ret.BoundaryStrategy != nil {
			agent.Config.BoundaryStrategy = strings.TrimSpace(*ret.BoundaryStrategy)
		}
		if ret.FallbackStrategy != nil {
			agent.Config.FallbackStrategy = strings.TrimSpace(*ret.FallbackStrategy)
		}
		if ret.CitationEnabled != nil {
			v := *ret.CitationEnabled
			agent.Config.CitationEnabled = &v
		}
	}

	if ov.OverrideSystemPrompt != nil {
		agent.Config.SystemPrompt = *ov.OverrideSystemPrompt
	}
	if ov.OverrideMaxIterations != nil {
		agent.Config.MaxIterations = *ov.OverrideMaxIterations
	}
}

func cloneCustomAgent(src *types.CustomAgent) (*types.CustomAgent, error) {
	if src == nil {
		return nil, nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	var dst types.CustomAgent
	if err := json.Unmarshal(raw, &dst); err != nil {
		return nil, err
	}
	return &dst, nil
}

func hasOracleContexts(ov *types.AgentEvalOverrides, cases []types.AgentEvalCaseInput) bool {
	if ov != nil && len(ov.OverrideOracleContexts) > 0 {
		return true
	}
	for _, c := range cases {
		if len(c.OracleContexts) > 0 {
			return true
		}
	}
	return false
}

func singleKBIfAny(kbs []string) string {
	if len(kbs) == 1 {
		return kbs[0]
	}
	return ""
}

func gradeAgentEvalCase(c types.AgentEvalCaseInput, actual string, execErr error) (bool, float64, []string) {
	if execErr != nil {
		return false, 0, []string{"execution error: " + execErr.Error()}
	}
	ans := strings.TrimSpace(actual)
	lowerAns := strings.ToLower(ans)

	if len(c.ExpectSubstrings) > 0 || len(c.RejectSubstrings) > 0 {
		totalChecks := len(c.ExpectSubstrings) + len(c.RejectSubstrings)
		passedChecks := 0
		var failures []string
		for _, want := range c.ExpectSubstrings {
			w := strings.TrimSpace(want)
			if w == "" {
				passedChecks++
				continue
			}
			if strings.Contains(lowerAns, strings.ToLower(w)) {
				passedChecks++
			} else {
				failures = append(failures, fmt.Sprintf("missing expected substring %q", w))
			}
		}
		for _, reject := range c.RejectSubstrings {
			r := strings.TrimSpace(reject)
			if r == "" {
				passedChecks++
				continue
			}
			if !strings.Contains(lowerAns, strings.ToLower(r)) {
				passedChecks++
			} else {
				failures = append(failures, fmt.Sprintf("contains rejected substring %q", r))
			}
		}
		score := 1.0
		if totalChecks > 0 {
			score = float64(passedChecks) / float64(totalChecks)
		}
		return len(failures) == 0, score, failures
	}

	expected := strings.TrimSpace(c.ExpectedAnswer)
	if expected != "" {
		if strings.Contains(lowerAns, strings.ToLower(expected)) {
			return true, 1.0, nil
		}
		f1 := tokenOverlapF1(expected, ans)
		if f1 >= 0.5 {
			return true, f1, nil
		}
		return false, f1, []string{fmt.Sprintf("answer overlap F1 %.2f < 0.50", f1)}
	}

	if ans == "" {
		return false, 0, []string{"empty answer"}
	}
	return true, 1.0, nil
}

// tokenOverlapF1 computes a language-agnostic (CJK + Latin) bag-of-tokens F1 score in [0, 1].
func tokenOverlapF1(expected, actual string) float64 {
	expTokens := evalTokenize(expected)
	actTokens := evalTokenize(actual)
	if len(expTokens) == 0 || len(actTokens) == 0 {
		return 0
	}
	expCounts := make(map[string]int, len(expTokens))
	for _, t := range expTokens {
		expCounts[t]++
	}
	actCounts := make(map[string]int, len(actTokens))
	for _, t := range actTokens {
		actCounts[t]++
	}
	overlap := 0
	for tok, c := range actCounts {
		if ec := expCounts[tok]; ec > 0 {
			if c < ec {
				overlap += c
			} else {
				overlap += ec
			}
		}
	}
	if overlap == 0 {
		return 0
	}
	prec := float64(overlap) / float64(len(actTokens))
	rec := float64(overlap) / float64(len(expTokens))
	return 2 * prec * rec / (prec + rec)
}

func evalTokenize(s string) []string {
	var tokens []string
	var word strings.Builder
	flushWord := func() {
		if word.Len() > 0 {
			tokens = append(tokens, strings.ToLower(word.String()))
			word.Reset()
		}
	}
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			tokens = append(tokens, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			word.WriteRune(r)
		default:
			flushWord()
		}
	}
	flushWord()
	return tokens
}

// markParetoFrontier identifies runs that are not dominated in (higher quality, lower latency, lower tokens).
func markParetoFrontier(entries []types.AgentEvalCompareEntry) []string {
	var frontier []string
	for i := range entries {
		if entries[i].Summary == nil {
			continue
		}
		dominated := false
		for j := range entries {
			if i == j || entries[j].Summary == nil {
				continue
			}
			if dominatesEvalSummary(entries[j].Summary, entries[i].Summary) {
				dominated = true
				break
			}
		}
		entries[i].ParetoOptimal = !dominated
		if !dominated {
			frontier = append(frontier, entries[i].RunID)
		}
	}
	return frontier
}

// dominatesEvalSummary returns true if a dominates b:
// quality(a) >= quality(b), latency(a) <= latency(b), tokens(a) <= tokens(b), with at least one strict improvement.
func dominatesEvalSummary(a, b *types.AgentEvalSummary) bool {
	if a == nil || b == nil {
		return false
	}
	qA, qB := a.PassRate, b.PassRate
	if a.K > 1 && b.K > 1 {
		qA, qB = a.PassAtK, b.PassAtK
	}
	betterOrEq := qA >= qB && a.AvgLatencyMs <= b.AvgLatencyMs && a.TotalTokens <= b.TotalTokens
	strictlyBetter := qA > qB || a.AvgLatencyMs < b.AvgLatencyMs || a.TotalTokens < b.TotalTokens
	return betterOrEq && strictlyBetter
}

func diffEffectiveSnapshots(base, curr *types.EffectiveConfigSnapshot) []types.AgentEvalConfigDiffItem {
	if base == nil || curr == nil {
		return nil
	}
	var diffs []types.AgentEvalConfigDiffItem
	cmp := func(field string, a, b any) {
		if !reflect.DeepEqual(a, b) {
			diffs = append(diffs, types.AgentEvalConfigDiffItem{
				Field:    field,
				Baseline: a,
				Current:  b,
			})
		}
	}

	bEff := base.Effective
	cEff := curr.Effective
	cmp("refs.model_profile", base.Refs.ModelProfile, curr.Refs.ModelProfile)
	cmp("refs.retrieval_profile", base.Refs.RetrievalProfile, curr.Refs.RetrievalProfile)
	cmp("refs.capability_packs", base.Refs.CapabilityPacks, curr.Refs.CapabilityPacks)
	cmp("agent_mode", bEff.AgentMode, cEff.AgentMode)
	cmp("access_level", bEff.AccessLevel, cEff.AccessLevel)
	cmp("model.model_id", bEff.Model.ModelID, cEff.Model.ModelID)
	cmp("model.query_understand_model_id", bEff.Model.QueryUnderstandModelID, cEff.Model.QueryUnderstandModelID)
	cmp("model.temperature", bEff.Model.Temperature, cEff.Model.Temperature)
	cmp("model.max_completion_tokens", bEff.Model.MaxCompletionTokens, cEff.Model.MaxCompletionTokens)
	cmp("model.thinking", bEff.Model.Thinking, cEff.Model.Thinking)
	cmp("model.reasoning_effort", bEff.Model.ReasoningEffort, cEff.Model.ReasoningEffort)
	cmp("model.llm_call_timeout", bEff.Model.LLMCallTimeout, cEff.Model.LLMCallTimeout)
	cmp("retrieval.strategy", bEff.Retrieval.Strategy, cEff.Retrieval.Strategy)
	cmp("retrieval.rerank_model_id", bEff.Retrieval.RerankModelID, cEff.Retrieval.RerankModelID)
	cmp("retrieval.allow_search_without_rerank", bEff.Retrieval.AllowSearchWithoutRerank, cEff.Retrieval.AllowSearchWithoutRerank)
	cmp("retrieval.embedding_top_k", bEff.Retrieval.EmbeddingTopK, cEff.Retrieval.EmbeddingTopK)
	cmp("retrieval.keyword_threshold", bEff.Retrieval.KeywordThreshold, cEff.Retrieval.KeywordThreshold)
	cmp("retrieval.vector_threshold", bEff.Retrieval.VectorThreshold, cEff.Retrieval.VectorThreshold)
	cmp("retrieval.rerank_top_k", bEff.Retrieval.RerankTopK, cEff.Retrieval.RerankTopK)
	cmp("retrieval.rerank_threshold", bEff.Retrieval.RerankThreshold, cEff.Retrieval.RerankThreshold)
	cmp("retrieval.faq_priority_enabled", bEff.Retrieval.FAQPriorityEnabled, cEff.Retrieval.FAQPriorityEnabled)
	cmp("retrieval.boundary_strategy", bEff.Retrieval.BoundaryStrategy, cEff.Retrieval.BoundaryStrategy)
	cmp("retrieval.fallback_strategy", bEff.Retrieval.FallbackStrategy, cEff.Retrieval.FallbackStrategy)
	cmp("retrieval.citation_enabled", bEff.Retrieval.CitationEnabled, cEff.Retrieval.CitationEnabled)
	cmp("retrieval.oracle_context_mode", bEff.Retrieval.OracleContextMode, cEff.Retrieval.OracleContextMode)
	cmp("kb_ids", bEff.KBIDs, cEff.KBIDs)
	cmp("tools", bEff.Tools, cEff.Tools)
	cmp("prompt_sha256", base.PromptSHA256, curr.PromptSHA256)
	cmp("max_iterations", bEff.MaxIterations, cEff.MaxIterations)
	return diffs
}
