<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminMomoCharges, type MomoModelCharge } from '@/api/momoOrganization'
import { formatDateTimeToMinute } from '@/utils/format'
const props = defineProps<{ userId: number }>()
const { t } = useI18n()
const abort = new AbortController()
const rows = ref<MomoModelCharge[]>([])
const loaded = ref(false), more = ref(false), busy = ref(false), failed = ref(false)
onBeforeUnmount(() => abort.abort())
async function load() {
  if (busy.value) return
  busy.value = true
  failed.value = false
  try {
    const next = await adminMomoCharges(props.userId, abort.signal, rows.value.at(-1)?.id)
    rows.value.push(...next)
    more.value = next.length === 25
    loaded.value = true
  } catch { if (!abort.signal.aborted) failed.value = true } finally { busy.value = false }
}
</script>
<template>
  <details class="space-y-2" @toggle="e => { if ((e.target as HTMLDetailsElement).open && !loaded) load() }">
    <summary class="cursor-pointer font-medium">{{ t('workspace.momoOrganization.modelCharges') }}</summary>
    <p v-if="loaded && !rows.length">{{ t('workspace.momoOrganization.noCharges') }}</p>
    <p v-if="failed" role="alert">{{ t('workspace.momoAdmin.loadFailed') }}</p>
    <ul class="space-y-2"><li v-for="row in rows" :key="row.id" class="border-b py-1 dark:border-dark-600"><p>#{{ row.id }} · {{ formatDateTimeToMinute(row.created_at) }} · {{ t(`workspace.momoOrganization.chargeState.${row.status}`) }} · USD {{ row.charged_usd }}</p><code class="break-all text-xs">{{ row.operation }}</code></li></ul>
    <button v-if="failed || more" type="button" :disabled="busy" class="btn btn-secondary btn-sm" @click="load">{{ t(failed ? 'workspace.retry' : 'workspace.momoOrganization.moreCharges') }}</button>
  </details>
</template>
