import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import MomoWorkspaceEntry from '../MomoWorkspaceEntry.vue'

const mocks = vi.hoisted(() => ({
  config: vi.fn(), open: vi.fn(), navigate: vi.fn(), auth: { user: { id: 42 } },
}))
vi.mock('@/api/momoWorkspace', () => ({ getMomoWorkspaceConfig: mocks.config, openMomoWorkspace: mocks.open }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => mocks.auth }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))

const running = { reused: false, workspace: { slug: 'aino-u42', url: 'https://aino-u42.workspaces.example.test', status: 'running' } }
const render = () => mount(MomoWorkspaceEntry, { global: { stubs: { Icon: true, RouterLink: RouterLinkStub } } })

beforeEach(() => {
  vi.clearAllMocks()
  mocks.auth.user = { id: 42 }
  mocks.config.mockResolvedValue({ enabled: true, hosting: { state: 'pending_activation', pending_days: 14 } })
  mocks.open.mockResolvedValue(running)
  vi.stubGlobal('location', { assign: mocks.navigate })
})
afterEach(() => vi.unstubAllGlobals())

describe('MoMo workspace entry', () => {
  it('stays hidden until the account is admitted to the pilot', async () => {
    mocks.config.mockResolvedValue({ enabled: false })
    const wrapper = render()
    expect(wrapper.find('section').exists()).toBe(false)
    await flushPromises()
    expect(wrapper.find('section').exists()).toBe(false)
    expect(mocks.open).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('opens only on an explicit click and navigates to the returned running workspace', async () => {
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('h2').text()).toBe('MoMo bot')
    expect(mocks.open).not.toHaveBeenCalled()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(mocks.open).toHaveBeenCalledTimes(1)
    expect(mocks.navigate).toHaveBeenCalledWith(running.workspace.url)
    wrapper.unmount()
  })

  it('shows hosting checkout before sending a provisioning request', async () => {
    mocks.config.mockResolvedValue({ enabled: true, hosting: { state: 'expired', pending_days: 0 } })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('workspace.momoHostingRequired')
    expect(wrapper.find('button').exists()).toBe(false)
    expect(mocks.open).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('offers checkout for an expired trial and keeps an active trial openable', async () => {
    mocks.config.mockResolvedValueOnce({
      enabled: true,
      hosting: { state: 'active', pending_days: 0 },
      trial: { days: 7, expires_at: '2026-11-30T00:00:00Z' },
      workspace: running.workspace,
    }).mockResolvedValueOnce({
      enabled: true,
      hosting: { state: 'expired', pending_days: 0 },
      trial: { days: 7, expires_at: '2026-11-01T00:00:00Z' },
      workspace: { ...running.workspace, status: 'suspended', billing_suspended: true },
    })
    const active = render()
    await flushPromises()
    expect(active.text()).toContain('workspace.momoTrialActive')
    expect(active.get('button').text()).toContain('workspace.momoOpen')
    active.unmount()

    const expired = render()
    await flushPromises()
    expect(expired.text()).toContain('workspace.momoTrialExpired')
    expect(expired.getComponent(RouterLinkStub).props('to')).toEqual({ path: '/purchase', query: { tab: 'hosting' } })
    expect(expired.find('button').exists()).toBe(false)
    expired.unmount()
  })

  it('keeps operator suspension ahead of the expired trial offer', async () => {
    mocks.config.mockResolvedValue({
      enabled: true,
      hosting: { state: 'expired', pending_days: 0 },
      trial: { days: 7, expires_at: '2026-11-01T00:00:00Z' },
      workspace: { ...running.workspace, status: 'suspended' },
    })
    const wrapper = render()
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('workspace.momoSuspended')
    expect(wrapper.get('button').attributes('disabled')).toBeDefined()
    expect(wrapper.findComponent(RouterLinkStub).exists()).toBe(false)
    expect(wrapper.text()).not.toContain('workspace.momoTrialExpired')
    wrapper.unmount()
  })

  it('reports a full hosting pool and keeps the retry available', async () => {
    const wrapper = render()
    await flushPromises()
    mocks.open.mockRejectedValueOnce({ reason: 'MOMO_FLEET_CAPACITY' })
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('workspace.momoWaitingForCapacity')
    expect(wrapper.get('button').attributes('disabled')).toBeUndefined()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(mocks.navigate).toHaveBeenCalledWith(running.workspace.url)
    wrapper.unmount()
  })

  it('waits for running before navigating', async () => {
    mocks.open.mockResolvedValueOnce({ ...running, workspace: { slug: running.workspace.slug, status: 'provisioning' } })
    const wrapper = render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('workspace.momoProvisioning')
    expect(mocks.navigate).not.toHaveBeenCalled()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(mocks.navigate).toHaveBeenCalledWith(running.workspace.url)
    wrapper.unmount()
  })

  it('shows suspended state without navigating, resuming or issuing another request', async () => {
    mocks.open.mockResolvedValue({ ...running, reused: true, workspace: { ...running.workspace, status: 'suspended' } })
    const wrapper = render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).toContain('workspace.momoSuspended')
    expect(wrapper.get('button').attributes('disabled')).toBeDefined()
    expect(mocks.navigate).not.toHaveBeenCalled()
    expect(mocks.open).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('allows retry after a failed request and prevents duplicate in-flight clicks', async () => {
    let reject!: (reason: Error) => void
    mocks.open.mockImplementationOnce(() => new Promise((_, fail) => { reject = fail }))
    const wrapper = render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    expect(wrapper.get('button').attributes('disabled')).toBeDefined()
    await wrapper.get('button').trigger('click')
    expect(mocks.open).toHaveBeenCalledTimes(1)
    reject(new Error('fixture unavailable'))
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('workspace.momoError')
    expect(wrapper.get('button').text()).toContain('workspace.retry')
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(mocks.open).toHaveBeenCalledTimes(2)
    expect(mocks.navigate).toHaveBeenCalledWith(running.workspace.url)
    wrapper.unmount()
  })

  it('aborts on unmount and ignores a response belonging to a previous account', async () => {
    let resolve!: (result: typeof running) => void
    mocks.open.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const wrapper = render()
    await flushPromises()
    await wrapper.get('button').trigger('click')
    const signal = mocks.open.mock.calls[0][0] as AbortSignal
    mocks.auth.user = { id: 43 }
    resolve(running)
    await flushPromises()
    expect(mocks.navigate).not.toHaveBeenCalled()
    wrapper.unmount()
    expect(signal.aborted).toBe(true)
  })
})
