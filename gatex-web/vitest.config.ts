import { defineConfig } from 'vitest/config'
import { resolve } from 'path'
import { readFileSync } from 'fs'
import vue from '@vitejs/plugin-vue'

// GATEX-HOOK: vitest's `--changed` dependency walk strips `?raw` and then parses that file as JS, which
// fails on Markdown; loading .md as a module keeps the affected-test graph buildable.
const mdAsModule = {
  name: 'gatex-md-as-module',
  enforce: 'pre' as const,
  load(id: string) {
    if (id.endsWith('.md')) return `export default ${JSON.stringify(readFileSync(id, 'utf8'))}`
  }
}

export default defineConfig({
  plugins: [mdAsModule, vue()],
  // Tests install the mock explicitly (installMock); main.ts is never loaded.
  define: { __GATEX_MOCK__: 'false' },
  resolve: {
    alias: {
      '@': resolve(__dirname, 'src'),
      'vue-i18n': 'vue-i18n/dist/vue-i18n.runtime.esm-bundler.js'
    }
  },
  test: {
    globals: true,
    environment: 'jsdom',
    setupFiles: ['./src/components/base/__tests__/setup.ts'],
    include: ['src/**/*.{test,spec}.ts']
  }
})
