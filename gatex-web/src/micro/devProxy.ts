import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import {
  parsePortalConfig,
  type PortalConfig,
  type PortalDevelopmentConfig
} from '../portal/config'
import { joinPortalPath } from '../portal/path'

export interface DevelopmentMicroRouting {
  entry: string
  routePrefix: string
  apiBaseURL: string
}

export interface DevelopmentRouting {
  contextPath: string
  routePrefix: string
  apiBaseURL: string
  aistack?: DevelopmentMicroRouting
}

export interface DevPathOverrides {
  gatex: string
  portal: string
  aistack: string
}

export type DevRequestTarget = 'api' | 'micro' | 'portal-page' | 'none'

const CONFIG_PATH = resolve(process.cwd(), 'public/portal.config.json')

export function loadPortalConfigForDevelopment(): PortalConfig {
  const raw = readFileSync(CONFIG_PATH, 'utf8')
  return parsePortalConfig(JSON.parse(raw), true)
}

// 开发态路径真源：三个 env 派生（缺省 /gatex、/portal、/aistack），不再依赖 portal.config.json 的 development。
const DEFAULT_DEV_OVERRIDES: DevPathOverrides = {
  gatex: '/gatex',
  portal: '/portal',
  aistack: '/aistack'
}

export function developmentOverridesFromEnv(
  env: Record<string, string | undefined>
): DevPathOverrides {
  return {
    portal: normalizePathOverride(env.PORTAL_CONTEXT_PATH, DEFAULT_DEV_OVERRIDES.portal),
    gatex: normalizePathOverride(env.GATEX_CONTEXT_PATH, DEFAULT_DEV_OVERRIDES.gatex),
    aistack: normalizePathOverride(env.AISTACK_CONTEXT_PATH, DEFAULT_DEV_OVERRIDES.aistack)
  }
}

function normalizePathOverride(value: string | undefined, fallback: string): string {
  const v = (value ?? '').trim()
  if (!v) return fallback
  return v.startsWith('/') ? v.replace(/\/+$/, '') || '/' : `/${v.replace(/\/+$/, '')}`
}

const DEFAULT_DEV_BASE: PortalDevelopmentConfig = {
  portal: { contextPath: '/portal' },
  apps: {
    gatex: { name: 'gatex', entry: '/portal/gatex/micro.html', routePrefix: '/portal/gatex', apiBaseURL: '/portal/gatex/api/v1' },
    aistack: { name: 'aistack', entry: '/portal/aistack/micro.html', routePrefix: '/portal/aistack', apiBaseURL: '/portal/aistack/api/v1' }
  }
}

export function deriveDevelopmentConfig(
  base: PortalDevelopmentConfig,
  overrides: DevPathOverrides
): PortalDevelopmentConfig {
  const gatexRoute = joinPortalPath(overrides.portal, overrides.gatex)
  const aistackRoute = joinPortalPath(overrides.portal, overrides.aistack)
  return {
    portal: { contextPath: overrides.portal },
    apps: {
      gatex: {
        name: base.apps.gatex.name,
        entry: `${gatexRoute}/micro.html`,
        routePrefix: gatexRoute,
        apiBaseURL: `${gatexRoute}/api/v1`
      },
      aistack: {
        name: base.apps.aistack.name,
        entry: `${aistackRoute}/micro.html`,
        routePrefix: aistackRoute,
        apiBaseURL: `${aistackRoute}/api/v1`
      }
    }
  }
}

export function loadDevelopmentPortalConfig(
  overrides?: DevPathOverrides
): PortalDevelopmentConfig {
  return deriveDevelopmentConfig(DEFAULT_DEV_BASE, overrides ?? DEFAULT_DEV_OVERRIDES)
}

export function classifyDevRequest(routing: DevelopmentRouting, url?: string, accept = ''): DevRequestTarget {
  if (!url) return 'none'
  const path = url.split(/[?#]/)[0]
  const isHtmlNavigation = accept.includes('text/html') || accept.includes('*/*')

  if (path === routing.contextPath || path === `${routing.contextPath}/`) {
    return isHtmlNavigation ? 'portal-page' : 'none'
  }
  const gatex = classifyMicroRoute(routing.routePrefix, routing.apiBaseURL, path, isHtmlNavigation)
  if (gatex) return gatex
  if (routing.aistack) {
    const aistack = classifyMicroRoute(
      routing.aistack.routePrefix,
      routing.aistack.apiBaseURL,
      path,
      isHtmlNavigation
    )
    if (aistack) return aistack
  }
  return 'none'
}

function classifyMicroRoute(
  routePrefix: string,
  apiBaseURL: string,
  path: string,
  isHtmlNavigation: boolean
): DevRequestTarget | undefined {
  if (path === apiBaseURL || path.startsWith(`${apiBaseURL}/`)) return 'api'
  if (path === `${routePrefix}/micro.html`) return 'micro'
  if (path === routePrefix || path.startsWith(`${routePrefix}/`)) {
    if (isHtmlNavigation && !isMicroResourcePath(path, routePrefix)) return 'portal-page'
    return 'micro'
  }
  return undefined
}

function isMicroResourcePath(path: string, routePrefix: string): boolean {
  const relative = path.startsWith(routePrefix) ? path.slice(routePrefix.length) : path
  return relative.startsWith('/assets/')
    || /\.(?:m?js|css|png|jpe?g|gif|svg|webp|ico|woff2?|ttf|eot|json|map|wasm)(?:$|[?#])/.test(relative)
}

export interface DevProxyRule {
  target: string
  changeOrigin: boolean
  rewrite?: (path: string) => string
}

function replacePrefix(path: string, source: string, target: string): string {
  if (path === source) return target
  return path.startsWith(source) ? `${target}${path.slice(source.length)}` : path
}

export function gatexDevProxyRules(
  routing: DevelopmentRouting,
  backendTarget: string,
  microTarget: string
): Record<string, DevProxyRule> {
  return {
    [routing.apiBaseURL]: {
      target: backendTarget,
      changeOrigin: true,
      rewrite: (path) => replacePrefix(path, routing.routePrefix, '')
    },
    [`${routing.routePrefix}/`]: {
      target: microTarget,
      changeOrigin: true
    }
  }
}

export function aistackDevProxyRules(
  routing: DevelopmentMicroRouting,
  upstreamDevEntry: string,
  standaloneBasePath: string,
  backendTarget: string
): Record<string, DevProxyRule> {
  const upstream = new URL(upstreamDevEntry)
  if (!['http:', 'https:'].includes(upstream.protocol) || !upstream.pathname.endsWith('/micro.html')) {
    throw new Error('AIStack development upstream devEntry must be an HTTP micro.html URL')
  }
  if (!standaloneBasePath.startsWith('/')) throw new Error('AIStack standalone basePath is missing or invalid')
  const upstreamMicroBase = upstream.pathname.slice(0, -'/micro.html'.length)

  return {
    [routing.apiBaseURL]: {
      target: backendTarget,
      changeOrigin: true,
      rewrite: (path) => replacePrefix(path, routing.routePrefix, standaloneBasePath)
    },
    [`${routing.routePrefix}/`]: {
      target: upstream.origin,
      changeOrigin: true,
      rewrite: (path) => replacePrefix(path, routing.routePrefix, upstreamMicroBase)
    }
  }
}
