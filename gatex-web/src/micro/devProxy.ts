import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import {
  parsePortalConfig,
  type PortalConfig,
  type PortalDevelopmentConfig
} from '../portal/config'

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

export type DevRequestTarget = 'api' | 'micro' | 'portal-page' | 'none'

const CONFIG_PATH = resolve(process.cwd(), 'public/portal.config.json')

export function loadPortalConfigForDevelopment(): PortalConfig {
  const raw = readFileSync(CONFIG_PATH, 'utf8')
  return parsePortalConfig(JSON.parse(raw), true)
}

export function loadDevelopmentPortalConfig(): PortalDevelopmentConfig {
  return loadPortalConfigForDevelopment().development!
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
