<template>
  <!--
    安全审计 (platform administrator): 旁路记录的每一次命中与处置，只读。
    时间窗口由前端先卡住（MAX_EVENT_RANGE_DAYS），超限时拦住查询并给出提示，避免把必然被拒的请求发出去。
    聚合视图（默认）另有 7 天硬限：切进去之前先拦，切进去之后再放宽同样拦住，交互与 93 天一致。
  -->
  <section class="gx-card space-y-3 p-4" data-test="guard-events">
    <CardHeader :title="t('guard.events.title')" :subtitle="t('guard.events.subtitle')" class="!mb-0" />

    <!--
      存储模式状态条：一行，不抢视觉重心。说的是这份审计数据的**能力边界**（能不能看完整报文与字段高亮），
      不是本次列表的来源——列表永远读 PG。
    -->
    <div
      v-if="storageMode"
      class="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-md border border-border bg-surface-2 px-3 py-1.5 text-caption"
      :data-mode="storageMode"
      data-test="guard-events-storage-mode"
    >
      <span class="inline-block h-1.5 w-1.5 shrink-0 rounded-full" :class="storageDotClass" aria-hidden="true" />
      <span class="font-medium text-fg" data-test="guard-events-storage-label">{{ storageLabel }}</span>
      <span class="text-fg-muted" data-test="guard-events-storage-hint">{{ storageHint }}</span>
    </div>

    <QueryFilter @search="search" @reset="reset">
      <QueryField :label="t('guard.events.filter.user')" :active="filters.personID !== null || filters.userID !== null">
        <template #default="{ id }">
          <GuardUserSelect :id="id" v-model="userFilterValue" />
        </template>
      </QueryField>
      <QueryField :label="t('guard.events.filter.apiKey')" :active="filters.apiKeyID !== null">
        <template #default="{ id }">
          <GuardAPIKeySelect :id="id" v-model="filters.apiKeyID" :person-id="filters.personID ?? ''" />
        </template>
      </QueryField>
      <QueryField :label="t('guard.events.filter.requestID')">
        <template #default="{ id }">
          <GxInput :id="id" v-model="filters.requestID" autocomplete="off" data-test="guard-events-filter-request-id" />
        </template>
      </QueryField>
      <QueryField :label="t('guard.events.filter.action')">
        <template #default="{ id }">
          <GxSelect :id="id" :model-value="filters.action" :options="actionOptions" :searchable="false" :aria-label="t('guard.events.filter.action')" data-test="guard-events-filter-action" @update:model-value="(value) => (filters.action = String(value ?? '') as Action | '')" />
        </template>
      </QueryField>
      <QueryField :label="t('guard.events.filter.dataLevel')" :active="filters.dataLevel !== ''">
        <template #default="{ id }">
          <GxSelect
            :id="id"
            :model-value="filters.dataLevel"
            :options="levelOptions"
            :searchable="false"
            :aria-label="t('guard.events.filter.dataLevel')"
            data-test="guard-events-filter-level"
            @update:model-value="(v) => (filters.dataLevel = String(v ?? ''))"
          />
        </template>
      </QueryField>
      <QueryField :label="t('guard.events.filter.range')" :active="rangeDeviates">
        <template #default="{ id }">
          <GxDateRangePicker :id="id" v-model:start-date="rangeStart" v-model:end-date="rangeEnd" data-test="guard-events-filter-range" />
        </template>
      </QueryField>
    </QueryFilter>

    <!-- 93 天优先：两个上限同时超限时，先说服务端那条，聚合视图的 7 天是它的子集。 -->
    <p v-if="rangeError" class="gx-form-error" data-test="guard-events-filter-range-error">
      {{ t('guard.events.rangeTooLong') }}
    </p>
    <p v-else-if="groupedRangeError" class="gx-form-error" data-test="guard-events-grouped-range-error">
      {{ t('guard.events.views.groupedRangeTooLong') }}
    </p>

    <!-- 视图切换：默认聚合视图（服务端默认是 detail，所以前端必须显式传 view=grouped）。 -->
    <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
      <Segmented
        :model-value="view"
        :options="viewOptions"
        :label="t('guard.events.views.label')"
        data-test="guard-events-view-switch"
        @update:model-value="switchView"
      />
      <p v-if="view === 'grouped'" class="text-caption text-fg-muted" data-test="guard-events-grouped-hint">
        {{ t('guard.events.views.groupedHint') }}
      </p>
    </div>

    <div class="overflow-hidden rounded-lg border border-border bg-surface">
      <GxDataTable :columns="columns" :data="rows" :loading="loading" row-key="id" data-test="guard-events-table">
        <template #cell-created_at="{ row }">
          <span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span>
        </template>
        <template #cell-owner="{ row }">
          <!-- 上行「谁」，下行「用哪把 Key」：两行都靠上对齐，行高只由这两行决定（不加额外间距）。 -->
          <div v-if="row.user_display_name || row.user_id !== null || row.api_key_name || row.api_key_id !== null" class="min-w-0 max-w-[240px]" data-test="guard-events-owner">
            <div v-if="row.user_display_name || row.user_id !== null" class="flex min-w-0 items-baseline gap-1">
              <span class="truncate font-medium text-fg">{{ row.user_display_name || `#${row.user_id}` }}</span>
              <span v-if="row.user_email" class="truncate text-caption text-fg-muted">{{ row.user_email }}</span>
            </div>
            <div v-if="row.api_key_name || row.api_key_id !== null" class="flex min-w-0 items-baseline gap-1">
              <span class="truncate text-fg">{{ row.api_key_name || `#${row.api_key_id}` }}</span>
              <span v-if="row.api_key_deleted" class="shrink-0 text-caption text-fg-muted">{{ t('guard.events.filter.apiKeyDeleted') }}</span>
              <code v-if="row.api_key_prefix" class="truncate font-mono text-caption text-fg-muted">{{ row.api_key_prefix }}</code>
            </div>
          </div>
          <span v-else class="text-fg-muted">{{ t('guard.common.none') }}</span>
        </template>
        <template #cell-source="{ row }">{{ t(`guard.events.sources.${row.source}`) }}</template>
        <template #cell-endpoint="{ row }">
          <div class="min-w-0 max-w-[280px]" data-test="guard-events-endpoint">
            <p class="text-caption text-fg-muted">{{ protocolLabel(row.protocol) }}</p>
            <p class="whitespace-normal break-all font-mono text-body text-fg">{{ row.endpoint }}</p>
          </div>
        </template>
        <template #cell-final_action="{ row }">
          <GxTag :tone="actionTone(row.final_action)">{{ t(`guard.enums.action.${row.final_action}`) }}</GxTag>
        </template>
        <template #cell-data_level="{ row }">
          <span :title="t(`guard.enums.dataLevelOptions.${row.data_level}`)">{{ t('guard.common.level', { level: row.data_level }) }}</span>
        </template>
        <template #cell-sensitive_content="{ row }">
          {{ row.sensitive_content ? t('guard.common.yes') : t('guard.common.no') }}
        </template>
        <!-- 命中数：单次命中数，不累加。聚合行的 ×N 次是「这一组触发了几次」，与命中数不是一回事，所以并排但分开。 -->
        <template #cell-hit_count="{ row }">
          <div class="flex min-w-0 flex-wrap items-center gap-1" data-test="guard-events-hit-count">
            <span class="tabular-nums">{{ row.hit_count }}</span>
            <button
              v-if="groupCountOf(row) > 1"
              type="button"
              class="gx-tag gx-tag-brand cursor-pointer hover:opacity-80"
              :title="t('guard.events.groupCountLabel', { n: groupCountOf(row) })"
              data-test="guard-events-group-count"
              @click.stop="openGroup(row as GuardEvent)"
            >
              {{ t('guard.events.groupCount', { n: groupCountOf(row) }) }}
            </button>
          </div>
        </template>
        <template #cell-actions="{ row }">
          <div class="flex flex-wrap items-center gap-2">
            <GxButton variant="link" size="sm" data-test="guard-events-detail" @click="openDetail(row as GuardEvent)">
              {{ t('guard.events.detail') }}
            </GxButton>
            <GxButton
              v-if="groupCountOf(row) > 1"
              variant="link"
              size="sm"
              data-test="guard-events-view-group"
              @click="openGroup(row as GuardEvent)"
            >
              {{ t('guard.events.viewGroup') }}
            </GxButton>
          </div>
        </template>
        <template #empty>
          <TableEmpty :error="error" :filtered="filtered" :title="t('guard.events.empty')" @retry="load" @reset="reset" />
        </template>
      </GxDataTable>
      <GxPagination
        v-if="total > 0"
        :total="total"
        :page="page"
        :page-size="pageSize"
        @update:page="onPage"
        @update:page-size="onPageSize"
      />
    </div>

    <!--
      详情抽屉：一个抽屉装两种内容（事件详情 / 同组记录），靠 pane 切换，不嵌套 GxDrawer。
      从聚合行进来时记住组上下文，面包屑的「返回聚合视图」把抽屉关掉、回到列表。
    -->
    <GxDrawer :show="detail.open" :title="drawerTitle" size="lg" @close="closeDrawer">
      <nav v-if="group.key" class="mb-3 flex flex-wrap items-center gap-1 text-caption text-fg-muted" data-test="guard-events-drawer-crumb">
        <GxButton variant="link" size="sm" data-test="guard-events-drawer-crumb-back" @click="backToAggregate">
          {{ t('guard.events.group.backToGrouped') }}
        </GxButton>
        <span aria-hidden="true">›</span>
        <GxButton
          v-if="detail.pane === 'event'"
          variant="link"
          size="sm"
          data-test="guard-events-drawer-crumb-group"
          @click="backToGroup"
        >
          {{ t('guard.events.group.crumbGroup') }}
        </GxButton>
        <span v-else class="text-fg">{{ t('guard.events.group.crumbGroup') }}</span>
      </nav>

      <!-- 同组记录：这一组的逐请求明细（view=detail&dedup_key=...） -->
      <div v-if="detail.pane === 'group'" class="space-y-3" data-test="guard-events-group">
        <p class="text-caption text-fg-muted" data-test="guard-events-group-summary">
          {{ t('guard.events.group.summary', { n: group.count, first: formatDateTime(group.firstSeenAt), last: formatDateTime(group.lastSeenAt) }) }}
        </p>
        <GxSkeleton v-if="group.loading" height="120px" />
        <p v-else-if="group.error" class="text-danger-600" data-test="guard-events-group-error">
          {{ t('guard.events.group.loadFailed', { message: group.error }) }}
        </p>
        <template v-else>
          <div class="overflow-hidden rounded-lg border border-border bg-surface">
            <GxDataTable :columns="groupColumns" :data="group.rows" row-key="id" data-test="guard-events-group-table">
              <template #cell-created_at="{ row }">
                <span class="tabular-nums">{{ formatDateTime(row.created_at) }}</span>
              </template>
              <template #cell-request_id="{ row }">
                <code class="font-mono text-caption text-fg">{{ displayRequestId(row.request_id) }}</code>
              </template>
              <template #cell-final_action="{ row }">
                <GxTag :tone="actionTone(row.final_action)">{{ t(`guard.enums.action.${row.final_action}`) }}</GxTag>
              </template>
              <template #cell-data_level="{ row }">
                <span :title="t(`guard.enums.dataLevelOptions.${row.data_level}`)">{{ t('guard.common.level', { level: row.data_level }) }}</span>
              </template>
              <template #cell-hit_count="{ row }">
                <span class="tabular-nums">{{ row.hit_count }}</span>
              </template>
              <template #cell-actions="{ row }">
                <GxButton variant="link" size="sm" data-test="guard-events-group-detail" @click="openDetail(row as GuardEvent)">
                  {{ t('guard.events.detail') }}
                </GxButton>
              </template>
              <template #empty>
                <GxEmptyState :title="t('guard.events.group.empty')" />
              </template>
            </GxDataTable>
            <GxPagination
              v-if="group.total > 0"
              :total="group.total"
              :page="group.page"
              :page-size="pageSize"
              @update:page="onGroupPage"
              @update:page-size="onGroupPageSize"
            />
          </div>
        </template>
      </div>

      <div v-else class="space-y-4" data-test="guard-events-drawer">
        <GxSkeleton v-if="detail.loading" height="160px" />
        <p v-else-if="detail.error" class="text-danger-600" data-test="guard-events-drawer-error">
          {{ t('guard.events.loadFailed', { message: detail.error }) }}
        </p>
        <template v-else-if="detail.event">
          <!-- 一、请求与身份 -->
          <section class="space-y-2">
            <p class="gx-form-label !mb-0">{{ t('guard.events.drawer.sections.request') }}</p>
            <dl class="grid grid-cols-1 gap-2 md:grid-cols-2">
              <div v-for="item in requestMeta" :key="item.label" class="min-w-0">
                <dt class="text-caption text-fg-muted">{{ item.label }}</dt>
                <dd class="break-all text-body text-fg">
                  <span v-if="item.requestId" class="flex min-w-0 items-center gap-1">
                    <RouterLink
                      :to="usageLinkOf(item.requestId, detail.event?.created_at)"
                      class="min-w-0 truncate text-link hover:text-link-hover"
                      :title="t('guard.events.drawer.toUsage')"
                      data-test="guard-events-drawer-request-link"
                    >
                      {{ item.value }}
                    </RouterLink>
                    <CopyButton :value="item.requestId" :label="t('guard.events.drawer.copyRequestID')" />
                  </span>
                  <span v-else>{{ item.value }}</span>
                  <span v-if="item.sub" class="block text-caption text-fg-muted">{{ item.sub }}</span>
                </dd>
              </div>
            </dl>
            <!-- 完整报文：pg_fallback 下按钮置灰，原因写在旁边而不是藏进 tooltip -->
            <div class="flex flex-wrap items-center gap-2 pt-1">
              <GxButton size="sm" :disabled="bodyDisabled" data-test="guard-events-body-open" @click="openBody">
                {{ t('guard.events.body.view') }}
              </GxButton>
              <GxButton
                size="sm"
                :disabled="bodyDisabled"
                :loading="bodyDownloading"
                data-test="guard-events-body-download"
                @click="downloadBody"
              >
                {{ t('guard.events.body.download') }}
              </GxButton>
              <span v-if="bodyDisabled" class="text-caption text-fg-muted" data-test="guard-events-body-disabled">
                {{ t('guard.events.body.disabled') }}
              </span>
            </div>
            <p v-if="bodyError" class="gx-form-error" data-test="guard-events-body-error">{{ bodyError }}</p>
          </section>

          <!-- 二、安全处置意见 -->
          <section class="space-y-2 border-t border-border pt-3">
            <p class="gx-form-label !mb-0">{{ t('guard.events.drawer.sections.verdict') }}</p>
            <dl class="grid grid-cols-1 gap-2 md:grid-cols-2">
              <div v-for="item in verdictMeta" :key="item.label" class="min-w-0">
                <dt class="text-caption text-fg-muted">{{ item.label }}</dt>
                <dd class="break-all text-body text-fg">{{ item.value }}</dd>
              </div>
            </dl>
          </section>

          <!-- 三、原文与命中高亮 -->
          <section class="space-y-2 border-t border-border pt-3">
            <div class="flex flex-wrap items-center gap-2">
              <p class="gx-form-label !mb-0">{{ sectionTitle }}</p>
              <GxTag :tone="excerptModeTone" data-test="guard-events-drawer-excerpt-mode">{{ excerptModeLabel }}</GxTag>
              <GxTag v-if="revealSource" :tone="revealSourceTone" data-test="guard-events-drawer-reveal-source">{{
                t(`guard.events.drawer.revealSources.${revealSource}`)
              }}</GxTag>
            </div>
            <p class="text-caption text-fg-muted" data-test="guard-events-drawer-excerpt-hint">{{ sectionHint }}</p>
            <!--
              PG 兜底模式没有字段级原文：reveal 的 fields 为空数组，这里只有摘录文本 + 命中明细里的脱敏预览。
              说一句，免得被当成「高亮坏了」。
            -->
            <p v-if="revealSource === 'pg_fallback'" class="text-caption text-fg-muted" data-test="guard-events-drawer-pg-fallback">
              {{ t('guard.events.drawer.revealPgFallbackHint') }}
            </p>
            <!--
              原始片段的原文不随列表/详情下发（服务端扣住），所以遮罩态里没有可模糊的真内容：
              放一段占位文案并同样模糊，保持「这里有内容但被遮住了」的观感，而不是一片空白。
              点「展开查看原文」才向服务端要原文，同时留一条 reveal 日志。
            -->
            <div
              v-if="excerptMasked"
              class="relative overflow-hidden rounded border border-border bg-surface-2"
              data-test="guard-events-drawer-excerpt-masked"
            >
              <pre
                class="max-h-64 min-h-[96px] select-none overflow-hidden whitespace-pre-wrap break-all p-2 font-mono text-caption text-fg blur-sm"
                aria-hidden="true"
                data-test="guard-events-drawer-excerpt"
                >{{ excerptText || t('guard.events.drawer.excerptPlaceholder') }}</pre
              >
              <div class="absolute inset-0 flex flex-col items-center justify-center gap-2 p-2 text-center">
                <p class="rounded bg-surface px-2 py-1 text-caption text-fg-muted">{{ t('guard.events.drawer.excerptMaskedHint') }}</p>
                <GxButton
                  size="sm"
                  variant="primary"
                  :loading="revealing"
                  data-test="guard-events-drawer-excerpt-reveal"
                  @click="revealExcerpt"
                >
                  {{ t('guard.events.drawer.excerptReveal') }}
                </GxButton>
              </div>
            </div>
            <!--
              卡片区与纯文本摘录不再互斥：
              - `fields` 为空（旧数据 / PG 兜底）→ 只渲染摘录；
              - `fields` 非空但全部 expired → 卡片空态 + 把 reveal 一起返回的摘要补在下面；
              - 有正常卡片 → 只渲染卡片，避免同一段原文展示两遍。
            -->
            <template v-else>
              <div v-if="revealFields.length" class="space-y-2" data-test="guard-events-drawer-fields">
                <article
                  v-for="(field, fi) in revealFields"
                  :key="`${fi}-${field.field_path}`"
                  class="overflow-hidden rounded border border-border bg-surface-2"
                  data-test="guard-events-drawer-field"
                  :data-field-path="field.field_path"
                  :data-expanded="isFieldExpanded(fi) ? 'true' : 'false'"
                >
                  <div class="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-border px-2 py-1.5">
                    <GxTag :tone="roleTone(field.role)">{{ roleLabel(field.role) }}</GxTag>
                    <code class="min-w-0 flex-1 break-all font-mono text-caption text-fg" data-test="guard-events-drawer-field-path">{{
                      field.field_path
                    }}</code>
                    <span class="shrink-0 tabular-nums text-caption text-fg-muted" data-test="guard-events-drawer-field-hits">{{
                      hitCountLabel(field)
                    }}</span>
                    <span class="shrink-0 tabular-nums text-caption text-fg-muted" data-test="guard-events-drawer-field-size">{{
                      sizeLabel(field)
                    }}</span>
                    <GxButton
                      v-if="!field.expired"
                      variant="link"
                      size="sm"
                      data-test="guard-events-drawer-field-toggle"
                      @click="toggleField(fi)"
                    >
                      {{ isFieldExpanded(fi) ? t('guard.events.drawer.fields.collapse') : t('guard.events.drawer.fields.expand') }}
                    </GxButton>
                  </div>

                  <!-- 保留期已过：窗口被清理，整卡换成空态，一个字的原文都不渲染 -->
                  <p v-if="field.expired" class="px-2 py-3 text-body text-fg-muted" data-test="guard-events-drawer-field-expired">
                    {{ t('guard.events.drawer.fields.expired') }}
                  </p>
                  <template v-else-if="isFieldExpanded(fi)">
                    <p
                      v-if="field.truncated"
                      class="px-2 pt-1.5 text-caption text-fg-muted"
                      data-test="guard-events-drawer-field-truncated"
                    >
                      {{ t('guard.events.drawer.fields.truncated') }}
                    </p>
                    <!-- 定位联动：上一处 / 下一处，配合下面的 mark 高亮（滚到视野中央 + 底色加深） -->
                    <div v-if="markCountOf(field) > 0" class="flex flex-wrap items-center gap-2 px-2 pt-1.5">
                      <GxButton variant="default" size="sm" data-test="guard-events-drawer-field-prev" @click="stepMark(fi, -1)">
                        {{ t('guard.events.drawer.fields.prev') }}
                      </GxButton>
                      <span class="tabular-nums text-caption text-fg-muted" data-test="guard-events-drawer-field-position">{{
                        t('guard.events.drawer.fields.position', { index: activeOrdinal(fi) + 1, total: markCountOf(field) })
                      }}</span>
                      <GxButton variant="default" size="sm" data-test="guard-events-drawer-field-next" @click="stepMark(fi, 1)">
                        {{ t('guard.events.drawer.fields.next') }}
                      </GxButton>
                    </div>
                    <!--
                      段由后端切好，这里只做拼接渲染：hit 有值的段包 <mark>，其余原样输出。
                      用 div + whitespace-pre-wrap 而不是 <pre>：<pre> 会关掉模板的空白压缩，
                      换行与缩进会混进文本节点，拼出来就和存储的窗口原文对不上了。
                    -->
                    <div
                      class="max-h-64 overflow-auto whitespace-pre-wrap break-all p-2 font-mono text-caption text-fg"
                      data-test="guard-events-drawer-field-body"
                      ><template v-for="(seg, si) in field.segments ?? []" :key="si"><mark
                          v-if="seg.hit"
                          :ref="(el) => setMarkRef(fi, si, el)"
                          :class="markClass(fi, si)"
                          :title="markTitle(seg.hit)"
                          :data-active="isActiveMark(fi, si) ? 'true' : 'false'"
                          data-test="guard-events-drawer-field-mark"
                        >{{ seg.text }}</mark><span v-else>{{ seg.text }}</span></template></div
                    >
                  </template>
                </article>
              </div>
              <!--
                全部字段都被保留期清理时的兜底：卡片只剩空态，这里把 reveal 同时返回的
                `input_excerpt` 补上，并说清它是什么、原文已经没了。
              -->
              <p
                v-if="allFieldsExpired"
                class="text-caption text-fg-muted"
                data-test="guard-events-drawer-excerpt-expired-hint"
              >
                {{ t('guard.events.drawer.fields.allExpired', { n: hitFieldCount }) }}
              </p>
              <pre
                v-if="showExcerpt"
                class="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded border border-border bg-surface-2 p-2 font-mono text-caption text-fg"
                data-test="guard-events-drawer-excerpt"
                >{{ excerptText || t('guard.common.none') }}</pre
              >
            </template>
            <!-- 拿不到原文就如实说，不能假装展开 -->
            <p v-if="revealError" class="gx-form-error" data-test="guard-events-drawer-excerpt-error">
              {{ t('guard.events.drawer.excerptRevealFailed', { message: revealError }) }}
            </p>
          </section>

          <!-- 四、命中规则明细 -->
          <section class="space-y-2 border-t border-border pt-3">
            <p class="gx-form-label !mb-0">{{ t('guard.events.drawer.sections.hits') }}</p>
            <p v-if="locatable" class="text-caption text-fg-muted" data-test="guard-events-drawer-hits-hint">
              {{ t('guard.events.drawer.hitsLocateHint') }}
            </p>
            <div class="overflow-hidden rounded-lg border border-border bg-surface">
              <!--
                只有原文已经展开（fields 非空）时行才可点：点一行就展开对应字段卡片并滚到那处命中。
                没展开时不给可点的观感，避免点了没反应。
              -->
              <GxDataTable
                :columns="hitColumns"
                :data="detail.event.hits"
                :column-settings="false"
                :clickable-rows="locatable"
                data-test="guard-events-drawer-hits-table"
                @row-click="locateHit"
              >
                <template #cell-rule_name="{ row }">
                  <span data-test="guard-events-drawer-hit-rule-name">{{ row.rule_name || t('guard.common.none') }}</span>
                </template>
                <template #cell-rule="{ row }"><span class="tabular-nums">{{ row.rule_id }}</span></template>
                <template #cell-type="{ row }">{{ t(`guard.enums.ruleType.${row.rule_type}`) }}</template>
                <template #cell-category="{ row }">{{ categoryLabel(row.category) }}</template>
                <template #cell-action="{ row }">
                  <GxTag :tone="actionTone(row.action)">{{ t(`guard.enums.action.${row.action}`) }}</GxTag>
                </template>
                <template #cell-level="{ row }">
                  <!-- 单条规则的密级：内容合规类不参与定密，显示 —；事件级密级（整条请求）照常显示 -->
                  <span
                    v-if="isContentModerationCategory(row.category)"
                    :title="t('guard.common.levelNotApplicable')"
                    data-test="guard-events-drawer-hit-level"
                  >{{ t('guard.common.none') }}</span>
                  <span v-else :title="t(`guard.enums.dataLevelOptions.${row.data_level}`)" data-test="guard-events-drawer-hit-level">{{ t('guard.common.level', { level: row.data_level }) }}</span>
                </template>
                <template #cell-location="{ row }">
                  <code class="font-mono text-caption text-fg" data-test="guard-events-drawer-hit-location">{{ locationLabel(row) }}</code>
                </template>
                <template #cell-range="{ row }">
                  <span class="tabular-nums">{{ row.offset }} + {{ row.length }}</span>
                </template>
                <template #cell-preview="{ row }">
                  <code class="font-mono text-caption text-fg-muted">{{ row.preview }}</code>
                </template>
                <template #empty>
                  <GxEmptyState :title="t('guard.events.drawer.noHits')" />
                </template>
              </GxDataTable>
            </div>
            <!-- 历史行的 hits_json 缺 rule_name / field_path / role，两列显示 — 是正确降级，说明一句 -->
            <p v-if="isLegacyExcerpt" class="text-caption text-fg-muted" data-test="guard-events-drawer-hits-legacy">
              {{ t('guard.events.drawer.hitsLegacyHint') }}
            </p>
          </section>
        </template>
      </div>
    </GxDrawer>

    <!-- 完整报文 JSON：格式化后滚动展示，复制与下载都拿同一份文本 -->
    <GxModal :show="bodyModal.open" :title="t('guard.events.body.title')" size="xl" @close="closeBody">
      <GxSkeleton v-if="bodyModal.loading" height="240px" />
      <p v-else-if="bodyModal.error" class="gx-form-error" data-test="guard-events-body-modal-error">{{ bodyModal.error }}</p>
      <pre
        v-else
        class="max-h-[60vh] overflow-auto whitespace-pre-wrap break-all rounded border border-border bg-surface-2 p-3 font-mono text-caption text-fg"
        data-test="guard-events-body-json"
        >{{ bodyModal.text || t('guard.events.body.empty') }}</pre
      >
      <template #footer>
        <span v-if="bodyModal.text" data-test="guard-events-body-copy"><CopyButton :value="bodyModal.text" :label="t('guard.events.body.copy')" /></span>
        <GxButton
          variant="primary"
          :disabled="!bodyModal.text"
          data-test="guard-events-body-modal-download"
          @click="downloadBodyText"
        >
          {{ t('guard.events.body.download') }}
        </GxButton>
      </template>
    </GxModal>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import {
  ACTIONS,
  DATA_LEVELS,
  EXCERPT_MODES,
  MAX_EVENT_RANGE_DAYS,
  MAX_GROUPED_RANGE_DAYS,
  getEvent,
  getGuardEventBody,
  isContentModerationCategory,
  listEvents,
  revealGuardEvent,
  type Action,
  type GuardAuditHit,
  type GuardEvent,
  type GuardEventView,
  type GuardExcerptMode,
  type GuardRevealField,
  type GuardRevealHit,
  type GuardStorageMode
} from '@/api/guard'
import { errorKey, errorMessage } from '@/api/errors'
import {
  DEFAULT_TABLE_PAGE_SIZE,
  GxButton,
  GxDataTable,
  GxDateRangePicker,
  GxDrawer,
  GxEmptyState,
  GxInput,
  GxModal,
  GxPagination,
  GxSelect,
  GxSkeleton,
  GxTag,
  type Column
} from '@/components/base'
import {
  CardHeader,
  CopyButton,
  QueryField,
  QueryFilter,
  Segmented,
  TableEmpty,
  formatDateTime,
  formatNumber
} from '@/components/house'
import { displayRequestId, usageLinkOf } from '../ops/usageLink'
import GuardAPIKeySelect from './GuardAPIKeySelect.vue'
import GuardUserSelect from './GuardUserSelect.vue'
import { downloadJson, formatJson } from './auditJson'

