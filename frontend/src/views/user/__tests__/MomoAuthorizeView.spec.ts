import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import MomoAuthorizeView from '../MomoAuthorizeView.vue'

const mocks = vi.hoisted(() => ({ authorize: vi.fn(), assign: vi.fn(), user: { id: 42 }, query: {} as Record<string, unknown> }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<div><slot /></div>' } }))
vi.mock('@/api/momoWorkspace', () => ({ authorizeMomoWorkspace: mocks.authorize }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: mocks.user }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: mocks.query }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

const request = { workspace: 'm-' + '3'.repeat(24), state: 'a'.repeat(42) + 'A', code_challenge: 'b'.repeat(42) + 'E' }
const callback = `https://${request.workspace}.fixture.test/api/auth/momo/callback?code=${'c'.repeat(42)}I&state=${request.state}`
const render = () => mount(MomoAuthorizeView, { global: { stubs: { AppLayout: { template: '<div><slot /></div>' }, RouterLink: true } } })

beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal('location', { assign: mocks.assign })
  mocks.query = request
  mocks.authorize.mockResolvedValue(callback)
})
afterEach(() => vi.unstubAllGlobals())

describe('MoMo workspace authorization', () => {
  it('requires confirmation and opens the callback for this workspace and state', async () => {
    const wrapper = render()
    expect(mocks.authorize).not.toHaveBeenCalled()
    await wrapper.get('button').trigger('click')
    await flushPromises()
    expect(mocks.authorize).toHaveBeenCalledWith(request, expect.any(AbortSignal))
    expect(mocks.assign).toHaveBeenCalledWith(callback)
    wrapper.unmount()
  })

  it('does not request authorization for ambiguous sign-in parameters', () => {
    mocks.query = { ...request, state: [request.state, request.state] }
    const wrapper = render()
    expect(wrapper.get('[role="alert"]').text()).toContain('workspace.momoSignInInvalid')
    expect(wrapper.find('button').exists()).toBe(false)
    expect(mocks.authorize).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('does not navigate to an unrelated workspace or a different state', async () => {
    mocks.authorize.mockResolvedValueOnce(callback.replace(request.workspace, 'm-' + '4'.repeat(24)))
    mocks.authorize.mockResolvedValueOnce(callback.replace(request.state, 'd'.repeat(42) + 'Q'))
    const wrapper = render()
    for (let attempt = 0; attempt < 2; attempt++) {
      await wrapper.get('button').trigger('click')
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toContain('workspace.momoSignInError')
      expect(mocks.assign).not.toHaveBeenCalled()
    }
    wrapper.unmount()
  })
})
