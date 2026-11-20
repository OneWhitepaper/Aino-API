import apiClient from './client'

export interface MomoWorkspaceState {
  slug: string
  url?: string
  billing_suspended?: boolean
  status: 'unopened' | 'provisioning' | 'running' | 'suspended' | 'error'
}

export interface MomoWorkspace {
  reused: boolean
  workspace: MomoWorkspaceState
}

export interface MomoWorkspaceTrial {
  days: number
  expires_at?: string
}

export interface MomoWorkspaceConfig {
  enabled: boolean
  workspace?: MomoWorkspaceState
  trial?: MomoWorkspaceTrial
  waiting_for_capacity?: boolean
  hosting?: { state: 'pending_activation' | 'active' | 'expired' | 'revoked'; expires_at?: string; pending_days: number }
}

export interface MomoAuthorizationRequest {
  workspace: string
  state: string
  code_challenge: string
}

export async function getMomoWorkspaceConfig(signal?: AbortSignal): Promise<MomoWorkspaceConfig> {
  const { data } = await apiClient.get<MomoWorkspaceConfig>('/momo/workspace', { signal })
  return data
}

export async function openMomoWorkspace(signal?: AbortSignal): Promise<MomoWorkspace> {
  const { data } = await apiClient.post<MomoWorkspace>('/momo/workspace', {}, { signal, timeout: 100000 })
  return data
}

export async function authorizeMomoWorkspace(request: MomoAuthorizationRequest, signal?: AbortSignal): Promise<string> {
  const { data } = await apiClient.post<{ callback: string }>('/momo/session/authorize', request, { signal })
  return data.callback
}
