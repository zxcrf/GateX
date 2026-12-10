import { describe, expect, it } from 'vitest'
import { menu, visibleMenu, type MenuItem } from '@/navigation/menu'
import { i18n } from '@/i18n'
import { createPortalMenu, portalMenu } from './menu'
import { defaultPortalConfig, type PortalConfig } from './config'

function flatten(items: MenuItem[]): MenuItem[] {
  return items.flatMap((item) => [item, ...(item.children ? flatten(item.children) : [])])
}

const expectedAIStackGroups = [
  {
    key: 'aistack-gpu-admin',
    labelKey: 'nav.aistackGpuAdmin',
    items: [
      ['aistack-admin-gpu-instances', 'nav.aistackGpuInstances', '/admin/gpu-instances'],
      ['aistack-admin-gpu-templates', 'nav.aistackGpuTemplates', '/admin/gpu-templates'],
      ['aistack-admin-gpu-storage', 'nav.aistackGpuStorage', '/admin/gpu-storage'],
      ['aistack-admin-gpu-storage-types', 'nav.aistackGpuStorageTypes', '/admin/gpu-storage-types'],
      ['aistack-admin-gpu-ssh-keys', 'nav.aistackGpuSshKeys', '/admin/gpu-ssh-keys']
    ]
  },
  {
    key: 'aistack-inference',
    labelKey: 'nav.aistackInference',
    items: [
      ['aistack-model-library', 'nav.aistackModelLibrary', '/admin/model-library'],
      ['aistack-model-deployments', 'nav.aistackModelDeployments', '/admin/models'],
      ['aistack-inference-backends', 'nav.aistackInferenceBackends', '/admin/inference-backends'],
      ['aistack-cache-services', 'nav.aistackCacheServices', '/admin/cache-services'],
      ['aistack-model-files', 'nav.aistackModelFiles', '/admin/model-files'],
      ['aistack-inference-pools', 'nav.aistackInferencePools', '/admin/inference-pools'],
      ['aistack-inference-tuning', 'nav.aistackInferenceTuning', '/admin/inference-tuning']
    ]
  },
  {
    key: 'aistack-benchmark',
    labelKey: 'nav.aistackBenchmark',
    items: [
      ['aistack-benchmark-tasks', 'nav.aistackBenchmarkTasks', '/admin/models/benchmark'],
      ['aistack-model-evaluations', 'nav.aistackModelEvaluations', '/admin/models/evaluations'],
      ['aistack-benchmark-reports', 'nav.aistackBenchmarkReports', '/admin/models/benchmark-reports'],
      ['aistack-model-endpoints', 'nav.aistackModelEndpoints', '/admin/models/benchmark-library/endpoints'],
      ['aistack-datasets', 'nav.aistackDatasets', '/admin/models/benchmark-library/datasets'],
      ['aistack-test-templates', 'nav.aistackTestTemplates', '/admin/models/benchmark-library/templates'],
      ['aistack-tokenizers', 'nav.aistackTokenizers', '/admin/models/benchmark-library/tokenizers'],
      ['aistack-host-checks', 'nav.aistackHostChecks', '/admin/clusters/host-checks'],
      ['aistack-operator-tracing', 'nav.aistackOperatorTracing', '/admin/clusters/operator-tracing']
    ]
  },
  {
    key: 'aistack-resources',
    labelKey: 'nav.aistackResources',
    items: [
      ['aistack-clusters', 'nav.aistackClusters', '/admin/clusters'],
      ['aistack-workers', 'nav.aistackWorkers', '/admin/workers'],
      ['aistack-gpus', 'nav.aistackGpus', '/admin/gpus']
    ]
  }
] as const

