<template>
  <GxDrawer :show="show" :width="920" :title="t('callTrace.drawer.title')" @close="emit('close')">
    <div class="ct-root space-y-3" data-test="call-trace-drawer-body">
      <!-- Loading -->
      <GxSkeleton v-if="loading" height="220px" data-test="call-trace-loading" />

      <!-- 403 Forbidden -->
      <div v-else-if="forbidden" class="ct-empty-card" data-test="call-trace-forbidden">
        <div class="ct-empty-icon is-err">
          <GxIcon name="error" size="20px" />
        </div>
        <h3 class="ct-empty-title">{{ t('callTrace.drawer.forbiddenTitle') }}</h3>
        <p class="ct-empty-desc">{{ t('callTrace.drawer.forbiddenDesc') }}</p>
      </div>

      <!-- Load failure -->
      <GxAlert v-else-if="loadError" type="warning" data-test="call-trace-error">
        <span>{{ t('callTrace.drawer.loadFailed', { message: loadError }) }}</span>
        <template #action>
          <GxButton size="sm" @click="load">{{ t('house.list.retry') }}</GxButton>
        </template>
      </GxAlert>

      <!-- Expired / Not Sampled -->
      <template v-else-if="view && (!view.found || view.expired || !trace || !model)">
        <section v-if="displayRequestId" class="ct-overview-card">
          <div class="ct-ov-top-row">
            <div class="ct-ov-top-left">
              <span v-if="emptyStatusPill" class="ct-tag" :class="tagToneClass(emptyStatusPill.tone)">
                {{ emptyStatusPill.text }}
              </span>
              <span class="ct-req-id" data-test="call-trace-request-id">{{ displayRequestId }}</span>
              <button type="button" class="ct-btn-sm" data-test="call-trace-copy" @click="copyRequestId">
                {{ t('callTrace.drawer.copy') }}
              </button>
            </div>
          </div>

          <div class="ct-caller-strip">
            <div v-if="emptyMetaItems.length > 0" class="ct-caller-meta">
              <span v-for="item in emptyMetaItems" :key="item.label" class="ct-caller-meta-item" :class="item.isTotal && 'is-total'">
                {{ item.label }}：<strong :class="item.num && 'ct-num'">{{ item.value }}</strong>
              </span>
            </div>
            <div class="ct-path-line">
              <span class="ct-path-label">{{ t('callTrace.drawer.pathLabel') }}：</span>
              <span v-if="meta?.model" class="ct-path-chip">
                <span class="ct-path-role">模型</span>
                <span class="ct-path-val ct-mono">{{ meta.model }}</span>
              </span>
              <span class="ct-path-sub-note">· 仅包含列表请求摘要（未采集上游节点轨迹）</span>
            </div>
          </div>
        </section>

        <section class="ct-empty-card" data-test="call-trace-expired">
          <div class="ct-empty-icon">
            <GxIcon name="info" size="20px" />
          </div>
          <h3 class="ct-empty-title">{{ t('callTrace.drawer.expiredTitle') }}</h3>
          <p class="ct-empty-desc">
            <template v-if="emptyFastSummary">{{ emptyFastSummary }}</template>
            {{ expiredDescription }}
          </p>
          <p class="ct-empty-sub">{{ t('callTrace.drawer.expiredRetention', { days: view.retention_days || 7 }) }}</p>
          <GxButton
            v-if="scope === 'platform' && view.sampling_mode !== 'all'"
            variant="primary"
            size="sm"
            data-test="call-trace-goto-settings"
            @click="goToSettings"
          >
            <template #icon><GxIcon name="settings" /></template>
            {{ t('callTrace.drawer.gotoSettings') }}
          </GxButton>
        </section>
      </template>

      <!-- Active Trace Content -->
      <template v-else-if="trace && model">
        <section class="ct-overview-card" data-test="call-trace-timeline">
          <div class="ct-ov-top-row">
            <div class="ct-ov-top-left">
              <span class="ct-tag" :class="tagToneClass(model.statusTone)">{{ model.statusText }}</span>
              <span class="ct-req-id" data-test="call-trace-request-id">{{ model.requestId || '-' }}</span>
              <button
                v-if="model.requestId"
                type="button"
                class="ct-btn-sm"
                data-test="call-trace-copy"
                @click="copyRequestId"
              >
                {{ t('callTrace.drawer.copy') }}
              </button>
              <span
                v-for="(pill, idx) in model.extraPills"
                :key="idx"
                class="ct-tag"
                :class="tagToneClass(pill.tone)"
              >
                {{ pill.text }}
              </span>
              <span v-if="view?.redacted" class="ct-tag ct-tag-blue" data-test="call-trace-role-badge">
                {{ t('callTrace.drawer.roleTeam') }}
              </span>
            </div>

            <div v-if="visibleStageNums.length > 0" class="ct-ov-actions">
              <button
                type="button"
                class="ct-btn-sm"
                data-test="call-trace-toggle-expand"
                @click="toggleExpandAll"
              >
                {{ allStagesOpen ? t('callTrace.drawer.collapseAll') : t('callTrace.drawer.expandAll') }}
              </button>
            </div>
          </div>

          <!-- Caller & Path Strip -->
          <div class="ct-caller-strip">
            <div v-if="callerMetaItems.length > 0" class="ct-caller-meta">
              <span v-for="item in callerMetaItems" :key="item.label" class="ct-caller-meta-item" :class="item.isTotal && 'is-total'">
                {{ item.label }}：<strong :class="item.num && 'ct-num'">{{ item.value }}</strong>
              </span>
            </div>
            <div class="ct-path-line">
              <span class="ct-path-label">{{ t('callTrace.drawer.pathLabel') }}：</span>
              <template v-for="(chip, idx) in model.pathChips" :key="idx">
                <span v-if="idx > 0" class="ct-path-arrow" aria-hidden="true">→</span>
                <span class="ct-path-chip" :class="chip.tone">
                  <span v-if="chip.role" class="ct-path-role">{{ chip.role }}</span>
                  <span v-if="chip.name" class="ct-path-val"><span class="ct-mono">{{ chip.name }}</span><span v-if="chip.statusNote" class="ct-path-status ct-num">{{ chip.statusNote }}</span></span>
                  <span v-else class="ct-path-val" :class="chip.isPlainText ? 'is-sans' : 'ct-mono'">{{ chip.text }}</span>
                </span>
              </template>
              <span v-if="model.pathNote" class="ct-path-sub-note">· {{ model.pathNote }}</span>
            </div>
          </div>

          <!-- 5-Step Horizontal Path Stepper -->
          <div class="ct-stepper">
            <template v-for="(st, idx) in model.steps" :key="st.stage">
              <span v-if="idx > 0" class="ct-step-connector" aria-hidden="true">→</span>
              <button
                type="button"
                class="ct-step-node"
                :class="stepClass(st.tone)"
                :disabled="st.tone === 'unreached'"
                @click="jumpToStage(st.stage)"
              >
                <span class="ct-step-head">
                  <span class="ct-step-ico" :class="st.tone" aria-hidden="true">
                    <svg v-if="st.tone === 'ok'" width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>
                    <svg v-else-if="st.tone === 'warn'" width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3.5v5"/><circle cx="8" cy="11.8" r="0.8" fill="currentColor" stroke="none"/></svg>
                    <svg v-else-if="st.tone === 'err'" width="13" height="13" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>
                    <svg v-else width="12" height="12" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="8" cy="8" r="4.5"/></svg>
                  </span>
                  <span>{{ t(st.titleKey) }}</span>
                </span>
                <span class="ct-step-sub">{{ st.sub }}</span>
              </button>
            </template>
          </div>

          <!-- Short-circuit Banner -->
          <div v-if="model.abortBanner" class="ct-abort-banner" data-test="call-trace-short-circuit">
            <span class="ct-abort-ico" aria-hidden="true">✕</span>
            <span>{{ model.abortBanner }}</span>
          </div>

          <!-- Latency Breakdown Bar -->
          <div v-if="model.latencySegs.length > 0" class="ct-latency-wrap">
            <div class="ct-latency-head">
              <span>{{ t('callTrace.drawer.timelineTitle', { ms: model.totalMs }) }}</span>
              <span>{{ t('callTrace.drawer.timelineHint') }}</span>
            </div>
            <div v-if="nonZeroLatencySegs.length > 0" class="ct-latency-bar">
              <div
                v-for="(seg, idx) in nonZeroLatencySegs"
                :key="idx"
                class="ct-latency-seg"
                :style="{ width: `${segPercent(seg.ms)}%`, background: seg.color }"
                :title="`${seg.label}: ${seg.ms}ms`"
              />
            </div>
            <div class="ct-latency-legend">
              <span v-for="(seg, idx) in model.latencySegs" :key="idx" class="ct-legend-item">
                <span class="ct-dot" :style="{ background: seg.color }" />
                <span>{{ seg.label }}</span>
                <strong class="ct-num">{{ formatMs(seg.ms) }}</strong>
              </span>
            </div>
          </div>
        </section>

        <!-- Vertical Trace Timeline -->
        <section class="ct-timeline">
          <!-- Stage 1 -->
          <div
            v-if="model.stage1"
            :id="`ct-stage-1`"
            class="ct-tl-row"
            :class="lastVisibleStage === 1 && 'is-last'"
          >
            <div class="ct-tl-rail">
              <span class="ct-tl-marker" :class="model.stage1.tone" aria-hidden="true">
                <svg v-if="model.stage1.tone === 'err'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>
                <svg v-else width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>
              </span>
            </div>
            <article
              class="ct-stage-card"
              :class="[cardToneClass(model.stage1.tone), stageOpen(1) && 'expanded']"
              data-test="stage-card-1"
            >
              <button type="button" class="ct-stage-head" @click="toggleStage(1)">
                <span class="ct-stage-head-left">
                  <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s1Title') }}</span>
                  <span class="ct-stage-summary">{{ model.stage1.summary }}</span>
                </span>
                <span class="ct-stage-head-right">
                  <span class="ct-stage-ms">{{ formatMs(model.stage1.ms) }}</span>
                  <span class="ct-stage-chev" aria-hidden="true"><GxIcon name="chevronRight" size="14px" /></span>
                </span>
              </button>
              <div class="ct-stage-body">
                <div v-if="!model.stage1.isAdvanced" class="ct-kv-panel">
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">接入接口：</span>
                    <span class="ct-kv-v ct-mono">{{ model.stage1.endpoint }}</span>
                  </div>
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">请求模型：</span>
                    <span class="ct-kv-v">
                      <span class="ct-mono">{{ model.stage1.reqModel }}</span>
                      <span class="ct-kv-sub-muted">（{{ model.stage1.billingNote }}）</span>
                    </span>
                  </div>
                  <div class="ct-kv-row full">
                    <span class="ct-kv-k">入口校验：</span>
                    <span class="ct-kv-v">
                      <span class="ct-tag" :class="tagToneClass(model.stage1.allowlistTone)">{{ model.stage1.allowlistTag }}</span>
                      <span class="ct-kv-sub-muted">{{ model.stage1.allowlistDesc }}</span>
                    </span>
                  </div>
                </div>

                <div v-else class="ct-kv-panel">
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">接入接口：</span>
                    <span class="ct-kv-v ct-mono">{{ model.stage1.endpoint }}</span>
                  </div>
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">请求模型：</span>
                    <span class="ct-kv-v ct-mono">{{ model.stage1.reqModel }}</span>
                  </div>
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">渠道映射：</span>
                    <span class="ct-kv-v">{{ model.stage1.mappingText }}</span>
                  </div>
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">计费口径：</span>
                    <span class="ct-kv-v">{{ model.stage1.billingText }}</span>
                  </div>
                  <div v-if="model.stage1.compositeText" class="ct-kv-row">
                    <span class="ct-kv-k">复合分组：</span>
                    <span class="ct-kv-v">{{ model.stage1.compositeText }}</span>
                  </div>
                  <div class="ct-kv-row">
                    <span class="ct-kv-k">入口校验：</span>
                    <span class="ct-kv-v">
                      <span class="ct-tag" :class="tagToneClass(model.stage1.allowlistTone)">{{ model.stage1.allowlistTag }}</span>
                      <span class="ct-kv-sub-muted">{{ model.stage1.allowlistDesc }}</span>
                    </span>
                  </div>
                </div>
              </div>
            </article>
          </div>

          <!-- Stage 2 -->
          <div
            v-if="model.stage2"
            :id="`ct-stage-2`"
            class="ct-tl-row"
            :class="lastVisibleStage === 2 && 'is-last'"
          >
            <div class="ct-tl-rail">
              <span class="ct-tl-marker" :class="model.stage2.tone" aria-hidden="true">
                <svg v-if="model.stage2.tone === 'err'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>
                <svg v-else-if="model.stage2.tone === 'warn'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3.5v5"/><circle cx="8" cy="11.8" r="0.8" fill="currentColor" stroke="none"/></svg>
                <svg v-else-if="model.stage2.tone === 'off'" width="10" height="10" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="8" cy="8" r="4.5"/></svg>
                <svg v-else width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>
              </span>
            </div>
            <article
              class="ct-stage-card"
              :class="[cardToneClass(model.stage2.tone), stageOpen(2) && 'expanded']"
              data-test="stage-card-2"
            >
              <button type="button" class="ct-stage-head" @click="toggleStage(2)">
                <span class="ct-stage-head-left">
                  <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s2Title') }}</span>
                  <span class="ct-stage-summary">{{ model.stage2.summary }}</span>
                </span>
                <span class="ct-stage-head-right">
                  <span class="ct-stage-ms">{{ formatMs(model.stage2.ms) }}</span>
                  <span class="ct-stage-chev" aria-hidden="true"><GxIcon name="chevronRight" size="14px" /></span>
                </span>
              </button>
              <div class="ct-stage-body">
                <div v-if="!model.stage2.enabled" class="ct-strip-msg neutral">
                  <span>{{ model.stage2.disabledFullNote }}</span>
                  <span class="ct-tag ct-tag-neutral">未开启</span>
                </div>
                <template v-else>
                  <div class="ct-check-list">
                    <div v-for="ck in model.stage2.checks" :key="ck.name" class="ct-check-row">
                      <span class="ct-check-name">{{ ck.name }}</span>
                      <span class="ct-tag" :class="tagToneClass(ck.tone)">{{ ck.tag }}</span>
                      <span class="ct-check-desc">{{ ck.desc }}</span>
                    </div>
                  </div>
                  <div v-if="model.stage2.disabledNote" class="ct-panel-foot-note">
                    {{ model.stage2.disabledNote }}
                  </div>
                </template>
              </div>
            </article>
          </div>

          <!-- Stage 3 -->
          <div
            v-if="model.stage3"
            :id="`ct-stage-3`"
            class="ct-tl-row"
            :class="lastVisibleStage === 3 && 'is-last'"
          >
            <div class="ct-tl-rail">
              <span class="ct-tl-marker" :class="model.stage3.tone" aria-hidden="true">
                <svg v-if="model.stage3.tone === 'err'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>
                <svg v-else-if="model.stage3.tone === 'warn'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3.5v5"/><circle cx="8" cy="11.8" r="0.8" fill="currentColor" stroke="none"/></svg>
                <svg v-else-if="model.stage3.tone === 'off'" width="10" height="10" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6"><circle cx="8" cy="8" r="4.5"/></svg>
                <svg v-else width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>
              </span>
            </div>
            <article
              class="ct-stage-card"
              :class="[cardToneClass(model.stage3.tone), stageOpen(3) && 'expanded']"
              data-test="stage-card-3"
            >
              <button type="button" class="ct-stage-head" @click="toggleStage(3)">
                <span class="ct-stage-head-left">
                  <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s3Title') }}</span>
                  <span class="ct-stage-summary">{{ model.stage3.summary }}</span>
                </span>
                <span class="ct-stage-head-right">
                  <span class="ct-stage-ms">{{ formatMs(model.stage3.ms) }}</span>
                  <span class="ct-stage-chev" aria-hidden="true"><GxIcon name="chevronRight" size="14px" /></span>
                </span>
              </button>
              <div class="ct-stage-body">
                <template v-if="!model.stage3.qosEnabled">
                  <div class="ct-kv-panel">
                    <div class="ct-kv-row full">
                      <span class="ct-kv-k">并发排队：</span>
                      <span class="ct-kv-v">
                        <span class="ct-tag ct-tag-neutral">未开启</span>
                        <span class="ct-kv-sub-muted">{{ model.stage3.qosDesc }}</span>
                      </span>
                    </div>
                  </div>
                </template>

                <template v-else>
                  <div class="ct-kv-panel">
                    <div class="ct-kv-row">
                      <span class="ct-kv-k">归属队列：</span>
                      <span class="ct-kv-v">{{ model.stage3.queueName }}</span>
                    </div>
                    <div class="ct-kv-row">
                      <span class="ct-kv-k">准入结果：</span>
                      <span class="ct-kv-v">
                        <span class="ct-tag" :class="tagToneClass(model.stage3.pathTone)">{{ model.stage3.pathText }}</span>
                      </span>
                    </div>
                    <div class="ct-kv-row">
                      <span class="ct-kv-k">排队等待：</span>
                      <span class="ct-kv-v ct-num">{{ model.stage3.waitText }}</span>
                    </div>
                    <div class="ct-kv-row">
                      <span class="ct-kv-k">溢出策略：</span>
                      <span class="ct-kv-v">{{ model.stage3.overflowText }}</span>
                    </div>
                    <div v-if="model.stage3.billingMultiplierText" class="ct-kv-row" data-test="ct-stage3-billing-mult">
                      <span class="ct-kv-k">计费倍率：</span>
                      <span class="ct-kv-v ct-num">{{ model.stage3.billingMultiplierText }}</span>
                    </div>
                  </div>

                  <div v-if="model.stage3.meter" class="ct-meter-box">
                    <div class="ct-meter-head">
                      <span class="ct-num">
                        队列占用：<strong>{{ model.stage3.meter.used }}</strong> / 上限 {{ model.stage3.meter.max }}（保底 {{ model.stage3.meter.min }} · 借用 {{ Math.max(0, model.stage3.meter.used - model.stage3.meter.min) }}）
                      </span>
                      <span class="ct-num text-fg-muted">
                        模型总池：{{ model.stage3.meter.poolUsed }} / {{ model.stage3.meter.poolCap }}
                      </span>
                    </div>
                    <div class="ct-meter-track">
                      <div class="ct-meter-guar" :style="{ width: `${model.stage3.meter.guarPct}%` }" />
                      <div
                        class="ct-meter-borrow"
                        :style="{ left: `${model.stage3.meter.minPct}%`, width: `${model.stage3.meter.borrowPct}%` }"
                      />
                      <div class="ct-meter-marker" :style="{ left: `${model.stage3.meter.minPct}%` }" />
                    </div>
                    <div class="ct-meter-foot">
                      <span>{{ model.stage3.meter.note }}</span>
                      <span class="ct-meter-legends">
                        <span class="ct-legend-item"><span class="ct-dot is-guar" />保底额度</span>
                        <span class="ct-legend-item"><span class="ct-dot is-borrow" />借用空闲额度</span>
                      </span>
                    </div>
                  </div>
                </template>

                <div v-if="model.stage3.billingSkippedNote" class="ct-strip-msg err">
                  <span><strong>准入拦截：</strong>{{ model.stage3.billingSkippedNote }}</span>
                </div>
                <div v-else-if="model.stage3.billingChecked" class="ct-strip-msg" :class="model.stage3.billingOk ? 'ok' : 'err'">
                  <span><strong>额度与余额预检：</strong>{{ model.stage3.billingDetail }}</span>
                  <span class="ct-tag" :class="model.stage3.billingOk ? 'ct-tag-green' : 'ct-tag-red'">
                    {{ model.stage3.billingOk ? '通过' : '拦截' }}
                  </span>
                </div>
              </div>
            </article>
          </div>

          <!-- Stage 4 -->
          <div
            v-if="model.stage4 && activeRound"
            :id="`ct-stage-4`"
            class="ct-tl-row"
            :class="lastVisibleStage === 4 && 'is-last'"
          >
            <div class="ct-tl-rail">
              <span class="ct-tl-marker" :class="model.stage4.tone" aria-hidden="true">
                <svg v-if="model.stage4.tone === 'err'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>
                <svg v-else-if="model.stage4.tone === 'warn'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3.5v5"/><circle cx="8" cy="11.8" r="0.8" fill="currentColor" stroke="none"/></svg>
                <svg v-else width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>
              </span>
            </div>
            <article
              class="ct-stage-card"
              :class="[cardToneClass(model.stage4.tone), stageOpen(4) && 'expanded']"
              data-test="stage-card-4"
            >
              <button type="button" class="ct-stage-head" @click="toggleStage(4)">
                <span class="ct-stage-head-left">
                  <span class="ct-stage-title">{{ t('callTrace.drawer.stages.s4Title') }}</span>
                  <span class="ct-stage-summary">{{ model.stage4.summary }}</span>
                </span>
                <span class="ct-stage-head-right">
                  <span class="ct-stage-ms">{{ formatMs(model.stage4.ms) }}</span>
                  <span class="ct-stage-chev" aria-hidden="true"><GxIcon name="chevronRight" size="14px" /></span>
                </span>
              </button>
              <div class="ct-stage-body">
                <div v-if="model.stage4.rounds.length > 1" class="ct-round-tabs">
                  <button
                    v-for="(r, idx) in model.stage4.rounds"
                    :key="idx"
                    type="button"
                    class="ct-round-tab"
                    :class="idx === safeRoundIdx && 'active'"
                    :data-test="`round-tab-${idx}`"
                    @click="activeRoundIdx = idx"
                  >
                    <span>{{ r.label }}</span>
                    <span v-if="r.outcomeText" class="ct-round-outcome" :class="r.outcomeTone">
                      {{ r.outcomeText }}
                    </span>
                  </button>
                </div>

                <div class="ct-policy-bar">
                  <div class="ct-policy-left">
                    <span class="text-fg-muted">调度策略：</span>
                    <strong>{{ activeRound.strategyName }}</strong>
                    <GxTooltip :content="activeRound.strategyHelp" width-class="w-72">
                      <template #trigger>
                        <button type="button" class="ct-help-btn" aria-label="查看排序规则说明">
                          <GxIcon name="information" size="14px" />
                        </button>
                      </template>
                    </GxTooltip>
                  </div>
                  <div class="ct-policy-filters">
                    <span
                      v-for="(f, idx) in activeRound.activeFilters"
                      :key="idx"
                      class="ct-tag"
                      :class="tagToneClass(f.tone)"
                    >
                      {{ f.text }}
                    </span>
                    <span v-if="activeRound.mutedFilters">{{ activeRound.mutedFilters }}</span>
                  </div>
                </div>

                <div v-if="view?.redacted" class="ct-redacted-box" data-test="call-trace-team-redacted">
                  <GxIcon name="info" size="14px" class="shrink-0 text-brand-500 mt-0.5" />
                  <span>{{ activeRound.redactedText }}</span>
                </div>
                <div v-else-if="activeRound.candidates.length > 0" class="gx-table-frame overflow-x-auto">
                  <table class="gx-table gx-table-compact ct-cand-table">
                    <thead>
                      <tr>
                        <th class="ct-col-fit">状态</th>
                        <th class="ct-col-fit">上游供应商</th>
                        <th class="ct-col-fit">优先级 / 平台</th>
                        <th class="text-right ct-col-fit">{{ activeRound.col1 }}</th>
                        <th class="text-right ct-col-fit">{{ activeRound.col2 }}</th>
                        <th>选源 / 剔除说明</th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr v-for="(cand, idx) in activeRound.candidates" :key="idx" :class="cand.rowCls">
                        <td class="ct-cell-nowrap">
                          <span class="ct-tag" :class="tagToneClass(cand.statusTone)">{{ cand.status }}</span>
                        </td>
                        <td class="ct-mono ct-cell-nowrap font-semibold">{{ cand.name }}</td>
                        <td class="ct-cell-nowrap">{{ cand.prio }}</td>
                        <td class="ct-num ct-cell-nowrap text-right">{{ cand.m1 }}</td>
                        <td class="ct-num ct-cell-nowrap text-right">{{ cand.m2 }}</td>
                        <td>{{ cand.reason }}</td>
                      </tr>
                    </tbody>
                  </table>
                </div>
              </div>
            </article>
          </div>

          <!-- Stage 5 -->
          <div
            v-if="model.stage5"
            :id="`ct-stage-5`"
            class="ct-tl-row"
            :class="lastVisibleStage === 5 && 'is-last'"
          >
            <div class="ct-tl-rail">
              <span class="ct-tl-marker" :class="model.stage5.tone" aria-hidden="true">
                <svg v-if="model.stage5.tone === 'err'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/></svg>
                <svg v-else-if="model.stage5.tone === 'warn'" width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3.5v5"/><circle cx="8" cy="11.8" r="0.8" fill="currentColor" stroke="none"/></svg>
                <svg v-else width="11" height="11" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3.5 8.5l3 3 6-6.5"/></svg>
              </span>
            </div>
            <article
              class="ct-stage-card"
              :class="[cardToneClass(model.stage5.tone), stageOpen(5) && 'expanded']"
              data-test="stage-card-5"
            >
              <button type="button" class="ct-stage-head" @click="toggleStage(5)">
                <span class="ct-stage-head-left">
                  <span class="ct-stage-title">{{ t(model.stage5.titleKey) }}</span>
                  <span class="ct-stage-summary">{{ model.stage5.summary }}</span>
                </span>
                <span class="ct-stage-head-right">
                  <span class="ct-stage-ms">{{ formatMs(model.stage5.ms) }}</span>
                  <span class="ct-stage-chev" aria-hidden="true"><GxIcon name="chevronRight" size="14px" /></span>
                </span>
              </button>
              <div class="ct-stage-body">
                <div class="ct-attempt-list">
                  <template v-for="att in model.stage5.attempts" :key="att.index">
                    <div v-if="att.transferBanner" class="ct-attempt-transfer">
                      <span aria-hidden="true">↪</span>
                      <span>{{ att.transferBanner }}</span>
                    </div>
                    <div class="ct-attempt-card" :class="att.cardCls">
                      <div class="ct-attempt-head">
                        <div class="ct-attempt-head-left">
                          <strong v-if="att.title">{{ att.title }}</strong>
                          <span class="ct-tag" :class="tagToneClass(att.poolTone)">{{ att.pool }}</span>
                          <span class="ct-mono font-semibold">{{ att.accountName }}</span>
                        </div>
                        <div class="ct-attempt-head-right">
                          <span v-if="att.durationText" class="ct-num text-caption text-fg-muted">{{ att.durationText }}</span>
                          <span class="ct-tag" :class="tagToneClass(att.statusTone)">{{ att.statusText }}</span>
                        </div>
                      </div>
                      <div class="ct-attempt-kv" :class="att.hideEndpoint && 'cols-2'">
                        <div class="ct-attempt-kv-item">
                          <div class="ct-attempt-k">实际请求模型</div>
                          <div class="ct-attempt-v">
                            <span class="ct-mono">{{ att.model }}</span>
                            <span v-if="att.modelDiffNote" class="ct-tag ct-tag-neutral ct-tag-xs">{{ att.modelDiffNote }}</span>
                          </div>
                        </div>
                        <div v-if="!att.hideEndpoint" class="ct-attempt-kv-item">
                          <div class="ct-attempt-k">上游接口</div>
                          <div class="ct-attempt-v ct-mono">{{ att.endpoint }}</div>
                        </div>
                        <div class="ct-attempt-kv-item">
                          <div class="ct-attempt-k">耗时明细</div>
                          <div class="ct-attempt-v ct-num">{{ att.latencyDetail }}</div>
                        </div>
                        <div v-if="att.cyberPolicy" class="ct-attempt-kv-item">
                          <div class="ct-attempt-k">策略标记</div>
                          <div class="ct-attempt-v">{{ att.cyberPolicy }}</div>
                        </div>
                      </div>
                      <div v-if="att.decisionText" class="ct-attempt-decision" :class="att.decisionTone">
                        <span aria-hidden="true">{{ att.decisionTone === 'dec-cancel' ? '⏹' : '⚠' }}</span>
                        <span>{{ att.decisionText }}</span>
                      </div>
                    </div>
                  </template>
                </div>
              </div>
            </article>
          </div>

          <div v-if="model.endNote" class="ct-timeline-end-note">
            {{ model.endNote }}
          </div>
        </section>
      </template>
    </div>
  </GxDrawer>
