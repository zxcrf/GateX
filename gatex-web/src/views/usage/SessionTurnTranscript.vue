<template>
  <div class="space-y-3" data-test="turn-transcript">
    <p v-if="body.state.status === 'loading' || body.state.status === 'idle'" class="text-body text-fg-muted" role="status" data-test="turn-loading">{{ t('usage.body.loading') }}</p>
    <!-- The read's typed failures (not recorded, switched off, the store busy with its Retry-After …) as the detail says them. -->
    <CallBodySections v-else-if="body.state.status === 'error'" :state="body.state" @retry="body.retry" />

    <template v-else-if="data">
      <!-- What this call added to the conversation: the messages after the last answer the client sent back. -->
      <p v-if="input && earlier > 0" class="text-caption text-fg-muted" data-test="turn-context">{{ t('usage.session.context', { n: earlier }) }}</p>
      <p v-if="!input" class="text-body text-fg-muted" data-test="turn-input-unknown">{{ inputUnknown }}</p>
      <article v-for="(m, i) in input?.latest ?? []" :key="`in-${i}`" :class="messageClass(m.role)" data-test="turn-message" :data-role="m.role">
        <TranscriptMessageView :message="m" />
      </article>

      <p v-if="reply?.incomplete" class="text-caption text-warning-600" data-test="turn-reply-incomplete">{{ t('usage.body.replyIncomplete') }}</p>
      <article v-if="reply?.message" :class="messageClass('assistant')" data-test="turn-message" data-role="assistant" data-reply="1">
        <TranscriptMessageView :message="reply.message" />
      </article>
      <p v-else class="text-body text-fg-muted" data-test="turn-reply-unknown">{{ replyUnknown }}</p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { getUsageRecordBody } from '@/api/usageRecords'
import { useCallBody } from './callBody'
import CallBodySections from './CallBodySections.vue'
import { BODY_DISPLAY_LIMIT, head } from './payload'
import { replyTranscript, requestTranscript, type TranscriptRole } from './sessionTranscript'
import TranscriptMessageView from './TranscriptMessageView.vue'

/**
 * One turn of a conversation as the 会话 view shows it: what the call added (the user's new message, a tool's
 * answer) and what the model replied, read from the call's stored request and response. Mounted when the reader
 * opens the turn: the read is written to the audit log like the detail drawer's, once per opening of the view.
 */
const props = defineProps<{ recordId: number }>()
const { t, te } = useI18n()

const body = useCallBody()
onMounted(() => body.open((signal) => getUsageRecordBody(props.recordId, signal)))

const data = computed(() => (body.state.status === 'ok' ? body.state.data : null))

/** The longest request or response the transcript is read from (beyond it the stored text is left to the detail). */
const READ_LIMIT = 4 * BODY_DISPLAY_LIMIT

const input = computed(() => {
  const d = data.value
  if (!d?.request_body || d.request_body.length > READ_LIMIT) return null
  return requestTranscript(d.request_body)
})
/** Messages of the conversation before this call (the system prompt included). */
const earlier = computed(() => (input.value ? input.value.messages.length - input.value.latest.length : 0))

const reply = computed(() => {
  const d = data.value
  if (!d?.response_body) return null
  const cut = d.response_body.length > READ_LIMIT
  return replyTranscript(cut ? head(d.response_body, READ_LIMIT) : d.response_body, d.response_body_truncated || cut)
})

/** Why nothing is shown of a side: not stored (and why), cut off by the store, or a format the view does not read. */
function unknown(stored: string, truncated: boolean, what: 'input' | 'reply'): string {
  const reason = data.value?.body_omitted_reason
  if (!stored && reason) return te(`usage.body.omitted.${reason}`) ? t(`usage.body.omitted.${reason}`) : t('usage.body.omitted.other', { reason })
  if (!stored) return t('usage.body.noData')
  if (truncated) return t(`usage.session.${what}Truncated`)
  return t(`usage.session.${what}Unknown`)
}
const inputUnknown = computed(() => unknown(data.value?.request_body ?? '', data.value?.request_body_truncated === true, 'input'))
const replyUnknown = computed(() => unknown(data.value?.response_body ?? '', false, 'reply'))

const ROLE_CLASS: Record<TranscriptRole, string> = {
  system: 'border-ink-300 bg-canvas',
  user: 'border-brand-500 bg-brand-50',
  assistant: 'border-success-500 bg-surface',
  tool: 'border-warning-400 bg-canvas'
}
const messageClass = (role: TranscriptRole): string[] => ['rounded-md border-l-4 px-3 py-2', ROLE_CLASS[role]]
</script>
