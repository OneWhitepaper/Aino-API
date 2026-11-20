import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { PaymentOrder } from '@/types/payment'
import AdminOrdersView from '../AdminOrdersView.vue'

const { getOrders, confirmMomoHostingRefund, queryRefund, showSuccess, showError } = vi.hoisted(() => ({
  getOrders: vi.fn(), confirmMomoHostingRefund: vi.fn(), queryRefund: vi.fn(), showSuccess: vi.fn(), showError: vi.fn(),
}))

vi.mock('@/api/admin/payment', () => {
  const api = { getOrders, confirmMomoHostingRefund, queryRefund }
  return { adminPaymentAPI: api, default: api }
})
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess, showError }) }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))

function order(id: number, overrides: Partial<PaymentOrder> = {}): PaymentOrder {
  return {
    id, user_id: id + 100, amount: 25, pay_amount: 25, currency: 'CNY', fee_rate: 0, payment_type: 'alipay',
    out_trade_no: `merchant-${id}`, payment_trade_no: `trade-${id}`, status: 'REFUND_PENDING', order_type: 'momo_hosting',
    created_at: '2026-11-20T10:00:00Z', expires_at: '2026-11-20T10:30:00Z', refund_amount: 25,
    manual_refund_confirmation: { merchant_id: 'easypay-merchant' }, ...overrides,
  }
}

function mockOrders(orders: PaymentOrder[]) {
  getOrders.mockResolvedValue({ data: { items: orders, total: orders.length } })
}

function mountView() {
  return mount(AdminOrdersView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' }, Pagination: true, Icon: true, Select: true, AdminRefundDialog: true,
        OrderTable: {
          props: ['orders'],
          template: '<div><div v-for="row in orders" :key="row.id" :data-order="row.id"><slot name="actions" :row="row" /></div></div>',
        },
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
      },
    },
  })
}

describe('admin MoMo refund confirmation', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    queryRefund.mockResolvedValue({ data: { pending: true } })
  })

  it('offers confirmation only on eligible orders and keeps provider queries on the normal path', async () => {
    const easyPay = order(1)
    const direct = order(2, { manual_refund_confirmation: undefined })
    mockOrders([easyPay, direct])
    const wrapper = mountView()
    await flushPromises()
    const confirm = wrapper.get('[data-order="1"]').findAll('button').find(b => b.text() === 'payment.admin.recordRefundConfirmation')
    expect(confirm).toBeDefined()
    expect(wrapper.get('[data-order="1"]').text()).not.toContain('payment.admin.queryRefundStatus')
    const directRow = wrapper.get('[data-order="2"]')
    expect(directRow.text()).not.toContain('payment.admin.recordRefundConfirmation')
    const query = directRow.findAll('button').find(b => b.text() === 'payment.admin.queryRefundStatus')
    expect(query).toBeDefined()
    await query!.trigger('click')
    expect(queryRefund).toHaveBeenCalledWith(direct.id)
    expect(confirmMomoHostingRefund).not.toHaveBeenCalled()
  })

  it('requires an explicit attestation and sends the merchant evidence once before refreshing the order', async () => {
    const pending = order(1)
    mockOrders([pending])
    const wrapper = mountView()
    await flushPromises()
    const record = wrapper.get('[data-order="1"]').findAll('button').find(b => b.text() === 'payment.admin.recordRefundConfirmation')
    expect(record).toBeDefined()
    await record!.trigger('click')
    const submit = wrapper.get<HTMLButtonElement>('button[form="momo-refund-confirm-form"]')
    expect(submit.element.disabled).toBe(true)
    await wrapper.get('#momo-refund-confirm-amount').setValue('24.99')
    await wrapper.get('#momo-refund-confirm-reference').setValue(' receipt-25 ')
    await wrapper.get('#momo-refund-confirm-note').setValue(' Verified against the original full refund. ')
    await wrapper.get('#momo-refund-confirm-attestation').setValue(true)
    expect(submit.element.disabled).toBe(true)
    expect(wrapper.get('#momo-refund-confirm-amount-error').text()).toBe('payment.admin.refundObservedAmountMismatch')
    await wrapper.get('#momo-refund-confirm-attestation').setValue(false)
    await wrapper.get('#momo-refund-confirm-amount').setValue('25.00')
    expect(submit.element.disabled).toBe(true)
    await wrapper.get('#momo-refund-confirm-attestation').setValue(true)
    expect(submit.element.disabled).toBe(false)
    let resolve!: (value: unknown) => void
    confirmMomoHostingRefund.mockReturnValue(new Promise((done) => { resolve = done }))
    const form = wrapper.get('#momo-refund-confirm-form')
    await form.trigger('submit')
    await form.trigger('submit')
    expect(confirmMomoHostingRefund).toHaveBeenCalledTimes(1)
    expect(confirmMomoHostingRefund).toHaveBeenCalledWith(1, {
      merchant_order: 'merchant-1', merchant_id: 'easypay-merchant', merchant_trade: 'trade-1', amount: '25.00',
      reference: 'receipt-25', note: 'Verified against the original full refund.', confirmed: true,
    })
    mockOrders([order(1, { status: 'REFUNDED', manual_refund_confirmation: undefined })])
    resolve({ data: { success: true } })
    await flushPromises()
    expect(wrapper.find('#momo-refund-confirm-form').exists()).toBe(false)
    expect(wrapper.get('[data-order="1"]').text()).not.toContain('payment.admin.recordRefundConfirmation')
    expect(showSuccess).toHaveBeenCalledWith('payment.admin.refundConfirmationSaved')
    expect(getOrders).toHaveBeenCalledTimes(2)
    expect(queryRefund).not.toHaveBeenCalled()
  })
})