</template>

<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import axios from 'axios'
import { useI18n } from 'vue-i18n'
import { routerKey } from 'vue-router'
import {
  getCallTrace,
  normalizeTraceRequestId,
  type CallTraceRowMeta,
  type CallTraceView
} from '@/api/callTrace'
import { errorKey, errorMessage } from '@/api/errors'
import type { ApiError } from '@/api/types'
import { GxAlert, GxButton, GxDrawer, GxSkeleton, GxTooltip, useToast } from '@/components/base'
import { formatDateTime } from '@/components/house'
import { GxIcon } from '@/components/icons'
import {
  buildTraceViewModel,
  formatMs,
  type TraceStepTone,
  type TraceTagTone
} from './callTraceFormat'

const props = defineProps<{
  show: boolean
  requestId: string
  scope: 'platform' | 'team'
  meta?: CallTraceRowMeta | null
}>()

const emit = defineEmits<{ (e: 'close'): void }>()
const { t } = useI18n()
const toast = useToast()
const router = inject(routerKey, null)

const loading = ref(false)
const forbidden = ref(false)
const loadError = ref('')
const view = ref<CallTraceView | null>(null)
const activeRoundIdx = ref(0)
const stageOverrides = reactive<Record<number, boolean>>({})

let seq = 0
let controller: AbortController | null = null

