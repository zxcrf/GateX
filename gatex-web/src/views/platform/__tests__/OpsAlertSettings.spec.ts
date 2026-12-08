import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { setMockFault } from '@/api/mock'
import { createOpsAlertRule } from '@/api/ops'
import { setMockSmtp } from '@/api/mock/adminData'
import { mockAlertRules, mockEmailAlert } from '@/api/mock/platformData'
import { MOCK_ADMIN_GROUPS } from '@/api/mock/subscriptionData'
import OpsView from '../OpsView.vue'
import { $, $$, btn, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const text = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
const rules = () => $$('[data-test=ops-rule]')
const rule = (id: number) => $(`[data-test=ops-rule][data-id="${id}"]`)!
const toasts = () => useToast().toasts.value.map((x) => x.message)
const group1 = () => MOCK_ADMIN_GROUPS().find((g) => g.id === 1)!.name

/** 运维监控 with 告警设置 open, the rules and the e-mail settings read. */
async function open(setup?: () => unknown) {
  cap = captureRequests()
  await mountView(OpsView, '/platform/ops', 'admin@gatex.dev', 0, '/platform/ops', async () => {
    await setup?.()
  })
  await waitFor(() => !!$('[data-test=ops-alert-settings-open]'))
  click($('[data-test=ops-alert-settings-open]'))
  await waitFor(() => rules().length > 0 && !!$('[data-test=ops-email-form]'))
  await flushPromises()
}

async function pick(id: string, label: string) {
  click(document.querySelector(`#${id}`))
  await waitFor(() => $$('[role=option]').length > 0)
  click($$('[role=option]').find((o) => o.textContent!.trim() === label))
  await flushPromises()
}

beforeEach(() => {
  useToast().clear()
  con = spyConsole()
})
afterEach(() => {
  cap?.stop()
  con.restore()
  cleanup()
})

describe('运维监控 · 告警设置: the rules', () => {
  it('opens from 告警事件; lists the rules newest first, each with its condition, timing, group and e-mail', async () => {
    await open()
    expect(cap.where('GET', '/admin/ops/alert-rules')).toHaveLength(1)
    expect(rules().map((r) => r.getAttribute('data-id'))).toEqual(['4', '3', '2', '1'])
    expect(text(rule(1).querySelector('[data-test=ops-rule-name]'))).toBe('错误率过高')
    expect(text(rule(1).querySelector('[data-test=ops-rule-condition]'))).toBe('错误率 > 5%')
    expect(text(rule(1).querySelector('[data-test=ops-rule-detail]'))).toBe('5 分钟窗口 · 持续 2 分钟 · 冷却 10 分钟 · 全部分组 · 发邮件')
    // a count has no %; the group is named; not e-mailed
    expect(text(rule(3).querySelector('[data-test=ops-rule-condition]'))).toBe('限流账号数 > 3')
    expect(text(rule(3).querySelector('[data-test=ops-rule-detail]'))).toBe(`1 分钟窗口 · 持续 2 分钟 · 冷却 10 分钟 · ${group1()} · 不发邮件`)
    // the instance's own figure takes no group
    expect(text(rule(4).querySelector('[data-test=ops-rule-detail]'))).toBe('1 分钟窗口 · 持续 2 分钟 · 冷却 0 分钟 · 发邮件')
    expect(rule(4).querySelector('[data-test=ops-rule-enabled]')!.getAttribute('aria-checked')).toBe('false')
  })

  it('creates a rule: the name is required, a group metric needs a group, the metric suggests its condition', async () => {
    await open()
    click($('[data-test=ops-rule-create]'))
    await waitFor(() => !!$('[data-test=ops-rule-form]'))
    expect($<HTMLInputElement>('#ops-rule-threshold')!.value).toBe('1')
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => text($('[data-test=ops-rule-form]')).includes('请输入名称'))
    expect(cap.where('POST', '/admin/ops/alert-rules')).toHaveLength(0)

    setInput($<HTMLInputElement>('#ops-rule-name'), ' 分组无可用账号 ')
    await pick('ops-rule-metric', '分组可用账号数')
    // the suggestion of the metric: < 1
    expect($<HTMLInputElement>('#ops-rule-threshold')!.value).toBe('1')
    expect(text($('#ops-rule-operator'))).toBe('<')
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => text($('[data-test=ops-rule-form]')).includes('请选择分组'))
    expect(cap.where('POST', '/admin/ops/alert-rules')).toHaveLength(0)

    await pick('ops-rule-group', group1())
    await pick('ops-rule-severity', 'P0')
    setInput($<HTMLInputElement>('#ops-rule-sustained'), '5')
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => cap.where('POST', '/admin/ops/alert-rules').length === 1)
    expect(cap.where('POST', '/admin/ops/alert-rules')[0].body).toEqual({
      name: '分组无可用账号',
      description: '',
      enabled: true,
      severity: 'P0',
      metric_type: 'group_available_accounts',
      operator: '<',
      threshold: 1,
      window_minutes: 1,
      sustained_minutes: 5,
      cooldown_minutes: 10,
      notify_email: true,
      filters: { group_id: 1 }
    })
    await waitFor(() => rules().length === 5)
    expect(text(rules()[0].querySelector('[data-test=ops-rule-name]'))).toBe('分组无可用账号')
    expect(toasts()).toContain('告警规则已创建')
    expect($('[data-test=ops-rule-form]')).toBeNull()
  })

  it('a percent threshold is at most 100; the server\'s refusal is shown in the form', async () => {
    await open()
    click($('[data-test=ops-rule-create]'))
    await waitFor(() => !!$('[data-test=ops-rule-form]'))
    setInput($<HTMLInputElement>('#ops-rule-name'), 'x')
    setInput($<HTMLInputElement>('#ops-rule-threshold'), '120')
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => text($('[data-test=ops-rule-form]')).includes('百分比阈值不能超过 100'))
    setInput($<HTMLInputElement>('#ops-rule-threshold'), '2')
    setMockFault({ method: 'POST', path: '/admin/ops/alert-rules', status: 400, body: { code: 400, message: 'threshold must be >= 0' }, times: 1 })
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => !!$('[data-test=ops-rule-error]'))
    expect(text($('[data-test=ops-rule-error]'))).toContain('threshold must be >= 0')
    expect(rules()).toHaveLength(4)
  })

  it('edits a rule keeping what the form does not show; switches it on and off; deletes it after asking', async () => {
    await open()
    click(rule(3).querySelector('[data-test=ops-rule-edit]'))
    await waitFor(() => !!$('[data-test=ops-rule-form]'))
    expect($<HTMLInputElement>('#ops-rule-name')!.value).toBe('账号限流过多')
    setInput($<HTMLInputElement>('#ops-rule-threshold'), '6')
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => cap.where('PUT', '/admin/ops/alert-rules/3').length === 1)
    expect(cap.where('PUT', '/admin/ops/alert-rules/3')[0].body).toMatchObject({ threshold: 6, filters: { group_id: 1 }, notify_email: false, severity: 'P2' })
    await waitFor(() => text(rule(3).querySelector('[data-test=ops-rule-condition]')) === '限流账号数 > 6')

    click(rule(1).querySelector('[data-test=ops-rule-enabled]'))
    await waitFor(() => cap.where('PUT', '/admin/ops/alert-rules/1').length === 1)
    expect(cap.where('PUT', '/admin/ops/alert-rules/1')[0].body).toMatchObject({ enabled: false, metric_type: 'error_rate', threshold: 5, window_minutes: 5 })
    await waitFor(() => rule(1).querySelector('[data-test=ops-rule-enabled]')!.getAttribute('aria-checked') === 'false')
    expect(mockAlertRules().find((r) => r.id === 1)!.enabled).toBe(false)

    click(rule(2).querySelector('[data-test=ops-rule-delete]'))
    // the confirmation is the topmost dialog (the drawer is one too)
    const confirm = () => $$('[role=dialog]').slice(-1)[0]
    await waitFor(() => text(confirm()).includes('删除规则「P99 延迟升高」？'))
    click(btn('删除', confirm()))
    await waitFor(() => cap.where('DELETE', '/admin/ops/alert-rules/2').length === 1)
    await waitFor(() => rules().length === 3)
    expect(mockAlertRules().map((r) => r.id)).toEqual([1, 3, 4])
  })
})

