<template>
  <!--
    快照发布 (GET /gatex/admin/guard/snapshots)：规则库是草稿，只有发布快照才会让网关切换版本。
    列表只读元数据（服务端不下发 payload），「生效中」标签靠运行态的 snapshot_version 对齐。
  -->
  <div class="space-y-3" data-test="guard-snapshots-tab">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <p class="text-caption text-fg-muted">{{ t('guard.snapshots.subtitle') }}</p>
      <GxButton variant="primary" data-test="guard-snapshots-publish" @click="openPublish">{{ t('guard.snapshots.publish') }}</GxButton>
    </div>

    <GxAlert v-if="loadError" type="warning" data-test="guard-snapshots-load-error">
      <span>{{ t('guard.snapshots.loadFailed', { message: loadError }) }}</span>
      <template #action>
        <GxButton size="sm" :loading="loading" data-test="guard-snapshots-retry" @click="load">{{ t('guard.common.retry') }}</GxButton>
      </template>
    </GxAlert>

    <div class="overflow-hidden rounded-lg border border-border bg-surface" data-test="guard-snapshots-table">
      <GxDataTable :columns="columns" :data="snapshots" :loading="loading && snapshots.length === 0" row-key="version">
        <template #cell-version="{ row }">
          <span class="flex items-center gap-2">
            <span class="font-medium tabular-nums text-fg">v{{ row.version }}</span>
            <GxTag v-if="row.version === activeVersion" tone="success" data-test="guard-snapshots-active">
              {{ t('guard.snapshots.active') }}
            </GxTag>
          </span>
        </template>
        <template #cell-rule_count="{ row }">
          <span class="tabular-nums">{{ row.rule_count }}</span>
        </template>
        <template #cell-checksum="{ row }">
          <span class="flex items-center gap-2">
            <!-- 只显示前 12 位：完整校验和太长，会挤掉后面的列；复制按钮拿到的仍是完整值 -->
            <code class="font-mono text-caption text-fg-muted">{{ shortChecksum(row.checksum) }}</code>
            <GxButton
              variant="text"
              size="sm"
              :aria-label="t('guard.snapshots.copyChecksum')"
              :title="t('guard.snapshots.copyChecksum')"
              :data-test="`guard-snapshots-copy-${row.version}`"
              @click="copyChecksum(row.checksum)"
            >
              <template #icon><GxIcon name="copy" /></template>
            </GxButton>
          </span>
        </template>
        <template #cell-status="{ row }">
          <GxTag :tone="row.status === 'published' ? 'success' : 'warning'">
            {{ row.status === 'published' ? t('guard.snapshots.published') : t('guard.snapshots.rolledBack') }}
          </GxTag>
        </template>
        <template #cell-note="{ row }">
          <span class="text-fg-muted">{{ row.note || t('guard.common.none') }}</span>
        </template>
        <template #cell-published_at="{ row }">
          <span class="tabular-nums">{{ formatDateTime(row.published_at) || t('guard.common.none') }}</span>
        </template>
        <template #empty>
          <GxEmptyState :title="t('guard.snapshots.empty')" data-test="guard-snapshots-empty" />
        </template>
      </GxDataTable>
    </div>

    <GxModal
      :show="publishOpen"
      :title="t('guard.publish.title')"
      size="md"
      @close="closePublish"
    >
      <div class="space-y-3">
        <p class="text-body text-fg-muted">{{ t('guard.publish.hint') }}</p>
        <GxTextArea
          v-model="note"
          :label="t('guard.publish.note')"
          :placeholder="t('guard.publish.notePlaceholder')"
          :error="noteError"
          data-test="guard-snapshots-note"
        />
        <p v-if="publishError" class="text-danger-600" data-test="guard-snapshots-publish-error">{{ publishError }}</p>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <GxButton data-test="guard-snapshots-publish-cancel" @click="closePublish">{{ t('guard.common.cancel') }}</GxButton>
          <GxButton
            variant="primary"
            :loading="publishing"
            :disabled="!!noteError"
            data-test="guard-snapshots-publish-confirm"
            @click="publish"
          >
            {{ t('guard.publish.confirm') }}
          </GxButton>
        </div>
      </template>
    </GxModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { MAX_SNAPSHOT_NOTE, getRuntime, listSnapshots, publishSnapshot, type GuardSnapshot } from '@/api/guard'
