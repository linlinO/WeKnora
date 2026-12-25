package types

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"
)

// EvaluationTaskRecord persists legacy RAG EvaluationService tasks so results survive restarts.
type EvaluationTaskRecord struct {
	ID           string    `gorm:"column:id;type:varchar(128);primaryKey" json:"id"`
	TenantID     uint64    `gorm:"column:tenant_id;not null;default:0;index" json:"tenant_id"`
	DatasetID    string    `gorm:"column:dataset_id;type:varchar(128);not null;default:''" json:"dataset_id"`
	Status       int       `gorm:"column:status;not null;default:0" json:"status"`
	ErrMsg       string    `gorm:"column:err_msg;type:text;not null;default:''" json:"err_msg"`
	Total        int       `gorm:"column:total;not null;default:0" json:"total"`
	Finished     int       `gorm:"column:finished;not null;default:0" json:"finished"`
	ConfigSHA256 string    `gorm:"column:config_sha256;type:varchar(64);not null;default:''" json:"config_sha256"`
	DetailJSON   string    `gorm:"column:detail_json;type:text;not null;default:'{}'" json:"detail_json"`
	StartTime    time.Time `gorm:"column:start_time;not null" json:"start_time"`
	CreatedAt    time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt    time.Time `gorm:"column:updated_at" json:"updated_at"`
}

func (EvaluationTaskRecord) TableName() string { return "evaluation_tasks" }

const (
	AgentEvalStatusPending = "pending"
	AgentEvalStatusRunning = "running"
	AgentEvalStatusSuccess = "success"
	AgentEvalStatusFailed  = "failed"
)

// AgentEvalModelOverride holds pointer-typed model overrides for Stage B orthogonal evaluation.
// A nil field inherits the agent's configured value (§3.1 override semantics).
type AgentEvalModelOverride struct {
	ModelID                *string  `json:"model_id,omitempty"`
	QueryUnderstandModelID *string  `json:"query_understand_model_id,omitempty"`
	Temperature            *float64 `json:"temperature,omitempty"`
	MaxCompletionTokens    *int     `json:"max_completion_tokens,omitempty"`
	Thinking               *bool    `json:"thinking,omitempty"`
	ReasoningEffort        *string  `json:"reasoning_effort,omitempty"`
	LLMCallTimeout         *int     `json:"llm_call_timeout,omitempty"`
}

// AgentEvalRetrievalOverride holds pointer-typed retrieval/boundary overrides for evaluation.
// A nil field inherits the agent's configured value (§3.1 override semantics).
type AgentEvalRetrievalOverride struct {
	RerankModelID            *string  `json:"rerank_model_id,omitempty"`
	AllowSearchWithoutRerank *bool    `json:"allow_search_without_rerank,omitempty"`
	EmbeddingTopK            *int     `json:"embedding_top_k,omitempty"`
	KeywordThreshold         *float64 `json:"keyword_threshold,omitempty"`
	VectorThreshold          *float64 `json:"vector_threshold,omitempty"`
	RerankTopK               *int     `json:"rerank_top_k,omitempty"`
	RerankThreshold          *float64 `json:"rerank_threshold,omitempty"`
	FAQPriorityEnabled       *bool    `json:"faq_priority_enabled,omitempty"`
	FAQDirectAnswerThreshold *float64 `json:"faq_direct_answer_threshold,omitempty"`
	FAQScoreBoost            *float64 `json:"faq_score_boost,omitempty"`
	EnableQueryExpansion     *bool    `json:"enable_query_expansion,omitempty"`
	EnableRewrite            *bool    `json:"enable_rewrite,omitempty"`
	KnowledgeOnly            *bool    `json:"knowledge_only,omitempty"`
	BoundaryStrategy         *string  `json:"boundary_strategy,omitempty"`
	FallbackStrategy         *string  `json:"fallback_strategy,omitempty"`
	CitationEnabled          *bool    `json:"citation_enabled,omitempty"`
}