const displayRequestId = computed(() => normalizeTraceRequestId(props.requestId))
const trace = computed(() => view.value?.trace ?? null)
const model = computed(() => (trace.value ? buildTraceViewModel(trace.value, props.meta, Boolean(view.value?.redacted)) : null))

watch(
  () => model.value?.stage4?.defaultRoundIdx,
  (idx) => {
    activeRoundIdx.value = idx ?? 0
  },
  { immediate: true }
)

const safeRoundIdx = computed(() => {
  const len = model.value?.stage4?.rounds.length ?? 0
  if (len === 0) return 0
  return Math.min(activeRoundIdx.value, len - 1)
})

const activeRound = computed(() => model.value?.stage4?.rounds[safeRoundIdx.value] ?? null)

const visibleStageNums = computed(() => {
  const m = model.value
  if (!m) return [] as number[]
  const nums: number[] = []
  if (m.stage1) nums.push(1)
  if (m.stage2) nums.push(2)
  if (m.stage3) nums.push(3)
  if (m.stage4) nums.push(4)
  if (m.stage5) nums.push(5)
  return nums
})

const lastVisibleStage = computed(() => visibleStageNums.value[visibleStageNums.value.length - 1] ?? 0)

function stageOpen(num: number): boolean {
  if (num in stageOverrides) return stageOverrides[num]
  return model.value?.defaultExpanded.includes(num) ?? false
}

