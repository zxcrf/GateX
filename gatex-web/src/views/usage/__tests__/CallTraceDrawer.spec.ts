import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup, mountReal } from '@/components/base/__tests__/real'
import { setMockFault } from '@/api/mock'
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

describe('CallTraceDrawer & minimal-intrusion table entry', () => {
  it('renders platform full view with timeline, collapsible stages, and multi-round switcher', async () => {
    const { pinia } = await loginAs('admin@gatex.dev')
    cap = captureRequests()
    mountReal(CallTraceDrawer, {
      props: { show: true, requestId: 'client:req-8f2a9c41', scope: 'platform' },
      global: { plugins: [pinia] }
    })
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    await flushPromises()

    expect($('[data-test=call-trace-request-id]')!.textContent).toBe('req-8f2a9c41')
    expect($('[data-test=call-trace-role-badge]')!.textContent).toContain('平台管理员 · 全量视图')
    expect(cap.where('GET', '/gatex/admin/call-traces/req-8f2a9c41')).toHaveLength(1)

    // Normal stages (1, 2) start collapsed; abnormal/multi-round stages (3, 4, 5) start expanded.
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-2]')!.classList.contains('expanded')).toBe(false)
    expect($('[data-test=stage-card-3]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-4]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-5]')!.classList.contains('expanded')).toBe(true)
    expect($('[data-test=stage-card-4]')!.textContent).toContain('openai-primary-a')

    // Multi-round switcher switches round candidates.
    click($('[data-test=round-tab-1]'))
    await flushPromises()
    expect($('[data-test=stage-card-4]')!.textContent).toContain('同优先级唯一候选')

    // Expand all / only abnormal controls toggle stage cards cleanly.
    click($('[data-test=call-trace-expand-all]'))
    await flushPromises()
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(true)
    click($('[data-test=call-trace-only-abnormal]'))
    await flushPromises()
    expect($('[data-test=stage-card-1]')!.classList.contains('expanded')).toBe(false)
  })

  it('renders team-admin redacted view and handles 403 / expired states', async () => {
    const { pinia } = await loginAs('alice@gatex.dev')
    cap = captureRequests()
    const w = mountReal(CallTraceDrawer, {
      props: { show: true, requestId: 'req-8f2a9c41', scope: 'team' },
      global: { plugins: [pinia] }
    })
    await waitFor(() => !!$('[data-test=call-trace-team-redacted]'))
    expect($('[data-test=call-trace-role-badge]')!.textContent).toContain('团队管理员 · 后端脱敏视图')
    expect($('[data-test=stage-card-4]')!.textContent).not.toContain('openai-primary-a')

    await w.setProps({ requestId: 'req-cross-team' })
    await waitFor(() => !!$('[data-test=call-trace-forbidden]'))
    expect($('[data-test=call-trace-forbidden]')!.textContent).toContain('403')

    await w.setProps({ requestId: 'req-expired' })
    await waitFor(() => !!$('[data-test=call-trace-expired]'))
    expect($('[data-test=call-trace-expired]')!.textContent).toContain('7 天')

    setMockFault({ method: 'GET', path: '/gatex/team/call-traces/:request_id', status: 500, body: { code: 500, message: 'err' }, times: 1 })
    await w.setProps({ requestId: 'req-err-retry' })
    await waitFor(() => !!$('[data-test=call-trace-error]'))
  })

  it('hides call trace trigger for regular members and shows it for admins without altering existing columns', async () => {
    // 1. Regular member on /usage and /usage?tab=errors: detail button exists, trace button MUST NOT exist.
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

    // 2. Team admin on /usage/team sees trace button and opens drawer via team endpoint.
    const teamAdmin = await openUsage('alice@gatex.dev', '/usage/team')
    await waitFor(() => $$('[data-test=usage-trace]').length > 0)
    click($$('[data-test=usage-trace]')[0])
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    expect(teamAdmin.get(/^\/gatex\/team\/call-traces\//).length).toBeGreaterThanOrEqual(1)
    teamAdmin.cap.stop()
    cleanup()

    // 3. Platform admin on /usage/all?tab=errors sees trace button and opens drawer via admin endpoint.
    const platErr = await openUsage('admin@gatex.dev', '/usage/all?tab=errors')
    await waitFor(() => $$('[data-test=error-trace]').length > 0)
    click($$('[data-test=error-trace]')[0])
    await waitFor(() => !!$('[data-test=call-trace-timeline]'))
    expect(platErr.get(/^\/gatex\/admin\/call-traces\//).length).toBeGreaterThanOrEqual(1)
    platErr.cap.stop()
  })
})
