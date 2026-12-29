import { get, post, put } from '@/utils/request'

export type CLIProviderID = 'codex' | 'agy' | 'claude'

export interface CLILoginFlowSnapshot {
  flow_id?: string
  provider: CLIProviderID
  mode?: string
  state: 'idle' | 'pending' | 'succeeded' | 'failed'
  verification_url?: string
  user_code?: string
  needs_code_input?: boolean
  message?: string
  error?: string
  started_at?: number
  expires_at?: number
}

export interface CLIProviderStatus {
  provider: CLIProviderID
  available: boolean
  allowed: boolean
  cli_path?: string
  version?: string
  logged_in: boolean
  status_text?: string
  login_modes?: string[]
  active_flow?: CLILoginFlowSnapshot
}

export interface CLIBridgeStatus {
  configured: boolean
  reachable: boolean
  version?: string
  env_allow_online_login: boolean
  setting_allow_online_login: boolean
  sidecar_allow_online_login: boolean
  effective_allow_online_login: boolean
  can_manage_auth: boolean
  providers: CLIProviderStatus[]
  error?: string
}

export interface CLIModelInfo {
  id: string
  label: string
  provider: CLIProviderID
  context_window?: number
  is_default?: boolean
}

export interface CLIModelsResponse {
  provider: CLIProviderID
  default_model?: string
  models: CLIModelInfo[]
}

export async function getCLIBridgeStatus(): Promise<CLIBridgeStatus> {
  const res: any = await get('/api/v1/cli-bridge/status')
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to load CLI sidecar status')
}

export async function listCLIModels(provider: CLIProviderID): Promise<CLIModelsResponse> {
  const res: any = await get(`/api/v1/cli-bridge/models?provider=${encodeURIComponent(provider)}`)
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to load CLI models')
}

export async function updateCLIBridgeSettings(allowOnlineLogin: boolean): Promise<CLIBridgeStatus> {
  const res: any = await put('/api/v1/cli-bridge/settings', { allow_online_login: allowOnlineLogin })
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to update CLI settings')
}

export async function startCLILogin(provider: CLIProviderID, mode?: string): Promise<CLILoginFlowSnapshot> {
  const res: any = await post('/api/v1/cli-bridge/auth/start', { provider, mode })
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to start CLI login')
}

export async function submitCLILoginCode(
  provider: CLIProviderID,
  flowId: string | undefined,
  code: string,
): Promise<CLILoginFlowSnapshot> {
  const res: any = await post('/api/v1/cli-bridge/auth/submit-code', {
    provider,
    flow_id: flowId || '',
    code,
  })
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to submit CLI authorization code')
}

export async function cancelCLILogin(provider: CLIProviderID): Promise<void> {
  await post('/api/v1/cli-bridge/auth/cancel', { provider })
}

export async function logoutCLIProvider(provider: CLIProviderID): Promise<CLIBridgeStatus> {
  const res: any = await post('/api/v1/cli-bridge/auth/logout', { provider })
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to logout CLI provider')
}

export async function testCLIConnection(params: {
  provider: CLIProviderID
  model_name: string
  reasoning_effort?: string
}): Promise<{ available: boolean; message: string }> {
  const res: any = await post('/api/v1/cli-bridge/test', params)
  if (res?.success && res?.data) {
    return res.data
  }
  throw new Error(res?.message || 'Failed to test CLI connection')
}
