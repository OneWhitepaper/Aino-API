<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { authorizeMomoWorkspace, type MomoAuthorizationRequest } from '@/api/momoWorkspace'
import AppLayout from '@/components/layout/AppLayout.vue'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n()
const route = useRoute()
const auth = useAuthStore()
const busy = ref(false)
const failed = ref(false)
const abort = new AbortController()
onBeforeUnmount(() => abort.abort())

const slugPattern = /^m-[a-f0-9]{24}$/
const codePattern = /^[A-Za-z0-9_-]{42}[AEIMQUYcgkosw048]$/
const request = computed<MomoAuthorizationRequest | null>(() => {
  const { workspace, state, code_challenge } = route.query
  if (typeof workspace !== 'string' || !slugPattern.test(workspace) ||
      typeof state !== 'string' || !codePattern.test(state) ||
      typeof code_challenge !== 'string' || !codePattern.test(code_challenge)) return null
  return { workspace, state, code_challenge }
})

function callbackURL(raw: string, input: MomoAuthorizationRequest): URL {
  const target = new URL(raw)
  const code = target.searchParams.get('code')
  if (target.protocol !== 'https:' || target.port || target.username || target.password || target.hash ||
      target.hostname.split('.')[0] !== input.workspace || target.pathname !== '/api/auth/momo/callback' ||
      [...target.searchParams.keys()].length !== 2 || target.searchParams.get('state') !== input.state || !code || !codePattern.test(code)) {
    throw new Error('Invalid MoMo authorization reply')
  }
  return target
}

async function confirm() {
  const input = request.value
  const userID = auth.user?.id
  if (!input || !userID || busy.value) return
  busy.value = true
  failed.value = false
  try {
    const result = await authorizeMomoWorkspace(input, abort.signal)
    if (!abort.signal.aborted && request.value === input && auth.user?.id === userID) {
      location.assign(callbackURL(result, input).href)
    }
  } catch {
    if (!abort.signal.aborted && request.value === input && auth.user?.id === userID) failed.value = true
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AppLayout>
    <div class="mx-auto max-w-xl px-4 py-12">
      <section class="card space-y-5 p-6" aria-labelledby="momo-sign-in-title">
        <div class="space-y-2">
          <h1 id="momo-sign-in-title" class="text-xl font-semibold">{{ t('workspace.momoSignInTitle') }}</h1>
          <p v-if="request" class="text-sm">{{ t('workspace.momoSignInBody') }}</p>
          <p v-else role="alert" class="text-sm">{{ t('workspace.momoSignInInvalid') }}</p>
          <p v-if="failed && request" role="alert" class="text-sm text-red-600 dark:text-red-400">{{ t('workspace.momoSignInError') }}</p>
        </div>
        <div class="flex flex-wrap items-center gap-3">
          <button v-if="request" type="button" class="btn btn-primary" :disabled="busy" :aria-busy="busy" @click="confirm">
            {{ t(busy ? 'workspace.momoOpening' : 'workspace.momoSignInContinue') }}
          </button>
          <RouterLink to="/dashboard" class="btn btn-secondary">{{ t('workspace.momoBack') }}</RouterLink>
        </div>
      </section>
    </div>
  </AppLayout>
</template>
