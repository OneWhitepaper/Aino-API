import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import MomoWorkspaceEntry from '../MomoWorkspaceEntry.vue'

const mocks = vi.hoisted(() => ({
  config: vi.fn(), open: vi.fn(), navigate: vi.fn(), auth: { user: { id: 42 } },
}))
vi.mock('@/api/momoWorkspace', () => ({ getMomoWorkspaceConfig: mocks.config, openMomoWorkspace: mocks.open }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => mocks.auth }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const running = { reused: false, workspace: { slug: 'aino-u42', url: 'https://aino-u42.workspaces.example.test', status: 'running' } }
const render = () => mount(MomoWorkspaceEntry, { global: { stubs: { Icon: true } } })

beforeEach(() => {
  vi.clearAllMocks()
  mocks.auth.user = { id: 42 }
  mocks.config.mockResolvedValue({ enabled: true })
  mocks.open.mockResolvedValue(running)
  vi.stubGlobal('location', { assign: mocks.navigate })
})
afterEach(() => vi.unstubAllGlobals())

describe('MoMo workspace entry', () => {
  it('stays hidden until the operator enables both destinations', async () => {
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
