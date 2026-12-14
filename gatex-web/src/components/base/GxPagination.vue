<template>
  <!-- AIStack PaginationBar: 共 N 条 on the left, antd Pagination (pages, then the page size) on the right. -->
  <div class="flex flex-wrap items-center justify-between gap-3 border-t border-border bg-surface px-4 py-[9px] text-body text-ink-500">
    <div class="flex flex-1 items-center justify-between sm:hidden">
      <GxButton size="sm" :disabled="disabled || page === 1" @click="goToPage(page - 1)">{{ t('pagination.previous') }}</GxButton>
      <span class="text-body text-ink-500">{{ t('pagination.pageOf', { page, total: pageCount }) }}</span>
      <GxButton size="sm" :disabled="disabled || page >= reachable" @click="goToPage(page + 1)">{{ t('pagination.next') }}</GxButton>
    </div>

    <div class="hidden min-w-0 sm:block" data-test="pagination-total">{{ t('pagination.total', { total }) }}</div>

    <div class="hidden flex-wrap items-center gap-2 sm:flex">
      <nav class="flex items-center gap-2" :aria-label="t('pagination.label')">
        <button
          type="button"
          :disabled="disabled || page === 1"
          :aria-label="t('pagination.previous')"
          class="gx-page-item"
          @click="goToPage(page - 1)"
        >
          <GxIcon name="chevronLeft" size="12px" />
        </button>

        <button
          v-for="(pageNum, index) in visiblePages"
          :key="`${pageNum}-${index}`"
          type="button"
          :disabled="typeof pageNum !== 'number' || pageNum > reachable || (disabled && pageNum !== page)"
          :class="['gx-page-item', pageNum === page && 'is-active', typeof pageNum !== 'number' && 'is-ellipsis']"
          :aria-label="typeof pageNum === 'number' ? t('pagination.goToPage', { page: pageNum }) : undefined"
          :aria-current="pageNum === page ? 'page' : undefined"
          @click="typeof pageNum === 'number' && goToPage(pageNum)"
        >
          {{ typeof pageNum === 'number' ? pageNum : '•••' }}
        </button>

        <button
          type="button"
          :disabled="disabled || page >= reachable"
          :aria-label="t('pagination.next')"
          class="gx-page-item"
          @click="goToPage(page + 1)"
        >
          <GxIcon name="chevronRight" size="12px" />
        </button>
      </nav>

      <div v-if="showPageSizeSelector" class="w-[100px]">
        <GxSelect
          :model-value="pageSize"
          :options="pageSizeSelectOptions"
          :searchable="false"
          :aria-label="t('pagination.perPage')"
          @update:model-value="handlePageSizeChange"
        />
      </div>

      <div v-if="showJump" class="flex items-center gap-2 text-ink-700">
        <span>{{ t('pagination.jumpTo') }}</span>
        <input
          v-model="jumpPage"
          type="number"
          min="1"
          :max="totalPages"
          class="gx-input h-ctl w-[60px] px-[11px]"
          :placeholder="t('pagination.jumpPlaceholder')"
          @keyup.enter="submitJump"
        />
        <GxButton @click="submitJump">{{ t('pagination.jumpAction') }}</GxButton>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { GxIcon } from '@/components/icons'
import GxSelect from './GxSelect.vue'
import GxButton from './GxButton.vue'
import { getConfiguredTablePageSizeOptions, normalizeTablePageSize } from './internal/tablePreferences'
import { setPersistedPageSize } from './internal/usePersistedPageSize'

const { t } = useI18n()

interface Props {
  total: number
  page: number
  pageSize?: number
  pageSizeOptions?: number[]
  showPageSizeSelector?: boolean
  showJump?: boolean
  /**
   * The last page that can be reached from here (keyset paging: the pages already visited and the next one); the
   * pages after it are shown but disabled. It may lie past the counted total (rows arrived after the count): that
   * page is shown and reachable too. Unset = every page.
   */
  maxPage?: number
  /** Nothing can be picked (a keyset page is loading: its cursor is not known yet). */
  disabled?: boolean
}

interface Emits {
  (e: 'update:page', page: number): void
  (e: 'update:pageSize', pageSize: number): void
}

const props = withDefaults(defineProps<Props>(), {
  pageSize: 20,
  pageSizeOptions: () => getConfiguredTablePageSizeOptions(),
  showPageSizeSelector: true,
  showJump: false,
  disabled: false
})

const emit = defineEmits<Emits>()

const totalPages = computed(() => Math.max(1, Math.ceil(props.total / props.pageSize)))
/** The pages shown: the counted ones, and past them a keyset page the count did not see yet. */
const pageCount = computed(() => (props.maxPage === undefined ? totalPages.value : Math.max(totalPages.value, props.maxPage)))
const reachable = computed(() => (props.maxPage === undefined ? totalPages.value : Math.max(1, props.maxPage)))

const pageSizeSelectOptions = computed(() => {
  const options = Array.from(new Set([...props.pageSizeOptions, normalizeTablePageSize(props.pageSize, props.pageSizeOptions)])).sort(
    (a, b) => a - b
  )
  return options.map((size) => ({ value: size, label: t('pagination.sizeOption', { size }) }))
})

const jumpPage = ref('')

const visiblePages = computed(() => {
  const pages: (number | string)[] = []
  const maxVisible = 7
  const total = pageCount.value

  if (total <= maxVisible) {
    for (let i = 1; i <= total; i++) pages.push(i)
  } else {
    pages.push(1)
    const start = Math.max(2, props.page - 2)
    const end = Math.min(total - 1, props.page + 2)
    if (start > 2) pages.push('...')
    for (let i = start; i <= end; i++) pages.push(i)
    if (end < total - 1) pages.push('...')
    pages.push(total)
  }

  return pages
})

const goToPage = (newPage: number) => {
  if (!props.disabled && newPage >= 1 && newPage <= reachable.value && newPage !== props.page) {
    emit('update:page', newPage)
  }
}

const handlePageSizeChange = (value: string | number | boolean | null) => {
  if (value === null || typeof value === 'boolean') return
  const newPageSize = normalizeTablePageSize(typeof value === 'string' ? parseInt(value, 10) : value, props.pageSizeOptions)
  setPersistedPageSize(newPageSize)
  emit('update:pageSize', newPageSize)
}

const submitJump = () => {
  const value = String(jumpPage.value).trim()
  if (!value) return
  const pageNum = Number.parseInt(value, 10)
  if (Number.isNaN(pageNum)) return
  jumpPage.value = ''
  goToPage(Math.min(Math.max(pageNum, 1), reachable.value))
}
</script>