describe('Portal GateX menu', () => {
  it('keeps every GateX section and menu item', () => {
    const gatexSections = portalMenu.filter((item) => menu.some((candidate) => candidate.key === item.key))
    expect(gatexSections.map((item) => item.key)).toEqual(menu.map((item) => item.key))
    expect(flatten(gatexSections).map((item) => item.key)).toEqual(flatten(menu).map((item) => item.key))
  })

  it('maps role-specific destinations, active prefixes and metadata into the Portal namespace', () => {
    const dashboard = portalMenu[0]!.children!.find((item) => item.key === 'dashboard')!
    expect(dashboard.toFor?.find((item) => item.roles.includes('platform_admin'))?.to).toBe('/app/gatex/platform/dashboard')
    expect(dashboard.activeFor).toContain('/app/gatex/team/dashboard')

    const team = portalMenu.find((item) => item.key === 'team')!.children!.find((item) => item.key === 'team-manage')!
    expect(team.to).toBe('/app/gatex/team/teams')
    expect(team.activeFor).toEqual(['/app/gatex/team/teams', '/app/gatex/team/members', '/app/gatex/team/member-limits'])
    expect(team.roles).toEqual(['team_admin', 'platform_admin'])
  })

  it('uses non-default development prefixes for GateX and AIStack destinations', () => {
    const routePrefix = '/workspace/gx-dev'
    const config: PortalConfig = {
      ...defaultPortalConfig,
      development: {
        portal: { contextPath: '/dev-shell' },
        apps: {
          gatex: {
            name: 'qa-gx',
            entry: '/remote-gx/dev.micro.html',
            routePrefix,
            apiBaseURL: '/gateway/gx-dev/api/v7'
          },
          aistack: {
            name: 'qa-ai',
            entry: '/workspace/ai-dev/micro.html',
            routePrefix: '/workspace/ai-dev',
            apiBaseURL: '/workspace/ai-dev/api/v1'
          }
        }
      }
    }

    const configured = createPortalMenu(config, true)
    const dashboard = configured[0]!.children!.find((item) => item.key === 'dashboard')!
    expect(dashboard.to).toBe(`${routePrefix}/dashboard`)
    expect(dashboard.toFor?.find((item) => item.roles.includes('platform_admin'))?.to).toBe(`${routePrefix}/platform/dashboard`)
    expect(dashboard.activeFor).toEqual([
      `${routePrefix}/dashboard`,
      `${routePrefix}/team/dashboard`,
      `${routePrefix}/platform/dashboard`
    ])

    const team = configured.find((item) => item.key === 'team')!.children!.find((item) => item.key === 'team-manage')!
    expect(team.activeFor).toEqual([
      `${routePrefix}/team/teams`,
      `${routePrefix}/team/members`,
      `${routePrefix}/team/member-limits`
    ])
    const aistack = flatten(configured).find((item) => item.key === 'aistack-model-library')
    expect(aistack?.to).toBe('/workspace/ai-dev/admin/model-library')
    expect(aistack?.activeFor).toEqual(['/workspace/ai-dev/admin/model-library'])
    expect(portalMenu[0]!.children![0]!.to).toBe('/app/gatex/dashboard')
  })

  it('keeps role-based visibility on injected menus', () => {
    const memberItems = visibleMenu(portalMenu, ['team_member'])
    expect(flatten(memberItems).some((item) => item.key === 'p-settings')).toBe(false)
    const adminItems = visibleMenu(portalMenu, ['platform_admin'])
    expect(flatten(adminItems).some((item) => item.key === 'p-settings')).toBe(true)
  })
})

describe('Portal AIStack admin menu', () => {
  it('contains exactly the four visible AIStack groups with complete prefixed destinations', () => {
    const groups = portalMenu.filter((item) => item.key.startsWith('aistack-'))
    // GPU 服务紧随“用量与计费”，因此排在其他 AIStack 分组之前。
    expect(groups.map((item) => item.key)).toEqual([
      'aistack-gpu-admin',
      'aistack-inference',
      'aistack-benchmark',
      'aistack-resources'
    ])

    for (const expected of expectedAIStackGroups) {
      const group = groups.find((item) => item.key === expected.key)!
      expect(group.labelKey).toBe(expected.labelKey)
      expect(group.roles).toEqual(['platform_admin'])
      expect(i18n.global.te(group.labelKey)).toBe(true)
      expect(group.children).toHaveLength(expected.items.length)

      for (const [key, labelKey, path] of expected.items) {
        const item = group.children?.find((candidate) => candidate.key === key)
        const to = `/app/aistack${path}`
        expect(item, key).toMatchObject({
          labelKey,
          to,
          activeFor: [to]
        })
        expect(item?.roles).toEqual(['platform_admin'])
        expect(item?.to?.toString()).toMatch(/^\/app\/aistack\//)
        expect(i18n.global.te(labelKey)).toBe(true)
      }
    }
  })

  it('shows AIStack only to platform admins', () => {
    const aistackWithTo = (items: MenuItem[]) => items.filter((item) => item.to && String(item.to).startsWith('/app/aistack/'))
    expect(aistackWithTo(flatten(visibleMenu(portalMenu, ['platform_admin'])))).toHaveLength(24)
    expect(aistackWithTo(flatten(visibleMenu(portalMenu, ['team_admin'])))).toHaveLength(0)
    expect(aistackWithTo(flatten(visibleMenu(portalMenu, ['team_member'])))).toHaveLength(0)
  })
})
