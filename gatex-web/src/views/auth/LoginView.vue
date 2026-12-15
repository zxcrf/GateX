<template>
  <div>
    <header class="mb-7">
      <h2 class="text-3xl font-semibold tracking-normal text-heading sm:text-4xl" data-test="login-title">{{ t('auth.welcome') }}</h2>
      <p class="mt-2 text-body text-fg-muted">{{ t('auth.loginSubtitle') }}</p>
    </header>

    <!-- Whether the sign-in can be configured is told before anything else: without it the question is unknown. -->
    <GxAlert v-if="optionsFailed" type="warning" class="mb-5" role="alert" data-test="login-options-error">
      <span>{{ t('auth.optionsFailed') }}</span>
      <template #action><button type="button" class="gx-link shrink-0 font-semibold" data-test="login-options-retry" @click="loadOptions">{{ t('house.list.retry') }}</button></template>
    </GxAlert>

    <form class="space-y-5" novalidate @submit.prevent="submit">
      <GxInput
        id="login-email"
        v-model="email"
        name="email"
        type="email"
        inputmode="email"
        size="lg"
        :label="t('auth.email')"
        :placeholder="t('auth.emailPlaceholder')"
        autocomplete="username"
        required
      >
        <template #prefix><GxIcon name="user" size="16px" /></template>
      </GxInput>
      <GxInput
        id="login-password"
        v-model="password"
        name="password"
        size="lg"
        :type="showPassword ? 'text' : 'password'"
        :label="t('auth.password')"
        :placeholder="t('auth.passwordPlaceholder')"
        autocomplete="current-password"
        required
      >
        <template #prefix><GxIcon name="lock" size="16px" /></template>
        <template #suffix>
          <button
            type="button"
            class="gx-btn gx-btn-text h-6 w-6 min-w-0 p-0 text-tertiary hover:text-fg"
            :aria-label="showPassword ? t('auth.hidePassword') : t('auth.showPassword')"
            :title="showPassword ? t('auth.hidePassword') : t('auth.showPassword')"
            data-test="toggle-password"
            @click="showPassword = !showPassword"
          >
            <GxIcon :name="showPassword ? 'eyeOff' : 'eye'" size="16px" />
          </button>
        </template>
      </GxInput>

      <GxInput
        v-if="totpVisible"
        id="login-totp"
        v-model="totp"
        name="totp"
        size="lg"
        inputmode="numeric"
        autocomplete="one-time-code"
        :label="t('auth.totpCode')"
        required
      />

      <div v-if="captchaVisible" class="space-y-1" data-test="captcha-field">
        <label for="login-captcha" class="gx-form-label"><span class="mr-1 text-danger-500" aria-hidden="true">*</span>{{ t('auth.captchaLabel') }}</label>
        <MathCaptchaInput
          id="login-captcha"
          v-model="mathCaptcha.answer.value"
          :image="mathCaptcha.question.value?.image ?? null"
          :loading="mathCaptcha.loading.value"
          :refresh-disabled="loading || refreshWait > 0"
          :error="captchaError"
          @refresh="void mathCaptcha.refresh()"
          @enter="void submit()"
        />
        <p v-if="refreshWait > 0" class="text-caption text-warning-700" role="status" data-test="captcha-rate-limited">
          {{ t('auth.captchaRateLimited', { wait: formatWait(refreshWait) }) }}
        </p>
        <p v-else-if="mathCaptcha.expired.value" class="text-caption text-warning-700" data-test="captcha-expired">{{ t('auth.captchaExpired') }}</p>
      </div>

      <LoginCaptcha v-if="challenge" ref="captcha" :key="challengeKey" :challenge="challenge" @token="turnstileToken = $event" />

      <GxAlert v-if="error" type="error" role="alert" data-test="login-error">{{ error }}</GxAlert>

      <GxButton type="submit" variant="primary" size="lg" class="w-full" :loading="loading" :disabled="cooldown > 0 || optionsFailed" data-test="login-submit">
        {{ cooldown > 0 ? t('auth.retryIn', { wait: waitLabel }) : loading ? t('auth.loggingIn') : t('auth.login') }}
        <GxIcon v-if="!loading && cooldown === 0" name="arrowRight" size="16px" />
      </GxButton>
    </form>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { errorMessage } from '@/api/errors'
