<template>
  <!-- eslint-disable-next-line vue/no-v-html -- static, vendored icon data (modoDuotone.ts), never user input -->
  <svg class="gx-icon modo-icon" :style="sizeStyle" viewBox="0 0 48 48" fill="none" aria-hidden="true" v-html="body"></svg>
</template>

<script lang="ts">
import { modoDuotone, type ModoDuotoneName } from './modoDuotone'

/**
 * The icons of AIStack (modo-icon, Duotone family): a 0.25-opacity layer plus a solid layer, both currentColor, so
 * the colour follows the text. GateX's own semantic names map onto them; the modo names can be used directly too.
 */
const aliases = {
  search: 'magnifier',
  plus: 'add',
  edit: 'pencil',
  x: 'close',
  close: 'close',
  moreHorizontal: 'more',
  users: 'human',
  user: 'human',
  team: 'group',
  tree: 'group',
  grid: 'appstore',
  cog: 'gear',
  settings: 'gear',
  login: 'loginRight',
  logout: 'logoutRight',
  exclamationTriangle: 'warning',
  exclamationCircle: 'warning',
  warning: 'warning',
  infoCircle: 'information',
  info: 'information',
  checkCircle: 'success',
  success: 'success',
  xCircle: 'closeCircle',
  error: 'closeCircle',
  externalLink: 'export',
  inbox: 'folder',
  arrowRight: 'right',
  arrowUp: 'up',
  arrowDown: 'down',
  link: 'chain',
  questionCircle: 'question',
  home: 'dashboard',
  chartBar: 'barChart'
} as const satisfies Record<string, ModoDuotoneName>

export type GxIconName = ModoDuotoneName | keyof typeof aliases

/** Every icon the GxIcon accepts, for pickers: the modo names first, then GateX's semantic aliases. */
export const gxIconNames: GxIconName[] = [
  ...(Object.keys(modoDuotone) as ModoDuotoneName[]),
  ...(Object.keys(aliases) as (keyof typeof aliases)[])
]
</script>

<script setup lang="ts">
import { computed } from 'vue'

const props = withDefaults(
  defineProps<{
    name: GxIconName
    /** 数字按 px，字符串原样；默认 1em，随字号缩放 */
    size?: number | string
    /** Kept for compatibility with the earlier outline set; duotone icons have no stroke. */
    strokeWidth?: number
  }>(),
  { size: '1em', strokeWidth: 1.5 }
)

const body = computed(() => {
  const key = (props.name in aliases ? aliases[props.name as keyof typeof aliases] : props.name) as ModoDuotoneName
  return modoDuotone[key] ?? ''
})

const sizeStyle = computed(() => {
  const s = typeof props.size === 'number' ? `${props.size}px` : props.size
  return { width: s, height: s, flexShrink: 0 }
})
</script>
