import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { router } from './router'
import { i18n } from '@/i18n'
import { useSessionStore } from '@/stores/session'
import { loadPortalConfig } from './config'
import '../styles/index.css'

async function bootstrapPortal(): Promise<void> {
  const config = await loadPortalConfig()
  document.title = config.portal.title
  let icon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
  if (!icon) {
    icon = document.createElement('link')
    icon.rel = 'icon'
    document.head.appendChild(icon)
  }
  icon.type = 'image/png'
  icon.href = config.portal.favicon

  const pinia = createPinia()
  const app = createApp(App).use(pinia).use(router).use(i18n)
  useSessionStore(pinia).restore()
  app.mount('#app')
}

void bootstrapPortal()
