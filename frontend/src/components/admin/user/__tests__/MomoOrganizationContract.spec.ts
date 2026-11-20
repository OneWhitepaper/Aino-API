import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import Contract from '../MomoOrganizationContract.vue'

const api = vi.hoisted(() => ({ contracts: vi.fn(), create: vi.fn(), update: vi.fn() }))
vi.mock('@/api/momoOrganization', () => ({ adminMomoContracts: api.contracts, momoOrganization: { create: api.create, update: api.update } }))
vi.mock('vue-i18n', async (original) => ({ ...await original<typeof import('vue-i18n')>(), useI18n: () => ({ t: (key: string) => key }) }))
const account = { id: 18, role: 'user' }
const sample = { id: 21, owner_id: account.id, payer_user_id: 56, name: 'Design team', seats: 3, monthly_budget_usd: '99.50', expires_at: '2029-04-01T12:30:00Z' }
const render = () => mount(Contract, { props: { account }, global: { stubs: { BaseDialog: { template: '<main><slot /></main>' } } } })
beforeEach(() => { vi.resetAllMocks() })

describe('MoMo organization contracts', () => {
  it('replays an uncertain save with the same operation and offers funding for the company account', async () => {
    api.contracts.mockResolvedValueOnce([]).mockResolvedValue([sample])
    api.create.mockRejectedValueOnce(new Error('response lost')).mockResolvedValue({ organization: { id: 21 }, payer_user_id: 56 })
    const view = render(); await flushPromises()
    await view.get('button').trigger('click')
    const [name, seats, budget, end] = view.findAll('input')
    await name.setValue(sample.name); await seats.setValue('3'); await budget.setValue('99.50'); await end.setValue('2029-04-01T12:30')
    await view.get('form').trigger('submit'); await flushPromises()
    expect(view.get('[role="alert"]').text()).toContain('error')
    await view.get('form').trigger('submit'); await flushPromises()
    expect(api.create.mock.calls[0][1]).toBe(api.create.mock.calls[1][1])
    expect(api.create.mock.calls[0][0]).toMatchObject({ owner_id: 18, monthly_budget_usd: '99.50', seats: 3 })
    await view.get('article').findAll('button')[1].trigger('click')
    expect(view.emitted('fund')).toEqual([[56]])
    view.unmount()
  })
  it('loads an existing contract and updates it without creating another wallet', async () => {
    api.contracts.mockResolvedValue([sample]); api.update.mockResolvedValue(undefined)
    const view = render(); await flushPromises()
    await view.get('article button').trigger('click'); await view.get('input[type="number"]').setValue('5')
    await view.get('form').trigger('submit'); await flushPromises()
    expect(api.update).toHaveBeenCalledWith(21, expect.objectContaining({ owner_id: 18, seats: 5 }), expect.any(AbortSignal))
    expect(api.create).not.toHaveBeenCalled(); view.unmount()
  })
})