/**
 * 安全审计：GET /guard/events 与 GET /guard/events/:id。
 * 时间窗口默认最近 7 天，跨度（含首尾）不得超过 MAX_EVENT_RANGE_DAYS，超限时拦住查询并给出提示。
 * 聚合视图另有 MAX_GROUPED_RANGE_DAYS（7 天）硬限，超限同样拦住。
 */
const { t, te } = useI18n()

/** 动作的语义色：放行绿、影子灰、告警黄、遮挡品牌色、硬过滤与阻断红。 */
const ACTION_TONES: Record<Action, 'neutral' | 'brand' | 'success' | 'warning' | 'danger'> = {
  allow: 'success',
  shadow: 'neutral',
  warn: 'warning',
  mask: 'brand',
  hard_filter: 'danger',
  block: 'danger'
}
const actionTone = (action: Action) => ACTION_TONES[action] ?? 'neutral'

/** 协议显示友好名；未知协议回退原值，不隐藏信息。 */
function protocolLabel(protocol: string): string {
  const key = `guard.enums.protocol.${protocol}`
  return te(key) ? t(key) : protocol
}

/** 分类是自由文本（词表导入写 content_* 系列），未知分类回退显示原值。 */
function categoryLabel(category: string): string {
  const key = `guard.enums.category.${category}`
  return te(key) ? t(key) : category
}

