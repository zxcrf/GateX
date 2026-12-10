import type { MenuItem } from '@/navigation/menu'
import {
  defaultPortalConfig,
  getDevelopmentPortalConfig,
  getPortalConfig
} from './config'

export function gatexPortalPath(path: string, routePrefix = defaultPortalConfig.apps.gatex.routePrefix): string {
  return `${routePrefix}${path}`
}

// Portal 独立维护菜单顺序。新增 AIStack 分区或页面时直接插入对应位置，不修改 GateX 的 navigation/menu.ts。
export const portalMenu: MenuItem[] = [
  {
    key: 'overview',
    labelKey: 'nav.sectionOverview',
    icon: 'home',
    children: [
      {
        key: 'dashboard',
        labelKey: 'nav.dashboard',
        icon: 'dashboard',
        to: '/app/gatex/dashboard',
        toFor: [
          { roles: ['platform_admin'], to: '/app/gatex/platform/dashboard' },
          { roles: ['team_admin'], to: '/app/gatex/team/dashboard' }
        ],
        activeFor: ['/app/gatex/dashboard', '/app/gatex/team/dashboard', '/app/gatex/platform/dashboard']
      },
      { key: 'p-ops', labelKey: 'nav.platformOps', icon: 'monitorService', to: '/app/gatex/platform/ops', roles: ['platform_admin'] },
      { key: 'keys', labelKey: 'nav.keys', icon: 'key', to: '/app/gatex/keys', activeFor: ['/app/gatex/keys'] }
    ]
  },
  {
    key: 'models',
    labelKey: 'nav.sectionModels',
    icon: 'grid',
    children: [
      { key: 'catalog', labelKey: 'nav.modelCatalog', icon: 'appstore', to: '/app/gatex/catalog', notRoles: ['platform_admin'] },
      { key: 'p-accounts', labelKey: 'nav.platformAccounts', icon: 'api', to: '/app/gatex/platform/providers', roles: ['platform_admin'] },
      { key: 'p-models', labelKey: 'nav.modelCatalog', icon: 'appstore', to: '/app/gatex/platform/models', roles: ['platform_admin'] },
      // AIStack-INSERT: 在“模型服务”分组内插入 AIStack 的模型、推理等页面。
      { key: 'p-qos-queues', labelKey: 'nav.qosQueues', icon: 'cluster', to: '/app/gatex/platform/qos-queues', activeFor: ['/app/gatex/platform/qos-queues'], roles: ['platform_admin'] },
      { key: 'p-routing-policies', labelKey: 'nav.routingPolicies', icon: 'routingTable', to: '/app/gatex/platform/routing-policies', roles: ['platform_admin'] },
      { key: 'limits', labelKey: 'nav.limits', icon: 'clock', to: '/app/gatex/team/limits', activeFor: ['/app/gatex/team/limits'], roles: ['platform_admin'] }
    ]
  },
  {
    key: 'billing',
    labelKey: 'nav.sectionBilling',
    icon: 'chartBar',
    children: [
      {
        key: 'usage',
        labelKey: 'nav.usage',
        icon: 'history',
        to: '/app/gatex/usage',
        toFor: [
          { roles: ['platform_admin'], to: '/app/gatex/usage/all' },
          { roles: ['team_admin'], to: '/app/gatex/usage/team' }
        ],
        activeFor: ['/app/gatex/usage']
      },
      { key: 'bills', labelKey: 'nav.billing', icon: 'creditCard', to: '/app/gatex/billing', activeFor: ['/app/gatex/billing'] }
    ]
  },
  // 普通用户只用 AI 网关：AIStack 的分组只给平台管理员。
  {
    key: 'aistack-gpu-admin',
    labelKey: 'nav.aistackGpuAdmin',
    icon: 'serverNode',
    roles: ['platform_admin'],
    children: [
      { key: 'aistack-admin-gpu-instances', labelKey: 'nav.aistackGpuInstances', icon: 'serverNode', to: '/app/aistack/admin/gpu-instances', activeFor: ['/app/aistack/admin/gpu-instances'], roles: ['platform_admin'] },
      { key: 'aistack-admin-gpu-templates', labelKey: 'nav.aistackGpuTemplates', icon: 'appstore', to: '/app/aistack/admin/gpu-templates', activeFor: ['/app/aistack/admin/gpu-templates'], roles: ['platform_admin'] },
      { key: 'aistack-admin-gpu-storage', labelKey: 'nav.aistackGpuStorage', icon: 'databaseSeal', to: '/app/aistack/admin/gpu-storage', activeFor: ['/app/aistack/admin/gpu-storage'], roles: ['platform_admin'] },
      { key: 'aistack-admin-gpu-storage-types', labelKey: 'nav.aistackGpuStorageTypes', icon: 'cluster', to: '/app/aistack/admin/gpu-storage-types', activeFor: ['/app/aistack/admin/gpu-storage-types'], roles: ['platform_admin'] },
      { key: 'aistack-admin-gpu-ssh-keys', labelKey: 'nav.aistackGpuSshKeys', icon: 'key', to: '/app/aistack/admin/gpu-ssh-keys', activeFor: ['/app/aistack/admin/gpu-ssh-keys'], roles: ['platform_admin'] }
    ]
  },
  // AIStack-INSERT: 在“用量与计费”后插入新的业务分区。
  {
    key: 'aistack-inference',
    labelKey: 'nav.aistackInference',
    icon: 'cloudServer',
    roles: ['platform_admin'],
    children: [
      { key: 'aistack-model-library', labelKey: 'nav.aistackModelLibrary', icon: 'appstore', to: '/app/aistack/admin/model-library', activeFor: ['/app/aistack/admin/model-library'], roles: ['platform_admin'] },
      { key: 'aistack-model-deployments', labelKey: 'nav.aistackModelDeployments', icon: 'serverNode', to: '/app/aistack/admin/models', activeFor: ['/app/aistack/admin/models'], roles: ['platform_admin'] },
      { key: 'aistack-inference-backends', labelKey: 'nav.aistackInferenceBackends', icon: 'cloudServer', to: '/app/aistack/admin/inference-backends', activeFor: ['/app/aistack/admin/inference-backends'], roles: ['platform_admin'] },
      { key: 'aistack-cache-services', labelKey: 'nav.aistackCacheServices', icon: 'databaseSeal', to: '/app/aistack/admin/cache-services', activeFor: ['/app/aistack/admin/cache-services'], roles: ['platform_admin'] },
      { key: 'aistack-model-files', labelKey: 'nav.aistackModelFiles', icon: 'folder', to: '/app/aistack/admin/model-files', activeFor: ['/app/aistack/admin/model-files'], roles: ['platform_admin'] },
      { key: 'aistack-inference-pools', labelKey: 'nav.aistackInferencePools', icon: 'cluster', to: '/app/aistack/admin/inference-pools', activeFor: ['/app/aistack/admin/inference-pools'], roles: ['platform_admin'] },
      { key: 'aistack-inference-tuning', labelKey: 'nav.aistackInferenceTuning', icon: 'ranking', to: '/app/aistack/admin/inference-tuning', activeFor: ['/app/aistack/admin/inference-tuning'], roles: ['platform_admin'] }
    ]
  },
  {
    key: 'aistack-benchmark',
    labelKey: 'nav.aistackBenchmark',
    icon: 'barChart',
    roles: ['platform_admin'],
    children: [
      { key: 'aistack-benchmark-tasks', labelKey: 'nav.aistackBenchmarkTasks', icon: 'barChart', to: '/app/aistack/admin/models/benchmark', activeFor: ['/app/aistack/admin/models/benchmark'], roles: ['platform_admin'] },
      { key: 'aistack-model-evaluations', labelKey: 'nav.aistackModelEvaluations', icon: 'documentCheck', to: '/app/aistack/admin/models/evaluations', activeFor: ['/app/aistack/admin/models/evaluations'], roles: ['platform_admin'] },
      { key: 'aistack-benchmark-reports', labelKey: 'nav.aistackBenchmarkReports', icon: 'documentCheck', to: '/app/aistack/admin/models/benchmark-reports', activeFor: ['/app/aistack/admin/models/benchmark-reports'], roles: ['platform_admin'] },
      { key: 'aistack-model-endpoints', labelKey: 'nav.aistackModelEndpoints', icon: 'api', to: '/app/aistack/admin/models/benchmark-library/endpoints', activeFor: ['/app/aistack/admin/models/benchmark-library/endpoints'], roles: ['platform_admin'] },
      { key: 'aistack-datasets', labelKey: 'nav.aistackDatasets', icon: 'databaseSeal', to: '/app/aistack/admin/models/benchmark-library/datasets', activeFor: ['/app/aistack/admin/models/benchmark-library/datasets'], roles: ['platform_admin'] },
      { key: 'aistack-test-templates', labelKey: 'nav.aistackTestTemplates', icon: 'appstore', to: '/app/aistack/admin/models/benchmark-library/templates', activeFor: ['/app/aistack/admin/models/benchmark-library/templates'], roles: ['platform_admin'] },
      { key: 'aistack-tokenizers', labelKey: 'nav.aistackTokenizers', icon: 'appstore', to: '/app/aistack/admin/models/benchmark-library/tokenizers', activeFor: ['/app/aistack/admin/models/benchmark-library/tokenizers'], roles: ['platform_admin'] },
      { key: 'aistack-host-checks', labelKey: 'nav.aistackHostChecks', icon: 'documentCheck', to: '/app/aistack/admin/clusters/host-checks', activeFor: ['/app/aistack/admin/clusters/host-checks'], roles: ['platform_admin'] },
      { key: 'aistack-operator-tracing', labelKey: 'nav.aistackOperatorTracing', icon: 'history', to: '/app/aistack/admin/clusters/operator-tracing', activeFor: ['/app/aistack/admin/clusters/operator-tracing'], roles: ['platform_admin'] }
    ]
  },
  {
    key: 'aistack-resources',
    labelKey: 'nav.aistackResources',
    icon: 'cluster',
    roles: ['platform_admin'],
    children: [
      { key: 'aistack-clusters', labelKey: 'nav.aistackClusters', icon: 'cluster', to: '/app/aistack/admin/clusters', activeFor: ['/app/aistack/admin/clusters'], roles: ['platform_admin'] },
      { key: 'aistack-workers', labelKey: 'nav.aistackWorkers', icon: 'serverNode', to: '/app/aistack/admin/workers', activeFor: ['/app/aistack/admin/workers'], roles: ['platform_admin'] },
      { key: 'aistack-gpus', labelKey: 'nav.aistackGpus', icon: 'grid', to: '/app/aistack/admin/gpus', activeFor: ['/app/aistack/admin/gpus'], roles: ['platform_admin'] }
    ]
  },
  {
    key: 'team',
    labelKey: 'nav.sectionTeam',
    icon: 'users',
    roles: ['team_admin', 'platform_admin'],
    children: [
      {
        key: 'team-manage',
        labelKey: 'nav.teamManage',
        icon: 'group',
        to: '/app/gatex/team/teams',
        activeFor: ['/app/gatex/team/teams', '/app/gatex/team/members', '/app/gatex/team/member-limits'],
        roles: ['team_admin', 'platform_admin']
      },
      { key: 'model-grants', labelKey: 'nav.modelGrants', icon: 'shieldCheck', to: '/app/gatex/team/model-grants', roles: ['team_admin', 'platform_admin'] }
    ]
  },
  {
    key: 'system',
    labelKey: 'nav.sectionSystem',
    icon: 'cog',
    roles: ['platform_admin'],
    children: [
      { key: 'p-people', labelKey: 'nav.platformPeople', icon: 'human', to: '/app/gatex/platform/users', roles: ['platform_admin'] },
      { key: 'p-announcements', labelKey: 'nav.announcements', icon: 'bell', to: '/app/gatex/platform/announcements', roles: ['platform_admin'] },
      { key: 'p-audit', labelKey: 'nav.auditLog', icon: 'documentCheck', to: '/app/gatex/platform/audit', roles: ['platform_admin'] },
      { key: 'p-usage-audit', labelKey: 'nav.usageAudit', icon: 'shieldCheck', to: '/app/gatex/platform/usage-audit', roles: ['platform_admin'] },
      { key: 'p-system', labelKey: 'nav.platformSystem', icon: 'serverNode', to: '/app/gatex/platform/system', roles: ['platform_admin'] },
      { key: 'p-settings', labelKey: 'nav.platformSettings', icon: 'gear', to: '/app/gatex/platform/settings', roles: ['platform_admin'] },
      { key: 'p-higress-import', labelKey: 'nav.higressImport', icon: 'download', to: '/app/gatex/platform/higress-import', roles: ['platform_admin'] }
    ]
  }
]

