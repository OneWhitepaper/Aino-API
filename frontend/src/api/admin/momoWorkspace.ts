import apiClient from '../client'
import type { MomoWorkspaceState, MomoWorkspaceTrial } from '../momoWorkspace'

export type MomoWorkspaceAction = 'grant' | 'grant-trial' | 'status' | 'suspend' | 'resume' | 'revoke'

export interface MomoWorkspaceAdminState {
  enabled: boolean
  slug?: string
  status?: MomoWorkspaceState['status']
  admitted: boolean
  desired_suspended: boolean
  billing_suspended?: boolean
  trial?: MomoWorkspaceTrial
  trial_offer_days?: number
  fleet_host_id?: string
  fleet_failure?: 'capacity' | 'model' | 'unavailable'
}

export async function getMomoWorkspaceAdminState(userID: number, signal: AbortSignal): Promise<MomoWorkspaceAdminState> {
  const { data } = await apiClient.get<MomoWorkspaceAdminState>(`/admin/users/${userID}/momo-workspace`, { signal })
  return data
}

export async function operateMomoWorkspace(userID: number, action: MomoWorkspaceAction, signal: AbortSignal): Promise<void> {
  await apiClient.post(`/admin/users/${userID}/momo-workspace/${action}`, {}, { signal, timeout: 110000 })
}
