export interface PortalAppConfig {
  label: string
  devEntry: string
  prodEntry: string
  /** Portal 内部路由前缀，例如 /app/gatex。变更属于路由契约，修改后需重新构建。 */
  routePrefix: string
  /** 该应用的 API 前缀，例如 /api、/token/api。 */
  apiPrefix: string
  /** 生产部署路径，例如 GateX /gatex、AIStack /token。 */
  contextPath?: string
  basePath?: string
  remotePath?: string
}

export interface PortalConfig {
  portal: {
    title: string
    favicon: string
  }
  apps: {
    gatex: PortalAppConfig
    aistack: PortalAppConfig
  }
}

export const defaultPortalConfig: PortalConfig = {
  portal: { title: '集成门户', favicon: '/logo-aistack.png' },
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

export function getPortalConfig(): PortalConfig {
  const runtime = (window as unknown as Record<string, PortalConfig | undefined>)[CONFIG_KEY]
  return runtime ?? defaultPortalConfig
}

export async function loadPortalConfig(): Promise<PortalConfig> {
  try {
    const response = await fetch(`${import.meta.env.BASE_URL}portal.config.json`, { cache: 'no-cache' })
    if (!response.ok) return defaultPortalConfig
    const config = (await response.json()) as PortalConfig
    ;(window as unknown as Record<string, PortalConfig>)[CONFIG_KEY] = config
    return config
  } catch {
    return defaultPortalConfig
  }
}
