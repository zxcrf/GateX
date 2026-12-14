import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  MOCK_CAPTCHA_DEFAULT_ANSWER,
  expireMockCaptchas,
  installMock,
  mockCaptchasIssued,
  resetMockState,
  setMockCaptcha,
  setMockCaptchaAnswer,
  setMockCaptchaEnforced,
  setMockCaptchaExpiresIn,
  setMockCaptchaRateLimited,
  setMockCaptchaUnavailable,
  setMockFault,
  setMockLatency,
  setMockMathCaptcha
} from '@/api/mock'
import { createAppRouter } from '@/router'
import AuthLayout from '@/layouts/AuthLayout.vue'
import { captureRequests } from '@/views/keys/__tests__/helpers'
import LoginView from '../LoginView.vue'

const opts = { timeout: 4000 }
let cap: ReturnType<typeof captureRequests>

beforeEach(() => {
  localStorage.clear()
  setActivePinia(createPinia())
  installMock()
  resetMockState()
  setMockLatency(0)
  // The arithmetic question is the default; a login checks it (the helpers of other suites sign in without one).
  setMockCaptchaEnforced(true)
  Object.defineProperty(navigator, 'locks', { configurable: true, value: { request: (_n: string, cb: () => unknown) => cb() } })
  cap = captureRequests()
})
afterEach(() => {
  cap.stop()
  vi.useRealTimers()
})

const asked = () => cap.where('POST', '/gatex/auth/captcha')
const logins = () => cap.where('POST', '/gatex/auth/login')

async function openLogin() {
  const router = createAppRouter(createMemoryHistory())
  await router.push('/login')
  const wrapper = mount(LoginView, { global: { plugins: [router] }, attachTo: document.body })
  // The page asks how it is protected, then for a question.
  await vi.waitFor(() => expect(wrapper.find('[data-test=captcha-image]').exists() || wrapper.find('[data-test=login-options-error]').exists()).toBe(true), opts)
  return { router, wrapper }
}
const image = (w: ReturnType<typeof mount>) => w.find('[data-test=captcha-image]')
const answerBox = (w: ReturnType<typeof mount>) => w.find('[data-test=captcha-answer]')
const refresh = (w: ReturnType<typeof mount>) => w.find('[data-test=captcha-refresh]')
const error = (w: ReturnType<typeof mount>) => w.find('[data-test=login-error]')

async function fill(w: ReturnType<typeof mount>, email: string, password: string, answer?: string) {
  await w.find('input[type="email"]').setValue(email)
  await w.find('input[name="password"]').setValue(password)
  if (answer !== undefined) await answerBox(w).setValue(answer)
}
async function submit(w: ReturnType<typeof mount>) {
  await w.find('form').trigger('submit')
}
/** The attempt in flight (if any) has been answered: nothing is left to arrive after the test. */
const settled = (w: ReturnType<typeof mount>) => vi.waitFor(() => expect(w.find('[data-test=login-submit]').attributes('aria-busy')).toBeUndefined(), opts)
/** Waits until a fresh question is shown (the asks so far are `count`). */
const waitForQuestion = (w: ReturnType<typeof mount>, count: number) =>
  vi.waitFor(() => {
    expect(asked()).toHaveLength(count)
    expect(image(w).exists()).toBe(true)
  }, opts)

