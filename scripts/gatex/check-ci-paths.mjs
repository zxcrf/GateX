#!/usr/bin/env node
// Proves that the CI workflows' path filters fire for the changes that can break them, and skip the ones that cannot
// (no dependencies; GitHub glob subset: * and **, and ! to exclude, where the last matching pattern wins).
//   gatex-web-ci.yml: fires for changes that can break the dual-SPA pipeline, notably upstream-only edits under frontend/.
//   backend-ci.yml, security-scan.yml: fire for everything but documentation (Markdown, docs/, openspec/), except
//   docs/legal/, whose compliance documents the console imports at build time.
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')

const globToRe = (g) =>
  new RegExp('^' + g.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*\*/g, '\0').replace(/\*/g, '[^/]*').replace(/\0/g, '.*') + '$')

// GitHub: a path runs the workflow when the last pattern that matches it is not a ! pattern.
const fires = (globs, p) => {
  let hit = false
  for (const g of globs) {
    if (g.startsWith('!')) { if (globToRe(g.slice(1)).test(p)) hit = false }
    else if (globToRe(g).test(p)) hit = true
  }
  return hit
}

const DOCS = [
  'README.md', 'README_CN.md', 'docs/gatex/followups.md', 'docs/gatex/upgrade/UPGRADE-a-to-b.md',
  'docs/screenshots/x.png', 'openspec/changes/x/proposal.md', 'openspec/config.yaml', 'deploy/k8s/README.md',
  'backend/migrations/README.md', 'frontend/src/router/README.md', 'skills/sub2api-admin/SKILL.md',
]
const CODE = [
  'backend/internal/service/auth_service.go', 'backend/go.mod', 'frontend/src/views/user/KeysView.vue',
  'frontend/pnpm-lock.yaml', 'gatex-web/package.json', 'Makefile', 'Dockerfile', 'deploy/k8s/upgrade.sh',
  'deploy/tests/docker-compose-simple-mode-env-test.sh', 'scripts/gatex/check-ci-paths.mjs',
  '.github/workflows/backend-ci.yml', '.github/audit-exceptions.yml', 'tools/check_pnpm_audit_exceptions.py',
  'docs/legal/admin-compliance.zh.md', 'docs/legal/admin-compliance.en.md',
]

const CHECKS = {
  '.github/workflows/gatex-web-ci.yml': {
    fire: [
      'frontend/src/router/index.ts', 'frontend/package.json', 'frontend/vite.config.ts', 'frontend/index.html',
      'Makefile', 'Dockerfile', 'deploy/Dockerfile', '.github/workflows/k8s-release.yml',
      'backend/internal/web/gatex_routes.go', 'backend/internal/web/embed_on.go', 'backend/cmd/server/main.go',
      'scripts/gatex/check-route-drift.mjs', 'gatex-web/src/router/routes.ts', 'gatex-web/package.json',
      '.github/workflows/gatex-web-ci.yml',
    ],
    skip: ['frontend/src/views/user/KeysView.vue', 'README.md', 'backend/internal/service/auth_service.go'],
  },
  '.github/workflows/backend-ci.yml': { fire: CODE, skip: DOCS },
  '.github/workflows/security-scan.yml': { fire: CODE, skip: DOCS },
}

let bad = 0
for (const [wf, { fire, skip }] of Object.entries(CHECKS)) {
  const src = readFileSync(resolve(root, wf), 'utf8')
  const paths = (event) => {
    const m = new RegExp(`^  ${event}:\\n    paths:\\n((?:      - .*\\n)+)`, 'm').exec(src)
    if (!m) { console.error(`${wf}: no paths filter under on.${event}`); process.exit(1) }
    return [...m[1].matchAll(/- '([^']+)'/g)].map((x) => x[1])
  }
  const push = paths('push'), pr = paths('pull_request')
  console.log(wf)
  if (JSON.stringify(push) !== JSON.stringify(pr)) { console.error('  push and pull_request path filters differ'); bad++ }
  for (const [list, want] of [[fire, true], [skip, false]]) {
    for (const p of list) {
      const hit = fires(push, p)
      console.log(`  ${hit === want ? 'ok  ' : 'FAIL'} ${hit ? 'runs ' : 'skips'} ${p}`)
      if (hit !== want) bad++
    }
  }
}
if (bad) { console.error(`check-ci-paths: ${bad} problem(s)`); process.exit(1) }
console.log('check-ci-paths: ok')
