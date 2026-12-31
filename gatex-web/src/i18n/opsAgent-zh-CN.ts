/**
 * 平台运维智能体（/platform/ops-agent）中文文案。挂在 i18n 根命名空间 `opsAgent` 下（./index.ts 注册）。
 */
export default {
  loading: '正在加载运维智能体...',
  disabledTitle: '平台运维智能体已关闭',
  disabledDesc: '运维智能体当前处于关闭状态，可由平台管理员通过服务端开关重新启用。',
  retry: '重新检测',
  loadFailed: '无法加载运维智能体：{message}',
  unauthorized: '当前平台管理员凭证已失效或过期，请刷新页面后重试。',
  forbidden: '仅平台管理员（platform_admin）可使用运维智能体。',
  modelLabel: '模型',
  modelPlaceholder: '选择模型',
  selectKeyFirst: '请先选择 API 密钥',
  keyLabel: 'API 密钥',
  keyPlaceholder: '选择 API 密钥',
  createKey: '创建 API 密钥',
  contextWindow: '上下文 {window}',
  missingModel: '当前没有可用的对话模型，请先在模型管理中发布并授权 chat 模型。',
  goModels: '前往模型管理',
  missingKey:
    '当前账号没有可用的 API 密钥。运维智能体仅支持「启用、未过期、已绑定有效分组且未设置 IP 白/黑名单」的密钥，请前往 API 密钥页面创建或调整。',
  goKeys: '前往 API 密钥',
  disabledReason: '当前服务未启用'
}
