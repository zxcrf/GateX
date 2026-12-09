<template>
  <GxTag :tone="tone" :data-billing="mode">{{ groupLabel(group) }}</GxTag>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { GxTag } from '@/components/base'
import type { Group } from '@/api/types'
import { billingModeOf, groupLabel, isCatalogGroup } from '@/utils/groupLabel'

type Tone = 'neutral' | 'brand' | 'success' | 'warning' | 'danger'

const props = defineProps<{ group: Pick<Group, 'name' | 'platform'> & Partial<Pick<Group, 'subscription_type'>> }>()

const TONES: Record<string, Tone> = { anthropic: 'warning', openai: 'success', gemini: 'brand' }
const mode = computed(() => billingModeOf(props.group))
/** The catalog groups by billing mode (订阅 stands out); other groups by platform. */
const tone = computed<Tone>(() => (isCatalogGroup(props.group.name) ? (mode.value === 'subscription' ? 'brand' : 'neutral') : (TONES[props.group.platform] ?? 'neutral')))
</script>