describe('登录页: the arithmetic question', () => {
  it('opens with the options read and one question asked: its picture next to the answer box, nothing else asked of the server', async () => {
    const { wrapper } = await openLogin()
    expect(cap.where('GET', '/gatex/auth/login-options')).toHaveLength(1)
    expect(asked()).toHaveLength(1)
    expect(image(wrapper).attributes('src')).toMatch(/^data:image\//)
    expect(wrapper.find('[data-test=captcha-field] label').text()).toBe('*图形验证码') // antd: the required mark before the label
    expect(answerBox(wrapper).attributes('placeholder')).toBe('输入验证码')
    expect(wrapper.find('[data-test=login-title]').text()).toBe('欢迎回来')
    expect(logins()).toHaveLength(0)
    wrapper.unmount()
  })

  it('the answer is digits only and at most three of them', async () => {
    const { wrapper } = await openLogin()
    await answerBox(wrapper).setValue('1a2b3c4d')
    expect((answerBox(wrapper).element as HTMLInputElement).value).toBe('123')
    wrapper.unmount()
  })

  it('a click on the picture asks another question and clears the typed answer', async () => {
    const { wrapper } = await openLogin()
    await answerBox(wrapper).setValue('12')
    await refresh(wrapper).trigger('click')
    await waitForQuestion(wrapper, 2)
    expect((answerBox(wrapper).element as HTMLInputElement).value).toBe('')
    wrapper.unmount()
  })

  it('no answer: nothing is sent and it says so', async () => {
    const { wrapper } = await openLogin()
    await fill(wrapper, 'bob@gatex.dev', 'gatex123')
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toBe('请先完成图形验证码'), opts)
    expect(logins()).toHaveLength(0)
    expect(asked()).toHaveLength(1) // the question is still the one that was shown
    wrapper.unmount()
  })

  it('the attempt carries the question\'s id and the answer, and a right one signs in', async () => {
    const { wrapper, router } = await openLogin()
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', MOCK_CAPTCHA_DEFAULT_ANSWER)
    await submit(wrapper)
    await vi.waitFor(() => expect(logins()).toHaveLength(1), opts)
    expect(logins()[0].body).toMatchObject({ email: 'bob@gatex.dev', password: 'gatex123', captcha_id: 'mockcaptcha-1', captcha_answer: '7' })
    await vi.waitFor(() => expect(router.currentRoute.value.name).not.toBe('login'), opts)
    wrapper.unmount()
  })

  it('a wrong answer is told in words, marks the field, asks another question and clears the answer', async () => {
    const { wrapper } = await openLogin()
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', '9')
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toBe('图形验证码错误或已过期，请重新输入'), opts)
    await waitForQuestion(wrapper, 2)
    expect((answerBox(wrapper).element as HTMLInputElement).value).toBe('')
    expect(answerBox(wrapper).attributes('aria-invalid')).toBe('true')
    // the next attempt carries the NEW question
    await answerBox(wrapper).setValue('7')
    await submit(wrapper)
    await vi.waitFor(() => expect(logins()).toHaveLength(2), opts)
    expect(logins()[1].body).toMatchObject({ captcha_id: 'mockcaptcha-2' })
    await settled(wrapper)
    wrapper.unmount()
  })

  it('whatever the reason of a failed login (here a wrong password), another question is asked and the answer is cleared', async () => {
    const { wrapper } = await openLogin()
    await fill(wrapper, 'bob@gatex.dev', 'wrong-password', '7')
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toContain('邮箱或密码错误'), opts)
    await waitForQuestion(wrapper, 2)
    expect((answerBox(wrapper).element as HTMLInputElement).value).toBe('')
    expect(answerBox(wrapper).attributes('aria-invalid')).toBeUndefined() // the question was fine
    wrapper.unmount()
  })

  it('a question is used up by the attempt even when the answer was right: the same one never works twice', async () => {
    const { wrapper } = await openLogin()
    await fill(wrapper, 'bob@gatex.dev', 'wrong-password', '7')
    await submit(wrapper)
    await waitForQuestion(wrapper, 2)
    // the mock holds only the new question: the first id is gone
    expect(logins()[0].body).toMatchObject({ captcha_id: 'mockcaptcha-1' })
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', '7')
    await submit(wrapper)
    await vi.waitFor(() => expect(logins()).toHaveLength(2), opts)
    expect(logins()[1].body).toMatchObject({ captcha_id: 'mockcaptcha-2' })
    await settled(wrapper)
    wrapper.unmount()
  })

  it('while an attempt is in flight the picture cannot be changed', async () => {
    const { wrapper } = await openLogin()
    setMockFault({ method: 'POST', path: '/gatex/auth/login', delayMs: 300, times: 1 })
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', '7')
    await submit(wrapper)
    await vi.waitFor(() => expect(refresh(wrapper).attributes('disabled')).toBeDefined(), opts)
    await refresh(wrapper).trigger('click')
    expect(asked()).toHaveLength(1)
    await settled(wrapper)
    wrapper.unmount()
  })

  it('a question that ran out of time says so, is not sent, and is replaced', async () => {
    setMockCaptchaExpiresIn(1)
    const { wrapper } = await openLogin()
    await vi.waitFor(() => expect(wrapper.find('[data-test=captcha-expired]').exists()).toBe(true), { timeout: 3000 })
    expect(wrapper.find('[data-test=captcha-expired]').text()).toBe('验证码已失效，请点击图片换一题')
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', '7')
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toBe('验证码已失效，请点击图片换一题'), opts)
    expect(logins()).toHaveLength(0)
    await waitForQuestion(wrapper, 2)
    setMockCaptchaExpiresIn(120)
    wrapper.unmount()
  })

  it('a question the server counts as out of time is an invalid one (and another is asked)', async () => {
    const { wrapper } = await openLogin()
    expireMockCaptchas()
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', '7')
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toBe('图形验证码错误或已过期，请重新输入'), opts)
    await waitForQuestion(wrapper, 2)
    wrapper.unmount()
  })

  it('when the replacement did not arrive, the next attempt asks to refresh first (nothing is sent); a click brings one', async () => {
    const { wrapper } = await openLogin()
    setMockCaptchaUnavailable(true)
    await fill(wrapper, 'bob@gatex.dev', 'wrong-password', '7')
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toBe('验证码服务暂不可用，请稍后重试'), opts)
    expect(image(wrapper).exists()).toBe(false)
    await flushPromises()
    await submit(wrapper)
    await vi.waitFor(() => expect(error(wrapper).text()).toBe('请刷新图形验证码后再登录'), opts)
    expect(logins()).toHaveLength(1)
    setMockCaptchaUnavailable(false)
    await refresh(wrapper).trigger('click')
    await vi.waitFor(() => expect(image(wrapper).exists()).toBe(true), opts)
    wrapper.unmount()
  })

  it('asking too often says how long to wait, switches the refresh off, counts down and asks again by itself', async () => {
    // Only the interval and the clock are fake: the mock answers on real timers.
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    const real = () => new Promise((r) => setTimeout(r, 40))
    const { wrapper } = await openLogin()
    const before = asked().length
    setMockCaptchaRateLimited(1)
    await refresh(wrapper).trigger('click')
    await real()
    await flushPromises()
    const note = () => wrapper.find('[data-test=captcha-rate-limited]')
    expect(note().text()).toBe('验证码获取过于频繁，请 7 秒后重试')
    expect(refresh(wrapper).attributes('disabled')).toBeDefined()
    expect(error(wrapper).exists()).toBe(false)
    vi.advanceTimersByTime(3000)
    await flushPromises()
    expect(note().text()).toBe('验证码获取过于频繁，请 4 秒后重试')
    expect(refresh(wrapper).attributes('disabled')).toBeDefined()
    vi.advanceTimersByTime(4000)
    await real()
    await flushPromises()
    expect(note().exists()).toBe(false)
    expect(image(wrapper).exists()).toBe(true)
    expect(refresh(wrapper).attributes('disabled')).toBeUndefined()
    expect(asked().length).toBe(before + 2)
    wrapper.unmount()
  })


  it('the answer the mock accepts can be set by a test', async () => {
    setMockCaptchaAnswer('42')
    const { wrapper, router } = await openLogin()
    await fill(wrapper, 'bob@gatex.dev', 'gatex123', '42')
    await submit(wrapper)
    await vi.waitFor(() => expect(router.currentRoute.value.name).not.toBe('login'), opts)
    wrapper.unmount()
  })
})

