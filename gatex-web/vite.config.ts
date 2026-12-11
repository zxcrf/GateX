import { defineConfig, loadEnv, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import { resolve } from 'path'
import { portalDevFallback } from './src/micro/devFallback'
import {
  aistackDevProxyRules,
  deriveDevelopmentConfig,
  developmentOverridesFromEnv,
  gatexDevProxyRules,
  loadDevelopmentPortalConfig,
  loadPortalConfigForDevelopment,
  type DevelopmentRouting
} from './src/micro/devProxy'
import { aistackDevAutoLogin } from './src/micro/devAutoLogin'
import type { PortalConfig } from './src/portal/config'

function withTrailingSlash(path: string): string {
  return path.endsWith('/') ? path : `${path}/`
}

function asDevelopmentRouting(development?: ReturnType<typeof loadDevelopmentPortalConfig>): DevelopmentRouting | undefined {
  return development
    ? {
        contextPath: development.portal.contextPath,
        routePrefix: development.apps.gatex.routePrefix,
        apiBaseURL: development.apps.gatex.apiBaseURL,
        aistack: {
          entry: development.apps.aistack.entry,
          routePrefix: development.apps.aistack.routePrefix,
          apiBaseURL: development.apps.aistack.apiBaseURL
        }
      }
    : undefined
}

/** dev 专用：拦截 portal.config.json，返回按三个 env 派生后的版本，浏览器与 dev server 保持一致。 */
function serveDerivedPortalConfig(baseConfig: PortalConfig, development: ReturnType<typeof loadDevelopmentPortalConfig>): Plugin {
  const body = JSON.stringify({ ...baseConfig, development })
  return {
    name: 'portal-config-dev-serve',
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const path = String(req.url ?? '').split(/[?#]/)[0]
        if (req.method === 'GET' && path.endsWith('/portal.config.json')) {
          res.setHeader('Content-Type', 'application/json; charset=utf-8')
          res.end(body)
          return
        }
        next()
      })
    }
  }
}

function hasPathOverrides(env: Record<string, string | undefined>): boolean {
  return Boolean(env.PORTAL_CONTEXT_PATH || env.GATEX_CONTEXT_PATH || env.AISTACK_CONTEXT_PATH)
}

function resolveDevelopment(portalConfig: PortalConfig | undefined, env: Record<string, string | undefined>): PortalConfig['development'] {
  const base = portalConfig?.development
  if (!base) return undefined
  const overrides = developmentOverridesFromEnv(env, base)
  return hasPathOverrides(env) ? deriveDevelopmentConfig(base, overrides) : base
}

function portalHistoryFallback(development?: DevelopmentRouting): Plugin {
  return {
    name: 'portal-history-fallback',
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        const accept = typeof req.headers.accept === 'string' ? req.headers.accept : ''
        const target = portalDevFallback(req.url, development, accept)
        if ((req.method === 'GET' || req.method === 'HEAD') && target) {
          req.url = target
        }
        next()
      })
    }
  }
}

export default defineConfig(({ mode, command }) => {
  const env = loadEnv(mode, process.cwd(), '')
  // `pnpm dev` talks to a real backend through the proxy below (same-origin /api/v1 in the browser).
  const backendUrl = env.VITE_DEV_PROXY_TARGET || 'http://localhost:8080'
  const aistackBackendUrl = env.VITE_AISTACK_PROXY_TARGET || 'https://aistack.token-go.click'
  const devPort = Number(env.VITE_DEV_PORT || 3001)
  const microPreviewPort = Number(env.VITE_GATEX_MICRO_PREVIEW_PORT || 3012)
  // The in-browser mock exists only in the dev server and only on request (VITE_GATEX_MOCK=1).
  // `vite build` always compiles the flag to `false`, so the mock is removed from production bundles.
  const mock = command === 'serve' && env.VITE_GATEX_MOCK === '1'
  const portalConfig = command === 'serve' ? loadPortalConfigForDevelopment() : undefined
  const development = resolveDevelopment(portalConfig, env)
  const developmentRouting = asDevelopmentRouting(development)
  const gatexProxy = development
    ? gatexDevProxyRules(
        {
          contextPath: development.portal.contextPath,
          routePrefix: development.apps.gatex.routePrefix,
          apiBaseURL: development.apps.gatex.apiBaseURL
        },
        backendUrl,
        `http://localhost:${microPreviewPort}`
      )
    : {}
  const aistackProxy = development && portalConfig
    ? aistackDevProxyRules(
        development.apps.aistack,
        portalConfig.apps.aistack.devEntry,
        portalConfig.apps.aistack.basePath ?? '/token',
        aistackBackendUrl
      )
    : {}

  return {
    // The production build is served under a configurable context path (backend gatex.context_path, default
    // /gatex): it is built with this placeholder base, which the server replaces in the files when it starts
    // (backend/internal/web/context_path.go). The dev server serves the Portal under the configured context.
    base: command === 'build' ? '/__GATEX_BASE__/' : development ? withTrailingSlash(development.portal.contextPath) : '/',
    plugins: [
      vue(),
      aistackDevAutoLogin({
        enabled: env.AISTACK_DEV_AUTO_LOGIN === '1',
        account: env.AISTACK_DEV_ACCOUNT ?? '',
        password: env.AISTACK_DEV_PASSWORD ?? '',
        backendOrigin: aistackBackendUrl,
        development: developmentRouting
      }),
      portalHistoryFallback(developmentRouting),
      ...(portalConfig && development ? [serveDerivedPortalConfig(portalConfig, development)] : []),
    ],
    define: { __GATEX_MOCK__: JSON.stringify(mock) },
    resolve: {
      alias: {
        '@': resolve(__dirname, 'src'),
        // 使用 vue-i18n 运行时版本，避免 CSP unsafe-eval 问题
        'vue-i18n': 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js'
      }
    },
    build: {
      outDir: '../backend/internal/web/gatexdist',
      emptyOutDir: true,
      rollupOptions: {
        input: {
          main: resolve(__dirname, 'index.html'),
          portal: resolve(__dirname, 'portal/index.html')
        }
      }
    },
    server: {
      host: '0.0.0.0',
      port: devPort,
      // The compliance statement is the repository's own document (docs/legal), imported as text.
      fs: { allow: [resolve(__dirname), resolve(__dirname, '..', 'docs', 'legal')] },
      proxy: {
        ...gatexProxy,
        ...aistackProxy,
        '/token/api/': { target: aistackBackendUrl, changeOrigin: true },
        '/api': { target: backendUrl, changeOrigin: true },
        '/v1': { target: backendUrl, changeOrigin: true },
        '/setup': { target: backendUrl, changeOrigin: true }
      }
    }
  }
})
