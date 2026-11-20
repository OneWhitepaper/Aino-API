<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { saveAs } from 'file-saver'
import { momoOrganization, type MomoInvitation, type MomoMember, type MomoOrganization, type MomoRole } from '@/api/momoOrganization'

const { t } = useI18n()
const ns = 'workspace.momoOrganization'
const organizations = ref<MomoOrganization[]>([])
const invitations = ref<MomoInvitation[]>([])
const members = ref<MomoMember[]>([])
const selected = ref<MomoOrganization>()
const candidate = ref<number>()
const candidateRole = ref<Exclude<MomoRole, 'owner'>>('member')
const month = ref(new Date().toISOString().slice(0, 7))
const busy = ref(false)
const status = ref('')
const failure = ref('')
const abort = new AbortController()
let poll: ReturnType<typeof setInterval> | undefined
const manages = (org: MomoOrganization) => org.role === 'owner' || org.role === 'admin'
const exportsBilling = (org: MomoOrganization) => org.role === 'owner' || org.role === 'finance'

async function load() {
  const data = await momoOrganization.list(abort.signal)
  if (abort.signal.aborted) return
  organizations.value = data.organizations
  invitations.value = data.invitations
  if (selected.value) {
    const current = organizations.value.find(org => org.id === selected.value?.id && manages(org))
    if (!current || current.role !== selected.value.role) {
      selected.value = undefined
      members.value = []
      candidate.value = undefined
    }
  }
}

async function run(action: () => Promise<unknown>) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  status.value = ''
  try { await action() } catch (error) {
    if (abort.signal.aborted) return
    const reason = (error as { reason?: string })?.reason
    failure.value = reason === 'MOMO_ORGANIZATION_SEATS' ? 'noSeats' : 'error'
  } finally { busy.value = false }
}

async function open(org: MomoOrganization) {
  try { await momoOrganization.open(org.id, abort.signal) } catch (error) {
    if ((error as { reason?: string })?.reason !== 'MOMO_FLEET_CAPACITY') throw error
    org.waiting_for_capacity = true
    return
  }
  await load()
}

async function manage(org: MomoOrganization) {
  if (selected.value?.id === org.id) { selected.value = undefined; return }
  members.value = await momoOrganization.members(org.id, abort.signal)
  selected.value = org
  candidateRole.value = 'member'
}

async function invite() {
  const org = selected.value
  if (!org || !candidate.value || !Number.isSafeInteger(candidate.value)) return
  await momoOrganization.invite(org.id, candidate.value, candidateRole.value, abort.signal)
  candidate.value = undefined
  status.value = 'invited'
}

async function accept(invitation: MomoInvitation) {
  await momoOrganization.accept(invitation, abort.signal)
  await load()
}

async function remove(org: MomoOrganization, member: MomoMember) {
  if (!window.confirm(t(`${ns}.removeConfirm`, { name: member.name }))) return
  await momoOrganization.remove(org.id, member.user_id, abort.signal)
  members.value = await momoOrganization.members(org.id, abort.signal)
}

async function download(org: MomoOrganization) {
  const selectedMonth = month.value
  const file = await momoOrganization.billing(org.id, selectedMonth, abort.signal)
  if (!abort.signal.aborted) saveAs(file, `momo-usage-${selectedMonth}.csv`)
}

onMounted(() => {
  void load().catch(() => {})
  poll = setInterval(() => { if (!busy.value) void load().catch(() => {}) }, 30_000)
})
onBeforeUnmount(() => { abort.abort(); clearInterval(poll) })
</script>

