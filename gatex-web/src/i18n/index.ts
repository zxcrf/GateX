import { createI18n } from 'vue-i18n'
import catalogAdmin, { catalogApiErrors } from './catalog-zh-CN'
import guard, { guardApiErrors } from './guard-zh-CN'
import modelGrants from './modelGrants-zh-CN'
import routing from './routing-zh-CN'
import usageAll from './usageAll-zh-CN'
import zhCN from './zh-CN'

export const i18n = createI18n({
  legacy: false,
  locale: 'zh-CN',
  fallbackLocale: 'zh-CN',
  messages: {
    'zh-CN': {
      ...zhCN,
      apiError: { ...zhCN.apiError, ...catalogApiErrors, ...guardApiErrors },
      routing,
      catalogAdmin,
      modelGrants,
      usageAll,
      ...guard
    }
  }
})