const allStagesOpen = computed(
  () => visibleStageNums.value.length > 0 && visibleStageNums.value.every((n) => stageOpen(n))
)

function toggleStage(num: number): void {
  stageOverrides[num] = !stageOpen(num)
}

function toggleExpandAll(): void {
  const next = !allStagesOpen.value
  for (const num of visibleStageNums.value) {
    stageOverrides[num] = next
  }
}

async function jumpToStage(num: number): Promise<void> {
  if (!visibleStageNums.value.includes(num)) return
  stageOverrides[num] = true
  await nextTick()
  document.getElementById(`ct-stage-${num}`)?.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' })
}

function resetOverrides(): void {
  for (const k of Object.keys(stageOverrides)) delete stageOverrides[Number(k)]
}

async function load(): Promise<void> {
  const rid = displayRequestId.value
  if (!props.show || !rid) return
  controller?.abort()
  const mine = (controller = new AbortController())
  const cur = ++seq
  loading.value = true
  forbidden.value = false
  loadError.value = ''
  view.value = null
  activeRoundIdx.value = 0
  resetOverrides()
  try {
    const res = await getCallTrace(rid, props.scope, mine.signal)
    if (mine.signal.aborted || cur !== seq) return
    view.value = res
  } catch (e) {
    if (mine.signal.aborted || axios.isCancel(e) || cur !== seq) return
    const status = (e as Partial<ApiError> | null)?.status
    const key = errorKey(e)
    if (status === 403 || key === 'GATEX_CALL_TRACE_FORBIDDEN' || key === 'GATEX_NOT_TEAM_ADMIN') {
      forbidden.value = true
    } else {
      loadError.value = errorMessage(e)
    }
  } finally {
    if (cur === seq) loading.value = false
    if (controller === mine) controller = null
  }
}

