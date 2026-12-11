import type { Plugin } from 'vite'
import { classifyDevRequest, type DevelopmentRouting } from './devProxy'

interface AutoLoginOptions {
  enabled: boolean
  account: string
  password: string
  backendOrigin: string
  development?: DevelopmentRouting
}

export function createAistackDevAutoLoginMiddleware(options: AutoLoginOptions) {
  return async (req: any, res: any, next: () => void): Promise<void> => {
    const url = String(req.url ?? '')
    const path = url.split(/[?#]/)[0]
    // 在配置驱动的 Portal 页面整页加载时登录；旧 /app/* 保留兼容。micro 资源与 API 不触发。
    // 即使浏览器已有旧 cookie（例如此前在 AIStack 独立站用平台管理员登录过，Portal 与独立站
    // 共用 localhost cookie），也强制重新登录，避免残留会话把普通用户工作台路由拦到 /forbidden。
    const configuredPortalPage = options.development
      ? classifyDevRequest(options.development, url, String(req.headers?.accept ?? '')) === 'portal-page'
      : false
    // 开发态由 classify 识别 Portal 页面；旧 /app/* 只在无 development 配置（生产默认）时兼容。
    const legacyPortalPage = !options.development && (path === '/app' || path.startsWith('/app/'))
    if (
      !options.enabled ||
      req.method !== 'GET' ||
      (!configuredPortalPage && !legacyPortalPage)
    ) {
      next()
      return
    }
    if (!options.account || !options.password) {
      next()
      return
    }

    try {
      const response = await fetch(`${options.backendOrigin.replace(/\/$/, '')}/token/api/v1/auth/login`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ account: options.account, password: options.password })
      })
      if (response.ok) {
        const cookies = response.headers.getSetCookie()
        if (cookies.length > 0) res.setHeader('Set-Cookie', cookies)
      }
    } catch {
      // The normal interactive login flow remains available when the dev helper is unreachable.
    }
    next()
  }
}

export function aistackDevAutoLogin(options: AutoLoginOptions): Plugin {
  return {
    name: 'aistack-dev-auto-login',
    configureServer(server) {
      server.middlewares.use(createAistackDevAutoLoginMiddleware(options))
    }
  }
}