import { errorMessage } from '@/api/errors'
import { GxAlert, GxButton, GxDataTable, GxEmptyState, GxModal, GxTag, GxTextArea, useToast, type Column } from '@/components/base'
import { formatDateTime } from '@/components/house'
import { GxIcon } from '@/components/icons'

/** 快照列表一页取 50 条：发布是低频操作，一屏足够覆盖近期的版本历史。 */
const SNAPSHOT_PAGE_SIZE = 50
/** 校验和只露前 12 位。 */
const CHECKSUM_PREVIEW = 12

const emit = defineEmits<{ (e: 'published'): void }>()

const { t } = useI18n()
const toast = useToast()

const snapshots = ref<GuardSnapshot[]>([])
const loading = ref(false)
const loadError = ref('')
/** 运行态里正在生效的版本；0 表示没读到，此时不打「生效中」标签。 */
const activeVersion = ref(0)

const columns = computed<Column[]>(() => [
  { key: 'version', label: t('guard.snapshots.columns.version') },
  { key: 'rule_count', label: t('guard.snapshots.columns.ruleCount') },
  { key: 'checksum', label: t('guard.snapshots.columns.checksum') },
  { key: 'status', label: t('guard.snapshots.columns.status') },
  { key: 'note', label: t('guard.snapshots.columns.note') },
  { key: 'published_at', label: t('guard.snapshots.columns.publishedAt') }
])

const shortChecksum = (checksum: string): string => (checksum ?? '').slice(0, CHECKSUM_PREVIEW)

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  try {
    const res = await listSnapshots(1, SNAPSHOT_PAGE_SIZE)
    snapshots.value = res.items
  } catch (e) {
    loadError.value = errorMessage(e)
  } finally {
    loading.value = false
  }
}

/**
 * 生效版本只读一次：它只用来给表格打标签，读失败就不打标签，不影响列表本身。
 * 发布成功后直接用 publishSnapshot 的返回值更新，不再多发一次请求。
 */
async function loadActiveVersion(): Promise<void> {
  try {
    const runtime = await getRuntime()
    activeVersion.value = runtime.snapshot_version
  } catch {
    activeVersion.value = 0
  }
}

/** 复制完整校验和。剪贴板在非安全上下文会被拒，此时静默——没有对应文案，也不该打断阅读。 */
async function copyChecksum(checksum: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(checksum)
    toast.success(t('guard.snapshots.copied'))
  } catch {
    // 剪贴板不可用：不弹错误
  }
}

const publishOpen = ref(false)
const note = ref('')
const publishing = ref(false)
const publishError = ref('')

const noteError = computed(() =>
  note.value.length > MAX_SNAPSHOT_NOTE ? t('guard.publish.noteTooLong', { max: MAX_SNAPSHOT_NOTE }) : ''
)

function openPublish(): void {
  note.value = ''
  publishError.value = ''
  publishOpen.value = true
}

function closePublish(): void {
  publishOpen.value = false
}

async function publish(): Promise<void> {
  if (noteError.value || publishing.value) return
  publishing.value = true
  publishError.value = ''
  try {
    const snapshot = await publishSnapshot(note.value)
    // 新快照就是新的生效版本：直接用它更新标签，省掉一次运行态请求
    activeVersion.value = snapshot.version
    toast.success(t('guard.publish.success', { version: snapshot.version }))
    publishOpen.value = false
    emit('published')
    await load()
  } catch (e) {
    publishError.value = t('guard.publish.failed', { message: errorMessage(e) })
  } finally {
    publishing.value = false
  }
}

onMounted(() => {
  void load()
  void loadActiveVersion()
})
</script>
