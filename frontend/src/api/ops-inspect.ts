import { get, post, put } from '@/utils/request'

export interface OpsBuiltinCommandCategory {
  key: string
  label: string
  commands: string[]
}

export interface OpsCommandRulePreset {
  rule: string
  label: string
}

export interface OpsBuiltinWhitelistInfo {
  categories: OpsBuiltinCommandCategory[]
  subcommand_rules: Record<string, string[]>
  forbidden_commands: string[]
  immutable_syntax: string[]
  presets: OpsCommandRulePreset[]
}

export interface OpsInspectSettingsSummary {
  default_ssh_user: string
  password_configured: boolean
  default_ssh_port: number
  allowed_cidrs: string
  extra_readonly_commands: string
  disabled_readonly_commands: string
  builtin_whitelist?: OpsBuiltinWhitelistInfo
  max_ssh_calls_single: number
  max_ssh_calls_multi: number
  npc_doc_url: string
  workspace_root: string
  updated_by?: string
  updated_at?: string
}

export interface OpsInspectSettingsUpdate {
  default_ssh_user: string
  default_ssh_password?: string
  clear_ssh_password?: boolean
  default_ssh_port: number
  allowed_cidrs: string
  extra_readonly_commands: string
  disabled_readonly_commands: string
  max_ssh_calls_single: number
  max_ssh_calls_multi: number
  npc_doc_url: string
}

export interface OpsCommandTestRequest {
  command: string
  extra_readonly_commands?: string
  disabled_readonly_commands?: string
}

export interface OpsCommandTestResult {
  allowed: boolean
  normalized_command?: string
  reason?: string
  policy_error?: string
}

export interface OpsIncidentContext {
  id: string
  tenant_id: number
  chat_id: string
  chat_type: string
  project_name: string
  ticket_no: string
  endpoint: string
  access_via_npc: boolean
  deploy_mode: string
  modules?: string[]
  problem?: string
  round_count: number
  workspace_rel_path: string
  status: string
  updated_at: string
}

export interface TicketSessionLink {
  session_id: string
  user_id?: string
  agent_id?: string
  bot_role?: string
  source: 'wecom' | 'web' | string
  updated_at: string
}

export interface TicketWorkspaceSummary {
  project_slug: string
  project_name: string
  ticket_slug: string
  ticket_no: string
  group_name?: string
  title?: string
  status?: string
  endpoint?: string
  deploy_mode?: string
  problem?: string
  round_count: number
  message_count: number
  report_count: number
  conflict_count: number
  has_review: boolean
  workspace_rel_path: string
  session_links?: TicketSessionLink[]
  updated_at: string
}

export interface ProjectWorkspaceNode {
  project_slug: string
  project_name: string
  ticket_count: number
  updated_at: string
  tickets: TicketWorkspaceSummary[]
}

export interface OpsONESInfo {
  ticket_no?: string
  title?: string
  group_name?: string
  project?: string
  status?: string
  assignee?: string
  reporter?: string
  url?: string
}

export interface IncidentFileSnapshot {
  tenant_id: number
  chat_id?: string
  project_name: string
  ticket_no: string
  group_name?: string
  ones: OpsONESInfo
  endpoint?: string
  access_via_npc?: boolean
  deploy_mode?: string
  modules?: string[]
  device_or_point?: string
  problem?: string
  requirement?: string
  extra_notes?: string[]
  last_commands?: string[]
  round_count: number
  workspace_rel_path: string
  session_links?: TicketSessionLink[]
  updated_at: string
}

export interface OpsMessageRecord {
  timestamp: string
  role: 'user' | 'assistant' | 'system' | string
  bot_role: 'qa_only' | 'remote_debug' | 'system' | string
  sender?: string
  kind?: string
  content: string
}

export interface OpsAuditRecord {
  timestamp: string
  node: string
  endpoint: string
  route?: string
  command: string
  status: string
  exit_code: number
  duration_ms: number
  summary?: string
}