describe('登录页: how it is protected', () => {
  it('with no captcha configured there is no question and none is asked', async () => {
    setMockMathCaptcha(false)
    const router = createAppRouter(createMemoryHistory())
    await router.push('/login')
    const wrapper = mount(LoginView, { global: { plugins: [router] }, attachTo: document.body })
    await vi.waitFor(() => expect(cap.where('GET', '/gatex/auth/login-options')).toHaveLength(1), opts)
    await flushPromises()
    expect(wrapper.find('[data-test=captcha-field]').exists()).toBe(false)
    expect(asked()).toHaveLength(0)
    await fill(wrapper, 'bob@gatex.dev', 'gatex123')
    await submit(wrapper)
    await vi.waitFor(() => expect(router.currentRoute.value.name).not.toBe('login'), opts)
    expect(mockCaptchasIssued()).toBe(0)
    wrapper.unmount()
  })

  it('another provider (Turnstile) keeps its own flow: no arithmetic question', async () => {
    setMockCaptcha({ provider: 'turnstile', site_key: 'site-key' })
    const router = createAppRouter(createMemoryHistory())
    await router.push('/login')
    const wrapper = mount(LoginView, { global: { plugins: [router] }, attachTo: document.body })
    await vi.waitFor(() => expect(cap.where('GET', '/gatex/auth/login-options')).toHaveLength(1), opts)
    await flushPromises()
    expect(wrapper.find('[data-test=captcha-field]').exists()).toBe(false)
    expect(asked()).toHaveLength(0)
    wrapper.unmount()
  })

  it('options that cannot be read: a notice with a retry, and the button is off meanwhile; the retry brings the question', async () => {
    setMockFault({ method: 'GET', path: '/gatex/auth/login-options', status: 500, body: { code: 500, message: 'boom' }, times: 1 })
    const router = createAppRouter(createMemoryHistory())
    await router.push('/login')
    const wrapper = mount(LoginView, { global: { plugins: [router] }, attachTo: document.body })
    await vi.waitFor(() => expect(wrapper.find('[data-test=login-options-error]').exists()).toBe(true), opts)
    expect(wrapper.find('[data-test=login-options-error]').text()).toContain('登录配置加载失败，请稍后重试。')
    expect(wrapper.find('[data-test=login-submit]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-test=login-options-retry]').trigger('click')
    await vi.waitFor(() => expect(image(wrapper).exists()).toBe(true), opts)
    expect(wrapper.find('[data-test=login-options-error]').exists()).toBe(false)
    expect(wrapper.find('[data-test=login-submit]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
})

describe('登录页: the look', () => {
  it('the password can be shown and hidden', async () => {
    const { wrapper } = await openLogin()
    const input = () => wrapper.find('input[name="password"]')
    expect(input().attributes('type')).toBe('password')
    await wrapper.find('[data-test=toggle-password]').trigger('click')
    expect(input().attributes('type')).toBe('text')
    expect(wrapper.find('[data-test=toggle-password]').attributes('aria-label')).toBe('隐藏密码')
    await wrapper.find('[data-test=toggle-password]').trigger('click')
    expect(input().attributes('type')).toBe('password')
    wrapper.unmount()
  })

  it('the layout is the brand on the left and the page on the right, AIStack by name, with the three features', () => {
    const wrapper = mount(AuthLayout, { slots: { default: '<p data-test="page">页面</p>' } })
    const brand = wrapper.find('[data-test=auth-brand]')
    expect(brand.exists()).toBe(true)
    expect(brand.findAll('li')).toHaveLength(3)
    expect(wrapper.find('[data-test=page]').exists()).toBe(true)
    // the brand column is hidden below lg (the logo stands at the top of the page instead)
    expect(brand.classes()).toContain('hidden')
    expect(brand.classes()).toContain('lg:flex')
    const logos = wrapper.findAll('[data-test=auth-logo]')
    expect(logos).toHaveLength(2)
    for (const logo of logos) {
      expect(logo.find('img').attributes('src')).toContain('aistack-expanded.png')
      expect(logo.find('img').attributes('alt')).toBe('AIStack')
      expect(logo.text()).not.toContain('AIStack')
    }
    wrapper.unmount()
  })
})
