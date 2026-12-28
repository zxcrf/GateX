<template>
  <button
    :type="type"
    :disabled="disabled || loading"
    :aria-busy="loading || undefined"
    :class="['gx-btn', variantClass, sizeClass, iconOnly && 'gx-btn-icon-only', danger && 'gx-btn-dangerous']"
  >
    <span v-if="loading" class="gx-btn-icon inline-flex"><GxSpinner size="sm" color="current" /></span>
    <span v-else-if="$slots.icon" class="gx-btn-icon inline-flex"><slot name="icon" /></span>
    <!-- antd autoInsertSpace ("取 消"): the gap is drawn by CSS, the text stays "取消" (one-item loop = a local) -->
    <template v-for="label in [spaced($slots.default?.())]" :key="label ?? ''">
      <span v-if="label" class="gx-btn-cjk2"><span class="gx-btn-cjk2-first">{{ label[0] }}</span>{{ label[1] }}</span>
      <slot v-else />
    </template>
  </button>
</template>

<script setup lang="ts">
import { computed, Comment, onMounted, Text, useSlots, type VNode } from 'vue'
import GxSpinner from './GxSpinner.vue'
import { installIconTooltips } from './internal/iconTooltip'

/**
 * A button with the look of AIStack's antd Button (theme/tokens.ts): 24 / 30 / 40px, 4px corners, the white default
 * with a hairline border and a faint shadow, brand primary, red danger, a minimal text button and a link.
 * Icon-only, it shows its title / aria-label in the antd tooltip (internal/iconTooltip.ts).
 */
type Variant = 'primary' | 'primary-outline' | 'default' | 'danger' | 'text' | 'link' | 'filled'
type Size = 'sm' | 'md' | 'lg'

const props = withDefaults(
  defineProps<{
    variant?: Variant
    size?: Size
    loading?: boolean
    disabled?: boolean
    /** antd `danger` on a default button: the red outline (a destructive row action). */
    danger?: boolean
    /** antd autoInsertSpace; AIStack turns it off on the filter row's 搜索 and 重置 ("搜索", not "搜 索"). */
    autoInsertSpace?: boolean
    type?: 'button' | 'submit' | 'reset'
  }>(),
  { variant: 'default', size: 'md', loading: false, disabled: false, danger: false, autoInsertSpace: true, type: 'button' }
)

const slots = useSlots()
const iconOnly = computed(() => !slots.default && (!!slots.icon || props.loading))

onMounted(installIconTooltips)

/** antd Button autoInsertSpace: /^[一-龥]{2}$/ as the only child, no icon, not a text / link button. */
const TWO_CJK = /^[一-龥]{2}$/
function spaced(nodes: VNode[] | undefined): string | null {
  if (!props.autoInsertSpace || !nodes || slots.icon || props.variant === 'text' || props.variant === 'link') return null
  const real = nodes.filter((n) => n.type !== Comment && !(n.type === Text && !String(n.children).trim()))
  if (real.length !== 1 || real[0].type !== Text) return null
  const label = String(real[0].children).trim()
  return TWO_CJK.test(label) ? label : null
}

const sizeClass = computed(() => {
  if (props.variant === 'link') return ''
  return { sm: 'gx-btn-sm', md: 'gx-btn-md', lg: 'gx-btn-lg' }[props.size]
})

const variantClass = computed(
  () =>
    ({
      primary: 'gx-btn-primary',
      'primary-outline': 'gx-btn-primary-outline',
      default: 'gx-btn-default',
      danger: 'gx-btn-danger',
      text: 'gx-btn-text',
      link: 'gx-btn-link',
      filled: 'gx-btn-filled'
    })[props.variant]
)
</script>
