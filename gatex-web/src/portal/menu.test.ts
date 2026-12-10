import { describe, expect, it } from 'vitest'
import { menu, visibleMenu, type MenuItem } from '@/navigation/menu'
import { i18n } from '@/i18n'
import { portalMenu } from './menu'

function flatten(items: MenuItem[]): MenuItem[] {
  return items.flatMap((item) => [item, ...(item.children ? flatten(item.children) : [])])
}

const expectedAIStackGroups = [
  {
    key: 'aistack-gpu',
    labelKey: 'nav.aistackGpuWorkspace',
    items: [
      ['aistack-training', 'nav.aistackTraining', '/training'],
      ['aistack-gpu-instances', 'nav.aistackGpuInstances', '/gpu-instances'],
      ['aistack-gpu-templates', 'nav.aistackGpuTemplates', '/gpu-templates'],
      ['aistack-gpu-storage', 'nav.aistackGpuStorage', '/gpu-storage'],
      ['aistack-gpu-ssh-keys', 'nav.aistackGpuSshKeys', '/gpu-ssh-keys']
    ]
  },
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
      'aistack-gpu',
      'aistack-gpu-admin',
      'aistack-inference',
      'aistack-benchmark',
      'aistack-resources'
    ])

    for (const expected of expectedAIStackGroups) {
      const group = groups.find((item) => item.key === expected.key)!
      const memberGpuGroup = expected.key === 'aistack-gpu'
      expect(group.labelKey).toBe(expected.labelKey)
      expect(group.roles ?? []).toEqual(memberGpuGroup ? [] : ['platform_admin'])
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
        expect(item?.roles ?? []).toEqual(memberGpuGroup ? [] : ['platform_admin'])
        expect(item?.to?.toString()).toMatch(/^\/app\/aistack\//)
        expect(i18n.global.te(labelKey)).toBe(true)
      }
    }
  })

  it('gives members the workspace GPU menu and platform admins the admin GPU menu', () => {
    const adminItems = flatten(visibleMenu(portalMenu, ['platform_admin']))
    const memberItems = flatten(visibleMenu(portalMenu, ['team_member']))
    const aistackWithTo = (items: MenuItem[]) => items.filter((item) => item.to && String(item.to).startsWith('/app/aistack/'))
    expect(aistackWithTo(adminItems)).toHaveLength(24)
    expect(aistackWithTo(memberItems)).toHaveLength(5)
    expect(memberItems.some((item) => item.key === 'aistack-training')).toBe(true)
    expect(memberItems.some((item) => item.key.startsWith('aistack-admin-gpu-'))).toBe(false)
    expect(memberItems.some((item) => item.key === 'aistack-inference-tuning')).toBe(false)
  })
})