<template>
  <section v-if="organizations.length || invitations.length" class="card space-y-4 p-5" aria-labelledby="momo-organizations" :aria-busy="busy">
    <h2 id="momo-organizations" class="text-lg font-semibold">{{ t(`${ns}.title`) }}</h2>
    <p v-if="failure" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t(`${ns}.${failure}`) }}</p>
    <p v-if="status" role="status" class="text-sm">{{ t(`${ns}.${status}`) }}</p>
    <div v-for="invitation in invitations" :key="`invite-${invitation.id}`" class="flex flex-wrap items-center justify-between gap-3 rounded-lg border p-3">
      <p>{{ t(`${ns}.invitation`, { name: invitation.organization, role: t(`${ns}.role.${invitation.role}`) }) }}</p>
      <button type="button" class="btn btn-primary btn-sm" :disabled="busy" @click="run(() => accept(invitation))">{{ t(`${ns}.accept`) }}</button>
    </div>
    <div v-for="org in organizations" :key="org.id" class="space-y-3 rounded-lg border p-3">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h3 class="font-medium">{{ org.name }}</h3>
          <p class="text-sm text-gray-500 dark:text-gray-400">{{ t(`${ns}.role.${org.role}`) }} · {{ t(`${ns}.seats`, { count: org.seats }) }} · {{ t(`workspace.momoAdmin.runtimeState.${org.workspace_status}`) }}</p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <a v-if="org.workspace_url" :href="org.workspace_url" class="btn btn-primary btn-sm">{{ t('workspace.momoOpen') }}</a>
          <button v-else-if="manages(org) && org.workspace_status !== 'suspended'" type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="run(() => open(org))">{{ t(org.waiting_for_capacity ? 'workspace.momoCheckStatus' : 'workspace.momoOpen') }}</button>
          <button v-if="manages(org)" type="button" class="btn btn-secondary btn-sm" :disabled="busy" :aria-expanded="selected?.id === org.id" @click="run(() => manage(org))">{{ t(`${ns}.manage`) }}</button>
        </div>
      </div>
      <p v-if="org.waiting_for_capacity" role="status" class="text-sm">{{ t(`${ns}.waitingForCapacity`) }}</p>
      <div v-if="exportsBilling(org) && org.current_budget" class="space-y-1 text-sm">
        <p>{{ t(`${ns}.monthSummary`, { month: org.current_budget.month, limit: org.current_budget.limit_usd, settled: org.current_budget.settled_usd, held: org.current_budget.held_usd }) }}</p>
        <p v-if="org.current_budget.status !== 'normal'" role="status" class="font-medium text-amber-800 dark:text-amber-300">{{ t(`${ns}.budgetStatus.${org.current_budget.status}`) }}</p>
      </div>
      <form v-if="exportsBilling(org)" class="flex flex-wrap items-end gap-2" @submit.prevent="run(() => download(org))">
        <label class="text-sm">{{ t(`${ns}.month`) }}<input v-model="month" type="month" required class="input mt-1" /></label>
        <button type="submit" class="btn btn-secondary btn-sm" :disabled="busy">{{ t(`${ns}.export`) }}</button>
      </form>
      <div v-if="manages(org) && selected?.id === org.id" class="space-y-3 border-t pt-3">
        <ul class="space-y-2">
          <li v-for="member in members" :key="member.user_id" class="flex flex-wrap items-center justify-between gap-2 text-sm">
            <span>{{ member.name }} · {{ t(`${ns}.role.${member.role}`) }}</span>
            <button v-if="member.role !== 'owner' && (org.role === 'owner' || member.role === 'member')" type="button" class="btn btn-secondary btn-sm" :disabled="busy" @click="run(() => remove(org, member))">{{ t(`${ns}.remove`) }}</button>
          </li>
        </ul>
        <form class="flex flex-wrap items-end gap-2" @submit.prevent="run(invite)">
          <label class="text-sm">{{ t(`${ns}.accountID`) }}<input v-model.number="candidate" type="number" min="1" step="1" required class="input mt-1" /></label>
          <label v-if="org.role === 'owner'" class="text-sm">{{ t(`${ns}.roleLabel`) }}<select v-model="candidateRole" class="input mt-1"><option v-for="role in (['member', 'admin', 'finance'] as const)" :key="role" :value="role">{{ t(`${ns}.role.${role}`) }}</option></select></label>
          <button type="submit" class="btn btn-secondary" :disabled="busy">{{ t(`${ns}.invite`) }}</button>
        </form>
      </div>
    </div>
  </section>
</template>