const pad = (n: number): string => String(n).padStart(2, '0')
const formatDay = (date: Date): string => `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`

/**
 * 三个身份筛选互斥地落在两个服务端字段上：选中自然人写 person_id（服务端优先），手输 ID 写 user_id。
 * 空值一律用 null，`clean()` 会把它们剔出 query。
 */
const filters = reactive({
  requestID: '',
  action: '' as Action | '',
  dataLevel: '',
  personID: null as number | null,
  userID: null as number | null,
  apiKeyID: null as number | null
})

/** 用户选择器的值：`person:<id>` / `user:<id>`，拆回上面两个字段。 */
const userFilterValue = computed<string | null>({
  get: () => {
    if (filters.personID !== null) return `person:${filters.personID}`
    if (filters.userID !== null) return `user:${filters.userID}`
    return null
  },
  set: (value) => {
    filters.personID = null
    filters.userID = null
    if (!value) return
    const id = Number(value.slice(value.indexOf(':') + 1))
    if (!Number.isInteger(id) || id <= 0) return
    if (value.startsWith('person:')) filters.personID = id
    else if (value.startsWith('user:')) filters.userID = id
  }
})

/** 默认最近 7 天（含今天）。 */
const initialEnd = new Date()
const initialStart = new Date()
initialStart.setDate(initialStart.getDate() - 6)
const rangeStart = ref(formatDay(initialStart))
const rangeEnd = ref(formatDay(initialEnd))

