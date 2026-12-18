/** Error reasons for 智能路由 (/gatex/admin/auto-router), merged into `apiError` by ./index.ts. */
export const autoRouterApiErrors = {
  GATEX_CONFIG_VERSION_CONFLICT: '配置已被其他人修改，请刷新后重新保存'
}

export default {
  title: '智能路由',
  subtitle: '业务方传 model: "auto"，由平台按问题难度自动选模',

  source: {
    label: '配置来源',
    yaml: '部署默认',
    db: '平台配置',
    force_off: '强制关闭（部署配置）'
  },

  status: {
    version: 'v{version}',
    classifier: '分类服务',
    classifierUnconfigured: '未配置',
    classifierUnknown: '探测中',
    classifierHealthy: '正常',
    classifierUnhealthy: '不可用',
    classifierLatency: '{ms} ms',
    sandbox: 'AI 调优助手',
    sandboxOn: '已启用',
    sandboxOff: '未启用',
    sandboxReason: {
      ready: '可用',
      disabled: '未启用（gatex.auto_router.sandbox_agent.enabled=false）',
      no_llm: '缺少 LLM 通道配置',
      init_failed: '初始化失败，请查看服务端日志'
    }
  },

  header: {
    status: {
      off: '已关闭',
      shadow: '影子观察中',
      active: '已正式启用',
      force_off: '已强制关闭'
    },
    testRoute: '测试路由',
    save: '保存配置',
    saving: '保存中…',
    reload: '刷新'
  },

  steps: {
    step1: '放好三档模型池',
    step2: '选择生效方式',
    step3: '按需定制对外入口',
    step3Shadow: '{count} 个入口局部影子观察',
    jump: '跳到步骤 {n}'
  },

  step1: {
    title: '1 配置三档模型池',
    subtitle: '智能路由按问题难度将请求分到三档之一，每档按从上到下的顺序优先选用第一个可用模型。',
    tier: {
      eco: '经济档',
      balanced: '均衡档',
      quality: '高质量档'
    },
    tierHint: {
      eco: '简单问答 / 低成本',
      balanced: '日常主力',
      quality: '复杂推理 / 长文本'
    },
    dragHint: '拖拽排序，或使用右侧上移 / 下移按钮',
    empty: '该档位还没有候选模型',
    unknownModel: '目录中找不到该模型（仍会保存）',
    protocolHint: '静态协议提示，最终以测试路由结果为准',
    addModel: '添加模型'
  },

  step2: {
    title: '2 选择生效方式',
    subtitle: '决定智能路由现在怎么工作；不确定时先开影子观察，线上零风险。',
    mode: {
      off: {
        title: '关闭',
        desc: '暂停智能路由，调用 auto 将返回不可用。'
      },
      shadow: {
        title: '影子观察',
        badge: '推荐先开',
        desc: '照常算分并记日志，实际请求全部发给下方指定的兜底模型，线上零风险。'
      },
      active: {
        title: '正式启用',
        desc: '按上方三档模型池与规则真实分流。'
      }
    },
    shadowFallback: '影子观察兜底模型',
    shadowFallbackHint: '观察期间所有请求实际转发给该模型；不能是 auto 系列。',
    shadowFallbackPlaceholder: '选择或输入模型 code',
    shadowFallbackRequired: '影子观察必须填写兜底模型',
    shadowFallbackAuto: '兜底模型不能是 auto 系列',
    bias: '默认路由偏好',
    biasHint: '当前偏好：{bias}。动态分档的默认倾向，单个入口可单独覆盖。',
    advancedToggle: '高级参数（默认值已适配大多数场景）',
    advancedToggleHide: '收起高级参数',
    advanced: {
      toolFloor: '带工具调用时的最低档位',
      toolFloorHint: '带工具的请求至少落到该档位',
      decisionServiceUrl: '分类服务地址',
      decisionServiceUrlPlaceholder: 'http://decision-service:8000',
      decisionTimeoutMs: '分类超时（毫秒）',
      sessionTtlSec: '会话粘滞 TTL（秒）',
      exposeInModelsList: '在模型列表中展示 auto 系列',
      allowTierFallback: '允许档位回退',
      explicitTierFallback: '显式档位回退',
      toolErrorUpgrade: '工具报错时升档',
      rangeError: '取值范围 {min}–{max}'
    }
  },

  step3: {
    title: '3 对外路由入口（可选定制）',
    subtitle: '大多数场景直接用默认 auto 即可；需要为特定业务限定档位范围（如 auto:coding）时再新建入口。',
    relation: '业务传 model: "auto:coding" → 下方入口限定档位范围 → 从步骤 1 对应模型池按顺序选出真实模型',
    col: {
      entry: '入口',
      mode: '生效方式',
      range: '档位范围',
      flags: '特性',
      enabled: '状态',
      actions: '操作'
    },
    kind: {
      main: '主入口',
      preset: '预置快捷',
      custom: '自定义场景'
    },
    mode: {
      active: '正式分流',
      shadowLocal: '局部影子观察',
      shadowGlobal: '影子观察（跟随全局）',
      off: '总闸已关闭',
      disabled: '已停用'
    },
    shadowFallback: '兜底：{model}',
    shadowFallbackGlobal: '兜底：跟随全局',
    switchShadow: '切影子',
    switchActive: '转正式',
    edit: '编辑',
    delete: '删除',
    create: '新建入口',
    empty: '还没有对外入口',
    builtinTag: '内置',
    disabledTag: '已停用',
    range: '{min} → {max}',
    fixedAt: '固定 {tier}',
    flags: {
      sticky: '会话粘滞',
      escalation: '工具报错升档'
    },
    deleteTitle: '删除对外入口',
    deleteMessage: '入口「{name}」将被永久删除，调用该虚拟模型名的请求会返回 404。确定继续吗？',
    deleteBlockedBuiltin: '主入口不可删除',
    disableBlockedBuiltin: '主入口不可停用',
  },

  drawer: {
    createTitle: '新建对外入口',
    editTitle: '编辑对外入口「{name}」',
    basicSection: '基本信息',
    routingSection: '选档规则',
    launchSection: '本入口上线方式（局部灰度）',
    launchHelp: '只影响这个入口；全局总闸关闭时仍然不生效。',
    launch: {
      follow: '跟随全局',
      followHint: '使用步骤 2 选择的生效方式',
      shadow: '仅本入口影子观察',
      shadowHint: '只观察这个入口，实际请求转发给兜底模型',
      active: '仅本入口正式分流',
      activeHint: '即使全局在影子观察，这个入口也正式分流'
    },
    fallback: '本入口兜底模型',
    fallbackHint: '留空则复用全局兜底模型；全局也没有时必填。',
    fallbackPlaceholder: '选择或输入模型 code',
    fallbackRequired: '全局没有兜底模型时，本入口必须填写兜底模型',
    fallbackAuto: '兜底模型不能是 auto 系列',
    advancedToggle: '高级选项',
    advancedToggleHide: '收起高级选项',
    id: '入口标识',
    idPlaceholder: '例如 coding',
    idHint: '小写字母或数字开头，可含 - 和 _，最多 32 个字符',
    modelName: '虚拟模型名',
    modelNameHint: '对外暴露的名字，形如 auto:coding',
    label: '显示名称',
    labelPlaceholder: '例如 编码',
    description: '用途说明',
    descriptionPlaceholder: '这个入口适合什么请求',
    enabled: '启用',
    routingMode: '选档规则',
    routingModeDynamic: '自动按难度分档',
    routingModeFixed: '固定使用某一档',
    bias: '倾向预设',
    biasInherit: '跟随全局（{bias}）',
    biasPreset: {
      cost: '省钱优先',
      balanced: '均衡',
      quality: '质量优先'
    },
    minTier: '保底档位',
    maxTier: '封顶档位',
    fixedTier: '固定档位',
    sticky: '会话粘滞（工具轮复用上次选择的模型）',
    toolErrorUpgrade: '工具报错时升档',
    overrideSection: '局部模型池覆写（可选）',
    overrideHelp: '非空时整档替换全局候选池；留空则复用全局配置。',
    overrideEmpty: '未覆写，复用全局候选池',
    rangeError: '保底档位不能高于封顶档位',
    slugError: '入口标识只能使用小写字母、数字、- 和 _，且以字母或数字开头',
    duplicateError: '入口标识或虚拟模型名重复',
    profileLimit: '最多只能配置 {max} 个入口'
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
      pool_empty: '{tier}的候选池为空，路由到该档位时将没有可用模型',
      pool_missing_anthropic: '{tier}没有 Anthropic 平台的模型，/v1/messages 请求可能找不到兼容模型',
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
    addProfile: '新建入口',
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

  sandbox: {
    entry: '测试路由',
    title: '测试路由',
    subtitle: '模拟一次请求看路由结果，或让 AI 调优助手只读诊断当前配置',
    tabDryRun: '单条模拟测试',
    tabAgent: 'AI 调优助手',

    dryRun: {
      formTitle: '模拟一次请求',
      resultTitle: '测试结果',
      notRunYet: '填写左侧表单后点击「开始测试」',
      model: '虚拟模型',
      modelHint: '从当前草稿的入口中选择',
      groupId: '分组 ID',
      groupIdPlaceholder: '例如 7',
      userId: '用户 ID（可选）',
      userIdPlaceholder: '公共组按该成员授权投影',
      endpoint: '端点',
      prompt: '用户消息',
      promptPlaceholder: '粘贴一段真实请求便于观察分档',
      systemPrompt: '系统提示（可选）',
      toolsSection: '工具轮',
      hasTools: '带工具定义',
      isToolTurn: '工具轮（多轮工具调用）',
      hasToolError: '上一轮工具报错',
      useClassifier: '调用分类服务',
      modeOverride: '模式预览',
      modeOverrideInherit: '跟随已保存模式（{mode}）',
      useDraft: '使用当前未保存草稿',
      useDraftHint: '只用于本次测试，不会保存',
      submit: '开始测试',
      running: '测试中…',
      reset: '重置',

      step1: '第一步 · 分档',
      step1Path: '决策路径',
      step1Tier: '档位',
      step1Reason: '原因',
      step1Latency: '耗时',
      step1Scores: '分值',
      step1Degraded: '降级原因',
      step2: '第二步 · 候选评估',
      step2Empty: '该档位没有候选模型',
      step2Allowed: '允许',
      step2Rejected: '拒绝',
      step3: '第三步 · 落点',
      step3Profile: '命中入口',
      step3Model: '落点模型',
      step3None: '无可用模型',
      shadowLocal: '局部影子观察（仅本入口）',
      shadowGlobal: '影子观察（跟随全局）',
      shadowSelected: '建议模型',
      shadowFallback: '实际转发兜底模型',
      shadowFallbackAllowed: '兜底可用',
      shadowFallbackRejected: '兜底被拒',
      draftUsed: '本次使用了未保存草稿',
      projected: '已按该成员授权投影',
      error: '测试失败',
      warnings: '测试提示',
      groupRequired: '请填写分组 ID',
      userInvalid: '用户 ID 必须是正整数',
      promptRequired: '请填写用户消息',
      promptTooLarge: '用户消息超过 {max} 字节',
      systemTooLarge: '系统提示超过 {max} 字节',
      draftTooLarge: '当前草稿超过 {max} 字节，无法作为 draft_config 发送',

      path: {
        explicit_tier: '显式档位',
        fixed_profile: '固定档位入口',
        classifier: '分类服务',
        heuristic: '启发式规则',
        sticky: '会话粘滞',
        sticky_reselect: '粘滞重选',
        escalated: '工具报错升档',
        shadow: '影子记录',
        passthrough: '直通（未路由）',
        profile_unavailable: '入口不可用'
      },
      reject: {
        ok: '允许',
        not_in_allowlist: '不在分组授权范围',
        missing_explicit_composite_route: '缺少显式复合路由',
        endpoint_incompatible: '端点不兼容',
        messages_dispatch_disabled: '分组未开放 /v1/messages'
      }
    },

    agent: {
      loading: '正在加载调优助手…',
      disabledTitle: 'AI 调优助手未启用',
      disabledDesc: '服务端未开启智能路由沙箱，单条模拟测试不受影响。',
      reason: {
        disabled: 'gatex.auto_router.sandbox_agent.enabled=false，需要开启并配置 LLM 通道。',
        no_llm: '已开启但缺少 llm.base_url 或 llm.model 配置。',
        init_failed: '初始化失败，请查看服务端日志。'
      },
      hint: '配置项位于 gatex.auto_router.sandbox_agent.*',
      loadFailed: '调优助手加载失败：{message}',
      retry: '重试',
      unauthorized: '登录状态已失效，请重新登录后再使用调优助手。',
      forbidden: '仅平台管理员可使用调优助手。',
      reauthRetry: '重新验证',
      ready: '调优助手已就绪',
      contextHint: '助手只读取本次页面的摘要信息，不会看到完整草稿。'
    }
  },

  toast: {
    saved: '智能路由配置已保存',
    savedInactive: '配置已保存，但当前被强制关闭，不会生效',
    created: '对外入口已创建',
    deleted: '对外入口已删除',
    reloaded: '已刷新为服务端最新配置'
  },

  empty: {
    title: '还没有可配置的模型',
    body: '请先在模型管理中发布模型，再回到本页配置候选池。',
    action: '前往模型管理'
  }
}
