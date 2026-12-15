import { isPortalPath } from './path'

export interface PortalAppConfig {
  label: string
  devEntry: string
  prodEntry: string
  /** 派生前缀字段：不再保存在 portal.config.json，由 env（开发）或 Go 生成（生产）补充；缺省回退默认值。 */
  routePrefix?: string
  /** 同上：API 前缀由 env/Go 生成。 */
  apiPrefix?: string
  /** 生产部署路径，例如 GateX /gatex、AIStack /token。 */
  contextPath?: string
  basePath?: string
  remotePath?: string
}

export interface PortalDevelopmentAppConfig {
  name: string
  entry: string
  routePrefix: string
  apiBaseURL: string
}

export interface PortalDevelopmentConfig {
  portal: {
    contextPath: string
  }
  apps: {
    gatex: PortalDevelopmentAppConfig
    aistack: PortalDevelopmentAppConfig
  }
}

export interface PortalConfig {
  portal: {
    title: string
    favicon: string
    /** Go 派生前缀模式下为 PORTAL_CONTEXT_PATH（如 /portal）；未启用时缺省。 */
    contextPath?: string
  }
  apps: {
    gatex: PortalAppConfig
    aistack: PortalAppConfig
  }
  development?: PortalDevelopmentConfig
}

export const defaultPortalConfig: PortalConfig = {
  portal: { title: 'AIStack', favicon: '/logo-aistack.png' },
  apps: {
    gatex: {
      label: 'GateX',
      devEntry: '/',
      prodEntry: '/gatex/',
      routePrefix: '/app/gatex',
      apiPrefix: '/api',
      contextPath: '/gatex'
    },
    aistack: {
      label: 'AIStack',
      devEntry: 'http://localhost:3002/app/aistack/micro.html',
      prodEntry: '/remotes/aistack/micro.html',
      routePrefix: '/app/aistack',
      apiPrefix: '/token/api',
      basePath: '/token',
      remotePath: '/remotes/aistack'
    }
  }
}

const CONFIG_KEY = '__PORTAL_CONFIG__'

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null
}

function isPortalAppConfig(value: unknown): boolean {
  return isRecord(value)
    && typeof value.label === 'string'
    && typeof value.devEntry === 'string'
    && typeof value.prodEntry === 'string'
    // routePrefix/apiPrefix 由 env（开发）或 Go 生成（生产）补充，静态 JSON 不再要求。
}

function hasPortalConfigShape(value: unknown): value is PortalConfig {
  if (!isRecord(value) || !isRecord(value.portal) || !isRecord(value.apps)) return false
  return typeof value.portal.title === 'string'
    && typeof value.portal.favicon === 'string'
    && isPortalAppConfig(value.apps.gatex)
    && isPortalAppConfig(value.apps.aistack)
}

function isDevelopmentAppConfig(value: unknown): value is PortalDevelopmentAppConfig {
  if (!isRecord(value)) return false
  return isUrlSafeName(value.name)
    && isPortalPath(value.entry)
    && value.entry !== '/'
    && isPortalPath(value.routePrefix)
    && value.routePrefix !== '/'
    && isPortalPath(value.apiBaseURL)
    && value.apiBaseURL !== '/'
}

function isDevelopmentConfig(value: unknown): value is PortalDevelopmentConfig {
  if (!isRecord(value) || !isRecord(value.portal) || !isRecord(value.apps)) return false
  return isPortalPath(value.portal.contextPath)
    && isDevelopmentAppConfig(value.apps.gatex)
    && isDevelopmentAppConfig(value.apps.aistack)
}

function isUrlSafeName(value: unknown): value is string {
  return typeof value === 'string' && /^[A-Za-z][A-Za-z0-9_-]*$/.test(value)
}

export function getDevelopmentPortalConfig(config: PortalConfig): PortalDevelopmentConfig {
  const development: unknown = config?.development
  if (!isDevelopmentConfig(development)) {
    throw new Error('Portal development config is missing or invalid')
  }
  return development
}

export function parsePortalConfig(value: unknown, _dev = import.meta.env.DEV): PortalConfig {
  if (!hasPortalConfigShape(value)) throw new Error('Invalid Portal config shape')
  // development 只在出现时校验；开发态路径由 env 派生，不再要求 JSON 写 development。
  if (value.development !== undefined) getDevelopmentPortalConfig(value)
  return value
}

export function getPortalConfig(): PortalConfig {
  const runtime = (window as unknown as Record<string, PortalConfig | undefined>)[CONFIG_KEY]
  return runtime ?? defaultPortalConfig
}

export async function loadPortalConfig(dev = import.meta.env.DEV): Promise<PortalConfig> {
  try {
    const response = await fetch(`${import.meta.env.BASE_URL}portal.config.json`, { cache: 'no-cache' })
    if (!response.ok) {
      if (dev) throw new Error('Portal development config is unavailable')
      return defaultPortalConfig
    }
    const config = parsePortalConfig(await response.json(), dev)
    ;(window as unknown as Record<string, PortalConfig>)[CONFIG_KEY] = config
    return config
  } catch (error) {
    if (dev) throw error
    return defaultPortalConfig
  }
}
