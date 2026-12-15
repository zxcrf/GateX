/** Error reasons for 调度策略 (/gatex/admin/routing-policies), merged into `apiError` by ./index.ts. */
export const routingPolicyApiErrors = {
  GATEX_ROUTING_POLICY_NOT_FOUND: '调度策略不存在或已被删除',
  GATEX_ROUTING_POLICY_CODE_TAKEN: '已有相同编码的调度策略',
  GATEX_ROUTING_POLICY_NAME_TAKEN: '已有相同名称的调度策略',
  GATEX_ROUTING_POLICY_IN_USE: '策略正被资源队列或预设模板引用，无法停用或删除',
  GATEX_ROUTING_POLICY_BUILTIN_LOCKED: '内置策略模板不可更改编码或删除',
  GATEX_ROUTING_DEFAULT_CANNOT_DISABLE: '全局默认策略不可停用或删除'
}

export default {
  create: '新建调度策略',
  edit: '编辑',
  delete: '删除',
  setDefault: '设为默认',
  empty: '还没有调度策略',
  filter: {
    keyword: '策略名称',
    keywordPlaceholder: '搜索策略名称 / 编码'
  },
  builtinTag: '内置',
  defaultTag: '默认',
  enabledLabel: '启用状态',
  statusOf: '{name} 启用状态',
  noRefs: '暂无引用',
  refKind: {
    queue: '队列',
    template: '模板'
  },
  inUseDetail: '该策略仍被以下对象引用：{refs}',
  col: {
    policy: '策略名称',
    mode: '选机模板',
    protections: '保护与增强',
    refs: '引用队列 / 模板',
    enabled: '状态',
    updated: '更新时间',
    actions: '操作'
  },
  mode: {
    default: {
      title: '默认亲和均衡',
      short: 'Default',
      desc: '先选优先级高的节点，同优先级保持会话缓存亲和并按负载率均衡；开启排队时单机满载自动软漂移。'
    },
    ttft: {
      title: '首字速度优先',
      short: 'TTFT',
      desc: '先选优先级高的节点，优先探测无样本或样本过期节点，同优先级按首字响应相近分带选优，带内按负载率均衡。'
    },
    tpot: {
      title: '吞吐速度优先',
      short: 'TPOT',
      desc: '先选优先级高的节点，优先探测无样本或样本过期节点，同优先级按单 Token 耗时相近分带选优，适合批量任务。'
    },
    weight: {
      title: '平滑权重分配',
      short: 'Weight',
      desc: '先选优先级高的节点，同优先级按账号权重（load_factor）平滑分配请求，并保留会话亲和容差。'
    }
  },
  badge: {
    ttftP99: '慢响应溢出',
    modelFallback: '故障兜底',
    vipFastPrefer: 'VIP 高速优先',
    vipFastHard: 'VIP 高速严格',
    sensitiveHard: '内网隔离',
    none: '无附加开关'
  },
  deleteTitle: '删除调度策略',
  deleteMessage: '调度策略「{name}」将被永久删除。确定继续吗？',
  deleteBlockedBuiltin: '内置模板不可删除',
  deleteBlockedDefault: '默认策略不可删除，请先将其他策略设为默认',
  deleteBlockedInUse: '该策略仍被资源队列或模板引用，无法删除',
  disableBlockedDefault: '默认策略不可停用，请先将其他策略设为默认',
  setDefaultTitle: '设为全局默认策略',
  setDefaultMessage: '「{name}」将成为未指定策略的队列与请求的默认调度策略（若未启用将同时启用）。确定继续吗？',
  toast: {
    created: '调度策略已创建',
    saved: '调度策略已保存',
    enabled: '调度策略已启用',
    disabled: '调度策略已停用',
    setDefault: '已设为全局默认策略',
    deleted: '调度策略已删除'
  },
  form: {
    createTitle: '新建调度策略',
    editTitle: '编辑调度策略 · {name}',
    basicSection: '基本信息',
    name: '策略名称',
    namePlaceholder: '例如 低延迟对话策略',
    code: '策略编码',
    codePlaceholder: '例如 chat-low-latency',
    codeHint: '以小写字母开头，可含小写字母、数字、_、-，2 到 64 位；内置策略不可改',
    description: '说明',
    descriptionPlaceholder: '简述适用场景与调度原则',
    isDefault: '创建后立即设为全局默认策略',
    sensitiveSection: '内网隔离（敏感保护）',
    sensitiveSectionHelp: '开启后，本策略下所有调度、慢响应溢出及故障兜底均强制限制在「内网」节点执行。',
    sensitiveHardFilter: '开启内网隔离',
    sensitiveHardDesc: '开启后，本策略下的常规调度、慢响应溢出与故障兜底均严格限制在「内网」部署的模型供应商，绝不向外部节点转发（后续接入敏感内容识别服务后可按命中条件精细控制）。',
    enabledCount: '已开启 {n} 项',
    vipFastTitle: 'VIP 高速节点',
    vipFastHelp: '开启后，在「资源队列 → 绑定 API Key」中标为 VIP 的密钥，将优先或限定路由至「模型供应商」中性能档位标为「高速」的节点（普通密钥不受影响）。',
    vipFastDesc: '仅对在「资源队列 → 绑定 API Key」中开启 VIP 的 API Key 生效，需先在「模型供应商」中将高端/低延迟节点的性能档位设为「高速」。普通请求不受影响。',
    vipFastTier: '启用 VIP 高速节点筛选',
    vipActionLabel: 'VIP 高速节点执行方式',
    vipAction: {
      prefer_only: '优先匹配',
      hard_filter: '严格排除'
    },
    vipPreferEffect: '优先使用高速供应商，高速满载或不可用时自动降级使用普通供应商。',
    vipHardEffect: '不满足高速条件的供应商将被直接排除，无可用高速节点时不再降级。',
    modeSection: '调度方式',
    modeSectionHelp: '决定同优先级内候选模型供应商的排序算法。四种方式均优先选择高优先级（数值更小）的健康节点。',
    paramsSection: '算法微调参数',
    paramsHint: '一般保持默认即可；仅在调优测速分带阈值或权重亲和容差时展开调整',
    tieEpsilonRatio: '分带容差比例（0 ~ 1）',
    tieEpsilonHint: 'TTFT/TPOT 相近节点视为同梯队按负载分流（默认 0.15）',
    staleProbeSec: '过期探测间隔（秒）',
    staleProbeHint: '超过该时长无样本的节点优先探测（默认 300 秒，最大 3600）',
    weightAffinityTolerance: '权重亲和容差',
    weightAffinityHint: '粘性会话允许偏离平滑权重的信用容差（0 ~ 1000，默认 10）',
    fallbackSection: '异常回退与溢出',
    fallbackSectionHelp: '当主用节点不可用、报错耗尽或首字变慢超阈值时的兜底与溢流规则（遵循上方的内网隔离限制）。',
    expandSettings: '展开设置',
    collapseSettings: '收起设置',
    isolationNote: '已启用内网隔离，溢出与兜底同样严格限制在内网节点，绝不外发。',
    modelFallbackTitle: '故障自动兜底',
    modelFallbackHelp: '开启后，当所有主用节点不可用、可重试错误耗尽或未启用排队时满载，将按序切入模型目录配置的同模型备源或跨模型回退。',
    modelFallbackDesc: '主用节点不可用、报错耗尽或未开排队时满载，按序尝试同模型备源或跨模型回退。',
    ttftP99Title: '慢响应自动溢出',
    ttftP99Help: '开启后，持续监测各主力渠道的首字响应耗时：单台变慢先避开；主力全部变慢超阈值时自动溢流到「模型目录 → 编辑模型 → 兜底策略」中配置的同模型弹性兜底渠道，冷却后自动探测恢复（与资源队列的「排队超时切备源」互补，无需满并发也会提前防慢）。',
    ttftP99Desc: '主用节点首字变慢超阈值时自动避开；全部变慢时自动溢流至模型目录配置的同模型「兜底备源」，冷却后探测恢复。',
    ttftP99CatalogLink: '去模型目录配置同模型兜底备源'
  },
  error: {
    nameRequired: '请输入策略名称',
    nameTooLong: '策略名称最多 100 个字符',
    codeRequired: '请输入策略编码',
    codeInvalid: '编码须以小写字母开头，仅含小写字母、数字、_ 或 -，2 到 64 位',
    descTooLong: '说明最多 500 个字符',
    tieEpsilonInvalid: '分带容差须大于 0 且小于 1',
    staleProbeInvalid: '过期探测间隔需为 1 到 3600 的整数',
    weightTolInvalid: '权重亲和容差需为 0 到 1000 的整数',
    server: '服务端未接受该字段的值'
  }
}
