import { get, post, put } from '@/utils/request'

export interface OpsInspectSettingsSummary {
  default_ssh_user: string
  password_configured: boolean
  default_ssh_port: number
  allowed_cidrs: string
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
  max_ssh_calls_single: number
  max_ssh_calls_multi: number
  npc_doc_url: string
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

export function getOpsInspectSettings() {
  return get<{ success: boolean; data: OpsInspectSettingsSummary }>('/api/v1/admin/ops-inspect/settings')
}

export function updateOpsInspectSettings(payload: OpsInspectSettingsUpdate) {
  return put<{ success: boolean; data: OpsInspectSettingsSummary }>('/api/v1/admin/ops-inspect/settings', payload)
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
