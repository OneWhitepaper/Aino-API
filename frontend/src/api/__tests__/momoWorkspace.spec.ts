import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getMomoWorkspaceConfig, openMomoWorkspace } from '../momoWorkspace'

const mocks = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }))
vi.mock('../client', () => ({ default: mocks }))

beforeEach(() => vi.clearAllMocks())

describe('MoMo workspace API', () => {
  it('reuses the authenticated panel client and sends no customer-selected settings', async () => {
    const signal = new AbortController().signal
    mocks.get.mockResolvedValue({ data: { enabled: true } })
    mocks.post.mockResolvedValue({ data: { reused: false, workspace: { slug: 'aino-u42', url: 'https://aino-u42.workspaces.example.test', status: 'running' } } })
    expect(await getMomoWorkspaceConfig(signal)).toEqual({ enabled: true })
    await openMomoWorkspace(signal)
    expect(mocks.get).toHaveBeenCalledWith('/momo/workspace', { signal })
    expect(mocks.post).toHaveBeenCalledWith('/momo/workspace', {}, { signal, timeout: 100000 })
  })
})
