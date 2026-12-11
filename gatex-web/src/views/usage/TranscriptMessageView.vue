<template>
  <div class="space-y-1.5" data-test="transcript-message">
    <p class="text-caption font-medium text-fg-muted" data-test="message-role">{{ t(`usage.session.role.${message.role}`) }}</p>
    <template v-for="(p, i) in message.parts" :key="i">
      <!-- Text interpolation only: whatever a message contains is shown as characters, never as markup. -->
      <p v-if="p.kind === 'text'" class="whitespace-pre-wrap break-words text-body text-fg" data-test="part-text">{{ shown(i, p.text) }}<template v-if="clipped(i, p.text)">…</template></p>
      <details v-else-if="p.kind === 'thinking'" class="text-caption text-fg-muted" data-test="part-thinking">
        <summary class="cursor-pointer select-none">{{ t('usage.session.thinking') }}</summary>
        <p class="mt-1 whitespace-pre-wrap break-words">{{ shown(i, p.text) }}<template v-if="clipped(i, p.text)">…</template></p>
      </details>
      <div v-else-if="p.kind === 'toolCall'" class="space-y-1" data-test="part-tool-call">
        <p class="text-caption text-fg-muted">{{ t('usage.session.toolCall', { name: p.name || '?' }) }}</p>
        <pre v-if="p.args" class="whitespace-pre-wrap break-words rounded bg-canvas px-2 py-1 font-mono text-caption text-fg">{{ shown(i, p.args) }}<template v-if="clipped(i, p.args)">…</template></pre>
      </div>
      <div v-else-if="p.kind === 'toolResult'" class="space-y-1" data-test="part-tool-result">
        <p class="text-caption text-fg-muted">{{ t('usage.session.toolResult') }}</p>
        <pre class="whitespace-pre-wrap break-words rounded bg-canvas px-2 py-1 font-mono text-caption text-fg">{{ shown(i, p.text) || t('usage.body.noData') }}<template v-if="clipped(i, p.text)">…</template></pre>
      </div>
      <GxTag v-else :data-test="`part-${p.kind}`">{{ t(`usage.session.part.${p.kind}`) }}</GxTag>
      <button v-if="clipped(i, textOf(p))" type="button" class="gx-link text-caption" data-test="part-more" @click="whole.add(i)">{{ t('usage.session.showAll') }}</button>
    </template>
  </div>
</template>

<script setup lang="ts">
import { reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxTag } from '@/components/base'
import type { TranscriptMessage, TranscriptPart } from './sessionTranscript'

/** One message of a conversation turn: who said it, then its parts (text, reasoning, tool calls and results, attachments). */
defineProps<{ message: TranscriptMessage }>()
const { t } = useI18n()

/** A long part shows its start; 展开全文 shows the whole of it. */
const PART_LIMIT = 4000
const whole = reactive(new Set<number>())
const clipped = (i: number, text: string): boolean => !whole.has(i) && text.length > PART_LIMIT
const shown = (i: number, text: string): string => (clipped(i, text) ? text.slice(0, PART_LIMIT) : text)
/** The text a part shows (its arguments for a tool call); '' for an attachment. */
const textOf = (p: TranscriptPart): string => ('text' in p ? p.text : p.kind === 'toolCall' ? p.args : '')
</script>
