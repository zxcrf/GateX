import { createI18n } from 'vue-i18n'
import autoRouter, { autoRouterApiErrors } from './autoRouter-zh-CN'
import catalogAdmin, { catalogApiErrors } from './catalog-zh-CN'
import callTrace, { callTraceApiErrors } from './callTrace-zh-CN'
import canonicalize from './canonicalize-zh-CN'
import finops from './finops-zh-CN'
import higress from './higress-zh-CN'
import modelGrants from './modelGrants-zh-CN'
import pivot from './pivot-zh-CN'
import qos, { qosApiErrors } from './qos-zh-CN'
import routing from './routing-zh-CN'
import routingPolicies, { routingPolicyApiErrors } from './routingPolicies-zh-CN'
import usageAll from './usageAll-zh-CN'
import zhCN from './zh-CN'

export const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  fallbackLocale: 'zh-CN',
  messages: {
    'zh-CN': {
      ...zhCN,
      apiError: { ...zhCN.apiError, ...catalogApiErrors, ...routingPolicyApiErrors, ...qosApiErrors, ...callTraceApiErrors, ...autoRouterApiErrors },
      callTrace,
      canonicalize,
      routing,
      routingPolicies,
      autoRouter,
      qos,
      catalogAdmin,
      modelGrants,
      usageAll,
      pivot,
      higress,
      finops
    }
  }
})
