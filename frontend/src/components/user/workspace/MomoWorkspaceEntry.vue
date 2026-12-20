<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { getMomoWorkspaceConfig, openMomoWorkspace, type MomoWorkspaceConfig } from '@/api/momoWorkspace'
import Icon from '@/components/icons/Icon.vue'
import { formatDateTimeToMinute } from '@/utils/format'

const { t } = useI18n()
const authStore = useAuthStore()
const config = ref<MomoWorkspaceConfig>()
const busy = ref(false)
const failed = ref(false)
let abort: AbortController

const status = computed(() => config.value?.workspace?.status)
const billingSuspended = computed(() => config.value?.workspace?.billing_suspended === true)
const manuallySuspended = computed(() => status.value === 'suspended' && !billingSuspended.value)
const canOpen = computed(() => ['pending_activation', 'active'].includes(config.value?.hosting?.state ?? ''))
const awaitingWorkspace = computed(() => status.value === 'provisioning' || billingSuspended.value || (status.value !== 'running' && config.value?.hosting?.state === 'pending_activation'))

watch(() => authStore.user?.id, async (id, _previous, onCleanup) => {
  const request = new AbortController()
  abort = request
  onCleanup(() => request.abort())
  config.value = undefined
  busy.value = failed.value = false
  if (!id) return
  try {
    const result = await getMomoWorkspaceConfig(request.signal)
    if (!request.signal.aborted && id === authStore.user?.id) config.value = result
  } catch {
    if (!request.signal.aborted) config.value = undefined
  }
}, { immediate: true })

async function openWorkspace() {
  const request = abort
  const userID = authStore.user?.id
  if (!userID || !config.value?.enabled || !canOpen.value || busy.value || manuallySuspended.value || request.signal.aborted) return
  busy.value = true
  failed.value = false
  const current = () => !request.signal.aborted && userID === authStore.user?.id
  try {
    const result = await openMomoWorkspace(request.signal)
    if (!current()) return
    config.value.workspace = result.workspace
    config.value.waiting_for_capacity = false
    if (result.workspace.status === 'running' && !result.workspace.billing_suspended && result.workspace.url) {
      location.assign(result.workspace.url)
    } else if (result.workspace.status === 'error') {
      failed.value = true
    }
  } catch (error) {
    if (!current()) return
    if (typeof error === 'object' && error && 'reason' in error && error.reason === 'MOMO_HOSTING_REQUIRED') {
      config.value.hosting = undefined
    } else {
      config.value.waiting_for_capacity = typeof error === 'object' && !!error && 'reason' in error && error.reason === 'MOMO_FLEET_CAPACITY'
      failed.value = !config.value.waiting_for_capacity
    }
  } finally {
    if (current()) busy.value = false
  }
}
</script>

<template>
  <section v-if="config?.enabled" class="workspace-endpoint" aria-labelledby="momo-workspace-title">
    <div class="min-w-0 flex-1">
      <h2 id="momo-workspace-title">MoMo bot</h2>
      <p>{{ t('workspace.momoDescription') }}</p>
      <p v-if="manuallySuspended" role="status">{{ t('workspace.momoSuspended') }}</p>
      <p v-else-if="!canOpen" role="status">{{ t('workspace.momoHostingRequired') }}</p>
      <p v-else-if="config.waiting_for_capacity" role="status">{{ t('workspace.momoWaitingForCapacity') }}</p>
      <p v-else-if="failed || status === 'error'" role="alert" class="text-red-600 dark:text-red-400">{{ t('workspace.momoError') }}</p>
      <p v-else-if="awaitingWorkspace" role="status">{{ t('workspace.momoProvisioning') }}</p>
      <p v-if="!manuallySuspended && config.trial && canOpen">
        {{ config.trial.expires_at ? t('workspace.momoTrialActive', { date: formatDateTimeToMinute(config.trial.expires_at) }) : t('workspace.momoTrialPending', { count: config.trial.days }) }}
      </p>
      <p v-else-if="!manuallySuspended && config.trial && config.hosting?.state === 'expired'">{{ t('workspace.momoTrialExpired') }}</p>
    </div>
    <RouterLink v-if="!canOpen && !manuallySuspended" :to="{ path: '/purchase', query: { tab: 'hosting' } }" class="btn btn-secondary shrink-0">
      {{ t('workspace.momoHosting') }}
    </RouterLink>
    <button v-else type="button" class="btn btn-secondary shrink-0" :disabled="busy || manuallySuspended" :aria-busy="busy" @click="openWorkspace">
      <Icon name="sparkles" size="sm" />
      {{ t(busy ? 'workspace.momoOpening' : manuallySuspended ? 'workspace.momoUnavailable' : failed || status === 'error' ? 'workspace.retry' : awaitingWorkspace ? 'workspace.momoCheckStatus' : 'workspace.momoOpen') }}
    </button>
  </section>
</template>
