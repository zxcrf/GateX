import { writeFileSync } from 'node:fs'
import { resolve } from 'path'
import { defineConfig, loadEnv } from 'vite'
import vue from '@vitejs/plugin-vue'
import { developmentOverridesFromEnv, loadDevelopmentPortalConfig } from './src/micro/devProxy'

function withTrailingSlash(path: string): string {
  return path.endsWith('/') ? path : `${path}/`
}

// UMD build of the GateX micro application, served by `vite preview` (no HMR). The Host dev server proxies
// /<routePrefix> traffic here and serves Portal page navigation itself.
export default defineConfig(({ mode, command }) => {
  const env = loadEnv(mode, process.cwd(), '')
  const development = loadDevelopmentPortalConfig(developmentOverridesFromEnv(env))
  const name = development.apps.gatex.name
  const previewPort = Number(env.VITE_GATEX_MICRO_PREVIEW_PORT || 3012)
  const outDir = resolve(__dirname, 'micro-gatex-dist')
  const mock = command === 'build' ? false : env.VITE_GATEX_MOCK === '1'

  return {
    base: withTrailingSlash(development.apps.gatex.routePrefix),
    plugins: [
      vue(),
      {
        name: 'gatex-micro-html',
        writeBundle(_options, bundle) {
          const js = Object.keys(bundle).find((file) => file.endsWith('.js')) ?? `${name}.js`
          const css = Object.keys(bundle).find((file) => file.endsWith('.css'))
          const html = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>GateX Micro</title>
    <link rel="icon" type="image/png" href="./logo-aistack.png" />
    ${css ? `<link rel="stylesheet" href="./${css}" />` : ''}
  </head>
  <body>
    <div id="app"></div>
    <script src="./${js}" entry></script>
  </body>
</html>
`
          writeFileSync(resolve(outDir, 'micro.html'), html)
        }
      }
    ],
    define: {
      __GATEX_MOCK__: JSON.stringify(mock),
      'process.env.NODE_ENV': JSON.stringify('production')
    },
    resolve: {
      alias: {
        '@': resolve(__dirname, 'src'),
        // 使用 vue-i18n 运行时版本，避免 CSP unsafe-eval 问题
        'vue-i18n': 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js'
      }
    },
    build: {
      outDir,
      emptyOutDir: true,
      lib: {
        entry: resolve(__dirname, 'src/main.ts'),
        name,
        formats: ['umd'],
        fileName: () => `${name}.js`
      },
      cssCodeSplit: false
    },
    preview: {
      host: '0.0.0.0',
      port: previewPort,
      strictPort: true
    }
  }
})