describe('运维监控 · 告警设置: a rule on a metric this page does not offer', () => {
  it('a proxy-expiry rule made in the upstream console can be renamed and saved, keeping its metric', async () => {
    await open(() => createOpsAlertRule({ name: '代理将过期', description: '', enabled: true, severity: 'P2', metric_type: 'proxy_expiring_soon_count', operator: '>', threshold: 0, window_minutes: 1, sustained_minutes: 1, cooldown_minutes: 60, notify_email: true, filters: null }))
    await waitFor(() => rules().length === 5)
    const id = Number(rules()[0].getAttribute('data-id'))
    expect(text(rule(id).querySelector('[data-test=ops-rule-condition]'))).toBe('其他指标（proxy_expiring_soon_count） > 0')
    click(rule(id).querySelector('[data-test=ops-rule-edit]'))
    await waitFor(() => !!$('[data-test=ops-rule-form]'))
    setInput($<HTMLInputElement>('#ops-rule-name'), '代理快过期了')
    click($('[data-test=ops-rule-save]'))
    await waitFor(() => cap.where('PUT', `/admin/ops/alert-rules/${id}`).length === 1)
    expect(cap.where('PUT', `/admin/ops/alert-rules/${id}`)[0].body).toMatchObject({ name: '代理快过期了', metric_type: 'proxy_expiring_soon_count', cooldown_minutes: 60 })
    expect(text($('[data-test=ops-rule-form]'))).not.toContain('请选择指标')
  })
})

