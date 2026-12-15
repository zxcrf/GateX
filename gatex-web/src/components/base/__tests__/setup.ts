import { config } from '@vue/test-utils'
import { i18n } from '@/i18n'

import { setMockCaptchaEnforcedDefault } from '@/api/mock'

// The dev preview checks the login captcha; tests sign in directly, so they start with it off.
setMockCaptchaEnforcedDefault(false)

config.global.plugins = [i18n]
config.global.stubs = { Teleport: true }

if (typeof window !== 'undefined' && !globalThis.ResizeObserver) {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
}

if (typeof window !== 'undefined' && !window.matchMedia) {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: (query: string) => ({
      matches: true,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false
    })
  })
}
