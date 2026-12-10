import type { Plugin } from 'vite'

interface AutoLoginOptions {
  enabled: boolean
  account: string
  password: string
  backendOrigin: string
}

export function createAistackDevAutoLoginMiddleware(options: AutoLoginOptions) {
  return async (req: any, res: any, next: () => void): Promise<void> => {
    const url = String(req.url ?? '')
    const path = url.split(/[?#]/)[0]
    // 开发预览的身份由 AISTACK_DEV_ACCOUNT 决定。在 Portal 入口（任何 /app/* 整页加载）就登录，
    // 而不是等 /app/aistack 页——菜单点击是 SPA 跳转，不会经过中间件；入口整页刷新才会。
    // 即使浏览器已有旧 cookie（例如此前在 AIStack 独立站用平台管理员登录过，Portal 与独立站
    // 共用 localhost cookie），也强制重新登录，避免残留会话把普通用户工作台路由拦到 /forbidden。
    if (
      !options.enabled ||
      req.method !== 'GET' ||
      (path !== '/app' && !path.startsWith('/app/'))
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