watch(
  () => [props.show, props.requestId, props.scope] as const,
  ([open]) => {
    if (open) {
      void load()
    } else {
      controller?.abort()
      controller = null
    }
  },
  { immediate: true }
)

onBeforeUnmount(() => {
  controller?.abort()
  controller = null
})

async function copyRequestId(): Promise<void> {
  const id = displayRequestId.value
  if (!id) return
  try {
    await navigator.clipboard?.writeText(id)
  } catch {
    /* ignore clipboard unavailability */
  }
  toast.success(t('callTrace.drawer.copied', { id }))
}

function goToSettings(): void {
  emit('close')
  void router?.push('/platform/settings')
}

interface MetaStripItem {
  label: string
  value: string
  num?: boolean
  isTotal?: boolean
}

function buildMetaItems(src: {
  createdAt?: string
  caller?: string
  apiKey?: string
  streamLabel?: string
  totalMs?: number | null
}): MetaStripItem[] {
  const items: MetaStripItem[] = []
  if (src.createdAt) {
    const dt = formatDateTime(src.createdAt)
    if (dt && dt !== '-') items.push({ label: t('callTrace.drawer.time'), value: dt, num: true })
  }
  if (src.caller) items.push({ label: t('callTrace.drawer.caller'), value: src.caller })
  if (src.apiKey) items.push({ label: t('callTrace.drawer.apiKey'), value: src.apiKey })
  if (src.streamLabel) items.push({ label: t('callTrace.drawer.streamLabel'), value: src.streamLabel })
  if (src.totalMs != null) items.push({ label: t('callTrace.drawer.totalMs'), value: `${src.totalMs}ms`, num: true, isTotal: true })
  return items
}

const callerMetaItems = computed(() => {
  const m = model.value
  if (!m) return []
  return buildMetaItems({
    createdAt: m.createdAt,
    caller: m.caller,
    apiKey: m.apiKey,
    streamLabel: m.streamLabel,
    totalMs: m.totalMs
  })
})

const emptyMetaItems = computed(() => {
  const m = props.meta
  if (!m) return []
  return buildMetaItems({
    createdAt: m.createdAt,
    caller: m.caller,
    apiKey: m.apiKey,
    streamLabel: m.stream === true ? t('callTrace.drawer.stream') : m.stream === false ? t('callTrace.drawer.sync') : '',
    totalMs: m.durationMs ?? null
  })
})

