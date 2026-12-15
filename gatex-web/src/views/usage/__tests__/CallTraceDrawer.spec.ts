import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
import { setMockCallTraceSamplingMode } from '@/api/mock/callTraceData'
import CallTraceDrawer from '../CallTraceDrawer.vue'
import { $, $$, captureRequests, click, loginAs, spyConsole, waitFor } from '../../team/__tests__/helpers'
import { openUsage } from './usageHelpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

beforeEach(() => {
  con = spyConsole()
})

afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('CallTraceDrawer v2 & minimal-intrusion table entry', () => {
  it('renders direct trace with Scheme A defaults (4 & 5 open) and single toggle button', async () => {
    const { pinia } = await loginAs('admin@gatex.dev')
    cap = captureRequests()
    mountReal(CallTraceDrawer, {
      props: {
        show: true,
        requestId: 'client:req-direct',
        scope: 'platform',
        meta: { caller: '张三（研发部）', apiKey: 'prod-chat-key', stream: true, model: 'qwen-small', statusCode: 200, durationMs: 1506 }
      },
      global: { plugins: [pinia] }
    })
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    await flushPromises()

    expect($('[data-test=call-trace-request-id]')!.textContent).toBe('req-direct')
    expect($('[data-test=call-trace-role-badge]')).toBeNull()
    expect($('[data-test=call-trace-timeline]')!.textContent).toContain('张三（研发部）')
    expect($('[data-test=call-trace-timeline]')!.textContent).toContain('prod-chat-key')

    // Scheme A on normal direct request: only stages 4 & 5 expanded.
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-2]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-3]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-4]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-5]')!.classList.contains('expanded')).toBe(true)

    // Stage 4 formats platform name and Chinese strategy; Stage 5 marks model diff without redundant green footer.
    expect($('[data-test=stage-card-4]')!.textContent).toContain('默认亲和均衡')
    expect($('[data-test=stage-card-4]')!.textContent).toContain('P1 · OpenAI')
    expect($('[data-test=stage-card-5]')!.textContent).toContain('账号级映射')
    expect($('[data-test=stage-card-5]')!.textContent).not.toContain('转发成功 ·')

    // Unified GxIcon for Stage 4 help trigger & stage header chevrons; tabular sans (.ct-num without .ct-mono) for metrics and latency.
    const helpBtn = $('[data-test=stage-card-4] .ct-help-btn')!
    expect(helpBtn.textContent?.trim()).toBe('')
    expect(helpBtn.querySelector('svg.gx-icon')).not.toBeNull()

    const chevs = $$('[data-test^=stage-card-] .ct-stage-chev')
    expect(chevs.length).toBeGreaterThan(0)
    for (const chev of chevs) {
      expect(chev.textContent?.trim()).toBe('')
      expect(chev.querySelector('svg.gx-icon')).not.toBeNull()
    }

    const candMetrics = $$('[data-test=stage-card-4] .ct-cand-table tbody td.ct-num')
    expect(candMetrics.length).toBeGreaterThan(0)
    for (const td of candMetrics) {
      expect(td.classList.contains('ct-mono')).toBe(false)
    }

    const stage5Latency = $('[data-test=stage-card-5] .ct-attempt-kv .ct-attempt-v.ct-num')!
    expect(stage5Latency).not.toBeNull()
    expect(stage5Latency.classList.contains('ct-mono')).toBe(false)

    // Single toggle button switches between 展开全部 and 全部收起.
    const toggleBtn = $('[data-test=call-trace-toggle-expand]')!
    expect(toggleBtn.textContent?.trim()).toBe('展开全部')
    click(toggleBtn)
    await flushPromises()
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-3]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-3]')!.textContent).toContain('3. 并发准入与额度预检')
    expect($('[data-test=stage-card-3]')!.textContent).toContain('额度与余额预检')
    expect($('[data-test=stage-card-3]')!.textContent).not.toContain('default')
    expect(toggleBtn.textContent?.trim()).toBe('全部收起')

    click(toggleBtn)
    await flushPromises()
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-5]')!.classList.contains('expanded')).toBe(false)
    expect(toggleBtn.textContent?.trim()).toBe('展开全部')
  })

  it('defaults multi-round routing to the final round and handles rejected 429 mid-abort', async () => {
    const { pinia } = await loginAs('admin@gatex.dev')
    cap = captureRequests()
    const w = mountReal(CallTraceDrawer, {
      props: { show: true, requestId: 'client:req-8f2a9c41', scope: 'platform' },
      global: { plugins: [pinia] }
    })
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    await flushPromises()

    // Abnormal stages (3, 4, 5) start expanded; multi-round defaults to final round (tab 1).
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-3]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-4]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-5]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=round-tab-1]')!.classList.contains('active')).toBe(true)
    expect($('[data-test=round-tab-0]')!.textContent).toContain('后续失败')
    expect($('[data-test=round-tab-1]')!.textContent).toContain('最终成功')
    expect($('[data-test=stage-card-4]')!.textContent).toContain('openai-primary-b')

    click($('[data-test=round-tab-0]'))
    await flushPromises()
    expect($('[data-test=round-tab-0]')!.classList.contains('active')).toBe(true)
    expect($('[data-test=stage-card-4]')!.textContent).toContain('openai-primary-a')

    // Rejected 429 at stage 3: stage 2 is off, stage 4 & 5 are not rendered.
    await w.setProps({ requestId: 'req-rejected-429' })
    await waitFor(() => !!$('[data-test=call-trace-short-circuit]'))
    await flushPromises()
    expect($('[data-test=stage-card-2]')!.classList.contains('tone-off')).toBe(true)
    expect($('[data-test=stage-card-3]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-4]')).toBeNull()
    expect($('[data-test=stage-card-5]')).toBeNull()
  })

  it('renders team redacted view (hiding endpoints) and unsampled empty state CTA', async () => {
    const { pinia } = await loginAs('alice@gatex.dev')
    cap = captureRequests()
    const w = mountReal(CallTraceDrawer, {
      props: { show: true, requestId: 'req-8f2a9c41', scope: 'team' },
      global: { plugins: [pinia] }
    })
    await waitFor(() => !!$('[data-test=call-trace-team-redacted]'))
    expect($('[data-test=call-trace-role-badge]')!.textContent).toContain('团队视图 · 已隐藏上游供应商详情')
    expect($('[data-test=stage-card-4]')!.textContent).not.toContain('openai-primary-a')
    expect($('[data-test=stage-card-5]')!.textContent).not.toContain('仅平台管理员可见')
    expect($('[data-test=stage-card-5]')!.textContent).not.toContain('/v1/chat/completions')

    await w.setProps({ requestId: 'req-cross-team' })
    await waitFor(() => !!$('[data-test=call-trace-forbidden]'))
    expect($('[data-test=call-trace-forbidden]')!.textContent).toContain('403')

    await w.setProps({ requestId: 'req-expired' })
    await waitFor(() => !!$('[data-test=call-trace-expired]'))
    expect($('[data-test=call-trace-expired]')!.textContent).toContain('7 天')
    expect($('[data-test=call-trace-goto-settings]')).toBeNull()

    setMockFault({ method: 'GET', path: '/gatex/team/call-traces/:request_id', status: 500, body: { code: 500, message: 'err' }, times: 1 })
    await w.setProps({ requestId: 'req-err-retry' })
    await waitFor(() => !!$('[data-test=call-trace-error]'))
  })

  it('navigates platform admin to /platform/settings from unsampled empty state', async () => {
    setMockCallTraceSamplingMode('abnormal')
    const { pinia } = await loginAs('admin@gatex.dev')
    cap = captureRequests()
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { template: '<i/>' } },
        { path: '/platform/settings', component: { template: '<i/>' } }
      ]
    })
    await router.push('/')
    await router.isReady()

    const w = mountReal(CallTraceDrawer, {
      props: {
        show: true,
        requestId: 'req-expired',
        scope: 'platform',
        meta: { model: 'qwen-small', statusCode: 200, durationMs: 3195 }
      },
      global: { plugins: [router, pinia] }
    })
    await waitFor(() => !!$('[data-test=call-trace-goto-settings]'))
    expect($('[data-test=call-trace-expired]')!.textContent).toContain('3195ms')
    click($('[data-test=call-trace-goto-settings]')!)
    await flushPromises()
    expect(w.emitted('close')).toHaveLength(1)
    expect(router.currentRoute.value.path).toBe('/platform/settings')
  })

  it('hides call trace trigger for regular members and shows it for admins passing row meta', async () => {
    const member = await openUsage('bob@gatex.dev', '/usage')
    await waitFor(() => $$('[data-test=usage-detail]').length > 0)
    expect($$('[data-test=usage-trace]')).toHaveLength(0)
    member.cap.stop()
    cleanup()

    const memberErr = await openUsage('bob@gatex.dev', '/usage?tab=errors')
    await waitFor(() => $$('[data-test=error-detail]').length > 0)
    expect($$('[data-test=error-trace]')).toHaveLength(0)
    memberErr.cap.stop()
    cleanup()

    const teamAdmin = await openUsage('alice@gatex.dev', '/usage/team')
    await waitFor(() => $$('[data-test=usage-trace]').length > 0)
    click($$('[data-test=usage-trace]')[0])
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    expect(teamAdmin.get(/^\/gatex\/team\/call-traces\//).length).toBeGreaterThanOrEqual(1)
    teamAdmin.cap.stop()
    cleanup()

    const platErr = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => $$('[data-test=error-trace]').length > 0)
    click($$('[data-test=error-trace]')[0])
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    expect(platErr.get(/^\/gatex\/admin\/call-traces\//).length).toBeGreaterThanOrEqual(1)
    platErr.cap.stop()
  })
})
