import { defineConfig, loadEnv, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import { resolve } from 'path'
import { portalDevFallback } from './src/micro/devFallback'
import { aistackDevAutoLogin } from './src/micro/devAutoLogin'

function portalHistoryFallback(): Plugin {
  return {
    name: 'portal-history-fallback',
    configureServer(server) {
      server.middlewares.use((req, _res, next) => {
        if ((req.method === 'GET' || req.method === 'HEAD') && portalDevFallback(req.url)) {
          req.url = '/portal/index.html'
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
  const devPort = Number(env.VITE_DEV_PORT || 3000)
  // The in-browser mock exists only in the dev server and only on request (VITE_GATEX_MOCK=1).
  // `vite build` always compiles the flag to `false`, so the mock is removed from production bundles.
  const mock = command === 'serve' && env.VITE_GATEX_MOCK === '1'

  return {
    // The production build is served under a configurable context path (backend gatex.context_path, default
    // /gatex): it is built with this placeholder base, which the server replaces in the files when it starts
    // (backend/internal/web/context_path.go). The dev server runs at the root.
    base: command === 'build' ? '/__GATEX_BASE__/' : '/',
    plugins: [
      vue(),
      aistackDevAutoLogin({
        enabled: env.AISTACK_DEV_AUTO_LOGIN === '1',
        account: env.AISTACK_DEV_ACCOUNT ?? '',
        password: env.AISTACK_DEV_PASSWORD ?? '',
        backendOrigin: aistackBackendUrl
      }),
      portalHistoryFallback(),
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
        '/api': { target: backendUrl, changeOrigin: true },
        '/token/api/': { target: aistackBackendUrl, changeOrigin: true },
        '/v1': { target: backendUrl, changeOrigin: true },
        '/setup': { target: backendUrl, changeOrigin: true }
      }
    }
  }
})
