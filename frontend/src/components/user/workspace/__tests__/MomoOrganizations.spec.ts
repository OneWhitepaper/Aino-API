import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import type { MomoOrganization, MomoRole } from '@/api/momoOrganization'
import zh from '@/i18n/locales/zh/workspace'
import MomoOrganizations from '../MomoOrganizations.vue'

const { list, open } = vi.hoisted(() => ({ list: vi.fn(), open: vi.fn() }))
vi.mock('@/api/momoOrganization', () => ({ momoOrganization: { list, open } }))

function result(role: MomoRole, status: 'normal' | 'warning' | 'exhausted') {
  const organization: MomoOrganization = {
    id: 17, role, name: '设计部', seats: 3, workspace_status: 'running', expires_at: '2028-01-01T00:00:00Z',
    current_budget: { month: '2026-11', limit_usd: '10.00', settled_usd: '3.50', held_usd: status === 'normal' ? '0.00' : '4.50', status },
  }
  return { organizations: [organization], invitations: [] }
}
const render = () => mount(MomoOrganizations, { global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })] } })
beforeEach(() => { list.mockReset(); open.mockReset(); vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] }) })
afterEach(() => vi.useRealTimers())

describe('MoMo organization budget', () => {
  it.each(['owner', 'finance'] as const)('shows the %s what is settled and what is still held, then clears the warning after release', async role => {
    list.mockResolvedValueOnce(result(role, 'warning')).mockResolvedValue(result(role, 'normal'))
    const view = render()
    try {
      await flushPromises()
      expect(view.get('[role="status"]').text()).toContain('80%')
      expect(view.text()).toContain('已结算 3.50 USD，待结算预留 4.50 USD')
      expect(view.find('input[type="month"]').exists()).toBe(true)
      await vi.advanceTimersByTimeAsync(30_000)
      await flushPromises()
      expect(view.find('[role="status"]').exists()).toBe(false)
      expect(view.text()).toContain('待结算预留 0.00 USD')
    } finally { view.unmount() }
  })

  it('remembers a full host after refresh and offers the link once a slot opens', async () => {
    const row = result('admin', 'normal').organizations[0]
    const pending = { ...row, workspace_status: 'provisioning' as const }
    list.mockResolvedValueOnce({ organizations: [pending], invitations: [] })
      .mockResolvedValueOnce({ organizations: [{ ...pending, waiting_for_capacity: true }], invitations: [] })
      .mockResolvedValue({ organizations: [{ ...row, workspace_url: 'https://work.fixture.test/' }], invitations: [] })
    open.mockRejectedValueOnce({ reason: 'MOMO_FLEET_CAPACITY' })
    let view = render()
    try {
      await flushPromises()
      await view.findAll('button')[0].trigger('click')
      await flushPromises()
      expect(view.get('[role="status"]').text()).toContain('等待空闲宿主')
      view.unmount(); view = render()
      await flushPromises()
      expect(view.get('[role="status"]').text()).toContain('等待空闲宿主')
      expect(view.findAll('button')[0].text()).toBe('查看状态')
      await vi.advanceTimersByTimeAsync(30_000); await flushPromises()
      expect(view.get('a').attributes('href')).toBe('https://work.fixture.test/')
      expect(view.find('[role="status"]').exists()).toBe(false)
    } finally { view.unmount() }
  })

  it.each(['member', 'admin'] as const)('keeps budget figures and billing controls off the %s dashboard', async role => {
    list.mockResolvedValue(result(role, 'exhausted'))
    const view = render()
    try {
      await flushPromises()
      expect(view.get('h3').text()).toBe('设计部')
      expect(view.text()).not.toContain('USD')
      expect(view.find('[role="status"]').exists()).toBe(false)
      expect(view.find('input[type="month"]').exists()).toBe(false)
    } finally { view.unmount() }
  })
})