/** 默认聚合视图：服务端默认 detail，所以必须显式传 view=grouped。 */
const view = ref<GuardEventView>('grouped')

/** 跨度按含首尾两天算：相差天数 + 1。日期非法时按 0 处理（不拦，交给服务端）。 */
const rangeDays = computed(() => {
  const start = Date.parse(`${rangeStart.value}T00:00:00`)
  const end = Date.parse(`${rangeEnd.value}T00:00:00`)
  if (Number.isNaN(start) || Number.isNaN(end)) return 0
  return Math.floor((end - start) / 86400000) + 1
})

/** 服务端硬限（93 天）：超了必然被拒，前端先拦住。 */
const rangeError = computed(() => rangeDays.value > MAX_EVENT_RANGE_DAYS)
/** 聚合视图硬限（7 天）：只在聚合视图下生效。 */
const groupedRangeBlocked = computed(() => rangeDays.value > MAX_GROUPED_RANGE_DAYS)
const groupedRangeError = computed(() => view.value === 'grouped' && groupedRangeBlocked.value)
/** 任一上限生效时不发请求。 */
const queryBlocked = computed(() => rangeError.value || groupedRangeError.value)

/** 当前区间是否偏离默认的「最近 7 天」。 */
const rangeDeviates = computed(
  () => rangeStart.value !== formatDay(initialStart) || rangeEnd.value !== formatDay(initialEnd)
)