export interface OpsKBConflictRecord {
  timestamp: string
  feedback_id?: string
  knowledge_base_id?: string
  source_knowledge_ids?: string[]
  conflict_summary: string
  kb_claim: string
  live_evidence: string
  suggested_fix: string
  command_trace?: string
}

export interface OpsReportFileInfo {
  name: string
  size: number
  updated_at: string
}

export interface TicketWorkspaceDetail {
  project_slug: string
  ticket_slug: string
  snapshot: IncidentFileSnapshot
  messages: OpsMessageRecord[]
  reports: OpsReportFileInfo[]
  latest_report: string
  audits: OpsAuditRecord[]
  conflicts: OpsKBConflictRecord[]
  review: string
}

export interface ContinueSessionResult {
  session_id: string
  reused: boolean
  agent_id?: string
  agent_mode?: string
  seeded_count: number
}

export interface OpsPromptTemplatesPayload {
  context_placeholder: string
  templates: Record<string, string>
  preset_policies: Record<string, Record<string, any>>
  immutable_redlines: string[]
}

export function getOpsPromptTemplates() {
  return get<{ success: boolean; data: OpsPromptTemplatesPayload }>('/api/v1/ops-inspect/prompt-templates')
}

export function getOpsInspectSettings() {
  return get<{ success: boolean; data: OpsInspectSettingsSummary }>('/api/v1/admin/ops-inspect/settings')
}

export function updateOpsInspectSettings(payload: OpsInspectSettingsUpdate) {
  return put<{ success: boolean; data: OpsInspectSettingsSummary }>('/api/v1/admin/ops-inspect/settings', payload)
}

export function testOpsReadOnlyCommand(payload: OpsCommandTestRequest) {
  return post<{ success: boolean; data: OpsCommandTestResult }>('/api/v1/admin/ops-inspect/test-command', payload)
}

export function listOpsIncidentContexts(limit = 50) {
  return get<{ success: boolean; data: OpsIncidentContext[] }>(`/api/v1/admin/ops-inspect/contexts?limit=${limit}`)
}

export function resetOpsIncidentContext(chatId: string) {
  return post<{ success: boolean; data: OpsIncidentContext | null }>(
    `/api/v1/admin/ops-inspect/contexts/${encodeURIComponent(chatId)}/reset`,
    {},
  )
}

export function listOpsWorkspaces(q = '') {
  const qs = q.trim() ? `?q=${encodeURIComponent(q.trim())}` : ''
  return get<{ success: boolean; data: ProjectWorkspaceNode[]; workspace_root: string }>(
    `/api/v1/ops-inspect/workspaces${qs}`,
  )
}

export function getOpsWorkspaceDetail(projectSlug: string, ticketSlug: string) {
  return get<{ success: boolean; data: TicketWorkspaceDetail }>(
    `/api/v1/ops-inspect/workspaces/${encodeURIComponent(projectSlug)}/${encodeURIComponent(ticketSlug)}`,
  )
}

export function getOpsWorkspaceReport(projectSlug: string, ticketSlug: string, fileName: string) {
  return get<{ success: boolean; data: { name: string; content: string } }>(
    `/api/v1/ops-inspect/workspaces/${encodeURIComponent(projectSlug)}/${encodeURIComponent(ticketSlug)}/reports/${encodeURIComponent(fileName)}`,
  )
}

export function appendOpsWorkspaceReview(projectSlug: string, ticketSlug: string, note: string) {
  return post<{ success: boolean; data: { review: string } }>(
    `/api/v1/ops-inspect/workspaces/${encodeURIComponent(projectSlug)}/${encodeURIComponent(ticketSlug)}/review`,
    { note },
  )
}

export function continueOpsWorkspaceSession(projectSlug: string, ticketSlug: string, agentId?: string) {
  return post<{ success: boolean; data: ContinueSessionResult }>(
    `/api/v1/ops-inspect/workspaces/${encodeURIComponent(projectSlug)}/${encodeURIComponent(ticketSlug)}/continue-session`,
    agentId ? { agent_id: agentId } : {},
  )
}
