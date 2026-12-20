import apiClient from './client'
import type { MomoWorkspace } from './momoWorkspace'

export type MomoRole = 'owner' | 'admin' | 'finance' | 'member'
export interface MomoOrganization {
  id: number
  name: string
  role: MomoRole
  current_budget?: { month: string; limit_usd: string; settled_usd: string; held_usd: string; status: 'normal' | 'warning' | 'exhausted' }
  waiting_for_capacity?: boolean
  seats: number
  workspace_status: MomoWorkspace['workspace']['status']
  workspace_url?: string
  expires_at: string
}
export interface MomoInvitation { id: number; organization_id: number; organization: string; role: MomoRole; expires_at: string }
export interface MomoMember { user_id: number; name: string; role: MomoRole }
export interface MomoContract { owner_id: number; name: string; seats: number; monthly_budget_usd: string; expires_at: string }
const path = '/momo/organizations'
const base = (id: number) => `${path}/${id}`

export const momoOrganization = {
  async list(signal: AbortSignal) {
    return (await apiClient.get<{ organizations: MomoOrganization[]; invitations: MomoInvitation[] }>(path, { signal })).data
  },
  async members(id: number, signal: AbortSignal) {
    return (await apiClient.get<MomoMember[]>(`${base(id)}/members`, { signal })).data
  },
  async open(id: number, signal: AbortSignal) {
    return (await apiClient.post<MomoWorkspace>(`${base(id)}/open`, {}, { signal, timeout: 105_000 })).data
  },
  async invite(id: number, user_id: number, role: Exclude<MomoRole, 'owner'>, signal: AbortSignal) {
    await apiClient.post(`${base(id)}/invitations`, { user_id, role }, { signal })
  },
  async accept(invitation: MomoInvitation, signal: AbortSignal) {
    await apiClient.post(`${base(invitation.organization_id)}/invitations/${invitation.id}/accept`, {}, { signal })
  },
  async remove(id: number, userID: number, signal: AbortSignal) {
    await apiClient.delete(`${base(id)}/members/${userID}`, { signal })
  },
  async billing(id: number, month: string, signal: AbortSignal) {
    return (await apiClient.get<Blob>(`${base(id)}/billing.csv`, { params: { month }, responseType: 'blob', signal })).data
  },
  async create(contract: MomoContract, operation: string, signal: AbortSignal) {
    return (await apiClient.post<{ organization: Pick<MomoOrganization, 'id' | 'name'>; payer_user_id: number }>(`/admin${path}`, contract, { signal, headers: { 'Idempotency-Key': operation } })).data
  },
  async update(id: number, contract: MomoContract, signal: AbortSignal) {
    await apiClient.put(`/admin${base(id)}`, contract, { signal })
  },
}

export interface MomoAdminContract extends MomoContract { id: number; payer_user_id: number }
export interface MomoModelCharge { id: number; operation: string; status: string; charged_usd: string; created_at: string }
export async function adminMomoContracts(id: number, signal: AbortSignal) {
  return (await apiClient.get<MomoAdminContract[]>(`/admin/users/${id}/momo-contracts`, { signal })).data
}
export async function adminMomoCharges(id: number, signal: AbortSignal, before?: number) {
  return (await apiClient.get<MomoModelCharge[]>(`/admin/users/${id}/momo-model-charges`, { signal, params: { before_id: before } })).data
}
