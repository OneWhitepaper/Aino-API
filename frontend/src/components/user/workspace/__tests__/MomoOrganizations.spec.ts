import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import type { MomoOrganization, MomoRole } from '@/api/momoOrganization'
import zh from '@/i18n/locales/zh/workspace'
import MomoOrganizations from '../MomoOrganizations.vue'

const { list } = vi.hoisted(() => ({ list: vi.fn() }))
vi.mock('@/api/momoOrganization', () => ({ momoOrganization: { list } }))

function result(role: MomoRole, status: 'normal' | 'warning' | 'exhausted') {
  const organization: MomoOrganization = {
    id: 17, role, name: '设计部', seats: 3, workspace_status: 'running', expires_at: '2028-01-01T00:00:00Z',
    current_budget: { month: '2026-11', limit_usd: '10.00', settled_usd: '3.50', held_usd: status === 'normal' ? '0.00' : '4.50', status },
  }
  return { organizations: [organization], invitations: [] }
}
const render = () => mount(MomoOrganizations, { global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh } })] } })
beforeEach(() => { list.mockReset(); vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] }) })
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
