import apiClient from './client'

export interface MomoWorkspace {
  reused: boolean
  workspace: {
    slug: string
    url: string
    status: 'running' | 'suspended'
  }
}

export async function getMomoWorkspaceConfig(signal?: AbortSignal): Promise<{ enabled: boolean }> {
  const { data } = await apiClient.get<{ enabled: boolean }>('/momo/workspace', { signal })
  return data
}

export async function openMomoWorkspace(signal?: AbortSignal): Promise<MomoWorkspace> {
  const { data } = await apiClient.post<MomoWorkspace>('/momo/workspace', {}, { signal, timeout: 100000 })
  return data
}