describe('运维监控 · 告警设置: the alert e-mails', () => {
  it('says when no mail server is set, with the way to 系统设置', async () => {
    await open()
    await waitFor(() => !!$('[data-test=ops-smtp-missing]'))
    expect(text($('[data-test=ops-smtp-missing]'))).toContain('还没有配置邮件服务器（SMTP）')
    expect($('[data-test=ops-smtp-link]')!.getAttribute('href')).toBe('/platform/settings')
  })

  it('names the mail server when one is set', async () => {
    await open(() => setMockSmtp({ host: 'smtp.corp.example' }))
    await waitFor(() => !!$('[data-test=ops-smtp-ready]'))
    expect(text($('[data-test=ops-smtp-ready]'))).toBe('经邮件服务器 smtp.corp.example 发送')
    expect($('[data-test=ops-smtp-missing]')).toBeNull()
  })

  it('saves the recipients, the minimum level and the hourly cap; refuses no recipient and a bad address', async () => {
    await open()
    const form = () => $('[data-test=ops-email-form]')!
    click($('[data-test=ops-email-save]'))
    await waitFor(() => text(form()).includes('发送告警邮件时至少要有一个收件人'))
    expect(cap.where('PUT', '/admin/ops/email-notification/config')).toHaveLength(0)

    setInput($<HTMLTextAreaElement>('#ops-email-recipients'), 'ops@corp.example\nnot-an-address')
    click($('[data-test=ops-email-save]'))
    await waitFor(() => text(form()).includes('邮箱地址格式不正确：not-an-address'))

    setInput($<HTMLTextAreaElement>('#ops-email-recipients'), 'ops@corp.example\n oncall@corp.example , ops@corp.example')
    await pick('ops-email-severity', 'P0 与 P1')
    setInput($<HTMLInputElement>('#ops-email-rate'), '30')
    click($('[data-test=ops-email-save]'))
    await waitFor(() => cap.where('PUT', '/admin/ops/email-notification/config').length === 1)
    expect(cap.where('PUT', '/admin/ops/email-notification/config')[0].body).toEqual({
      alert: { enabled: true, recipients: ['ops@corp.example', 'oncall@corp.example'], min_severity: 'warning', rate_limit_per_hour: 30, batching_window_seconds: 0, include_resolved_alerts: false }
    })
    await waitFor(() => toasts().includes('告警邮件设置已保存'))
    expect(mockEmailAlert()).toMatchObject({ recipients: ['ops@corp.example', 'oncall@corp.example'], min_severity: 'warning', rate_limit_per_hour: 30 })
  })

  it('e-mail off needs no recipient', async () => {
    await open()
    click($('[data-test=ops-email-enabled]'))
    click($('[data-test=ops-email-save]'))
    await waitFor(() => cap.where('PUT', '/admin/ops/email-notification/config').length === 1)
    expect(cap.where('PUT', '/admin/ops/email-notification/config')[0].body).toMatchObject({ alert: { enabled: false, recipients: [] } })
  })
})
