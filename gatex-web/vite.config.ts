import { defineConfig, loadEnv } from 'vite'
import vue from '@vitejs/plugin-vue'
import { resolve } from 'path'

export default defineConfig(({ mode, command }) => {
  const env = loadEnv(mode, process.cwd(), '')
  // `pnpm dev` talks to a real backend through the proxy below (same-origin /api/v1 in the browser).
  const backendUrl = env.VITE_DEV_PROXY_TARGET || 'http://localhost:8080'
  const devPort = Number(env.VITE_DEV_PORT || 3000)
  // The in-browser mock exists only in the dev server and only on request (VITE_GATEX_MOCK=1).
  // `vite build` always compiles the flag to `false`, so the mock is removed from production bundles.
  const mock = command === 'serve' && env.VITE_GATEX_MOCK === '1'

  return {
    // The production build is served under a configurable context path (backend gatex.context_path, default
    // /gatex): it is built with this placeholder base, which the server replaces in the files when it starts
    // (backend/internal/web/context_path.go). The dev server runs at the root.
    base: command === 'build' ? '/__GATEX_BASE__/' : '/',
    plugins: [vue()],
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
      emptyOutDir: true
    },
    server: {
      host: '0.0.0.0',
      port: devPort,
      // The compliance statement is the repository's own document (docs/legal), imported as text.
      fs: { allow: [resolve(__dirname), resolve(__dirname, '..', 'docs', 'legal')] },
      proxy: {
        '/api': { target: backendUrl, changeOrigin: true },
        '/v1': { target: backendUrl, changeOrigin: true },
        '/setup': { target: backendUrl, changeOrigin: true }
      }
    }
  }
})
