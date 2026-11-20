<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { adminMomoContracts, momoOrganization, type MomoAdminContract, type MomoContract } from '@/api/momoOrganization'
import { formatDateTimeToMinute } from '@/utils/format'

const props = defineProps<{ account: { id: number; role: string } }>()
const emit = defineEmits<{ close: []; fund: [id: number] }>()
const { t } = useI18n()
const ns = 'workspace.momoOrganization'
const abort = new AbortController()
const contracts = ref<MomoAdminContract[]>([])
const selection = ref<MomoAdminContract | 'new'>()
const ready = ref(false)
const busy = ref(false)
const error = ref('')
const form = reactive({ name: '', seats: 1, budget: '0', expiry: '' })
const saved = ref('')
const canCreate = computed(() => ready.value && props.account.role !== 'momo_workspace_payer')
let lastCreate: { payload: string; operation: string } | undefined
onBeforeUnmount(() => abort.abort())

async function load() {
  contracts.value = await adminMomoContracts(props.account.id, abort.signal)
  ready.value = true
}
async function run(fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try { await fn() } catch (e) {
    if (!abort.signal.aborted) error.value = (e as { reason?: string })?.reason === 'MOMO_ORGANIZATION_SEATS' ? 'occupiedSeats' : 'error'
  } finally { busy.value = false }
}
onMounted(() => { void run(load) })

function localDate(iso: string) {
  const d = new Date(iso)
  return new Date(d.getTime() - d.getTimezoneOffset() * 60_000).toISOString().slice(0, 16)
}
function edit(item: MomoAdminContract | 'new') {
  selection.value = item
  error.value = saved.value = ''
  if (item === 'new') Object.assign(form, { name: '', seats: 1, budget: '0', expiry: '' })
  else Object.assign(form, { name: item.name, seats: item.seats, budget: item.monthly_budget_usd, expiry: localDate(item.expires_at) })
}
async function submit() {
  const item = selection.value
  if (!item) return
  const contract: MomoContract = { owner_id: item === 'new' ? props.account.id : item.owner_id, name: form.name.trim(), seats: form.seats,
    monthly_budget_usd: form.budget, expires_at: new Date(form.expiry).toISOString() }
  if (item === 'new') {
    const payload = JSON.stringify(contract)
    if (lastCreate?.payload !== payload) lastCreate = { payload, operation: crypto.randomUUID() }
    const result = await momoOrganization.create(contract, lastCreate.operation, abort.signal)
    saved.value = t(`${ns}.saved`, { id: result.organization.id, payer: result.payer_user_id })
  } else {
    await momoOrganization.update(item.id, contract, abort.signal)
    saved.value = t(`${ns}.updated`)
  }
  selection.value = undefined
  await load()
  lastCreate = undefined
}
</script>

<template>
  <BaseDialog :show="true" :title="t(`${ns}.adminTitle`)" @close="emit('close')">
    <div class="space-y-4 text-sm" :aria-busy="busy">
      <p>{{ t(`${ns}.accountID`) }}: {{ account.id }}</p>
      <p v-if="saved" role="status">{{ saved }}</p>
      <p v-if="error" role="alert" class="text-red-600 dark:text-red-400">{{ t(`${ns}.${error}`) }}</p>
      <button v-if="!ready && error" type="button" class="btn btn-secondary" @click="run(load)">{{ t('workspace.retry') }}</button>
      <template v-if="!selection && ready">
        <p v-if="!contracts.length" class="text-gray-500 dark:text-gray-400">{{ t(`${ns}.noContracts`) }}</p>
        <article v-for="item in contracts" :key="item.id" class="space-y-2 rounded-lg border p-3 dark:border-dark-600">
          <h3 class="font-medium">{{ item.name }} · #{{ item.id }}</h3>
          <p>{{ t(`${ns}.seats`, { count: item.seats }) }} · {{ t(`${ns}.budget`) }}: {{ item.monthly_budget_usd }}</p>
          <p>{{ t(`${ns}.expires`) }}: {{ formatDateTimeToMinute(item.expires_at) }}</p>
          <p>{{ t(`${ns}.payer`) }}: {{ item.payer_user_id }}</p>
          <div class="flex flex-wrap gap-2"><button class="btn btn-secondary btn-sm" type="button" @click="edit(item)">{{ t('common.edit') }}</button><button class="btn btn-secondary btn-sm" type="button" @click="emit('fund', item.payer_user_id)">{{ t('admin.users.deposit') }}</button></div>
        </article>
        <button v-if="canCreate" class="btn btn-primary" type="button" @click="edit('new')">{{ t(`${ns}.newContract`) }}</button>
      </template>
      <form v-if="selection" class="grid gap-3" @submit.prevent="run(submit)">
        <label>{{ t(`${ns}.name`) }}<input v-model="form.name" required maxlength="100" class="input mt-1" /></label>
        <label>{{ t(`${ns}.seatCount`) }}<input v-model.number="form.seats" type="number" required min="1" max="500" step="1" class="input mt-1" /></label>
        <label>{{ t(`${ns}.budget`) }}<input v-model="form.budget" required inputmode="decimal" pattern="[0-9]{1,12}(\.[0-9]{1,8})?" class="input mt-1" /></label>
        <label>{{ t(`${ns}.expires`) }}<input v-model="form.expiry" type="datetime-local" required class="input mt-1" /></label>
        <div class="flex justify-end gap-2"><button class="btn btn-secondary" type="button" :disabled="busy" @click="selection = undefined">{{ t('common.cancel') }}</button><button class="btn btn-primary" type="submit" :disabled="busy">{{ t('common.save') }}</button></div>
      </form>
    </div>
  </BaseDialog>
</template>