const emptyStatusPill = computed<{ text: string; tone: TraceTagTone } | null>(() => {
  const s = props.meta?.statusCode
  if (!s) return null
  if (s === 499) return { text: '客户端断开 499', tone: 'neutral' }
  if (s === 429) return { text: '拒载 429', tone: 'red' }
  if (s === 402) return { text: '余额不足 402', tone: 'amber' }
  if (s >= 400) return { text: `失败 ${s}`, tone: 'red' }
  return { text: `成功 ${s}`, tone: 'green' }
})

const emptyFastSummary = computed(() => {
  const s = props.meta?.statusCode
  const d = props.meta?.durationMs
  if (s && s >= 200 && s < 400 && d != null) {
    return `该请求为正常快速请求（HTTP ${s}，耗时 ${d}ms）。`
  }
  return ''
})

const expiredDescription = computed(() => {
  const mode = view.value?.sampling_mode
  if (mode === 'off') return t('callTrace.drawer.expiredDescOff')
  if (mode === 'all') return t('callTrace.drawer.expiredDescAll')
  return t('callTrace.drawer.expiredDescAbnormal', { slow: view.value?.slow_threshold_ms || 5000 })
})

const nonZeroLatencySegs = computed(() => (model.value?.latencySegs ?? []).filter((s) => s.ms > 0))
const totalBarMs = computed(() => Math.max(1, nonZeroLatencySegs.value.reduce((acc, s) => acc + s.ms, 0)))

function segPercent(ms: number): number {
  return Math.max(2, (Math.max(0, ms) / totalBarMs.value) * 100)
}

function tagToneClass(tone: TraceTagTone): string {
  switch (tone) {
    case 'green':
      return 'ct-tag-green'
    case 'amber':
      return 'ct-tag-amber'
    case 'red':
      return 'ct-tag-red'
    case 'blue':
      return 'ct-tag-blue'
    default:
      return 'ct-tag-neutral'
  }
}

function stepClass(tone: TraceStepTone): string {
  if (tone === 'warn') return 'is-warn'
  if (tone === 'err') return 'is-err'
  if (tone === 'off') return 'is-off'
  if (tone === 'unreached') return 'is-unreached'
  return ''
}

function cardToneClass(tone: TraceStepTone): string {
  if (tone === 'warn') return 'tone-warn'
  if (tone === 'err') return 'tone-err'
  if (tone === 'off') return 'tone-off'
  return 'tone-ok'
}
</script>

<style scoped>
.ct-root {
  font-size: 13px;
  line-height: 20px;
  color: var(--text);
}

.ct-mono {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
}

.ct-num {
  font-variant-numeric: tabular-nums;
}

.ct-btn-sm {
  height: 24px;
  padding: 0 8px;
  border-radius: 4px;
  border: 1px solid var(--border-primary);
  background: var(--surface);
  color: var(--text);
  font-family: inherit;
  font-size: 12px;
  font-weight: 500;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  cursor: pointer;
  box-shadow: var(--btn-default-shadow);
  white-space: nowrap;
}

.ct-btn-sm:hover {
  background: var(--bg-hover);
}

.ct-tag {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 8px;
  border-radius: 4px;
  font-size: 12px;
  font-weight: 500;
  border: 1px solid transparent;
  white-space: nowrap;
  line-height: 20px;
}

.ct-tag-xs {
  height: 20px;
  padding: 0 6px;
  font-size: 12px;
  line-height: 18px;
}

.ct-tag-green {
  background: var(--color-success-bg);
  border-color: var(--color-success-border);
  color: var(--color-success-text);
}

.ct-tag-amber {
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
  color: var(--color-warning-text);
}

.ct-tag-red {
  background: var(--color-error-bg);
  border-color: var(--color-error-border);
  color: var(--color-error-text);
}

.ct-tag-blue {
  background: var(--color-primary-bg);
  border-color: var(--color-primary-border);
  color: var(--color-primary);
}

.ct-tag-neutral {
  background: var(--surface-2);
  border-color: var(--border);
  color: var(--color-text-secondary);
}

/* Top Overview Card */
.ct-overview-card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 14px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.ct-ov-top-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.ct-ov-top-left {
  display: flex;
  align-items: center;
  gap: 6px 8px;
  flex-wrap: wrap;
  min-width: 0;
  flex: 1;
}

.ct-req-id {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}

.ct-ov-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.ct-caller-strip {
  background: var(--bg);
  border-radius: 6px;
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ct-caller-meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 16px;
  font-size: 12px;
  line-height: 18px;
  color: var(--text-muted);
}

.ct-caller-meta-item strong {
  color: var(--text);
  font-weight: 500;
}

.ct-caller-meta-item.is-total strong {
  font-weight: 600;
}

.ct-path-line {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--color-text-secondary);
}

.ct-caller-meta + .ct-path-line {
  padding-top: 6px;
  border-top: 1px solid var(--border);
}

.ct-path-label {
  color: var(--text-muted);
}

.ct-path-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
  font-weight: 600;
  color: var(--text);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 4px;
  padding: 1px 7px;
  line-height: 20px;
}

.ct-path-chip.fail {
  border-color: var(--color-error-border);
  background: var(--color-error-bg);
  color: var(--color-error-text);
}

.ct-path-role {
  font-size: 12px;
  font-weight: 400;
  color: var(--text-muted);
}

.ct-path-chip.ok .ct-path-status {
  color: var(--color-success-text);
}

.ct-path-chip.fail .ct-path-role,
.ct-path-chip.fail .ct-path-status {
  color: var(--color-error-text);
}

.ct-path-val {
  display: inline-flex;
  align-items: baseline;
  font-weight: 600;
}

.ct-path-val.is-sans {
  font-family: inherit;
  font-weight: 500;
}

.ct-path-status {
  font-family: inherit;
  font-weight: 500;
  color: var(--color-text-secondary);
}

.ct-path-sub-note {
  font-size: 12px;
  color: var(--text-muted);
  margin-left: 2px;
}

.ct-path-arrow {
  color: var(--color-text-placeholder);
  font-size: 12px;
}

/* 5-Step Horizontal Stepper */
.ct-stepper {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr) auto minmax(0, 1fr) auto minmax(0, 1fr) auto minmax(0, 1fr);
  align-items: center;
  gap: 6px;
}

.ct-step-node {
  border: 1px solid var(--border);
  background: var(--surface);
  border-radius: 6px;
  padding: 8px 10px;
  text-align: left;
  cursor: pointer;
  display: flex;
  flex-direction: column;
  gap: 2px;
  transition: border-color 0.12s, background 0.12s;
  font-family: inherit;
  min-width: 0;
}

.ct-step-node:hover:not(.is-unreached) {
  border-color: var(--color-primary-border);
  background: var(--color-primary-bg);
}

.ct-step-node.is-warn {
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
}

.ct-step-node.is-warn:hover {
  border-color: var(--color-warning);
  background: var(--color-warning-bg);
}

.ct-step-node.is-err {
  background: var(--color-error-bg);
  border-color: var(--color-error-border);
}

.ct-step-node.is-err:hover {
  border-color: var(--color-error);
  background: var(--color-error-bg);
}

.ct-step-node.is-off,
.ct-step-node.is-unreached {
  background: var(--bg);
  border-color: var(--border);
  color: var(--text-muted);
}

.ct-step-node.is-unreached {
  cursor: default;
  opacity: 0.72;
}