import { getLoginOptions } from '@/api/gatexAuth'
import type { ApiError, CaptchaChallenge, CaptchaProof, LoginOptions } from '@/api/types'
import { GxAlert, GxButton, GxInput } from '@/components/base'
import { GxIcon } from '@/components/icons'
import { enterApp, goToRedirect } from '@/session/enter'
import { useSessionStore } from '@/stores/session'
import LoginCaptcha from './LoginCaptcha.vue'
import MathCaptchaInput from './MathCaptchaInput.vue'
import { useLoginCaptcha } from './useLoginCaptcha'

/**
 * 登录: e-mail and password, and the arithmetic question the server asks on EVERY login (`login-options`: provider
 * `math`, required). The question is asked as soon as the page opens, is changed by a click on its picture, and is
 * used up by every attempt that sends it (right or wrong): after any attempt another is asked and the typed answer
 * is cleared. The other providers (Turnstile, Tencent) keep their own challenge flow.
 */
const { t } = useI18n()
const router = useRouter()
const route = useRoute()
const session = useSessionStore()

const email = ref('')
const password = ref('')
const showPassword = ref(false)
const error = ref('')
const loading = ref(false)

/** How the sign-in is protected, read when the page opens (null until then). */
const options = ref<LoginOptions | null>(null)
const optionsFailed = ref(false)
/** The arithmetic question's field: shown when the server asks it on every login. */
const captchaVisible = computed(() => options.value?.captcha.provider === 'math' && options.value.captcha.required)
/** The last failure was about the question (wrong, expired, missing): its field is marked. */
const captchaError = ref(false)
const mathCaptcha = useLoginCaptcha(onCaptchaError)

/** Seconds until the picture may be asked for again after a 429 (the per-IP limit on questions). */
const refreshWait = ref(0)
let refreshWaitTimer: ReturnType<typeof setInterval> | null = null
let refreshWaitDeadline = 0

function stopRefreshWait(): void {
  if (refreshWaitTimer) clearInterval(refreshWaitTimer)
  refreshWaitTimer = null
  refreshWait.value = 0
}

function tickRefreshWait(): void {
  const left = Math.ceil((refreshWaitDeadline - Date.now()) / 1000)
  if (left > 0) {
    refreshWait.value = left
    return
  }
  stopRefreshWait()
  // The wait is over and there is still no picture: ask again.
  if (captchaVisible.value && !mathCaptcha.question.value) void mathCaptcha.refresh()
}

/** A 429 on asking for a picture with a wait: the refresh button is off and counts down; anything else is the error. */
function onCaptchaError(e: unknown): void {
  const err = e as ApiError
  const seconds = err.status === 429 ? retrySeconds(err) : 0
  if (seconds > 0) {
    stopRefreshWait()
    const s = Math.min(Math.ceil(seconds), MAX_COOLDOWN_SECONDS)
    refreshWaitDeadline = Date.now() + s * 1000
    refreshWait.value = s
    refreshWaitTimer = setInterval(tickRefreshWait, 1000)
    return
  }
  error.value = errorMessage(e, t('auth.captchaLoadFailed'))
}

async function loadOptions(): Promise<void> {
  optionsFailed.value = false
  try {
    options.value = await getLoginOptions()
  } catch {
    optionsFailed.value = true
    return
  }
  // Signed in through AIStack already: nothing to ask.
  if (options.value.shared_session && (await session.adoptSharedSession())) {
    await enterApp(router)
    return
  }
  if (captchaVisible.value) void mathCaptcha.refresh()
}