/** 有任一筛选条件生效：空态据此区分「没有数据」与「没有匹配结果」。 */
const filtered = computed(
  () =>
    !!filters.requestID ||
    filters.action !== '' ||
    filters.dataLevel !== '' ||
    filters.apiKeyID !== null ||
    filters.personID !== null ||
    filters.userID !== null ||
    rangeDeviates.value
)

const actionOptions = computed(() => [
  { value: '', label: t('guard.events.filter.all') },
  ...ACTIONS.map((action) => ({ value: action, label: t(`guard.enums.action.${action}`) }))
])
/** 密级筛选：简短中文标签，避免把筛选栏撑宽。 */
const levelOptions = computed(() => [
  { value: '', label: t('guard.events.filter.all') },
  ...DATA_LEVELS.map((level) => ({ value: String(level), label: t(`guard.enums.dataLevelShort.${level}`) }))
])

/** 存储模式来自列表信封：它说明这份数据的能力边界，不是本次列表的来源。 */
const storageMode = ref<GuardStorageMode | null>(null)
const storageLabel = computed(() => (storageMode.value ? t(`guard.events.storage.${storageMode.value}`) : ''))
const storageHint = computed(() => (storageMode.value ? t(`guard.events.storage.${storageMode.value}Hint`) : ''))
/** 正向 / 警示两档语义色，只用现有 token 的色阶。 */
const storageDotClass = computed(() => (storageMode.value === 'es_full' ? 'bg-success-500' : 'bg-warning-500'))

/**
 * 聚合视图在时间范围超过 7 天时不可选：按钮置灰 + 旁边写明原因（Segmented 的 reason 就是为此准备的）。
 * 已经处在聚合视图时不置灰自己——那时由 groupedRangeError 拦住查询并给提示。
 */
const viewOptions = computed(() => [
  {
    value: 'grouped' as GuardEventView,
    label: t('guard.events.views.grouped'),
    disabled: view.value !== 'grouped' && groupedRangeBlocked.value,
    reason: t('guard.events.views.groupedBlocked')
  },
  { value: 'detail' as GuardEventView, label: t('guard.events.views.detail') }
])

