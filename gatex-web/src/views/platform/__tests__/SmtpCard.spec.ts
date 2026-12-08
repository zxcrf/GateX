import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { cleanup } from '@/components/base/__tests__/real'
import { useToast } from '@/components/base'
import { mockSentTestMails, mockSmtp, setMockSmtp } from '@/api/mock/adminData'
import SettingsView from '../SettingsView.vue'
import { $, $$, captureRequests, click, mountView, setInput, spyConsole, waitFor } from '../../team/__tests__/helpers'

vi.setConfig({ testTimeout: 15000 })

let cap: ReturnType<typeof captureRequests>
let con: ReturnType<typeof spyConsole>

const SMTP = '/gatex/admin/smtp'
const text = (el: Element | null | undefined) => (el?.textContent ?? '').replace(/\s+/g, ' ').trim()
const input = (id: string) => $<HTMLInputElement>(`#${id}`)!
const toasts = () => useToast().toasts.value.map((x) => x.message)

async function open(setup?: () => void) {
  cap = captureRequests()
  await mountView(SettingsView, '/platform/settings', 'admin@gatex.dev', 0, '/platform/settings', async () => setup?.())
  await waitFor(() => !!$('[data-test=smtp-form]'))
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

describe('系统设置: 邮件服务器 (SMTP)', () => {
  it('is the last card; an unset server shows upstream\'s defaults and no password', async () => {
    await open()
    const cards = $$('[data-test=retention-card], [data-test=mirror-card], [data-test=smtp-card]').map((c) => c.getAttribute('data-test'))
    expect(cards).toEqual(['retention-card', 'mirror-card', 'smtp-card'])
    expect(cap.where('GET', SMTP)).toHaveLength(1)
    expect(input('smtp-host').value).toBe('')
    expect(input('smtp-port').value).toBe('587')
    expect(input('smtp-password').placeholder).toBe('')
    expect(input('smtp-password').type).toBe('password')
  })

  it('saves the form; the password only when one is typed, and it is never shown again', async () => {
    await open()
    setInput(input('smtp-host'), ' smtp.corp.example ')
    setInput(input('smtp-port'), '465')
    setInput(input('smtp-username'), 'ops')
    setInput(input('smtp-password'), 's3cret')
    setInput(input('smtp-from'), 'ops@corp.example')
    setInput(input('smtp-from-name'), '平台告警')
    click($('[data-test=smtp-tls]'))
    click($('[data-test=smtp-save]'))
    await waitFor(() => cap.where('PUT', SMTP).length === 1)
    expect(cap.where('PUT', SMTP)[0].body).toEqual({ host: 'smtp.corp.example', port: 465, username: 'ops', from: 'ops@corp.example', from_name: '平台告警', use_tls: true, password: 's3cret' })
    await waitFor(() => toasts().includes('邮件服务器设置已保存'))
    expect(mockSmtp()).toMatchObject({ host: 'smtp.corp.example', password: 's3cret', password_set: true })
    // the field is emptied; it says a password is kept
    expect(input('smtp-password').value).toBe('')
    expect(input('smtp-password').placeholder).toBe('已保存，留空不修改')

    setInput(input('smtp-from-name'), 'AIStack')
    click($('[data-test=smtp-save]'))
    await waitFor(() => cap.where('PUT', SMTP).length === 2)
    expect(cap.where('PUT', SMTP)[1].body).not.toHaveProperty('password')
    expect(mockSmtp().password).toBe('s3cret')
  })

  it('refuses a bad port, host or sender before asking the server', async () => {
    await open()
    setInput(input('smtp-port'), '70000')
    setInput(input('smtp-host'), 'smtp corp')
    setInput(input('smtp-from'), '运维 <ops@corp.example>')
    click($('[data-test=smtp-save]'))
    await waitFor(() => text($('[data-test=smtp-form]')).includes('请输入 1 到 65535 的端口'))
    expect(text($('[data-test=smtp-form]'))).toContain('服务器地址不能含空格、/ 或 @')
    expect(text($('[data-test=smtp-form]'))).toContain('请输入一个邮箱地址')
    expect(cap.where('PUT', SMTP)).toHaveLength(0)
  })

  it('tests the form as typed, before it is saved; a stored password is used when none is typed', async () => {
    await open(() => setMockSmtp({ host: 'smtp.corp.example', username: 'ops' }, 'kept'))
    expect(input('smtp-password').placeholder).toBe('已保存，留空不修改')
    setInput(input('smtp-host'), 'smtp-down.corp.example')
    click($('[data-test=smtp-test]'))
    await waitFor(() => toasts().some((m) => m.startsWith('连接失败')))
    expect(cap.where('POST', '/admin/settings/test-smtp')[0].body).toEqual({ smtp_host: 'smtp-down.corp.example', smtp_port: 587, smtp_username: 'ops', smtp_password: '', smtp_use_tls: false })
    expect(cap.where('PUT', SMTP)).toHaveLength(0)

    setInput(input('smtp-host'), 'smtp.corp.example')
    click($('[data-test=smtp-test]'))
    await waitFor(() => toasts().includes('连接成功'))
  })

  it('sends a test e-mail to the address given', async () => {
    await open(() => setMockSmtp({ host: 'smtp.corp.example', from: 'ops@corp.example' }))
    click($('[data-test=smtp-send]'))
    await waitFor(() => text($('[data-test=smtp-form]')).includes('请输入测试收件地址'))
    expect(cap.where('POST', '/admin/settings/send-test-email')).toHaveLength(0)
    setInput(input('smtp-test-to'), 'me@corp.example')
    click($('[data-test=smtp-send]'))
    await waitFor(() => toasts().includes('测试邮件已发送到 me@corp.example'))
    expect(cap.where('POST', '/admin/settings/send-test-email')[0].body).toMatchObject({ email: 'me@corp.example', smtp_host: 'smtp.corp.example', smtp_from_email: 'ops@corp.example' })
    expect(mockSentTestMails()).toEqual([{ email: 'me@corp.example', host: 'smtp.corp.example' }])
  })
})