/** The second factor: asked for after the password (400 TOTP_REQUIRED). */
const totpVisible = ref(false)
const totp = ref('')

/** Set by 403 GATEX_CHALLENGE_REQUIRED; stays until a login succeeds (every further attempt needs a proof). */
// (for `none` it is the per-email lockout of the current window)
const challenge = ref<CaptchaChallenge | null>(null)
const challengeKey = ref(0)
const turnstileToken = ref('')
const captcha = ref<InstanceType<typeof LoginCaptcha> | null>(null)

const provider = computed(() => challenge.value?.provider ?? '')
const solvable = computed(() => (provider.value === 'turnstile' || provider.value === 'tencent') && !!challenge.value?.site_key)

/** Seconds until another attempt is allowed after a 429 (GATEX_TOO_MANY_ATTEMPTS or the route limiter). */
const cooldown = ref(0)
let cooldownTimer: ReturnType<typeof setInterval> | null = null

/** "45 秒", or "14 分 56 秒" once past a minute. */
function formatWait(seconds: number): string {
  return seconds >= 60 ? t('auth.waitMinSec', { m: Math.floor(seconds / 60), s: seconds % 60 }) : t('auth.waitSec', { s: seconds })
}
const waitLabel = computed(() => formatWait(cooldown.value))

/** A server-sent wait is never shown (or enforced) for longer than this. */
const MAX_COOLDOWN_SECONDS = 3600
/** When the wait ends; the display is derived from it on every tick, so a sleeping tab cannot drift. */
let cooldownDeadline = 0
/** The per-email lockout ends when another e-mail is typed; the per-IP route limiter does not. */
let cooldownReason = ''

function stopCooldown(): void {
  if (cooldownTimer) clearInterval(cooldownTimer)
  cooldownTimer = null
  cooldown.value = 0
  cooldownReason = ''
}

function tickCooldown(): void {
  const left = Math.ceil((cooldownDeadline - Date.now()) / 1000)
  if (left <= 0) stopCooldown()
  else cooldown.value = left
}

watch(email, () => {
  if (cooldown.value > 0 && cooldownReason === 'GATEX_TOO_MANY_ATTEMPTS') stopCooldown()
})

/** `Retry-After` (parsed by http.ts) or the body's `metadata.retry_after_seconds`. */
function retrySeconds(e: ApiError): number {
  const fromHeader = e.retry_after_seconds
  if (typeof fromHeader === 'number' && fromHeader > 0) return fromHeader
  const fromBody = Number((e.metadata as Record<string, unknown> | undefined)?.retry_after_seconds)
  return Number.isFinite(fromBody) && fromBody > 0 ? fromBody : 0
}

function startCooldown(seconds: number, reason: string): void {
  stopCooldown()
  const s = Math.min(Math.ceil(seconds), MAX_COOLDOWN_SECONDS)
  cooldownDeadline = Date.now() + s * 1000
  cooldownReason = reason
  cooldown.value = s
  cooldownTimer = setInterval(tickCooldown, 1000)
}

onBeforeUnmount(() => {
  stopCooldown()
  stopRefreshWait()
})

onMounted(() => {
  if (session.isAuthenticated && session.hasMember) {
    const r = route.query.redirect
    void goToRedirect(router, Array.isArray(r) ? r[0] : r)
    return
  }
  void loadOptions()
})

function challengeOf(e: ApiError): CaptchaChallenge {
  const body = (e.data && typeof e.data === 'object' ? e.data : e.metadata) as Partial<CaptchaChallenge> | undefined
  return { provider: typeof body?.provider === 'string' && body.provider ? body.provider : 'none', site_key: body?.site_key, region: body?.region }
}

