<template>
  <GxSelect
    :id="id"
    :model-value="modelValue"
    :options="options"
    :search-placeholder="t('guard.events.filter.userSearch')"
    :empty-text="failed ? t('guard.events.filter.userSearchFailed') : t('guard.events.filter.userEmpty')"
    :loading="loading"
    :aria-label="t('guard.events.filter.user')"
    remote
    clearable
    data-test="guard-events-filter-user"
    @search="search"
    @update:model-value="pick"
  />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { listUsers } from '@/api/admin'
import { GxSelect, type SelectOption } from '@/components/base'

/**
 * 审计筛选的「用户」选择器：远程搜索自然人（GET /admin/users?search=），一次 20 条。
 *
 * 值带前缀区分两种语义：`person:<id>` 是自然人 id（服务端 person_id，优先），`user:<id>` 是审计行里的
 * 上游用户 id（服务端 user_id）。搜索框输入纯数字时额外给一条 `user:<id>` 选项，让运维能直接按 ID 精确
 * 筛选——不把「同一个输入框既当搜索又当 ID」的歧义交互塞进控件里。两个 ID 空间不是一回事，所以这条选项
 * 的文案写死「上游用户 ID」，与上面的「姓名（邮箱）」自然人选项区分开。
 */
const props = defineProps<{ id?: string; modelValue: string | null }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: string | null): void }>()
const { t } = useI18n()

const rows = ref<SelectOption[]>([])
const loading = ref(false)
const failed = ref(false)
/** 最近一次搜索词：纯数字时据此给出「按上游用户 ID 精确筛选」选项。 */
const query = ref('')
/** 见过的选项文案，按值记住：已选值不在当前搜索结果里时仍显示名字，而不是一串 ID。 */
const known = reactive<Record<string, string>>({})
let controller: AbortController | null = null

async function search(q: string): Promise<void> {
  controller?.abort()
  const mine = (controller = new AbortController())
  query.value = q
  loading.value = true
  try {
    const res = await listUsers({ search: q || undefined, page_size: 20 }, mine.signal)
    if (mine.signal.aborted) return
    failed.value = false
    rows.value = res.items.map((p) => {
      const value = `person:${p.id}`
      const label = p.display_name ? `${p.display_name}（${p.email}）` : p.email
      known[value] = label
      return { value, label }
    })
  } catch {
    if (mine.signal.aborted) return
    failed.value = true
    rows.value = []
  } finally {
    if (!mine.signal.aborted) loading.value = false
  }
}

/** 纯数字且为正整数：可以按上游用户 ID 精确筛选。 */
const rawId = computed<number | null>(() => {
  const q = query.value.trim()
  if (!/^\d{1,18}$/.test(q)) return null
  const n = Number(q)
  return n > 0 ? n : null
})

const fallbackLabel = (value: string): string => {
  const id = Number(value.slice(value.indexOf(':') + 1))
  if (!Number.isFinite(id)) return value
  // 两种 ID 空间分开说：`user:` 是上游 users.id，`person:` 是 gatex_users.id（自然人）。
  return t(value.startsWith('user:') ? 'guard.events.filter.userFallback' : 'guard.events.filter.personFallback', { id })
}

const options = computed<SelectOption[]>(() => {
  const out: SelectOption[] = []
  const raw = rawId.value
  if (raw !== null) out.push({ value: `user:${raw}`, label: t('guard.events.filter.userByID', { id: raw }) })
  out.push(...rows.value)
  // 已选值保活：当前搜索结果不含它时仍作为一条选项，否则控件会显示成占位符。
  const picked = props.modelValue
  if (picked && !out.some((o) => o.value === picked)) out.unshift({ value: picked, label: known[picked] ?? fallbackLabel(picked) })
  return out
})

function pick(value: unknown): void {
  const next = typeof value === 'string' ? value : null
  // 记住被选中项的文案（含「按 ID 精确筛选」这条临时选项），下次打开下拉时能原样显示。
  if (next && !known[next]) {
    const hit = options.value.find((o) => o.value === next)
    if (hit) known[next] = hit.label
  }
  query.value = ''
  emit('update:modelValue', next)
}

onMounted(() => void search(''))
onBeforeUnmount(() => controller?.abort())
</script>