const rows = ref<GuardEvent[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(DEFAULT_TABLE_PAGE_SIZE)
const loading = ref(false)
const error = ref('')
/** 只有最新一次请求可以写状态。 */
let seq = 0

/**
 * 9 列：协议与入口合成一列（省一列给「用户 / API Key」），耗时只在详情抽屉里看，
 * 避免 11 列在 1280px 下横向滚动。
 */
const columns = computed<Column[]>(() => [
  { key: 'created_at', label: t('guard.events.columns.createdAt') },
  { key: 'owner', label: t('guard.events.columns.owner') },
  { key: 'source', label: t('guard.events.columns.source') },
  { key: 'endpoint', label: t('guard.events.columns.protocolEndpoint') },
  { key: 'final_action', label: t('guard.events.columns.action') },
  { key: 'data_level', label: t('guard.events.columns.level') },
  { key: 'sensitive_content', label: t('guard.events.columns.sensitive') },
  { key: 'hit_count', label: t('guard.events.columns.hitCount') },
  { key: 'actions', label: t('guard.events.columns.actions') }
])

/** 同组记录的列：只留能区分「哪一次请求」的字段，其余去详情里看。 */
const groupColumns = computed<Column[]>(() => [
  { key: 'created_at', label: t('guard.events.group.columns.createdAt') },
  { key: 'request_id', label: t('guard.events.group.columns.requestID') },
  { key: 'final_action', label: t('guard.events.group.columns.action') },
  { key: 'data_level', label: t('guard.events.group.columns.level') },
  { key: 'hit_count', label: t('guard.events.group.columns.hitCount') },
  { key: 'actions', label: t('guard.events.group.columns.actions') }
])

const hitColumns = computed<Column[]>(() => [
  { key: 'rule_name', label: t('guard.events.drawer.columns.ruleName') },
  { key: 'rule', label: t('guard.events.drawer.columns.ruleID') },
  { key: 'type', label: t('guard.events.drawer.columns.type') },
  { key: 'category', label: t('guard.events.drawer.columns.category') },
  { key: 'action', label: t('guard.events.drawer.columns.action') },
  { key: 'level', label: t('guard.events.drawer.columns.level') },
  { key: 'location', label: t('guard.events.drawer.columns.location') },
  { key: 'range', label: t('guard.events.drawer.columns.range') },
  { key: 'preview', label: t('guard.events.drawer.columns.preview') }
])

/** 聚合行的触发次数；明细行恒为 0（服务端只在 grouped 行填它）。 */
const groupCountOf = (row: GuardEvent): number => row.group_count ?? 0

/** 列表查询的公共参数：两个视图只差 view / dedup_key。 */
function rangeParams(): { from: string; to: string } {
  return {
    from: new Date(`${rangeStart.value}T00:00:00`).toISOString(),
    to: new Date(`${rangeEnd.value}T23:59:59.999`).toISOString()
  }
}

async function load(): Promise<void> {
  if (queryBlocked.value) return
  const id = ++seq
  loading.value = true
  error.value = ''
  try {
    const res = await listEvents({
      view: view.value,
      page: page.value,
      page_size: pageSize.value,
      request_id: filters.requestID.trim(),
      final_action: filters.action,
      data_level: filters.dataLevel === '' ? '' : Number(filters.dataLevel),
      api_key_id: filters.apiKeyID ?? '',
      person_id: filters.personID ?? '',
      user_id: filters.userID ?? '',
      ...rangeParams()
    })
    if (id !== seq) return
    rows.value = res.items
    total.value = res.total
    storageMode.value = res.storage_mode
  } catch (e) {
    if (id !== seq) return
    error.value = errorMessage(e)
  } finally {
    if (id === seq) loading.value = false
  }
}

function search(): void {
  // QueryFilter 的搜索按钮是它内部的 submit，无法从外面 disable：超限时在这里拦住，绝不发请求。
  if (queryBlocked.value) return
  page.value = 1
  void load()
}

function reset(): void {
  filters.requestID = ''
  filters.action = ''
  filters.dataLevel = ''
  filters.apiKeyID = null
  filters.personID = null
  filters.userID = null
  rangeStart.value = formatDay(initialStart)
  rangeEnd.value = formatDay(initialEnd)
  search()
}

/** 切视图：聚合视图在范围超 7 天时不可进（按钮已置灰，这里再兜一道）。 */
function switchView(next: GuardEventView): void {
  if (next === view.value) return
  if (next === 'grouped' && groupedRangeBlocked.value) return
  view.value = next
  page.value = 1
  void load()
}

function onPage(next: number): void {
  page.value = next
  void load()
}
function onPageSize(size: number): void {
  pageSize.value = size
  page.value = 1
  void load()
}

/** 抽屉里的两副内容：事件详情 / 同组记录。 */
type DrawerPane = 'event' | 'group'

const detail = reactive({
  open: false,
  pane: 'event' as DrawerPane,
  loading: false,
  error: '',
  event: null as GuardEvent | null
})

/**
 * 组上下文：从聚合行进来时记住这一组的键、次数与时间窗。
 * 面包屑据此出现，并在同一个抽屉里换成「同组记录」——不嵌套 GxDrawer。
 */
const group = reactive({
  key: '',
  count: 0,
  firstSeenAt: '',
  lastSeenAt: '',
  loading: false,
  error: '',
  rows: [] as GuardEvent[],
  total: 0,
  page: 1
})

const drawerTitle = computed(() =>
  detail.pane === 'group' ? t('guard.events.group.title') : t('guard.events.drawer.title')
)

function resetGroup(): void {
  group.key = ''
  group.count = 0
  group.firstSeenAt = ''
  group.lastSeenAt = ''
  group.rows = []
  group.total = 0
  group.page = 1
  group.error = ''
}

/** 同组记录：这一组的逐请求明细（view=detail&dedup_key=...）。 */
async function loadGroup(): Promise<void> {
  if (!group.key) return
  group.loading = true
  group.error = ''
  try {
    const res = await listEvents({
      view: 'detail',
      dedup_key: group.key,
      page: group.page,
      page_size: pageSize.value,
      ...rangeParams()
    })
    group.rows = res.items
    group.total = res.total
  } catch (e) {
    group.error = errorMessage(e)
  } finally {
    group.loading = false
  }
}

function onGroupPage(next: number): void {
  group.page = next
  void loadGroup()
}
function onGroupPageSize(size: number): void {
  pageSize.value = size
  group.page = 1
  void loadGroup()
}

/** 打开某一组的逐请求记录。 */
function openGroup(row: GuardEvent): void {
  if (!row.dedup_key) return
  group.key = row.dedup_key
  group.count = groupCountOf(row)
  group.firstSeenAt = row.first_seen_at || row.created_at
  group.lastSeenAt = row.created_at
  group.page = 1
  group.rows = []
  group.total = 0
  detail.open = true
  detail.pane = 'group'
  void loadGroup()
}

/** 面包屑「返回聚合视图」：关掉抽屉，回到后面那张聚合列表。 */
function backToAggregate(): void {
  closeDrawer()
}

/** 面包屑「同组记录」：从事件详情回到组列表。 */
function backToGroup(): void {
  detail.pane = 'group'
  if (!group.rows.length) void loadGroup()
}

function closeDrawer(): void {
  detail.open = false
  detail.pane = 'event'
  resetGroup()
  bodyError.value = ''
  bodyModal.open = false
}

/**
 * 摘录区的留存模式。两种兜底都落到「脱敏上下文」：
 * 历史行（`excerpt_mode === ''`）本来就是脱敏存下来的；后端将来新增的模式前端还不认识，
 * 直接拿去拼 i18n key 会渲染出裸 key，所以不在已知列表里也按默认模式显示。
 */
const excerptMode = computed<GuardExcerptMode>(() => {
  const mode = detail.event?.excerpt_mode
  return mode && (EXCERPT_MODES as readonly string[]).includes(mode) ? (mode as GuardExcerptMode) : 'masked_context'
})
/**
 * 迁移前的行（`excerpt_mode === ''`）：写入时还没有留存模式，只落了 `[REDACTED]` / `[BLOCKED]` 标记，
 * 原文从来没进过库。`excerptMode` 的兜底只管遮罩判定与色调，展示上必须说实话——
 * 不能把「本该存前后各约 100 字」的 masked_context 文案安到一行没存过原文的数据上。
 */
const isLegacyExcerpt = computed(() => !!detail.event && !detail.event.excerpt_mode)
const excerptModeLabel = computed(() =>
  isLegacyExcerpt.value
    ? t('guard.events.drawer.excerptModes.legacy')
    : t(`guard.events.drawer.excerptModes.${excerptMode.value}`)
)
const excerptModeTone = computed<'neutral' | 'success' | 'warning'>(() => {
  if (excerptMode.value === 'raw_excerpt') return 'warning'
  if (excerptMode.value === 'strict_redacted') return 'success'
  return 'neutral'
})
/**
 * 摘录里到底存了什么，提示必须说实话：
 * - 历史行：只有标记，没有原文，也没有上下文；
 * - 原始片段：有命中才是明文命中内容，零命中存的是请求原文前 256 字；
 * - 严格脱敏：一个字都不存，只有 [BLOCKED] / [REDACTED] 标记；
 * - 零命中（纯净放行抽检）：存的是请求原文的前 256 字，不是「已脱敏」；
 * - 有命中的脱敏上下文：才是「已脱敏上下文」。
 */
const excerptHint = computed(() => {
  if (isLegacyExcerpt.value) return t('guard.events.drawer.excerptHintLegacy')
  const clean = detail.event?.hit_count === 0
  if (excerptMode.value === 'raw_excerpt') {
    return clean ? t('guard.events.drawer.excerptHintRawClean') : t('guard.events.drawer.excerptHintRaw')
  }
  if (excerptMode.value === 'strict_redacted') return t('guard.events.drawer.excerptHintStrict')
  if (clean) return t('guard.events.drawer.excerptHintClean')
  return t('guard.events.drawer.excerptHint')
})

/**
 * 服务端扣住原文（`excerpt_withheld`）时默认遮罩，展开成功后才显示。
 * 解除遮罩看布尔位而不是原文是否非空：服务端可能对 withheld 行返回空串，
 * 用字符串真值判断会让用户反复点一个永远解不开的按钮。
 */
const excerptRevealed = ref(false)
const revealedExcerpt = ref('')
const revealing = ref(false)
const revealError = ref('')
/** reveal 的响应说明原文来自哪一份存储：ES 才有字段级高亮，PG 兜底只有摘录。 */
const revealSource = ref<GuardStorageMode | ''>('')
const revealSourceTone = computed<'neutral' | 'success' | 'warning'>(() => {
  if (revealSource.value === 'es_full') return 'success'
  if (revealSource.value === 'pg_fallback') return 'warning'
  return 'neutral'
})
const excerptMasked = computed(() => detail.event?.excerpt_withheld === true && !excerptRevealed.value)
/** 展示用文本：展开拿到的原文优先，其余模式直接用详情里的摘录。 */
const excerptText = computed(() => revealedExcerpt.value || detail.event?.input_excerpt || '')

/**
 * 命中字段原文卡片区。`fields` 为空说明没有字段级原文（旧数据，或 PG 兜底——契约保证
 * `source === 'pg_fallback'` 时 `fields` 恒为空数组），此时整块不渲染，回退到摘录展示，
 * 不出现空白的「命中字段」标题。
 */
const revealFields = ref<GuardRevealField[]>([])
/** 所有字段的原文都被保留期清理了：卡片只剩空态，此时要把 reveal 一起返回的摘要补上。 */
const allFieldsExpired = computed(() => revealFields.value.length > 0 && revealFields.value.every((field) => field.expired))
/** 展开中的卡片序号。第 3 张起默认折叠：卡片区权重必须低于「判定结果」，不能一屏全是原文。 */
const expandedFields = ref(new Set<number>())
/** 每张卡片当前定位到第几处命中（按 segments 里 hit 非空的段序，从 0 开始）。 */
const activeMarks = ref<Record<number, number>>({})
/** <mark> 的 DOM 引用，键是「卡片序号:段序号」。 */
const markRefs = new Map<string, HTMLElement>()

/** 默认展开前两张，其余折叠；初始集合就是「前两张」，之后完全由用户点击决定。 */
function defaultExpanded(count: number): Set<number> {
  return new Set(Array.from({ length: Math.min(count, 2) }, (_, i) => i))
}

const isFieldExpanded = (fi: number): boolean => expandedFields.value.has(fi)

function toggleField(fi: number): void {
  const next = new Set(expandedFields.value)
  if (next.has(fi)) next.delete(fi)
  else next.add(fi)
  expandedFields.value = next
}

function expandField(fi: number): void {
  if (expandedFields.value.has(fi)) return
  expandedFields.value = new Set(expandedFields.value).add(fi)
}

/**
 * 有命中字段卡片时，这一块的标题与提示换成「按字段看原文」的说法：
 * 上面那句「默认隐藏」在展开之后就不成立了，继续显示会自相矛盾。
 */
const sectionTitle = computed(() =>
  revealFields.value.length ? t('guard.events.drawer.fields.sectionTitle') : t('guard.events.drawer.excerpt')
)
const sectionHint = computed(() =>
  revealFields.value.length
    ? t('guard.events.drawer.fields.hint', { n: revealFields.value.length })
    : excerptHint.value
)

/**
 * 窗口里能数到的命中段个数——只用于「上一处 / 下一处」的定位与计数。
 * 卡片头部的命中数不走这里：`expired` 的字段 `segments` 为空，数出来恒为 0，
 * 而它当初正是因为「有命中」才进了列表，所以头部一律用 `field.hit_count`。
 */
function markCountOf(field: GuardRevealField): number {
  // The API sends [] for a cleaned-up field, but a null must not throw here:
  // the drawer would go blank instead of showing the "cleaned up" card.
  return (field.segments ?? []).filter((seg) => !!seg.hit).length
}

/**
 * 卡片头部的命中数文案。
 * `hit_count`（写入时记录）与窗口里能定位的高亮段数各是真的，但两者不等时并排显示会被读成矛盾：
 * 同一段文本被两条规则命中会合并成一个 `<mark>`，所以「命中 3 处」旁边可能只有 2 处可定位。
 * 相等时不多此一举；`expired` 时没有可定位的段，也不加括号。
 */
function hitCountLabel(field: GuardRevealField): string {
  const marks = markCountOf(field)
  if (!field.expired && marks !== field.hit_count) {
    return t('guard.events.drawer.fields.hitCountLocatable', { hits: field.hit_count, marks })
  }
  return t('guard.events.drawer.fields.hitCount', { n: field.hit_count })
}

/** 命中段在 segments 里的下标，按出现顺序。定位联动靠它把「第 i 处命中」落到具体段上。 */
function hitSegmentIndexes(field: GuardRevealField): number[] {
  const indexes: number[] = []
  ;(field.segments ?? []).forEach((seg, si) => {
    if (seg.hit) indexes.push(si)
  })
  return indexes
}

/** 当前定位是这张卡片的第几处命中（0 基）；默认第一处，让计数与高亮一开始就有意义。 */
function activeOrdinal(fi: number): number {
  const field = revealFields.value[fi]
  const total = field ? markCountOf(field) : 0
  if (total === 0) return 0
  const current = activeMarks.value[fi] ?? 0
  return current < total ? current : 0
}

function isActiveMark(fi: number, si: number): boolean {
  const field = revealFields.value[fi]
  if (!field) return false
  const indexes = hitSegmentIndexes(field)
  if (!indexes.length) return false
  return indexes[activeOrdinal(fi)] === si
}

/**
 * <mark> 的配色全部复用现有语义色：warning 是项目里既有的「需要注意」语义（GxTag / GxAlert 同源），
 * 当前定位的那一处再加深一档并加一圈描边，不靠滚动位置单独提示。
 * 两档底色互斥地写，不叠加同名 bg-*：同名工具类谁生效取决于生成顺序，不能靠它表达状态。
 */
const MARK_BASE = 'rounded-sm text-fg underline decoration-warning-400 underline-offset-2'
function markClass(fi: number, si: number): string {
  return isActiveMark(fi, si)
    ? `${MARK_BASE} bg-warning-200 ring-1 ring-warning-500`
    : `${MARK_BASE} bg-warning-100`
}

/**
 * <mark> 的悬浮提示：规则名 · 密级 · 动作。动作未知时原样显示，不渲染裸 i18n key。
 *
 * 内容合规类规则没有企业密级，这里也不能拿 L1 冒充——那会让读者以为这条命中
 * 真的被评成了「公开」。
 */
function markTitle(hit: GuardRevealHit): string {
  const key = `guard.enums.action.${hit.action}`
  const action = te(key) ? t(key) : hit.action
  if (isContentModerationCategory(hit.category)) {
    return t('guard.events.drawer.fields.markTitleNoLevel', {
      rule: hit.rule_name || `#${hit.rule_id}`,
      action
    })
  }
  return t('guard.events.drawer.fields.markTitle', {
    rule: hit.rule_name || `#${hit.rule_id}`,
    level: hit.data_level,
    action
  })
}

/** 角色标签：未知角色原样显示，不隐藏信息。 */
function roleLabel(role: string): string {
  const key = `guard.events.drawer.fields.roles.${role}`
  return te(key) ? t(key) : role
}

/** 角色语义色：用户=品牌、助手=中性、工具=告警、系统=中性（系统消息最不可能是敏感外泄源头）。 */
function roleTone(role: string): 'neutral' | 'brand' | 'warning' {
  if (role === 'user') return 'brand'
  if (role === 'tool') return 'warning'
  return 'neutral'
}

/** 窗口大小统一按 KiB 显示，1 位小数。 */
function kiB(bytes: number): string {
  return (Math.max(bytes, 0) / 1024).toFixed(1)
}

/**
 * 卡片头部的大小。截断时 `byte_size` 只是保留下来的前缀，不是字段全文大小，
 * 所以补一句「已截断」，免得这个数字被读成「这个字段就这么大」。完整说明在下面的提示里。
 */
function sizeLabel(field: GuardRevealField): string {
  const size = kiB(field.byte_size)
  return field.truncated
    ? t('guard.events.drawer.fields.sizeTruncated', { size })
    : t('guard.events.drawer.fields.size', { size })
}

function setMarkRef(fi: number, si: number, el: unknown): void {
  const key = `${fi}:${si}`
  if (el instanceof HTMLElement) markRefs.set(key, el)
  else markRefs.delete(key)
}

/** 滚到某一处命中并把它设为当前定位。jsdom 没有 scrollIntoView，测试里安全跳过。 */
async function focusMark(fi: number, ordinal: number): Promise<void> {
  activeMarks.value[fi] = ordinal
  await nextTick()
  const field = revealFields.value[fi]
  if (!field) return
  const si = hitSegmentIndexes(field)[ordinal]
  const el = si === undefined ? undefined : markRefs.get(`${fi}:${si}`)
  el?.scrollIntoView?.({ block: 'center' })
}

/** 上一处 / 下一处：围绕命中段循环，不会走到空处。 */
function stepMark(fi: number, delta: number): void {
  const field = revealFields.value[fi]
  if (!field) return
  const total = markCountOf(field)
  if (total === 0) return
  void focusMark(fi, (activeOrdinal(fi) + delta + total) % total)
}

/** 命中明细表只有在真有可定位的命中时才可点：没有卡片、或卡片都已清理，点了也没反应。 */
const locatable = computed(() => revealFields.value.some((field) => !field.expired && markCountOf(field) > 0))
/**
 * 点命中明细的某一行：按 field_path 找到对应卡片，展开它，再滚到同规则的那处命中。
 * 同一规则在同一字段里命中多次时定位到第一处——命中明细行没带「第几次」，前端不猜。
 */
function locateHit(hit: GuardAuditHit): void {
  if (!hit.field_path) return
  const fi = revealFields.value.findIndex((field) => field.field_path === hit.field_path)
  if (fi < 0) return
  const field = revealFields.value[fi]
  const segments = field.segments ?? []
  const ordinal = hitSegmentIndexes(field).findIndex((si) => segments[si].hit?.rule_id === hit.rule_id)
  if (ordinal < 0) return
  expandField(fi)
  void focusMark(fi, ordinal)
}

/**
 * 何时渲染那段纯文本摘录（`input_excerpt`）：
 * - `fields` 为空（旧数据 / PG 兜底）：它是唯一能展示的东西；
 * - `fields` 非空但**全部** expired：卡片只剩空态，reveal 同时返回的摘要还能读，
 *   不补上就是「一个字都看不到」的死路。
 * 部分 expired 时不渲染：正常卡片已经在展示同一段原文，再来一份是重复。
 */
const showExcerpt = computed(() => !revealFields.value.length || allFieldsExpired.value)

/**
 * 事件级命中字段数：全部清理时用来说明「几个字段都没了」。
 * 后端没给（0）时退回实际渲染的卡片数，不显示「0 个字段」这种自相矛盾的话。
 */
const hitFieldCount = computed(() => detail.event?.hit_field_count || revealFields.value.length)

/**
 * 展开原文：向服务端要（同时留一条 reveal 日志）。失败就如实报错、保持遮罩——
 * 原文不在这次响应里，拿不到就不能假装展开。
 */
async function revealExcerpt(): Promise<void> {
  const event = detail.event
  if (!event || revealing.value) return
  revealing.value = true
  revealError.value = ''
  try {
    const res = await revealGuardEvent(event.id)
    revealedExcerpt.value = res.input_excerpt
    // 旧数据的响应里没有 fields，按空数组兜底，回退到 input_excerpt
    revealFields.value = res.fields ?? []
    revealSource.value = res.source
    expandedFields.value = defaultExpanded(revealFields.value.length)
    // 请求成功即视为已展开：返回空串也是服务端的答复，不该把用户卡在遮罩上
    excerptRevealed.value = true
  } catch (e) {
    console.warn('guard event reveal failed', e)
    revealError.value = errorMessage(e)
  } finally {
    revealing.value = false
  }
}

/** 触发位置：字段路径 + 角色，缺一个就只显示有的那个；都没有时给占位符。 */
function locationLabel(hit: GuardAuditHit): string {
  const parts = [hit.field_path, hit.role].filter((part): part is string => !!part)
  return parts.length ? parts.join(' · ') : t('guard.common.none')
}

/** 完整报文只在 es_full 下可取：pg_fallback 没有 ES，按钮直接置灰。 */
const bodyDisabled = computed(() => storageMode.value === 'pg_fallback')
const bodyDownloading = ref(false)
/** 抽屉里「下载」失败的错误；「查看」的错误显示在弹窗里。 */
const bodyError = ref('')
const bodyModal = reactive({ open: false, loading: false, error: '', text: '' })

/** 取回完整报文并格式化成可展示的文本。 */
async function fetchBodyText(): Promise<string> {
  const event = detail.event
  if (!event) return ''
  return formatJson(JSON.stringify(await getGuardEventBody(event.id)))
}

/**
 * 报文相关的错误文案：ES 未命中是「过期或未记录」这个确定结论，
 * 其余（网络、权限、审计日志写失败）带上服务端消息。
 */
function bodyErrorMessage(e: unknown): string {
  if (errorKey(e) === 'GATEX_GUARD_BODY_UNAVAILABLE') return t('apiError.GATEX_GUARD_BODY_UNAVAILABLE')
  return t('guard.events.body.loadFailed', { message: errorMessage(e) })
}

function bodyFileName(): string {
  return `guard-event-${detail.event?.id ?? 'unknown'}.json`
}

/** 查看：打开弹窗再取，加载与错误都落在弹窗里。 */
async function openBody(): Promise<void> {
  if (bodyDisabled.value || bodyModal.loading) return
  bodyModal.open = true
  bodyModal.loading = true
  bodyModal.error = ''
  bodyModal.text = ''
  try {
    bodyModal.text = await fetchBodyText()
  } catch (e) {
    bodyModal.error = bodyErrorMessage(e)
  } finally {
    bodyModal.loading = false
  }
}

/** 下载：已经取过就直接存，不重复打接口（每次取报文都会写一条审计日志）。 */
async function downloadBody(): Promise<void> {
  if (bodyDisabled.value || bodyDownloading.value) return
  bodyError.value = ''
  if (bodyModal.text) {
    downloadJson(bodyFileName(), bodyModal.text)
    return
  }
  bodyDownloading.value = true
  try {
    const text = await fetchBodyText()
    bodyModal.text = text
    downloadJson(bodyFileName(), text)
  } catch (e) {
    bodyError.value = bodyErrorMessage(e)
  } finally {
    bodyDownloading.value = false
  }
}

/** 弹窗里的下载：文本已经在手，直接存文件。 */
function downloadBodyText(): void {
  if (bodyModal.text) downloadJson(bodyFileName(), bodyModal.text)
}

function closeBody(): void {
  bodyModal.open = false
}

async function openDetail(row: GuardEvent): Promise<void> {
  // 从「同组记录」里点进来时保留组上下文：面包屑要能回到那一组，不能因为子行是明细行就把组丢了。
  const fromGroup = detail.open && detail.pane === 'group'
  detail.open = true
  detail.pane = 'event'
  detail.event = null
  detail.error = ''
  detail.loading = true
  // 从聚合行进来时记住组上下文，抽屉里可以直接切到「同组记录」；换到别的组就清掉上一组。
  if (fromGroup) {
    // 保留 group.*
  } else if (groupCountOf(row) > 1 && row.dedup_key) {
    group.key = row.dedup_key
    group.count = groupCountOf(row)
    group.firstSeenAt = row.first_seen_at || row.created_at
    group.lastSeenAt = row.created_at
  } else if (row.dedup_key !== group.key) {
    resetGroup()
  }
  // 换一条事件就回到遮罩态：上一次展开拿到的原文与展开状态都不能带到下一条上
  excerptRevealed.value = false
  revealedExcerpt.value = ''
  revealError.value = ''
  revealFields.value = []
  revealSource.value = ''
  expandedFields.value = new Set()
  markRefs.clear()
  activeMarks.value = {}
  bodyError.value = ''
  bodyModal.open = false
  bodyModal.text = ''
  try {
    detail.event = await getEvent(row.id)
  } catch (e) {
    detail.error = errorMessage(e)
  } finally {
    detail.loading = false
  }
}

/** 详情抽屉「请求与身份」的一项：`sub` 是第二行小字，`requestId` 有值时该行渲染成跳转 + 复制。 */
interface RequestMetaItem {
  label: string
  value: string
  sub?: string
  requestId?: string
}

/**
 * 「名称 + ID」双行：上行名称（查不到名称时回落 `#ID`），下行 `#ID · 附加信息`（邮箱 / Key 前缀）。
 * 名称与 ID 都没有时只显示占位符，不编造。
 */
function identityMeta(name: string, id: number | null, extra: string): { value: string; sub: string } {
  const tag = id === null ? '' : `#${id}`
  if (!name) return { value: tag || t('guard.common.none'), sub: extra }
  return { value: name, sub: [tag, extra].filter(Boolean).join(' · ') }
}

const requestMeta = computed<RequestMetaItem[]>(() => {
  const event = detail.event
  if (!event) return []
  const user = identityMeta(event.user_display_name, event.user_id, event.user_email)
  // A soft-deleted key keeps its name, so the deleted marker rides along in the sub line.
  const keyExtra = [event.api_key_prefix, event.api_key_deleted ? t('guard.events.filter.apiKeyDeleted') : '']
    .filter(Boolean)
    .join(' · ')
  const apiKey = identityMeta(event.api_key_name, event.api_key_id, keyExtra)
  return [
    {
      label: t('guard.events.drawer.requestID'),
      value: displayRequestId(event.request_id),
      requestId: event.request_id
    },
    { label: t('guard.events.drawer.source'), value: t(`guard.events.sources.${event.source}`) },
    { label: t('guard.events.drawer.protocol'), value: protocolLabel(event.protocol) },
    { label: t('guard.events.drawer.endpoint'), value: event.endpoint },
    { label: t('guard.events.drawer.model'), value: event.model || t('guard.common.none') },
    { label: t('guard.events.drawer.user'), value: user.value, sub: user.sub },
    { label: t('guard.events.drawer.team'), value: event.team_name || t('guard.common.none') },
    { label: t('guard.events.drawer.apiKey'), value: apiKey.value, sub: apiKey.sub },
    {
      label: t('guard.events.drawer.groupID'),
      value: event.group_id === null ? t('guard.common.none') : String(event.group_id)
    },
    { label: t('guard.events.drawer.createdAt'), value: formatDateTime(event.created_at) }
  ]
})

const verdictMeta = computed<Array<{ label: string; value: string }>>(() => {
  const event = detail.event
  if (!event) return []
  const items = [
    { label: t('guard.events.drawer.finalAction'), value: t(`guard.enums.action.${event.final_action}`) },
    { label: t('guard.events.drawer.dataLevel'), value: t('guard.common.level', { level: event.data_level }) },
    {
      label: t('guard.events.drawer.sensitive'),
      value: event.sensitive_content ? t('guard.common.yes') : t('guard.common.no')
    },
    { label: t('guard.events.drawer.attachment'), value: event.attachment_hit ? t('guard.common.yes') : t('guard.common.no') },
    { label: t('guard.events.drawer.hitCount'), value: formatNumber(event.hit_count) },
    { label: t('guard.events.drawer.latency'), value: `${formatNumber(event.latency_us)} µs` },
    { label: t('guard.events.drawer.snapshotVersion'), value: `v${event.snapshot_version}` },
    { label: t('guard.events.drawer.policyVersion'), value: `v${event.policy_version}` }
  ]
  // 豁免与请求头密级：取自该行的处置意见文档，有值才补一行，不拿「—」冒充「未豁免」。
  //
  // 没有「Key 默认密级」这一行：后端没有这个概念，凭空补一个字段只会让审计页
  // 显示一个从未参与裁决的数字。
  if (event.exempt_mode) {
    const key = `guard.enums.exemptMode.${event.exempt_mode}`
    items.push({ label: t('guard.events.drawer.exempt'), value: te(key) ? t(key) : event.exempt_mode })
  }
  if (typeof event.header_level === 'number') {
    items.push({ label: t('guard.events.drawer.headerLevel'), value: t('guard.common.level', { level: event.header_level }) })
  }
  return items
})

onMounted(() => {
  void load()
})
</script>