/** The proof for this attempt; null = not available yet (the reason is already shown). */
async function collectProof(): Promise<CaptchaProof | null> {
  if (!challenge.value) return {}
  if (provider.value === 'turnstile') {
    if (turnstileToken.value) return { turnstile_token: turnstileToken.value }
    error.value = t('auth.captchaRequired')
    return null
  }
  if (provider.value === 'tencent' && solvable.value) return (await captcha.value?.verifyTencent()) ?? null
  // Lockout (`none`) or a provider this app cannot render: the attempt goes out without a proof, so
  // the user can simply try again once the window has passed. The component shows the reason.
  return {}
}

/** The reasons that say the arithmetic question was missing, wrong, out of time or used. */
const CAPTCHA_REASONS = ['GATEX_CAPTCHA_REQUIRED', 'GATEX_CAPTCHA_INVALID']

/** What stands in the way of sending the attempt for want of the question, or '' (it is there and answered). */
function questionProblem(): string {
  if (!captchaVisible.value) return ''
  // Asking for one is in flight, or it did not arrive / was used and not yet replaced.
  if (!mathCaptcha.question.value) return mathCaptcha.consumed.value ? t('auth.captchaRefreshFirst') : t('auth.captchaNeeded')
  if (mathCaptcha.expired.value) return t('auth.captchaExpired')
  if (!mathCaptcha.answer.value) return t('auth.captchaNeeded')
  return ''
}

async function submit(): Promise<void> {
  if (loading.value || cooldown.value > 0 || mathCaptcha.loading.value) return
  error.value = ''
  captchaError.value = false
  const problem = questionProblem()
  if (problem) {
    error.value = problem
    captchaError.value = true
    // Nothing is sent: an old question is replaced, a missing one is asked for again.
    if ((!mathCaptcha.question.value || mathCaptcha.expired.value) && !mathCaptcha.loading.value) void mathCaptcha.refresh()
    return
  }
  loading.value = true
  try {
    // At most two rounds: the second one answers a challenge that the first one discovered.
    for (let round = 0; round < 2; round++) {
      const proof = await collectProof()
      if (!proof) return
      // The question goes out with the attempt and is gone from here on (right or wrong, it is used up).
      const asked = captchaVisible.value ? mathCaptcha.question.value : null
      const withQuestion: CaptchaProof = asked ? { ...proof, captcha_id: asked.captcha_id, captcha_answer: mathCaptcha.answer.value } : { ...proof }
      if (totpVisible.value && totp.value.trim()) withQuestion.totp_code = totp.value.trim()
      if (asked) mathCaptcha.consume()
      try {
        await session.login(email.value.trim(), password.value, withQuestion)
      } catch (e) {
        const err = e as ApiError
        captcha.value?.reset()
        // Another question, and the typed answer is gone (after every failed attempt, whatever its reason).
        if (asked) void mathCaptcha.refresh()
        if (CAPTCHA_REASONS.includes(err.reason ?? '')) captchaError.value = true
        if (err.reason === 'TOTP_REQUIRED' || err.reason === 'TOTP_INVALID') {
          totpVisible.value = true
          totp.value = ''
        }
        if (err.reason !== 'GATEX_CHALLENGE_REQUIRED') throw e
        const next = challengeOf(err)
        if (!challenge.value || challenge.value.provider !== next.provider || challenge.value.site_key !== next.site_key) {
          challengeKey.value++
        }
        challenge.value = next
        turnstileToken.value = ''
        await nextTick()
        // Tencent is a dialog: open it right away and resend. Turnstile waits for its widget.
        if (round === 0 && next.provider === 'tencent' && solvable.value) continue
        if (solvable.value) error.value = t('auth.captchaRequired')
        return
      }
      challenge.value = null
      await enterApp(router)
      return
    }
  } catch (e) {
    error.value = errorMessage(e, t('auth.loginFailed'))
    if ((e as ApiError).status === 429) {
      const seconds = retrySeconds(e as ApiError)
      if (seconds > 0) startCooldown(seconds, (e as ApiError).reason ?? '')
    }
  } finally {
    loading.value = false
  }
}
</script>