// AgentEvalOverrides defines the Evaluation Override Hook (§5.3).
// Overrides are applied to an in-memory clone of the agent and NEVER mutate the DB record.
type AgentEvalOverrides struct {
	// OverrideKBIDs overrides the agent's knowledge base scope (Stage A: fixed model, swap KBs).
	OverrideKBIDs []string `json:"override_kb_ids,omitempty"`
	// OverrideRetrievalProfileID overrides the agent's RetrievalProfile by ID (Phase 3).
	OverrideRetrievalProfileID *string `json:"override_retrieval_profile_id,omitempty"`
	// OverrideRetrieval overrides retrieval and boundary parameters.
	OverrideRetrieval *AgentEvalRetrievalOverride `json:"override_retrieval,omitempty"`
	// OverrideModelProfileID overrides the agent's ModelProfile by ID (Phase 3, Stage B).
	OverrideModelProfileID *string `json:"override_model_profile_id,omitempty"`
	// OverrideModel overrides model selection and generation parameters (Stage B: fixed KB, swap models).
	OverrideModel *AgentEvalModelOverride `json:"override_model,omitempty"`
	// OverrideOracleContexts skips retrieval and injects gold contexts directly (Phase 0 upper-bound test).
	OverrideOracleContexts []string `json:"override_oracle_contexts,omitempty"`
	// OverrideSystemPrompt optionally overrides the agent's system prompt for prompt ablation experiments.
	OverrideSystemPrompt *string `json:"override_system_prompt,omitempty"`
	// OverrideMaxIterations optionally overrides ReAct max iterations.
	OverrideMaxIterations *int `json:"override_max_iterations,omitempty"`
}

// AgentEvalCaseInput describes one inline evaluation test case.
type AgentEvalCaseInput struct {
	CaseID           string          `json:"case_id,omitempty"`
	Query            string          `json:"query"`
	ExpectedAnswer   string          `json:"expected_answer,omitempty"`
	ExpectSubstrings []string        `json:"expect_substrings,omitempty"`
	RejectSubstrings []string        `json:"reject_substrings,omitempty"`
	OracleContexts   []string        `json:"oracle_contexts,omitempty"`
	ReplayFixture    json.RawMessage `json:"replay_fixture,omitempty"`
}

// AgentEvalRunRequest is the input payload for POST /api/v1/agent-evaluations.
type AgentEvalRunRequest struct {
	AgentID       string               `json:"agent_id" binding:"required"`
	DatasetID     string               `json:"dataset_id,omitempty"`
	Cases         []AgentEvalCaseInput `json:"cases,omitempty"`
	RunsPerCase   int                  `json:"runs_per_case,omitempty"`
	Overrides     *AgentEvalOverrides  `json:"overrides,omitempty"`
	ReplayFixture json.RawMessage      `json:"replay_fixture,omitempty"`
	Sync          bool                 `json:"sync,omitempty"`
}

