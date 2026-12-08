#!/usr/bin/env node
// Proves that .github/workflows/gatex-web-ci.yml triggers (push AND pull_request) fire for changes that can break
// the dual-SPA pipeline, notably upstream-only edits under frontend/ (no dependencies; GitHub glob subset: * and **).
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const wf = '.github/workflows/gatex-web-ci.yml'
const src = readFileSync(resolve(root, wf), 'utf8')

const globToRe = (g) =>
  new RegExp('^' + g.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*\*/g, '\0').replace(/\*/g, '[^/]*').replace(/\0/g, '.*') + '$')

function paths(event) {
  const m = new RegExp(`^  ${event}:\\n    paths:\\n((?:      - .*\\n)+)`, 'm').exec(src)
  if (!m) { console.error(`${wf}: no paths filter under on.${event}`); process.exit(1) }
  return [...m[1].matchAll(/- '([^']+)'/g)].map((x) => x[1])
}
const push = paths('push'), pr = paths('pull_request')
let bad = 0
if (JSON.stringify(push) !== JSON.stringify(pr)) { console.error('push and pull_request path filters differ'); bad++ }

const MUST_MATCH = [
  'frontend/src/router/index.ts', 'frontend/package.json', 'frontend/vite.config.ts', 'frontend/index.html',
  'Makefile', 'Dockerfile', 'deploy/Dockerfile', '.github/workflows/k8s-release.yml',
  'backend/internal/web/gatex_routes.go', 'backend/internal/web/embed_on.go', 'backend/cmd/server/main.go',
  'scripts/gatex/check-route-drift.mjs', 'gatex-web/src/router/routes.ts', 'gatex-web/package.json', wf,
]
const MUST_NOT_MATCH = ['frontend/src/views/user/KeysView.vue', 'README.md', 'backend/internal/service/auth_service.go']
for (const [list, want] of [[MUST_MATCH, true], [MUST_NOT_MATCH, false]]) {
  for (const p of list) {
    const hit = push.some((g) => globToRe(g).test(p))
    console.log(`  ${hit === want ? 'ok  ' : 'FAIL'} ${hit ? 'matched    ' : 'not matched'} ${p}`)
    if (hit !== want) bad++
  }
}
if (bad) { console.error(`check-ci-paths: ${bad} problem(s)`); process.exit(1) }
console.log('check-ci-paths: ok')
