import { getPortalConfig, type PortalAppConfig } from '@/portal/config'

export type MicroAppName = 'gatex' | 'aistack'

export function resolveMicroApp(app: MicroAppName = 'gatex', dev = import.meta.env.DEV) {
  const config: PortalAppConfig = getPortalConfig().apps[app]
  const devOverride =
    app === 'gatex'
      ? (import.meta.env.VITE_GATEX_DEV_ENTRY as string | undefined)
      : (import.meta.env.VITE_AISTACK_DEV_ENTRY as string | undefined)
  return {
    name: app,
    label: config.label,
    entry: dev ? (devOverride ?? config.devEntry) : config.prodEntry,
    basename: `${config.routePrefix}/`
  }
}