// AgentEvalToolCall captures one tool invocation observed during a trial.
type AgentEvalToolCall struct {
	ToolName   string         `json:"tool_name"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	Success    bool           `json:"success"`
	Error      string         `json:"error,omitempty"`
	DurationMs int64          `json:"duration_ms,omitempty"`
}

// AgentEvalSummary holds aggregated evaluation metrics for one run.
type AgentEvalSummary struct {
	TotalCases            int     `json:"total_cases"`
	TotalTrials           int     `json:"total_trials"`
	PassedTrials          int     `json:"passed_trials"`
	FailedTrials          int     `json:"failed_trials"`
	ErrorTrials           int     `json:"error_trials"`
	PassRate              float64 `json:"pass_rate"`
	K                     int     `json:"k"`
	PassAtK               float64 `json:"pass_at_k"`
	PassPowK              float64 `json:"pass_pow_k"`
	AvgScore              float64 `json:"avg_score"`
	AvgLatencyMs          float64 `json:"avg_latency_ms"`
	P95LatencyMs          int64   `json:"p95_latency_ms"`
	TotalPromptTokens     int     `json:"total_prompt_tokens"`
	TotalCompletionTokens int     `json:"total_completion_tokens"`
	TotalTokens           int     `json:"total_tokens"`
}

// AgentEvalRun persists run-level metadata and summary in agent_eval_runs.
type AgentEvalRun struct {
	ID            string     `gorm:"column:id;type:varchar(64);primaryKey" json:"id"`
	TenantID      uint64     `gorm:"column:tenant_id;not null;default:0;index" json:"tenant_id"`
	AgentID       string     `gorm:"column:agent_id;type:varchar(64);not null;index" json:"agent_id"`
	DatasetID     string     `gorm:"column:dataset_id;type:varchar(128);not null;default:''" json:"dataset_id,omitempty"`
	ConfigSHA256  string     `gorm:"column:config_sha256;type:varchar(64);not null;default:'';index" json:"config_sha256"`
	PromptSHA256  string     `gorm:"column:prompt_sha256;type:varchar(64);not null;default:''" json:"prompt_sha256"`
	OverridesJSON string     `gorm:"column:overrides_json;type:text;not null;default:'{}'" json:"-"`
	Status        string     `gorm:"column:status;type:varchar(20);not null;default:'pending'" json:"status"`
	RunsPerCase   int        `gorm:"column:runs_per_case;not null;default:1" json:"runs_per_case"`
	SummaryJSON   string     `gorm:"column:summary_json;type:text;not null;default:'{}'" json:"-"`
	ErrorMessage  string     `gorm:"column:error_message;type:text;not null;default:''" json:"error_message,omitempty"`
	CreatedBy     string     `gorm:"column:created_by;type:varchar(64);not null;default:''" json:"created_by,omitempty"`
	CreatedAt     time.Time  `gorm:"column:created_at" json:"created_at"`
	CompletedAt   *time.Time `gorm:"column:completed_at" json:"completed_at,omitempty"`

	// Decoded convenience fields
	Overrides *AgentEvalOverrides `gorm:"-" json:"overrides,omitempty"`
	Summary   *AgentEvalSummary   `gorm:"-" json:"summary,omitempty"`
}

func (AgentEvalRun) TableName() string { return "agent_eval_runs" }

// EncodeFields serializes Overrides and Summary into valid JSON columns.
func (r *AgentEvalRun) EncodeFields() {
	if r == nil {
		return
	}
	if r.Overrides != nil {
		if b, err := json.Marshal(r.Overrides); err == nil {
			r.OverridesJSON = string(b)
		}
	}
	if strings.TrimSpace(r.OverridesJSON) == "" {
		r.OverridesJSON = "{}"
	}
	if r.Summary != nil {
		if b, err := json.Marshal(r.Summary); err == nil {
			r.SummaryJSON = string(b)
		}
	}
	if strings.TrimSpace(r.SummaryJSON) == "" {
		r.SummaryJSON = "{}"
	}
}

// DecodeFields hydrates Overrides and Summary from persisted JSON columns.
func (r *AgentEvalRun) DecodeFields() {
	if r == nil {
		return
	}
	if raw := strings.TrimSpace(r.OverridesJSON); raw != "" && raw != "{}" && raw != "null" {
		var ov AgentEvalOverrides
		if err := json.Unmarshal([]byte(raw), &ov); err == nil {
			r.Overrides = &ov
		}
	}
	if raw := strings.TrimSpace(r.SummaryJSON); raw != "" && raw != "{}" && raw != "null" {
		var sum AgentEvalSummary
		if err := json.Unmarshal([]byte(raw), &sum); err == nil {
			r.Summary = &sum
		}
	}
}

// AgentEvalCaseResult persists one trial result of one case in agent_eval_case_results.
type AgentEvalCaseResult struct {
	ID                 string    `gorm:"column:id;type:varchar(64);primaryKey" json:"id"`
	RunID              string    `gorm:"column:run_id;type:varchar(64);not null;index" json:"run_id"`
	TenantID           uint64    `gorm:"column:tenant_id;not null;default:0;index" json:"tenant_id"`
	CaseID             string    `gorm:"column:case_id;type:varchar(128);not null" json:"case_id"`
	TrialIndex         int       `gorm:"column:trial_index;not null;default:0" json:"trial_index"`
	Query              string    `gorm:"column:query;type:text;not null;default:''" json:"query"`
	ExpectedAnswer     string    `gorm:"column:expected_answer;type:text;not null;default:''" json:"expected_answer,omitempty"`
	ActualAnswer       string    `gorm:"column:actual_answer;type:text;not null;default:''" json:"actual_answer"`
	Passed             bool      `gorm:"column:passed;not null;default:false" json:"passed"`
	Score              float64   `gorm:"column:score;not null;default:0" json:"score"`
	FailureReasonsJSON string    `gorm:"column:failure_reasons_json;type:text;not null;default:'[]'" json:"-"`
	ToolCallsJSON      string    `gorm:"column:tool_calls_json;type:text;not null;default:'[]'" json:"-"`
	LatencyMs          int64     `gorm:"column:latency_ms;not null;default:0" json:"latency_ms"`
	PromptTokens       int       `gorm:"column:prompt_tokens;not null;default:0" json:"prompt_tokens"`
	CompletionTokens   int       `gorm:"column:completion_tokens;not null;default:0" json:"completion_tokens"`
	TotalTokens        int       `gorm:"column:total_tokens;not null;default:0" json:"total_tokens"`
	ErrorMessage       string    `gorm:"column:error_message;type:text;not null;default:''" json:"error_message,omitempty"`
	CreatedAt          time.Time `gorm:"column:created_at" json:"created_at"`

	// Decoded convenience fields
	FailureReasons []string            `gorm:"-" json:"failure_reasons,omitempty"`
	ToolCalls      []AgentEvalToolCall `gorm:"-" json:"tool_calls,omitempty"`
}

func (AgentEvalCaseResult) TableName() string { return "agent_eval_case_results" }

// EncodeFields serializes slice columns into valid JSON strings.
func (c *AgentEvalCaseResult) EncodeFields() {
	if c == nil {
		return
	}
	if c.FailureReasons == nil {
		c.FailureReasons = []string{}
	}
	if b, err := json.Marshal(c.FailureReasons); err == nil {
		c.FailureReasonsJSON = string(b)
	}
	if strings.TrimSpace(c.FailureReasonsJSON) == "" {
		c.FailureReasonsJSON = "[]"
	}
	if c.ToolCalls == nil {
		c.ToolCalls = []AgentEvalToolCall{}
	}
	if b, err := json.Marshal(c.ToolCalls); err == nil {
		c.ToolCallsJSON = string(b)
	}
	if strings.TrimSpace(c.ToolCallsJSON) == "" {
		c.ToolCallsJSON = "[]"
	}
}

// DecodeFields hydrates slice columns from persisted JSON strings.
func (c *AgentEvalCaseResult) DecodeFields() {
	if c == nil {
		return
	}
	c.FailureReasons = nil
	if raw := strings.TrimSpace(c.FailureReasonsJSON); raw != "" && raw != "[]" && raw != "null" {
		_ = json.Unmarshal([]byte(raw), &c.FailureReasons)
	}
	c.ToolCalls = nil
	if raw := strings.TrimSpace(c.ToolCallsJSON); raw != "" && raw != "[]" && raw != "null" {
		_ = json.Unmarshal([]byte(raw), &c.ToolCalls)
	}
}

// AgentEvalRunDetail is returned by GET /api/v1/agent-evaluations/:id.
type AgentEvalRunDetail struct {
	Run      *AgentEvalRun            `json:"run"`
	Snapshot *EffectiveConfigSnapshot `json:"snapshot,omitempty"`
	Cases    []*AgentEvalCaseResult   `json:"cases"`
}

// AgentEvalListFilter defines filter options for GET /api/v1/agent-evaluations.
type AgentEvalListFilter struct {
	AgentID      string
	ConfigSHA256 string
	Limit        int
	Offset       int
}

// AgentEvalConfigDiffItem describes one effective configuration difference against the baseline run.
type AgentEvalConfigDiffItem struct {
	Field    string `json:"field"`
	Baseline any    `json:"baseline"`
	Current  any    `json:"current"`
}

// AgentEvalConfigDiff lists effective config differences for a compared run relative to baseline_run_id.
type AgentEvalConfigDiff struct {
	RunID         string                    `json:"run_id"`
	BaselineRunID string                    `json:"baseline_run_id"`
	Changes       []AgentEvalConfigDiffItem `json:"changes"`
}

// AgentEvalCompareEntry represents one row of the Pareto comparison table.
type AgentEvalCompareEntry struct {
	RunID         string                   `json:"run_id"`
	AgentID       string                   `json:"agent_id"`
	DatasetID     string                   `json:"dataset_id,omitempty"`
	ConfigSHA256  string                   `json:"config_sha256"`
	PromptSHA256  string                   `json:"prompt_sha256"`
	Status        string                   `json:"status"`
	RunsPerCase   int                      `json:"runs_per_case"`
	Summary       *AgentEvalSummary        `json:"summary,omitempty"`
	Overrides     *AgentEvalOverrides      `json:"overrides,omitempty"`
	Snapshot      *EffectiveConfigSnapshot `json:"snapshot,omitempty"`
	ParetoOptimal bool                     `json:"pareto_optimal"`
	CreatedAt     time.Time                `json:"created_at"`
}

// AgentEvalCompareResponse is returned by GET /api/v1/agent-evaluations/compare?run_ids=a,b.
type AgentEvalCompareResponse struct {
	Runs           []AgentEvalCompareEntry `json:"runs"`
	ConfigDiffs    []AgentEvalConfigDiff   `json:"config_diffs"`
	ParetoFrontier []string                `json:"pareto_frontier"`
}

// ComputePassAtK calculates the unbiased pass@k estimator: 1 - C(n-c, k) / C(n, k).
// When n == k, this equals 1.0 if c >= 1 (at least one pass) and 0.0 otherwise.
func ComputePassAtK(n, c, k int) float64 {
	if n <= 0 || k <= 0 || c <= 0 {
		return 0
	}
	if k > n {
		k = n
	}
	if n-c < k {
		return 1.0
	}
	// Compute C(n-c, k) / C(n, k) stably in product form.
	failProb := 1.0
	for i := 0; i < k; i++ {
		failProb *= float64(n-c-i) / float64(n-i)
	}
	val := 1.0 - failProb
	if val < 0 {
		return 0
	}
	if val > 1 {
		return 1
	}
	return val
}

// ComputePassPowK calculates pass^k (all-k reliability): C(c, k) / C(n, k).
// When n == k, this equals 1.0 iff c == k (all k trials passed) and 0.0 otherwise.
func ComputePassPowK(n, c, k int) float64 {
	if n <= 0 || k <= 0 || c < k {
		return 0
	}
	if k > n {
		k = n
	}
	if c < k {
		return 0
	}
	prob := 1.0
	for i := 0; i < k; i++ {
		prob *= float64(c-i) / float64(n-i)
	}
	if prob < 0 {
		return 0
	}
	if prob > 1 {
		return 1
	}
	return prob
}

// ComputeAgentEvalSummary aggregates trial results into pass rate, pass@k, pass^k, latency, and token metrics.
func ComputeAgentEvalSummary(results []*AgentEvalCaseResult, k int) AgentEvalSummary {
	if k <= 0 {
		k = 1
	}
	sum := AgentEvalSummary{K: k}
	if len(results) == 0 {
		return sum
	}

	type caseAgg struct {
		total  int
		passed int
	}
	byCase := make(map[string]*caseAgg)
	latencies := make([]int64, 0, len(results))
	var totalScore float64
	var totalLatency int64

	for _, r := range results {
		if r == nil {
			continue
		}
		sum.TotalTrials++
		if r.Passed {
			sum.PassedTrials++
		} else {
			sum.FailedTrials++
		}
		if strings.TrimSpace(r.ErrorMessage) != "" {
			sum.ErrorTrials++
		}
		totalScore += r.Score
		totalLatency += r.LatencyMs
		latencies = append(latencies, r.LatencyMs)
		sum.TotalPromptTokens += r.PromptTokens
		sum.TotalCompletionTokens += r.CompletionTokens
		sum.TotalTokens += r.TotalTokens

		agg, ok := byCase[r.CaseID]
		if !ok {
			agg = &caseAgg{}
			byCase[r.CaseID] = agg
		}
		agg.total++
		if r.Passed {
			agg.passed++
		}
	}

	sum.TotalCases = len(byCase)
	if sum.TotalTrials > 0 {
		sum.PassRate = float64(sum.PassedTrials) / float64(sum.TotalTrials)
		sum.AvgScore = totalScore / float64(sum.TotalTrials)
		sum.AvgLatencyMs = float64(totalLatency) / float64(sum.TotalTrials)
	}

	if len(latencies) > 0 {
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		idx := int(math.Ceil(0.95*float64(len(latencies)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(latencies) {
			idx = len(latencies) - 1
		}
		sum.P95LatencyMs = latencies[idx]
	}

	if len(byCase) > 0 {
		var passAtKSum, passPowKSum float64
		for _, agg := range byCase {
			effectiveK := k
			if effectiveK > agg.total {
				effectiveK = agg.total
			}
			passAtKSum += ComputePassAtK(agg.total, agg.passed, effectiveK)
			passPowKSum += ComputePassPowK(agg.total, agg.passed, effectiveK)
		}
		sum.PassAtK = passAtKSum / float64(len(byCase))
		sum.PassPowK = passPowKSum / float64(len(byCase))
	}

	return sum
}