export function createPortalMenu(config = getPortalConfig(), dev = import.meta.env.DEV): MenuItem[] {
  const development = dev ? getDevelopmentPortalConfig(config) : undefined
  const replacements = [
    [
      defaultPortalConfig.apps.gatex.routePrefix,
      development ? development.apps.gatex.routePrefix : config.apps.gatex.routePrefix
    ],
    [
      defaultPortalConfig.apps.aistack.routePrefix,
      development ? development.apps.aistack.routePrefix : config.apps.aistack.routePrefix
    ]
  ] as const
  if (replacements.every(([source, target]) => source === target)) return portalMenu

  const replacePrefix = (value: string) => {
    for (const [source, target] of replacements) {
      if (value === source || value.startsWith(`${source}/`)) {
        return `${target}${value.slice(source.length)}`
      }
    }
    return value
  }
  const mapItem = (item: MenuItem): MenuItem => ({
    ...item,
    ...(typeof item.to === 'string' ? { to: replacePrefix(item.to) } : {}),
    ...(item.toFor ? { toFor: item.toFor.map((target) => ({ ...target, to: typeof target.to === 'string' ? replacePrefix(target.to) : target.to })) } : {}),
    ...(item.activeFor ? { activeFor: item.activeFor.map(replacePrefix) } : {}),
    ...(item.children ? { children: item.children.map(mapItem) } : {})
  })
  return portalMenu.map(mapItem)
}
