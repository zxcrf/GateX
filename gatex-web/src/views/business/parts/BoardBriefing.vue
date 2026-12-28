<template>
  <!--
    本期数据事实速览 (§6.2): the sentences businessBoardState.ts briefingLines() computes from the fields of the responses —
    the totals and their 环比, the calls and the average ask, the staffed members and their penetration, the peak day, the
    two reuse figures, the Top 5 share and the unnamed keys. Every line can be checked against a figure on the page; none
    says whether the usage is healthy, heavy or growing (§1.3).

    One compact line keeps the KPI cards and the main chart in the first screen: the facts take turns (one at a time,
    with 上一条 / 下一条, a 暂停 switch and 展开全部 for the whole list). The turning stops on hover, on focus inside,
    while it is expanded and under prefers-reduced-motion — a fact never moves away while it is being read (WCAG 2.2.2).
  -->
  <section
    :class="['flex gap-3 rounded-lg border border-border bg-surface px-3 py-1.5', open ? 'items-start' : 'items-center']"
    data-test="board-briefing"
    @mouseenter="hover = true"
    @mouseleave="hover = false"
    @focusin="focusWithin = true"
    @focusout="focusWithin = false"
  >
    <GxTag tone="brand" class="shrink-0">{{ t('businessBoard.brief.title') }}</GxTag>

    <!-- 展开全部: the whole ordered list, the same sentences the 复制速览 action writes out. -->
    <ol v-if="open" class="flex min-w-0 flex-1 flex-col gap-1 py-1 text-body text-fg" data-test="brief-lines">
      <li v-for="(line, i) in lines" :key="i" class="flex gap-2">
        <span class="shrink-0 tabular-nums text-fg-muted" aria-hidden="true">{{ i + 1 }}.</span>
        <span>{{ line }}</span>
      </li>
    </ol>
    <!-- 默认单行: the fact being read, one at a time (a single fact never turns). -->
    <template v-else>
      <div class="min-w-0 flex-1" aria-live="polite" data-test="brief-line">
        <Transition name="brief-slide" mode="out-in">
          <p :key="index" class="truncate text-body text-fg" :title="current">{{ current }}</p>
        </Transition>
      </div>
      <template v-if="multi">
        <span class="shrink-0 tabular-nums text-caption text-fg-muted" data-test="brief-index">{{ index + 1 }} / {{ lines.length }}</span>
        <GxButton size="sm" variant="text" :aria-label="t('businessBoard.brief.prev')" data-test="brief-prev" @click="step(-1)">
          <template #icon><GxIcon name="chevronLeft" size="14px" /></template>
        </GxButton>
        <GxButton size="sm" variant="text" :aria-label="t('businessBoard.brief.next')" data-test="brief-next" @click="step(1)">
          <template #icon><GxIcon name="chevronRight" size="14px" /></template>
        </GxButton>
        <GxButton
          v-if="!reduced"
          size="sm"
          variant="text"
          :aria-label="paused ? t('businessBoard.brief.resume') : t('businessBoard.brief.pause')"
          data-test="brief-pause"
          @click="paused = !paused"
        >
          <template #icon><GxIcon :name="paused ? 'play' : 'pause'" size="14px" /></template>
        </GxButton>
      </template>
    </template>

    <GxButton v-if="multi" size="sm" variant="text" data-test="brief-toggle" @click="open = !open">
      {{ open ? t('businessBoard.brief.collapse') : t('businessBoard.brief.expand') }}
    </GxButton>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxButton, GxTag } from '@/components/base'
import { GxIcon } from '@/components/icons'

const props = defineProps<{ lines: string[] }>()

/** How long one fact is shown before the next takes its place. */
const ROTATE_MS = 5000

const { t } = useI18n()
/** Open at first? No: the folded single line is what keeps the figures in the first screen (§6.2). */
const open = ref(false)
/** 暂停: the reader's own switch; hover and focus pause too, without touching it. */
const paused = ref(false)
const hover = ref(false)
const focusWithin = ref(false)
/** `prefers-reduced-motion: reduce`: nothing turns by itself, the first fact stays. */
const reduced = ref(typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches)
const index = ref(0)

const multi = computed(() => props.lines.length > 1)
const current = computed(() => props.lines[index.value] ?? '')
const turning = computed(() => multi.value && !open.value && !paused.value && !hover.value && !focusWithin.value && !reduced.value)

let timer: number | undefined
function stop(): void {
  if (timer !== undefined) window.clearInterval(timer)
  timer = undefined
}
watch(
  turning,
  (on) => {
    stop()
    if (on) timer = window.setInterval(() => (index.value = (index.value + 1) % props.lines.length), ROTATE_MS)
  },
  { immediate: true }
)
/** Another window reads another set of facts: the strip starts over at the first. */
watch(
  () => props.lines,
  () => (index.value = 0)
)
/** 上一条 / 下一条: wraps, and a manual pick pauses the turning as long as the buttons hold focus. */
function step(delta: number): void {
  index.value = (index.value + delta + props.lines.length) % props.lines.length
}

onBeforeUnmount(stop)
</script>

<style scoped>
/* 纵向平滑切条: the leaving fact leaves upward, the next one comes up from below. */
.brief-slide-enter-active,
.brief-slide-leave-active {
  transition:
    opacity 180ms ease,
    transform 180ms ease;
}
.brief-slide-enter-from {
  opacity: 0;
  transform: translateY(8px);
}
.brief-slide-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}
@media (prefers-reduced-motion: reduce) {
  .brief-slide-enter-active,
  .brief-slide-leave-active {
    transition: none;
  }
}
</style>
