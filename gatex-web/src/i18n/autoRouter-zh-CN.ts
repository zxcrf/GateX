/** Error reasons for 智能路由 (/gatex/admin/auto-router), merged into `apiError` by ./index.ts. */
export const autoRouterApiErrors = {
  GATEX_CONFIG_VERSION_CONFLICT: '配置已被其他人修改，请刷新后重新保存'
}

export default {
  title: '智能路由',
  subtitle: '管理对外虚拟模型 auto / auto:<profile> 的路由策略与三档候选池',

  source: {
    label: '配置来源',
    yaml: '部署配置（YAML）',
    db: '平台配置（数据库）',
    force_off: '强制关闭（YAML force_off）'
  },

  status: {
    version: '版本 v{version}',
    classifier: '分类服务',
    classifierUnconfigured: '未配置',
    classifierUnknown: '探测中',
    classifierHealthy: '正常',
    classifierUnhealthy: '不可用',
    classifierLatency: '{ms} ms',
    sandbox: '调优沙箱',
    sandboxOn: '已启用',
    sandboxOff: '未启用',
    sandboxReason: {
      ready: '可用',
      disabled: '未启用（gatex.auto_router.sandbox_agent.enabled=false）',
      no_llm: '缺少 LLM 通道配置',
      init_failed: '初始化失败，请查看服务端日志'
    }
  },

  alert: {
    forceOffTitle: '强制关闭已生效',
    forceOffBody: '部署配置中 gatex.auto_router.force_off=true，运行时路由器保持关闭。本页可以查看与保存配置，但保存后不会生效。',
    corruptTitle: '数据库中的配置已损坏',
    corruptBody: '服务端保留了最后一次可用的配置，页面展示的是回退值。保存一次即可覆盖修复。',
    conflictTitle: '配置已被其他人修改',
    conflictBody: '当前页面基于旧版本。刷新获取最新配置后重新编辑。',
    saveFix: '保存修复',
    warningsTitle: '配置提示（不影响保存）',
    warning: {
      pool_empty: '{tier} 档位的候选池为空，路由到该档位时将没有可用模型',
      pool_missing_anthropic: '{tier} 档位没有 Anthropic 平台的模型，/v1/messages 请求可能找不到兼容模型',
      db_config_corrupt: '数据库中的配置已损坏，当前展示的是回退配置',
      force_off_active: '部署配置强制关闭了智能路由，保存后不会生效',
      unknown: '{warning}'
    }
  },

  action: {
    save: '保存配置',
    saving: '保存中…',
    reload: '刷新',
    discard: '放弃修改',
    addProfile: '新建策略',
    editProfile: '编辑',
    deleteProfile: '删除',
    addModel: '添加模型',
    moveUp: '上移',
    moveDown: '下移',
    remove: '移除'
  },

  dirty: {
    title: '有未保存的修改',
    body: '离开本页将丢失这些修改。确定要离开吗？',
    stay: '留在本页',
    leave: '离开'
  },

  global: {
    title: '全局运行设置',
    help: '控制智能路由的运行模式、分类服务与全局默认倾向；保存后立即生效（force_off 除外）。',
    commonSection: '常用',
    advancedSection: '分类服务与进阶',
    advancedToggle: '展开进阶设置',
    advancedToggleHide: '收起进阶设置',
    mode: '运行模式',
    modeHint: 'off 关闭；shadow 只记录不切换；active 实际按策略路由',
    modeOption: {
      off: '关闭（off）',
      shadow: '影子（shadow）',
      active: '启用（active）'
    },
    shadowFallback: '影子回退模型',
    shadowFallbackHint: 'shadow 模式下实际使用的模型，不能是 auto 系列',
    shadowFallbackPlaceholder: '选择或输入模型 code',
    bias: '全局倾向',
    biasHint: '动态分档的默认倾向；策略可单独覆盖',
    toolFloor: '工具调用最低档',
    toolFloorHint: '带工具的请求至少落到该档位',
    decisionServiceUrl: '分类服务地址',
    decisionServiceUrlPlaceholder: 'http://decision-service:8000',
    decisionTimeoutMs: '分类超时（毫秒）',
    sessionTtlSec: '会话粘滞 TTL（秒）',
    exposeInModelsList: '在模型列表中展示 auto 系列',
    allowTierFallback: '允许档位回退',
    explicitTierFallback: '显式档位回退',
    toolErrorUpgrade: '工具报错时升档',
    rangeError: '取值范围 {min}–{max}',
    shadowRequired: 'shadow 模式必须填写回退模型',
    shadowAuto: '回退模型不能是 auto 系列'
  },

  layer1: {
    title: '第一层 · 路由策略（Profiles）',
    help: "每个策略对外暴露为一个虚拟模型名：auto 为动态分档，auto:{'<slug>'} 为自定义策略。内置 auto 不可删除或停用。",
    empty: '还没有路由策略',
    builtinTag: '内置',
    disabledTag: '已停用',
    col: {
      policy: '策略',
      mode: '分档方式',
      range: '档位范围',
      flags: '特性',
      enabled: '状态'
    },
    mode: {
      dynamic: '动态分档',
      fixed: '固定单档'
    },
    range: '{min} → {max}',
    fixedAt: '固定 {tier}',
    flags: {
      sticky: '会话粘滞',
      escalation: '工具报错升档'
    },
    deleteTitle: '删除路由策略',
    deleteMessage: '策略「{name}」将被永久删除，调用该虚拟模型名的请求会返回 404。确定继续吗？',
    deleteBlockedBuiltin: '内置策略不可删除',
    disableBlockedBuiltin: '内置策略不可停用'
  },

  layer2: {
    title: '第二层 · 全局三档候选池（Tier Pools）',
    help: '每个档位按顺序尝试候选模型。拖拽或使用上移 / 下移调整优先级；策略的局部覆写池留空时复用这里的配置。',
    tier: {
      eco: '经济（eco）',
      balanced: '均衡（balanced）',
      quality: '高质量（quality）'
    },
    tierHint: {
      eco: '低成本、短请求',
      balanced: '常规对话与轻量编码',
      quality: '复杂推理与长上下文'
    },
    empty: '该档位还没有候选模型',
    dragHint: '拖拽排序，或使用右侧上移 / 下移按钮',
    unknownModel: '目录中找不到该模型（仍会保存）',
    protocolHint: '静态协议提示，最终以 Dry-Run 结果为准'
  },

  form: {
    createTitle: '新建路由策略',
    editTitle: '编辑路由策略「{name}」',
    basicSection: '基本信息',
    routingSection: '分档规则',
    overrideSection: '局部候选池覆写（可选）',
    overrideHelp: '非空时整档替换全局候选池；留空则复用全局配置。',
    overrideEmpty: '未覆写，复用全局候选池',
    id: '策略标识',
    idPlaceholder: '例如 coding',
    idHint: '小写字母或数字开头，可含 - 和 _，最多 32 个字符',
    modelName: '虚拟模型名',
    modelNameHint: '对外暴露的名字，形如 auto:coding',
    label: '显示名称',
    labelPlaceholder: '例如 编码',
    description: '说明',
    descriptionPlaceholder: '这个策略适合什么请求',
    enabled: '启用',
    routingMode: '分档方式',
    bias: '倾向预设',
    biasInherit: '跟随全局（{bias}）',
    biasPreset: {
      cost: '成本优先',
      balanced: '均衡',
      quality: '质量优先'
    },
    minTier: '保底档位',
    maxTier: '封顶档位',
    fixedTier: '固定档位',
    sticky: '会话粘滞（工具轮复用上次选择的模型）',
    toolErrorUpgrade: '工具报错时升档',
    rangeError: '保底档位不能高于封顶档位',
    slugError: '策略标识只能使用小写字母、数字、- 和 _，且以字母或数字开头',
    duplicateError: '策略标识或虚拟模型名重复',
    profileLimit: '最多只能配置 {max} 个策略'
  },

  toast: {
    saved: '智能路由配置已保存',
    savedInactive: '配置已保存，但当前被强制关闭，不会生效',
    created: '路由策略已创建',
    deleted: '路由策略已删除',
    reloaded: '已刷新为服务端最新配置'
  },

  empty: {
    title: '还没有可配置的模型',
    body: '请先在模型管理中发布模型，再回到本页配置候选池。',
    action: '前往模型管理'
  }
}
