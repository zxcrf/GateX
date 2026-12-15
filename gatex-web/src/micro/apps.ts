import {
  getDevelopmentPortalConfig,
  getPortalConfig,
  type PortalAppConfig
} from '@/portal/config'

export type MicroAppName = 'gatex' | 'aistack'

export interface MicroAppRegistration {
  name: string
  label: string
  entry: string
  basename: string
  apiBaseURL?: string
}

export function resolveMicroApp(app: MicroAppName = 'gatex', dev = import.meta.env.DEV): MicroAppRegistration {
  const portalConfig = getPortalConfig()
  const config: PortalAppConfig = portalConfig.apps[app]
  if (dev) {
    const development = getDevelopmentPortalConfig(portalConfig).apps[app]
    return {
      name: development.name,
      label: config.label,
      entry: development.entry,
      basename: `${development.routePrefix}/`,
      apiBaseURL: development.apiBaseURL
    }
  }
  const derived = portalConfig.portal.contextPath !== undefined
  return {
    name: app,
    label: config.label,
    entry: config.prodEntry,
    basename: `${config.routePrefix}/`,
    // 派生前缀模式下 Go 生成的 apiPrefix 已带 /portal/{gatex,aistack}/api，
    // 这里补 /v1 作为 micro 的运行时 API base；未启用派生时保持微应用自带 BASE_URL。
    ...(derived ? { apiBaseURL: `${config.apiPrefix}/v1` } : {})
  }
}
