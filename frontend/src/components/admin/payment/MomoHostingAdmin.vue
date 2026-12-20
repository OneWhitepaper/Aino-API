<template>
  <section class="card space-y-5 p-5" aria-labelledby="momo-hosting-admin">
    <div class="flex items-center justify-between gap-3">
      <h2 id="momo-hosting-admin" class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('payment.hosting.title') }}</h2>
      <button type="button" class="btn btn-secondary" :disabled="loading || submitting" @click="load()">{{ t('common.refresh') }}</button>
    </div>
    <form class="grid items-end gap-3 md:grid-cols-5" @submit.prevent="publish">
      <label class="space-y-1 text-sm"><span>{{ t('payment.hosting.code') }}</span><input v-model.trim="form.code" class="input" required maxlength="40" pattern="[a-z][a-z0-9\-]{0,39}" /></label>
      <label class="space-y-1 text-sm"><span>{{ t('payment.hosting.name') }}</span><input v-model.trim="form.name" class="input" required maxlength="100" /></label>
      <label class="space-y-1 text-sm"><span>{{ t('payment.hosting.price') }}</span><input v-model.number="form.price" class="input" required type="number" min="0.01" max="1000000" step="0.01" /></label>
      <label class="space-y-1 text-sm"><span>{{ t('payment.hosting.term') }}</span><input v-model.number="form.days" class="input" required type="number" min="1" max="366" step="1" /></label>
      <button type="submit" class="btn btn-primary" :disabled="submitting">{{ t('payment.hosting.publish') }}</button>
    </form>
    <ul v-if="model?.plans.length" class="divide-y divide-gray-200 dark:divide-dark-600">
      <li v-for="plan in model.plans" :key="plan.id" class="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
        <span>{{ plan.name }} · {{ plan.code }} · {{ t('payment.hosting.version', { version: plan.version }) }}</span>
        <span>{{ formatPaymentAmount(plan.price_minor / 100, plan.currency, locale) }} · {{ t('payment.hosting.days', { days: plan.term_days }) }}</span>
        <span v-if="plan.retired_at" class="text-gray-500 dark:text-gray-400">{{ t('payment.hosting.retired') }}</span>
        <button v-else type="button" class="btn btn-secondary" :disabled="submitting" @click="retireTarget = plan.id">{{ t('payment.hosting.retire') }}</button>
      </li>
    </ul>
    <div class="space-y-2 border-t border-gray-200 pt-4 dark:border-dark-600">
      <h3 class="font-semibold text-gray-900 dark:text-white">{{ t('payment.hosting.history') }}</h3>
      <form class="flex flex-wrap items-end gap-3" @submit.prevent="load()">
        <label class="space-y-1 text-sm"><span>{{ t('payment.orders.userId') }}</span><input v-model.number="filterUser" type="number" min="1" step="1" class="input" /></label>
        <button class="btn btn-secondary" type="submit" :disabled="loading">{{ t('common.search') }}</button>
      </form>
      <p v-if="model?.entitlement" class="text-sm text-gray-700 dark:text-gray-200">
        {{ t('payment.hosting.states.' + model.entitlement.state) }}
        <span v-if="model.entitlement.state === 'active' && model.entitlement.expires_at">· {{ t('payment.hosting.until', { date: new Date(model.entitlement.expires_at).toLocaleString(locale) }) }}</span>
      </p>
      <ul v-if="model?.ledger.length" class="divide-y divide-gray-200 dark:divide-dark-600">
        <li v-for="entry in model.ledger" :key="entry.id" class="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
          <span>#{{ entry.order_id }} · {{ t('payment.orders.userId') }} {{ entry.user_id }} · {{ entry.plan_name }} · {{ t('payment.hosting.version', { version: entry.plan_version }) }}</span>
          <span>{{ t('payment.hosting.' + entry.kind + 'Entry') }} · {{ formatPaymentAmount(entry.amount_minor / 100, entry.currency, locale) }} · {{ new Date(entry.occurred_at).toLocaleString(locale) }}</span>
        </li>
      </ul>
      <button v-if="model?.next_before_id && appliedUser === filterUser" type="button" class="btn btn-secondary" :disabled="loading" @click="load(model.next_before_id)">{{ t('payment.hosting.more') }}</button>
    </div>
    <ConfirmDialog :show="retireTarget !== null" :title="t('payment.hosting.retire')" :message="t('payment.hosting.retireConfirm')" :confirm-text="t('payment.hosting.retire')" @confirm="retire" @cancel="retireTarget = null" />
  </section>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminPaymentAPI } from '@/api/admin/payment'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { formatPaymentAmount } from '@/components/payment/currency'
import { useAppStore } from '@/stores/app'
import type { MomoHostingInfo } from '@/types/payment'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t, locale } = useI18n()
const appStore = useAppStore()
const loading = ref(false)
const submitting = ref(false)
const model = ref<MomoHostingInfo | null>(null)
const form = reactive({ code: '', name: '', price: 0, days: 30 })
const retireTarget = ref<number | null>(null)
const filterUser = ref<number | ''>('')
const appliedUser = ref<number | ''>('')

async function load(beforeId = 0) {
  loading.value = true
  const user = filterUser.value
  try {
    const { data } = await adminPaymentAPI.getMomoHosting({ user_id: user || undefined, before_id: beforeId || undefined })
    if (beforeId && model.value) data.ledger = [...model.value.ledger, ...data.ledger]
    model.value = data
    appliedUser.value = user
  } catch (err: unknown) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    loading.value = false
  }
}

async function publish() {
  submitting.value = true
  try {
    await adminPaymentAPI.publishMomoHostingPlan({ code: form.code, name: form.name, currency: 'CNY', price_minor: Math.round(form.price * 100), term_days: form.days })
    await load()
  } catch (err: unknown) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    submitting.value = false
  }
}

async function retire() {
  if (retireTarget.value === null) return
  submitting.value = true
  try {
    await adminPaymentAPI.retireMomoHostingPlan(retireTarget.value)
    retireTarget.value = null
    await load()
  } catch (err: unknown) {
    appStore.showError(extractApiErrorMessage(err, t('common.error')))
  } finally {
    submitting.value = false
  }
}

onMounted(() => { void load() })
</script>
