<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { getMomoWorkspaceConfig, openMomoWorkspace } from '@/api/momoWorkspace'
import Icon from '@/components/icons/Icon.vue'

const { t } = useI18n()
const authStore = useAuthStore()
const enabled = ref(false)
const busy = ref(false)
const failed = ref(false)
const suspended = ref(false)
const abort = new AbortController()

onMounted(async () => {
  try {
    const config = await getMomoWorkspaceConfig(abort.signal)
    if (!abort.signal.aborted) enabled.value = config.enabled === true
  } catch {
    enabled.value = false
  }
})
onBeforeUnmount(() => abort.abort())

async function openWorkspace() {
  if (busy.value || suspended.value || abort.signal.aborted) return
  const userId = authStore.user?.id
  if (!userId) return
  busy.value = true
  failed.value = false
  try {
    const result = await openMomoWorkspace(abort.signal)
    if (abort.signal.aborted || userId !== authStore.user?.id) return
    if (result.workspace.status === 'suspended') {
      suspended.value = true
      return
    }
    location.assign(result.workspace.url)
  } catch {
    if (!abort.signal.aborted && userId === authStore.user?.id) failed.value = true
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section v-if="enabled" class="workspace-endpoint" aria-labelledby="momo-workspace-title">
    <div class="min-w-0 flex-1">
      <h2 id="momo-workspace-title">MoMo bot</h2>
      <p>{{ t('workspace.momoDescription') }}</p>
      <p v-if="suspended" role="status">{{ t('workspace.momoSuspended') }}</p>
      <p v-else-if="failed" role="alert" class="text-red-600 dark:text-red-400">{{ t('workspace.momoError') }}</p>
    </div>
    <button type="button" class="btn btn-secondary shrink-0" :disabled="busy || suspended" :aria-busy="busy" @click="openWorkspace">
      <Icon name="sparkles" size="sm" />
      {{ t(busy ? 'workspace.momoOpening' : suspended ? 'workspace.momoUnavailable' : failed ? 'workspace.retry' : 'workspace.momoOpen') }}
    </button>
  </section>
</template>
