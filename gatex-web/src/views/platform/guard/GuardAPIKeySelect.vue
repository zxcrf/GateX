<template>
  <GxSelect
    :id="id"
    :model-value="modelValue"
    :options="options"
    :search-placeholder="t('guard.events.filter.apiKeySearch')"
    :empty-text="failed ? t('guard.events.filter.apiKeySearchFailed') : t('guard.events.filter.apiKeyEmpty')"
    :loading="loading"
    :aria-label="t('guard.events.filter.apiKey')"
    remote
    clearable
    data-test="guard-events-filter-api-key"
    @search="search"
    @update:model-value="pick"
    @change="remember"
  />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { listGuardAPIKeys, type GuardAPIKeySummary } from '@/api/guard'
import { GxSelect, type SelectOption } from '@/components/base'

/**
 * 审计筛选的「API Key」选择器：远程搜索 Key 名称 / 前缀 / ID（GET /guard/api-keys，一次 20 条），值就是
 * api_key_id。只回前缀（sk-a****wxyz），完整 Key 不出服务端。
 *
 * `personId` 变化时按人收窄重查，并单独发一次精确查询确认已选 Key 是否真属于该人：查不到才清空——
 * 否则筛选条件会自相矛盾（用户 A 配着用户 B 的 Key，结果必然为空）。不能靠「在不在前 20 条」推断：
 * 该人名下 Key 超过 20 个时，排在后面的已选 Key 会被误清。手输 ID 选中的那条不参与自动清空：那是
 * 运维显式指定的。`personId` 变成空（切到裸 user ID 筛选）时无法判断归属，保留用户的选择。
 */
const props = defineProps<{ id?: string; modelValue: number | null; personId: number | '' }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: number | null): void }>()
const { t } = useI18n()

const rows = ref<SelectOption[]>([])
const loading = ref(false)
const failed = ref(false)
/** 最近一次搜索词：纯数字时据此给出「按 Key ID 精确筛选」选项。 */
const query = ref('')
/** 见过的选项文案，按值记住：已选值不在当前搜索结果里时仍显示名称与前缀。 */
const known = reactive<Record<number, string>>({})
/** 当前值是不是手输 ID 选中的（这类值不参与「不属于该用户就清空」的判断）。 */
const rawPicked = ref<number | null>(null)
let controller: AbortController | null = null

const labelOf = (k: GuardAPIKeySummary): string => {
  const name = k.name || `#${k.id}`
  const prefix = k.key_prefix ? ` · ${k.key_prefix}` : ''
  return `${name}${prefix}${k.deleted ? t('guard.events.filter.apiKeyDeleted') : ''}`
}

/**
 * 归属确认：已选 Key 是否真属于当前自然人。`api_key_id` 在服务端走 `AND k.id = $n` 精确匹配（且不过滤已软删），
 * `person_id` 又把范围收窄到该自然人名下的上游用户，所以「查不到」才等于「不属于他」；查到了就一定是这一条。
 * 查询失败时不动用户的选择。
 */
async function confirmOwnership(signal: AbortSignal): Promise<void> {
  const id = props.modelValue
  if (id === null || id === rawPicked.value || props.personId === '') return
  try {
    const res = await listGuardAPIKeys({ api_key_id: id, person_id: props.personId, limit: 1 }, signal)
    if (signal.aborted || props.modelValue !== id) return
    // 空结果才清空：非空的唯一一条就是它本身，用来刷新文案（含「已删除」标记）。
    if (res.items.length === 0) {
      rawPicked.value = null
      emit('update:modelValue', null)
      return
    }
    known[id] = labelOf(res.items[0])
  } catch {
    // 确认失败就保留选择：宁可多留一个筛选条件，也别悄悄清掉运维的选择。
  }
}

async function load(q: string, prune: boolean): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  query.value = q
  loading.value = true
  try {
    const res = await listGuardAPIKeys({ search: q || undefined, person_id: props.personId, limit: 20 }, mine.signal)
    if (mine.signal.aborted) return
    failed.value = false
    rows.value = res.items.map((k) => {
      known[k.id] = labelOf(k)
      return { value: k.id, label: known[k.id] }
    })
    // 换人之后确认一次归属：不属于新的人就清空，别让两个筛选条件互相打架。
    if (prune) await confirmOwnership(mine.signal)
  } catch {
    if (mine.signal.aborted) return
    failed.value = true
    rows.value = []
  } finally {
    if (!mine.signal.aborted) loading.value = false
  }
}

const search = (q: string): void => void load(q, false)

/** 纯数字且为正整数：可以按 Key ID 精确筛选（Key 已被删除、搜不到时也能筛）。 */
const rawId = computed<number | null>(() => {
  const q = query.value.trim()
  if (!/^\d{1,18}$/.test(q)) return null
  const n = Number(q)
  return n > 0 ? n : null
})

const options = computed<SelectOption[]>(() => {
  const out: SelectOption[] = []
  // 服务端已把纯数字当 ID 精确查；查到了就用带名称前缀的那条，别给两条同值的选项。
  const raw = rawId.value
  if (raw !== null && !rows.value.some((o) => o.value === raw)) {
    out.push({ value: raw, label: t('guard.events.filter.apiKeyByID', { id: raw }), raw: true })
  }
  out.push(...rows.value)
  const picked = props.modelValue
  if (picked !== null && !out.some((o) => o.value === picked)) {
    out.unshift({ value: picked, label: known[picked] ?? t('guard.events.filter.apiKeyFallback', { id: picked }) })
  }
  return out
})

function pick(value: unknown): void {
  const next = typeof value === 'number' ? value : null
  if (next !== null && !known[next]) {
    const hit = options.value.find((o) => o.value === next)
    if (hit) known[next] = hit.label
  }
  query.value = ''
  emit('update:modelValue', next)
}

/** 只有「按 Key ID 精确筛选」那条算手输值；从搜索结果里选的 Key 参与按人收窄时的自动清空。 */
function remember(value: unknown, option: SelectOption | null): void {
  rawPicked.value = option?.raw === true && typeof value === 'number' ? value : null
}

onMounted(() => void load('', false))
watch(
  () => props.personId,
  () => void load('', true)
)
// Reset (modelValue -> null) drops the hand-typed marker too, so the next pick
// starts from a clean state instead of inheriting the old exemption.
watch(
  () => props.modelValue,
  (v) => {
    if (v === null) rawPicked.value = null
  }
)
onBeforeUnmount(() => controller?.abort())
</script>
