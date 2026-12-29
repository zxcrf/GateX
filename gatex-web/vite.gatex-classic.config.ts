import { writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

const BASE_PLACEHOLDER = '/__GATEX_BASE__/'
const outDir = resolve(__dirname, '../backend/internal/web/gatexdist')

// Production Classic UMD build of the GateX app (index.html) embedded alongside the Portal build.
// Building GateX as a Classic script avoids qiankun 3's ESM sandbox multi-importmap capability check,
// which fails on Chrome 109 and Firefox 115 ESR. Run after `vite build` (emptyOutDir: false).
export default defineConfig({
  base: BASE_PLACEHOLDER,
  plugins: [
    vue(),
    {
      name: 'gatex-classic-html',
      writeBundle(_options, bundle) {
        const items = Object.values(bundle)
        const js = items.find((item) => item.type === 'chunk' && item.isEntry)?.fileName
        if (!js) {
          throw new Error('gatex-classic-html: entry JS chunk not found in bundle')
        }
        const cssFiles = items
          .filter((item) => item.type === 'asset' && item.fileName.endsWith('.css'))
          .map((item) => item.fileName)
        if (cssFiles.length === 0) {
          throw new Error('gatex-classic-html: no CSS asset found in bundle')
        }
        const stylesheets = cssFiles
          .map((css) => `    <link rel="stylesheet" href="${BASE_PLACEHOLDER}${css}" />`)
          .join('\n')
        const html = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <link rel="icon" type="image/png" href="${BASE_PLACEHOLDER}logo-aistack.png" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>AIStack</title>
${stylesheets}
  </head>
  <body>
    <div id="app"></div>
    <script src="${BASE_PLACEHOLDER}${js}" entry></script>
  </body>
</html>
`
        writeFileSync(resolve(outDir, 'index.html'), html)
      }
    }
  ],
  define: {
    __GATEX_MOCK__: JSON.stringify(false),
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
    emptyOutDir: false,
    copyPublicDir: false,
    target: ['es2020', 'chrome109', 'firefox115'],
    cssCodeSplit: false,
    lib: {
      entry: resolve(__dirname, 'src/main.ts'),
      name: 'gatex',
      formats: ['umd']
    },
    rollupOptions: {
      output: {
        // Hyphen + 8-char hash matches backend/internal/web/static_cache.go immutable caching.
        entryFileNames: 'assets/main-[hash].js',
        assetFileNames: 'assets/[name]-[hash][extname]'
      }
    }
  }
})
