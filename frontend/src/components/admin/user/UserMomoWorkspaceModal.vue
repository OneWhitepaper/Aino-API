<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import MomoModelCharges from './MomoModelCharges.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { formatDateTimeToMinute } from '@/utils/format'
import {
  getMomoWorkspaceAdminState,
  operateMomoWorkspace,
  type MomoWorkspaceAction,
  type MomoWorkspaceAdminState
} from '@/api/admin/momoWorkspace'

const props = defineProps<{ user: { id: number; email: string } }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const abort = new AbortController()
const state = ref<MomoWorkspaceAdminState>()
const busy = ref(false)
const loadFailed = ref(false)
const failed = ref('')
const confirmation = ref<'suspend' | 'revoke'>()
const access = computed(() => {
  if (!state.value?.admitted) return state.value?.slug ? 'revoked' : 'notAdmitted'
  return state.value.desired_suspended ? 'suspended' : 'admitted'
})
const canStop = computed(() => state.value?.slug && (
  (state.value.admitted && !state.value.desired_suspended) ||
  (state.value.desired_suspended && state.value.status !== 'suspended' && state.value.status !== 'unopened')
))
const canResume = computed(() => state.value?.admitted && (state.value.desired_suspended || (state.value.status === 'suspended' && !state.value.billing_suspended)))

onBeforeUnmount(() => abort.abort())
onMounted(() => run())

async function run(action?: MomoWorkspaceAction) {
  if (busy.value) return
  busy.value = true
  confirmation.value = undefined
  loadFailed.value = false
  failed.value = ''
  try {
    if (action) await operateMomoWorkspace(props.user.id, action, abort.signal)
  } catch (error) {
    if (abort.signal.aborted) return
    const reason = typeof error === 'object' && error && 'reason' in error ? error.reason : undefined
    failed.value = reason === 'MOMO_HOSTING_REQUIRED' ? 'hostingRequired' : reason === 'MOMO_TRIAL_UNAVAILABLE' ? 'trialUnavailable' : reason === 'MOMO_FLEET_CAPACITY' ? 'capacity' : 'operationFailed'
  } finally {
    if (!abort.signal.aborted) {
      try {
        state.value = await getMomoWorkspaceAdminState(props.user.id, abort.signal)
      } catch {
        if (!abort.signal.aborted) {
          state.value = undefined
          loadFailed.value = true
        }
      }
      busy.value = false
    }
  }
}
</script>

<template>
  <BaseDialog :show="true" :title="t('workspace.momoAdmin.title')" @close="emit('close')">
    <div class="space-y-4 text-sm" :aria-busy="busy">
      <p class="break-all text-gray-600 dark:text-gray-400">{{ user.email }}</p>
      <p v-if="loadFailed" role="alert">{{ t('workspace.momoAdmin.loadFailed') }}</p>
      <p v-if="failed" role="alert" class="text-red-600 dark:text-red-400">{{ t(`workspace.momoAdmin.${failed}`) }}</p>
      <p v-if="busy" role="status">{{ t('workspace.momoAdmin.checking') }}</p>
      <p v-if="state && !state.enabled">{{ t('workspace.momoAdmin.disabled') }}</p>
      <dl v-if="state?.enabled" class="grid grid-cols-2 gap-x-4 gap-y-2">
        <dt>{{ t('workspace.momoAdmin.access') }}</dt>
        <dd>{{ t(`workspace.momoAdmin.accessState.${access}`) }}</dd>
        <template v-if="state.billing_suspended">
          <dt>{{ t('workspace.momoAdmin.hosting') }}</dt>
          <dd>{{ t('workspace.momoAdmin.waitingForHosting') }}</dd>
        </template>
        <template v-if="state.trial">
          <dt>{{ t('workspace.momoAdmin.trial') }}</dt>
          <dd>{{ state.trial.expires_at ? t('workspace.momoAdmin.trialExpiresAt', { date: formatDateTimeToMinute(state.trial.expires_at) }) : t('workspace.momoTrialPending', { count: state.trial.days }) }}</dd>
        </template>
        <template v-if="state.slug && state.status">
          <dt>{{ t('workspace.momoAdmin.runtime') }}</dt>
          <dd>{{ t(`workspace.momoAdmin.runtimeState.${state.status}`) }}</dd>
          <dt>{{ t('workspace.momoAdmin.workspace') }}</dt>
          <dd class="break-all font-mono">{{ state.slug }}</dd>
          <dt>{{ t('workspace.momoAdmin.fleetHost') }}</dt>
          <dd class="break-all">{{ state.fleet_host_id || t('workspace.momoAdmin.fleetUnassigned') }}</dd>
        </template>
        <template v-if="state.fleet_failure && state.fleet_failure !== failed">
          <dt>{{ t('workspace.momoAdmin.lastFailure') }}</dt>
          <dd>{{ t(`workspace.momoAdmin.fleetFailure.${state.fleet_failure}`) }}</dd>
        </template>
      </dl>
      <MomoModelCharges v-if="state?.slug" :user-id="user.id" />
      <p v-if="confirmation">{{ t(`workspace.momoAdmin.confirm.${confirmation}`) }}</p>
    </div>

    <template #footer>
      <div v-if="confirmation" class="flex flex-wrap justify-end gap-2">
        <button type="button" class="btn btn-secondary" @click="confirmation = undefined">{{ t('common.cancel') }}</button>
        <button type="button" class="btn btn-danger" @click="run(confirmation)">{{ t(`workspace.momoAdmin.action.${confirmation}`) }}</button>
      </div>
      <div v-else class="flex flex-wrap justify-end gap-2">
        <button v-if="loadFailed" type="button" class="btn btn-secondary" :disabled="busy" @click="run()">{{ t('workspace.retry') }}</button>
        <template v-if="state?.enabled">
          <button v-if="state.slug" type="button" class="btn btn-secondary" :disabled="busy" @click="run('status')">{{ t('workspace.momoAdmin.action.status') }}</button>
          <button v-if="!state.admitted" type="button" class="btn btn-primary" :disabled="busy" @click="run('grant')">{{ t('workspace.momoAdmin.action.grant') }}</button>
          <button v-if="state.trial_offer_days" type="button" class="btn btn-secondary" :disabled="busy" @click="run('grant-trial')">{{ t('workspace.momoAdmin.grantTrial', { count: state.trial_offer_days }) }}</button>
          <button v-if="canResume" type="button" class="btn btn-primary" :disabled="busy" @click="run('resume')">{{ t('workspace.momoAdmin.action.resume') }}</button>
          <button v-if="canStop" type="button" class="btn btn-secondary" :disabled="busy" @click="confirmation = 'suspend'">{{ t('workspace.momoAdmin.action.suspend') }}</button>
          <button v-if="state.admitted" type="button" class="btn btn-secondary" :disabled="busy" @click="confirmation = 'revoke'">{{ t('workspace.momoAdmin.action.revoke') }}</button>
        </template>
      </div>
    </template>
  </BaseDialog>
</template>
