import { get, post } from '@/utils/request'

export type AgentEvalStatus = 'pending' | 'running' | 'success' | 'failed'

export interface AgentEvalModelOverride {
  model_id?: string
  query_understand_model_id?: string
  temperature?: number
  max_completion_tokens?: number
  thinking?: boolean
  reasoning_effort?: string
  llm_call_timeout?: number
}

export interface AgentEvalRetrievalOverride {
  rerank_model_id?: string
  allow_search_without_rerank?: boolean
  embedding_top_k?: number
  keyword_threshold?: number
  vector_threshold?: number
  rerank_top_k?: number
  rerank_threshold?: number
  faq_priority_enabled?: boolean
  faq_direct_answer_threshold?: number
  faq_score_boost?: number
  enable_query_expansion?: boolean
  enable_rewrite?: boolean
  knowledge_only?: boolean
  boundary_strategy?: 'strict_refuse' | 'helpful_clues' | 'open_fallback' | ''
  fallback_strategy?: 'fixed' | 'model' | ''
  citation_enabled?: boolean
}

export interface AgentEvalOverrides {
  override_kb_ids?: string[]
  override_retrieval_profile_id?: string
  override_retrieval?: AgentEvalRetrievalOverride
  override_model_profile_id?: string
  override_model?: AgentEvalModelOverride
  override_oracle_contexts?: string[]
  override_system_prompt?: string
  override_max_iterations?: number
}

export interface AgentEvalCaseInput {
  case_id?: string
  query: string
  expected_answer?: string
  expect_substrings?: string[]
  reject_substrings?: string[]
  oracle_contexts?: string[]
  replay_fixture?: Record<string, unknown>
}

export interface AgentEvalRunRequest {
  agent_id: string
  dataset_id?: string
  cases?: AgentEvalCaseInput[]
  runs_per_case?: number
  overrides?: AgentEvalOverrides
  replay_fixture?: Record<string, unknown>
  sync?: boolean
}

export interface AgentEvalToolCall {
  tool_name: string
  arguments?: Record<string, unknown>
  success: boolean
  error?: string
  duration_ms?: number
}

export interface AgentEvalSummary {
  total_cases: number
  total_trials: number
  passed_trials: number
  failed_trials: number
  error_trials: number
  pass_rate: number
  k: number
  pass_at_k: number
  pass_pow_k: number
  avg_score: number
  avg_latency_ms: number
  p95_latency_ms: number
  total_prompt_tokens: number
  total_completion_tokens: number
  total_tokens: number
}

export interface AgentEvalRun {
  id: string
  tenant_id: number
  agent_id: string
  dataset_id?: string
  config_sha256: string
  prompt_sha256: string
  status: AgentEvalStatus
  runs_per_case: number
  overrides?: AgentEvalOverrides
  summary?: AgentEvalSummary
  error_message?: string
  created_by?: string
  created_at: string
  completed_at?: string
}

export interface AgentEvalCaseResult {
  id: string
  run_id: string
  tenant_id: number
  case_id: string
  trial_index: number
  query: string
  expected_answer?: string
  actual_answer: string
  passed: boolean
  score: number
  failure_reasons?: string[]
  tool_calls?: AgentEvalToolCall[]
  latency_ms: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  error_message?: string
  created_at: string
}

export interface EffectiveConfigSnapshot {
  agent_id: string
  config_sha256: string
  prompt_sha256: string
  refs: {
    model_profile?: string
    retrieval_profile?: string
    capability_packs?: string[]
    system_prompt_id?: string
    ops_mode?: string
  }
  effective: {
    agent_mode: string
    access_level: string
    model: Record<string, unknown>
    retrieval: Record<string, unknown>
    tools: string[]
    kb_ids: string[]
    system_prompt_id?: string
    prompt_sha256: string
    max_iterations?: number
    multi_turn_enabled?: boolean
    web_search_enabled?: boolean
  }
}

export interface AgentEvalRunDetail {
  run: AgentEvalRun
  snapshot?: EffectiveConfigSnapshot
  cases: AgentEvalCaseResult[]
}

export interface AgentEvalConfigDiffItem {
  field: string
  baseline: unknown
  current: unknown
}

export interface AgentEvalConfigDiff {
  run_id: string
  baseline_run_id: string
  changes: AgentEvalConfigDiffItem[]
}

export interface AgentEvalCompareEntry {
  run_id: string
  agent_id: string
  dataset_id?: string
  config_sha256: string
  prompt_sha256: string
  status: AgentEvalStatus
  runs_per_case: number
  summary?: AgentEvalSummary
  overrides?: AgentEvalOverrides
  snapshot?: EffectiveConfigSnapshot
  pareto_optimal: boolean
  created_at: string
}

export interface AgentEvalCompareResponse {
  runs: AgentEvalCompareEntry[]
  config_diffs: AgentEvalConfigDiff[]
  pareto_frontier: string[]
}

export interface ListAgentEvalRunsParams {
  agent_id?: string
  config_sha256?: string
  limit?: number
  offset?: number
}

export function createAgentEvalRun(payload: AgentEvalRunRequest) {
  return post<{ success: boolean; data: AgentEvalRun | AgentEvalRunDetail }>(
    '/api/v1/agent-evaluations',
    payload,
  )
}

export function listAgentEvalRuns(params: ListAgentEvalRunsParams = {}) {
  const qs = new URLSearchParams()
  if (params.agent_id) qs.set('agent_id', params.agent_id)
  if (params.config_sha256) qs.set('config_sha256', params.config_sha256)
  if (params.limit != null) qs.set('limit', String(params.limit))
  if (params.offset != null) qs.set('offset', String(params.offset))
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return get<{ success: boolean; data: AgentEvalRun[]; total: number }>(
    `/api/v1/agent-evaluations${suffix}`,
  )
}

export function getAgentEvalRunDetail(runId: string) {
  return get<{ success: boolean; data: AgentEvalRunDetail }>(
    `/api/v1/agent-evaluations/${encodeURIComponent(runId)}`,
  )
}

export function compareAgentEvalRuns(runIds: string[]) {
  const qs = new URLSearchParams({ run_ids: runIds.join(',') })
  return get<{ success: boolean; data: AgentEvalCompareResponse }>(
    `/api/v1/agent-evaluations/compare?${qs.toString()}`,
  )
}
