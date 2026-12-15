import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { i18n } from '@/i18n'
import { useSessionStore } from '@/stores/session'
import { setAPIBaseURL } from '@/api/url'
import { getDevelopmentPortalConfig, loadPortalConfig } from './config'
import { joinPortalPath } from './path'
import '../styles/index.css'

async function bootstrapPortal(): Promise<void> {
  const config = await loadPortalConfig()
  // The Portal host talks to the GateX backend itself (menu, session, settings): use the GateX
  // integrated API prefix (dev from development.*, prod from apiPrefix) instead of BASE_URL, so the
  // request goes through the configured proxy/rewrite rather than falling into the SPA fallback.
  const gatexApiBase = import.meta.env.DEV
    ? getDevelopmentPortalConfig(config).apps.gatex.apiBaseURL
    : `${config.apps.gatex.apiPrefix}/v1`
  setAPIBaseURL(gatexApiBase)
  const { createPortalRouter } = await import('./router')
  const router = createPortalRouter(config)
  document.title = config.portal.title
  let icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  if (!icon) {
    icon = document.createElement('link')
    icon.rel = 'icon'
    document.head.appendChild(icon)
  }
  icon.type = 'image/png'
  icon.href = import.meta.env.DEV
    ? joinPortalPath(getDevelopmentPortalConfig(config).portal.contextPath, config.portal.favicon)
    : config.portal.favicon

  const pinia = createPinia()
  const app = createApp(App).use(pinia).use(router).use(i18n)
  useSessionStore(pinia).restore()
  app.mount('#app')
}

void bootstrapPortal()