.ct-step-head {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 13px;
  line-height: 18px;
  font-weight: 600;
  color: var(--text);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.ct-step-node.is-off .ct-step-head,
.ct-step-node.is-unreached .ct-step-head {
  color: var(--text-muted);
  font-weight: 500;
}

.ct-step-node.is-warn .ct-step-head {
  color: var(--color-warning-text);
}

.ct-step-node.is-err .ct-step-head {
  color: var(--color-error-text);
}

.ct-step-sub {
  font-size: 12px;
  line-height: 16px;
  color: var(--text-muted);
  padding-left: 19px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  font-variant-numeric: tabular-nums;
}

.ct-step-node.is-warn .ct-step-sub {
  color: var(--color-warning-text);
}

.ct-step-node.is-err .ct-step-sub {
  color: var(--color-error-text);
}

.ct-step-connector {
  color: var(--color-text-placeholder);
  font-size: 12px;
}

.ct-step-ico {
  width: 14px;
  height: 14px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.ct-step-ico.ok { color: var(--color-success); }
.ct-step-ico.warn { color: var(--color-warning); }
.ct-step-ico.err { color: var(--color-error); }
.ct-step-ico.off,
.ct-step-ico.unreached { color: var(--color-text-placeholder); }

.ct-abort-banner {
  background: var(--color-error-bg);
  border: 1px solid var(--color-error-border);
  color: var(--color-error-text);
  border-radius: 4px;
  padding: 8px 12px;
  font-size: 13px;
  font-weight: 500;
  display: flex;
  align-items: center;
  gap: 8px;
}

.ct-abort-ico {
  font-weight: 700;
  flex-shrink: 0;
}

/* Latency Breakdown Bar */
.ct-latency-wrap {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 2px;
}

.ct-latency-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
  color: var(--text-muted);
}

.ct-latency-bar {
  height: 6px;
  width: 100%;
  border-radius: 3px;
  background: var(--surface-2);
  overflow: hidden;
  display: flex;
  gap: 1px;
}

.ct-latency-seg {
  height: 100%;
  min-width: 3px;
}

.ct-latency-legend {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px 16px;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.ct-legend-item {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-variant-numeric: tabular-nums;
}

.ct-legend-item strong {
  color: var(--text);
  font-weight: 600;
}

.ct-dot {
  width: 8px;
  height: 8px;
  border-radius: 2px;
  flex-shrink: 0;
  display: inline-block;
}

.ct-dot.is-guar { background: var(--color-success); }
.ct-dot.is-borrow { background: var(--color-warning); }

/* Vertical Timeline (NO left thick border!) */
.ct-timeline {
  display: flex;
  flex-direction: column;
}

.ct-tl-row {
  display: grid;
  grid-template-columns: 20px minmax(0, 1fr);
  gap: 10px;
  position: relative;
}

.ct-tl-row + .ct-tl-row {
  margin-top: 10px;
}

.ct-tl-rail {
  display: flex;
  flex-direction: column;
  align-items: center;
  position: relative;
}

.ct-tl-rail::after {
  content: '';
  position: absolute;
  top: 29px;
  bottom: -21px;
  left: 50%;
  width: 1px;
  transform: translateX(-50%);
  background: var(--border);
}

.ct-tl-row.is-last .ct-tl-rail::after {
  display: none;
}

.ct-tl-marker {
  width: 18px;
  height: 18px;
  margin-top: 11px;
  border-radius: 50%;
  background: var(--surface);
  border: 1px solid var(--border);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  z-index: 1;
  flex-shrink: 0;
}

.ct-tl-marker.ok {
  background: var(--surface);
  border-color: var(--border-primary);
  color: var(--color-success);
}

.ct-tl-marker.off {
  background: var(--surface);
  border-color: var(--border-primary);
  color: var(--color-text-placeholder);
}

.ct-tl-marker.warn {
  background: var(--color-warning-bg);
  border-color: var(--color-warning-border);
  color: var(--color-warning);
}

.ct-tl-marker.err {
  background: var(--color-error-bg);
  border-color: var(--color-error-border);
  color: var(--color-error);
}

/* Uniform 1px border stage cards */
.ct-stage-card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 6px;
  overflow: hidden;
}

.ct-stage-card.tone-warn {
  border-color: var(--color-warning-border);
}

.ct-stage-card.tone-err {
  border-color: var(--color-error-border);
}

.ct-stage-head {
  width: 100%;
  border: none;
  background: var(--surface);
  padding: 10px 14px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  cursor: pointer;
  text-align: left;
  font-family: inherit;
}

.ct-stage-head:hover {
  background: var(--bg);
}

.ct-stage-card.expanded > .ct-stage-head {
  background: var(--bg);
}

.ct-stage-card.expanded > .ct-stage-head:hover {
  background: var(--bg-hover);
}

.ct-stage-card.tone-warn .ct-stage-head {
  background: var(--color-warning-bg);
}

.ct-stage-card.tone-warn .ct-stage-head:hover {
  background: var(--color-bg-text-hover);
}

.ct-stage-card.tone-err .ct-stage-head {
  background: var(--color-error-bg);
}

.ct-stage-card.tone-err .ct-stage-head:hover {
  background: var(--color-bg-text-hover);
}

.ct-stage-head-left {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex: 1;
}

.ct-stage-title {
  font-size: 14px;
  line-height: 20px;
  font-weight: 600;
  color: var(--text);
  white-space: nowrap;
}

.ct-stage-card.tone-off .ct-stage-title {
  color: var(--color-text-secondary);
}

.ct-stage-summary {
  font-size: 12px;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ct-stage-card.tone-warn .ct-stage-summary {
  color: var(--color-warning-text);
}

.ct-stage-card.tone-err .ct-stage-summary {
  color: var(--color-error-text);
}

.ct-stage-head-right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.ct-stage-ms {
  font-size: 12px;
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.ct-stage-chev {
  color: var(--text-muted);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: transform 0.14s ease;
}

.ct-stage-card.expanded .ct-stage-chev {
  transform: rotate(90deg);
}

.ct-stage-body {
  display: none;
  padding: 12px 14px 14px;
  border-top: 1px solid var(--border);
  background: var(--surface);
}

.ct-stage-card.expanded .ct-stage-body {
  display: block;
}

.ct-kv-panel {
  background: var(--bg);
  border-radius: 6px;
  padding: 11px 14px;
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px 20px;
}

.ct-kv-row {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
  font-size: 13px;
}

.ct-kv-row.full {
  grid-column: 1 / -1;
}

.ct-kv-k {
  color: var(--text-muted);
  flex-shrink: 0;
}

.ct-kv-v {
  color: var(--text);
  font-weight: 500;
  word-break: break-word;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ct-kv-sub-muted {
  font-family: var(--font-family);
  font-weight: 400;
  color: var(--text-muted);
  font-size: 12px;
}

.ct-panel-foot-note {
  margin-top: 8px;
  font-size: 12px;
  color: var(--text-muted);
}

/* Stage 2 Checklist */
.ct-check-list {
  background: var(--bg);
  border-radius: 6px;
  padding: 4px 14px;
}

.ct-check-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 8px 0;
  font-size: 13px;
}

.ct-check-row + .ct-check-row {
  border-top: 1px solid var(--border);
}

.ct-check-name {
  font-weight: 500;
  color: var(--text);
  min-width: 110px;
}

.ct-check-desc {
  flex: 1;
  color: var(--color-text-secondary);
  font-size: 12px;
}

/* Stage 3 Meter + Billing Strip */
.ct-meter-box {
  margin-top: 10px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 10px 12px;
}

.ct-meter-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 13px;
  margin-bottom: 7px;
  color: var(--text);
}

.ct-meter-track {
  height: 8px;
  border-radius: 4px;
  background: var(--border);
  position: relative;
  overflow: hidden;
}

.ct-meter-guar {
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
  background: var(--color-success);
}

.ct-meter-borrow {
  position: absolute;
  top: 0;
  bottom: 0;
  background: var(--color-warning);
}

.ct-meter-marker {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 2px;
  background: var(--text);
}

.ct-meter-foot {
  margin-top: 7px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--text-muted);
}

.ct-meter-legends {
  display: inline-flex;
  align-items: center;
  gap: 12px;
}

.ct-strip-msg {
  border-radius: 4px;
  padding: 8px 12px;
  font-size: 13px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  border: 1px solid var(--border);
}

.ct-kv-panel + .ct-strip-msg,
.ct-meter-box + .ct-strip-msg {
  margin-top: 10px;
}

.ct-strip-msg.ok {
  background: var(--color-success-bg);
  border-color: var(--color-success-border);
  color: var(--color-success-text);
}

.ct-strip-msg.err {
  background: var(--color-error-bg);
  border-color: var(--color-error-border);
  color: var(--color-error-text);
}

.ct-strip-msg.neutral {
  background: var(--bg);
  border-color: var(--border);
  color: var(--color-text-secondary);
}

/* Stage 4 Routing */
.ct-round-tabs {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  background: var(--surface-2);
  padding: 3px;
  border-radius: 6px;
  margin-bottom: 10px;
  flex-wrap: wrap;
}

.ct-round-tab {
  border: none;
  background: transparent;
  color: var(--color-text-secondary);
  padding: 4px 10px;
  border-radius: 4px;
  font-family: inherit;
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.ct-round-tab.active {
  background: var(--surface);
  color: var(--color-primary-hover);
  font-weight: 600;
  box-shadow: var(--btn-default-shadow);
}

.ct-round-outcome {
  font-size: 12px;
  font-weight: 500;
  padding: 0 5px;
  border-radius: 3px;
  line-height: 18px;
}

.ct-round-outcome.ok {
  background: var(--color-success-bg);
  color: var(--color-success-text);
  border: 1px solid var(--color-success-border);
}

.ct-round-outcome.fail {
  background: var(--color-error-bg);
  color: var(--color-error-text);
  border: 1px solid var(--color-error-border);
}

.ct-policy-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  background: var(--bg);
  border-radius: 6px;
  padding: 8px 12px;
  margin-bottom: 10px;
  font-size: 13px;
}

.ct-policy-left {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.ct-help-btn {
  border: none;
  background: transparent;
  padding: 0;
  color: var(--color-text-tertiary);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: help;
  transition: color 0.12s;
}

.ct-help-btn:hover,
.ct-help-btn:focus-visible {
  color: var(--color-primary);
}

.ct-policy-filters {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--text-muted);
}

.ct-col-fit {
  width: 1%;
  white-space: nowrap;
}

.ct-cell-nowrap {
  white-space: nowrap;
}

.ct-cand-table > tbody > tr.row-selected > td:first-child {
  box-shadow: inset 2px 0 0 var(--color-success);
}

.ct-cand-table > tbody > tr.row-excluded > td {
  background: var(--bg);
  color: var(--text-muted);
}

.ct-redacted-box {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 11px 14px;
  color: var(--color-text-secondary);
  font-size: 13px;
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

/* Stage 5 Attempts */
.ct-attempt-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ct-attempt-transfer {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  font-size: 12px;
  color: var(--color-info-text);
  background: var(--color-primary-bg);
  border: 1px dashed var(--color-primary-border);
  border-radius: 4px;
}

.ct-attempt-card {
  border: 1px solid var(--border);
  border-radius: 6px;
  overflow: hidden;
  background: var(--surface);
}

.ct-attempt-card.att-fail {
  border-color: var(--color-error-border);
}

.ct-attempt-card.att-veto {
  border-color: var(--color-warning-border);
}

.ct-attempt-card.att-cancel {
  border-color: var(--border-primary);
}

.ct-attempt-head {
  padding: 8px 12px;
  background: var(--bg);
  border-bottom: 1px solid var(--border);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.ct-attempt-card.att-fail .ct-attempt-head {
  background: var(--color-error-bg);
  border-bottom-color: var(--color-error-border);
}

.ct-attempt-head-left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ct-attempt-head-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.ct-attempt-kv {
  padding: 12px;
  display: grid;
  grid-template-columns: minmax(140px, 0.95fr) minmax(160px, 1fr) minmax(240px, 1.4fr);
  gap: 10px 20px;
  font-size: 13px;
  line-height: 20px;
}

.ct-attempt-kv.cols-2 {
  grid-template-columns: minmax(160px, 1fr) minmax(260px, 1.4fr);
}

.ct-attempt-kv-item {
  min-width: 0;
}

.ct-attempt-k {
  font-size: 12px;
  line-height: 16px;
  color: var(--text-muted);
  margin-bottom: 4px;
}

.ct-attempt-v {
  color: var(--text);
  font-weight: 500;
  word-break: break-word;
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ct-attempt-decision {
  padding: 7px 12px;
  border-top: 1px solid var(--border);
  font-size: 13px;
  display: flex;
  align-items: center;
  gap: 6px;
}

.ct-attempt-decision.dec-retry {
  background: var(--color-warning-bg);
  color: var(--color-warning-text);
  border-top-color: var(--color-warning-border);
}

.ct-attempt-decision.dec-stop {
  background: var(--color-error-bg);
  color: var(--color-error-text);
  border-top-color: var(--color-error-border);
}

.ct-attempt-decision.dec-cancel {
  background: var(--color-fill-tertiary);
  color: var(--color-text-secondary);
}

.ct-timeline-end-note {
  margin-left: 30px;
  margin-top: 8px;
  padding: 8px 12px;
  border-radius: 6px;
  border: 1px dashed var(--border);
  background: var(--surface);
  color: var(--text-muted);
  font-size: 12px;
}

/* Empty & Forbidden State Card */
.ct-empty-card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 36px 28px;
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  gap: 10px;
}

.ct-empty-icon {
  width: 40px;
  height: 40px;
  border-radius: 50%;
  background: var(--color-primary-bg);
  border: 1px solid var(--color-primary-border);
  color: var(--color-primary);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.ct-empty-icon.is-err {
  background: var(--color-error-bg);
  border-color: var(--color-error-border);
  color: var(--color-error);
}

.ct-empty-title {
  font-size: 16px;
  font-weight: 600;
  color: var(--text);
}

.ct-empty-desc {
  max-width: 560px;
  font-size: 13px;
  line-height: 21px;
  color: var(--color-text-secondary);
}

.ct-empty-sub {
  font-size: 12px;
  color: var(--text-muted);
  margin-bottom: 4px;
}
</style>
