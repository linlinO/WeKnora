import { get, post, put, del } from '@/utils/request'

export type RetrievalStrategy = 'chunk_rag' | 'wiki' | 'hybrid_rag_wiki'

export interface ModelRoutingPolicy {
  enabled: boolean
  escalation_model_id?: string
  escalation_effort?: string
  trigger_conditions?: string[]
}

export interface ModelProfileRevision {
  profile_id: string
  revision: number
  content_sha256: string
  primary_model_id: string
  query_model_id?: string
  temperature: number
  max_completion_tokens: number
  reasoning_effort?: string
  llm_call_timeout_sec?: number
  routing_policy?: ModelRoutingPolicy
  created_by?: string
  created_at: string
}

export interface ModelProfileDetail {
  id: string
  tenant_id: number
  name: string
  description: string
  current_revision: number
  created_by?: string
  created_at: string
  updated_at: string
  current?: ModelProfileRevision
}

export interface ModelProfilePayload {
  name: string
  description?: string
  primary_model_id: string
  query_model_id?: string
  temperature?: number
  max_completion_tokens?: number
  reasoning_effort?: string
  llm_call_timeout_sec?: number
  routing_policy?: ModelRoutingPolicy
}

export interface ModelOverride {
  primary_model_id?: string
  query_model_id?: string
  temperature?: number
  max_completion_tokens?: number
  thinking?: boolean
  reasoning_effort?: string
  llm_call_timeout_sec?: number
}

export interface RetrievalProfileRevision {
  profile_id: string
  revision: number
  content_sha256: string
  strategy: RetrievalStrategy
  rerank_model_id?: string
  allow_search_without_rerank: boolean
  embedding_top_k: number
  keyword_threshold: number
  vector_threshold: number
  rerank_top_k: number
  rerank_threshold: number
  faq_priority_enabled: boolean
  faq_direct_answer_threshold: number
  faq_score_boost: number
  enable_query_expansion: boolean
  enable_rewrite: boolean
  boundary_strategy?: '' | 'strict_refuse' | 'helpful_clues' | 'open_fallback'
  fallback_strategy: 'fixed' | 'model'
  fallback_response?: string
  citation_enabled: boolean
  created_by?: string
  created_at: string
}

export interface RetrievalProfileDetail {
  id: string
  tenant_id: number
  name: string
  description: string
  current_revision: number
  created_by?: string
  created_at: string
  updated_at: string
  current?: RetrievalProfileRevision
}

export interface RetrievalProfilePayload {
  name: string
  description?: string
  strategy?: RetrievalStrategy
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
  boundary_strategy?: '' | 'strict_refuse' | 'helpful_clues' | 'open_fallback'
  fallback_strategy?: 'fixed' | 'model'
  fallback_response?: string
  citation_enabled?: boolean
}

export interface RetrievalOverride {
  strategy?: RetrievalStrategy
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
  boundary_strategy?: '' | 'strict_refuse' | 'helpful_clues' | 'open_fallback'
  fallback_strategy?: 'fixed' | 'model'
  fallback_response?: string
  citation_enabled?: boolean
}

export interface ContextGateSpec {
  extractor_id: string
  required_slots?: string[]
  render_slots?: string[]
  switch_mode?: 'auto' | 'manual_reset'
  primary_slot?: string
  missing_slots_template?: string
  switch_notice_template?: string
}

export interface CapabilityPack {
  id: string
  name: string
  description?: string
  tools: string[]
  requires_context: boolean
  aci_prompt_template_id?: string
  context_gate?: ContextGateSpec
  workspace_persist: boolean
  forces_react: boolean
  requires_single_kb?: boolean
  supported_file_types?: string[]
  builtin: boolean
}

// ---------- ModelProfile APIs ----------

export function listModelProfiles() {
  return get<{ success: boolean; data: ModelProfileDetail[] }>('/api/v1/model-profiles')
}

export function getModelProfile(id: string) {
  return get<{ success: boolean; data: ModelProfileDetail }>(`/api/v1/model-profiles/${encodeURIComponent(id)}`)
}

export function createModelProfile(payload: ModelProfilePayload) {
  return post<{ success: boolean; data: ModelProfileDetail }>('/api/v1/model-profiles', payload)
}

export function updateModelProfile(id: string, payload: ModelProfilePayload) {
  return put<{ success: boolean; data: ModelProfileDetail }>(`/api/v1/model-profiles/${encodeURIComponent(id)}`, payload)
}

export function deleteModelProfile(id: string) {
  return del<{ success: boolean }>(`/api/v1/model-profiles/${encodeURIComponent(id)}`)
}

export function listModelProfileRevisions(id: string) {
  return get<{ success: boolean; data: ModelProfileRevision[] }>(
    `/api/v1/model-profiles/${encodeURIComponent(id)}/revisions`,
  )
}

// ---------- RetrievalProfile APIs ----------

export function listRetrievalProfiles() {
  return get<{ success: boolean; data: RetrievalProfileDetail[] }>('/api/v1/retrieval-profiles')
}

export function getRetrievalProfile(id: string) {
  return get<{ success: boolean; data: RetrievalProfileDetail }>(`/api/v1/retrieval-profiles/${encodeURIComponent(id)}`)
}

export function createRetrievalProfile(payload: RetrievalProfilePayload) {
  return post<{ success: boolean; data: RetrievalProfileDetail }>('/api/v1/retrieval-profiles', payload)
}

export function updateRetrievalProfile(id: string, payload: RetrievalProfilePayload) {
  return put<{ success: boolean; data: RetrievalProfileDetail }>(
    `/api/v1/retrieval-profiles/${encodeURIComponent(id)}`,
    payload,
  )
}

export function deleteRetrievalProfile(id: string) {
  return del<{ success: boolean }>(`/api/v1/retrieval-profiles/${encodeURIComponent(id)}`)
}

export function listRetrievalProfileRevisions(id: string) {
  return get<{ success: boolean; data: RetrievalProfileRevision[] }>(
    `/api/v1/retrieval-profiles/${encodeURIComponent(id)}/revisions`,
  )
}

// ---------- CapabilityPack API ----------

export function listCapabilityPacks() {
  return get<{ success: boolean; data: CapabilityPack[] }>('/api/v1/capability-packs')
}
