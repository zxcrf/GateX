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
      disabled: 'gatex.auto_router.sandbox_agent.enabled=false',
      no_llm: '缺少 LLM 通道配置',
      init_failed: '初始化失败，请查看服务端日志'
    }
  },

  header: {
    status: {
      off: '已关闭',
      shadow: '全局影子观察中',
      active: '已正式启用',
      force_off: '已被系统配置强制关闭'
    },
    guidance: '点击左侧任意对外入口，右侧实时高亮命中的档位、模型顺序与影子转发路径。',
    advanced: '高级参数',
    advancedHide: '收起高级参数',
    testRoute: '测试路由',
    save: '保存配置',
    saving: '保存中…',
    reload: '刷新'
  },

  control: {
    mode: '全局总开关',
    modeOff: '关闭',
    modeShadow: '全局影子',
    modeActive: '正式启用',
    bias: '默认偏好',
    biasCost: '省钱优先',
    biasBalanced: '均衡',
    biasQuality: '质量优先',
    shadowFallback: '全局影子兜底模型',
    shadowFallbackPlaceholder: '选择或输入模型 code',
    shadowFallbackRequired: '全局影子必须填写兜底模型',
    shadowFallbackAuto: '兜底模型不能是 auto 系列',
    forceOff: '当前由系统配置强制关闭（force_off），配置可编辑保存但不会生效。',
    refresh: '刷新'
  },

  advanced: {
    title: '高级参数',
    subtitle: '默认值已适配大多数场景；修改后随「保存配置」提交。',
    toolFloor: '带工具调用时的最低档位',
    toolFloorHint: '带工具的请求至少落到该档位',
    decisionServiceUrl: '分类服务地址',
    decisionServiceUrlPlaceholder: 'http://decision-service:8000',
    decisionTimeoutMs: '分类超时（毫秒）',
    sessionTtlSec: '会话粘滞 TTL（秒）',
    exposeInModelsList: '在模型列表中展示 auto 系列',
    allowTierFallback: '允许档位回退',
    allowTierFallbackHint: '当前档位没有可用模型时，允许自动尝试其他档位',
    explicitTierFallback: '显式档位回退',
    explicitTierFallbackHint: '用户直接指定固定档位（如 auto:eco）但该档无可用模型时，也允许跨档回退',
    toolErrorUpgrade: '工具报错时升档',
    rangeError: '取值范围 {min}–{max}'
  },

  focus: {
    title: '当前聚焦',
    off: '总闸已关闭，不执行智能路由',
    disabled: '当前入口已停用',
    active: '业务传 {model} → 蓝色实线：在 {tiers} 算分并分流 → 命中档位按顺序选出真实模型',
    shadow: '业务传 {model} → 蓝色虚线：在 {tiers} 算分并记日志 → 橙色实线：线上真实流量全部转发给 {fallback}',
    legend: {
      active: '正式分流',
      shadowLog: '影子仅记日志',
      shadowForward: '影子实际转发'
    }
  },

  topology: {
    entriesTitle: '一级路由 · 对外入口',
    entriesSubtitle: '点击入口聚焦，右侧实时显示命中档位与影子转发路径',
    create: '新建入口',
    poolsTitle: '二级路由 · 三档模型池',
    poolsSubtitle: '每档按从上到下的顺序优先选用第一个可用模型',
    shadowCardTitle: '实际转发目标（影子兜底模型）',
    shadowCardHint: '影子观察期间，线上真实流量全部转发给该模型；不会影响正式分流。',
    shadowCardFallback: '兜底模型',
    shadowCardFallbackPlaceholder: '选择或输入模型 code',
    shadowCardFallbackRequired: '请选择兜底模型',
    shadowCardFallbackAuto: '兜底模型不能是 auto 系列',
    shadowCardSwitchActive: '验证无误，转正式分流',
    hit: '可命中',
    shadowHit: '影子演习评估',
    miss: '当前入口不命中',
    overrideNote: '当前入口使用局部覆写模型池，点击左侧「编辑规则」修改',
    offHint: '总闸已关闭，不执行智能路由',
    disabledHint: '当前入口已停用',
    entry: {
      empty: '还没有对外入口',
      kind: {
        main: '主入口',
        preset: '预置快捷',
        custom: '自定义场景'
      },
      edit: '编辑规则',
      switchShadow: '切影子',
      switchActive: '转正式',
      delete: '删除',
      enabled: '启用',
      disabledTag: '已停用',
      ruleDynamic: '动态 · {min} → {max}',
      ruleFixed: '固定 · {tier}',
      status: {
        off: '总闸已关闭',
        disabled: '已停用',
        active: '正式分流',
        shadowLocal: '局部影子',
        shadowGlobal: '跟随全局影子'
      },
      deleteTitle: '删除对外入口',
      deleteMessage: '入口「{name}」将被永久删除，调用该虚拟模型名的请求会返回 404。确定继续吗？',
      deleteBlockedBuiltin: '主入口不可删除',
      disableBlockedBuiltin: '主入口不可停用'
    }
  },

  shadowObserve: {
    title: '影子观察结果',
    subtitle: '当前服务实例内存（最多保留最近 500 条真实影子流量，服务重启后清零；「测试路由」手动模拟不计入）',
    headerButton: '影子观察',
    summaryBar: '已观察 {total} 条 · 经济档 {eco}% / 均衡档 {balanced}% / 高质量档 {quality}% · 降级 {degraded} 次',
    summaryLoading: '正在加载观察数据…',
    summaryError: '观察数据加载失败',
    viewResults: '查看观察结果 →',
    profileFilter: '入口筛选',
    allProfiles: '全部影子入口',
    startedAt: '统计起始',
    refresh: '刷新',
    reset: '清空样本',
    resetTitle: '清空影子观察样本',
    resetMessageAll: '将清空当前实例内存中的全部影子观察样本与计数，且不可恢复。确定继续吗？',
    resetMessageProfile: '将清空入口「{profile}」的影子观察样本与计数，且不可恢复。确定继续吗？',
    resetConfirm: '清空',
    resetDone: '影子观察样本已清空',
    loadFailed: '影子观察数据加载失败',
    retry: '重试',
    loading: '正在加载影子观察数据…',
    emptyTitle: '还没有影子观察样本',
    emptyAll: '影子观察只记录真实业务流量；「测试路由」手动模拟不计入。请让真实请求经过影子入口后再查看。',
    emptyProfile: '该入口还没有影子观察样本；「测试路由」手动模拟不计入。请让真实请求经过该入口后再查看。',
    kpi: {
      total: '影子请求数',
      avgLatency: '平均决策耗时',
      degraded: '分类服务降级',
      lastSeen: '最近命中时间',
      bufferHint: '缓冲 {buffered} / {capacity}（{pct}%）',
      degradedHint: '降级率 {pct}%',
      lastSeenHint: '最近一条影子样本的时间'
    },
    tierDistribution: '分档分布',
    tierCount: '{count} 条（{pct}%）',
    suggestedModels: '建议模型',
    fallbackModels: '兜底模型',
    noModelData: '暂无数据',
    recentSamples: '最近样本',
    tierFilter: '档位筛选',
    allTiers: '全部档位',
    onlyDegraded: '仅看降级',
    noFilteredSamples: '当前筛选条件下没有样本',
    table: {
      time: '时间',
      profile: '入口',
      tier: '档位',
      suggested: '建议模型',
      actual: '实际模型',
      reason: '分档原因',
      degraded: '降级原因',
      latency: '耗时'
    },
    adjustRules: '不符合预期？去调整规则',
    switchActive: '验证无误，转正式分流'
  },

  step1: {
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
    protocolHint: '静态协议提示，最终以测试路由结果为准'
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
      followHint: '使用全局总开关选择的生效方式',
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
    bias: '偏好策略',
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
      pool_missing_anthropic_merged: '{tiers}未配置 Claude（Anthropic 协议）模型：仅影响使用 Claude Code 等原生接口的请求，如业务只用 OpenAI 兼容接口可忽略。',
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
      model: '对外入口',
      modelHint: '从当前草稿的入口中选择',
      groupId: '测试分组',
      groupIdPlaceholder: '按名称搜索，或直接输入分组 ID',
      groupIdPlaceholderFallback: '分组列表加载失败，可直接输入数字分组 ID',
      groupIdCreatable: '使用分组 ID',
      groupLoadFailed: '分组列表加载失败，可直接输入数字分组 ID',
      userId: '用户 ID（可选）',
      userIdPlaceholder: '公共分组时可填成员 ID，按该成员权限模拟',
      endpoint: '接口协议',
      prompt: '测试消息',
      promptPlaceholder: '粘贴一段真实请求便于观察分档',
      systemPrompt: '系统提示（可选）',
      toolsSection: '工具轮',
      hasTools: '带工具定义',
      isToolTurn: '工具轮（多轮工具调用）',
      hasToolError: '上一轮工具报错',
      useClassifier: '调用分类服务',
      modeOverride: '模式预览',
      modeOverrideInherit: '跟随当前配置（{mode}）',
      useDraft: '使用当前未保存草稿',
      useDraftHint: '只用于本次测试，不会保存',
      draftAutoHint: '检测到页面有未保存修改，已默认按草稿模拟',
      more: '更多测试条件',
      moreHide: '收起更多测试条件',
      submit: '开始测试',
      running: '测试中…',
      reset: '重置',

      modeLabel: {
        off: '已关闭',
        shadow: '影子观察',
        active: '正式分流'
      },
      endpointLabel: {
        chat: 'OpenAI 对话 (/v1/chat/completions)',
        responses: 'OpenAI Responses (/v1/responses)',
        messages: 'Claude 原生 (/v1/messages)'
      },

      conclusionTitle: '最终结论',
      finalModel: '最终调用模型',
      conclusionProfile: '命中入口',
      conclusionTier: '档位',
      conclusionLatency: '耗时',

      step1: '步骤 1 · 入口匹配与分档',
      step1Profile: '命中入口',
      step1Path: '分档方式',
      step1Tier: '最终档位',
      step1Reason: '分档原因',
      step1Latency: '耗时',
      step1Scores: '分值',
      step1Degraded: '降级原因',
      step2: '步骤 2 · 档位候选池逐个筛查',
      step2Tier: '当前筛查档位',
      step2Hint: '按候选池顺序逐个筛查，命中第一个可用模型',
      step2Empty: '该档位没有候选模型',
      step2Allowed: '允许',
      step2Rejected: '拒绝',
      step2Selected: '最终命中',
      step2ShadowSelected: '模拟建议命中',
      step2Unused: '未采用',
      step3: '步骤 3 · 最终流向',
      step3Profile: '命中入口',
      step3Model: '落点模型',
      step3None: '未找到可用模型',
      shadowLocal: '局部影子观察（仅本入口）',
      shadowGlobal: '影子观察（跟随全局）',
      shadowActual: '线上实际转发',
      shadowSuggestion: '路由模拟建议',
      shadowSuggestionNote: '仅记录日志，不发真实流量',
      shadowSelected: '建议模型',
      shadowFallback: '实际转发兜底模型',
      shadowFallbackAllowed: '兜底可用',
      shadowFallbackRejected: '兜底被拒',
      draftUsed: '本次使用了未保存草稿',
      projected: '已按该成员授权投影',
      error: '测试失败',
      warnings: '测试提示',
      groupRequired: '请选择或填写测试分组',
      userInvalid: '用户 ID 必须是正整数',
      promptRequired: '请填写测试消息',
      promptTooLarge: '测试消息超过 {max} 字节',
      systemTooLarge: '系统提示超过 {max} 字节',
      draftTooLarge: '当前草稿超过 {max} 字节，无法作为 draft_config 发送',

      reason: {
        classifier: '分类服务判定',
        explicit_tier: '用户显式指定档位',
        fixed_profile: '固定档位入口',
        sticky: '会话粘滞，复用上次模型',
        sticky_reselect: '会话粘滞重选',
        stickyReselectWith: '会话粘滞重选：{reason}',
        escalated: '工具报错后升档',
        mode_off: '总闸已关闭，未执行路由',
        passthrough: '直通（未路由）',
        profile_unavailable: '入口不可用',
        ok: '正常',
        no_candidate: '没有可用候选模型',
        tierFallback: '{from}无可用模型，已跨档回退至{to}',
        heuristic: '启发式规则（{tags}）',
        heuristicSimple: '启发式规则（简单请求）',
        heuristicTag: {
          simple: '简单请求',
          long: '长文本',
          medium: '中等长度文本',
          short: '短文本',
          long_user: '用户消息较长',
          medium_user: '用户消息中等',
          long_system: '系统提示较长',
          medium_system: '系统提示中等',
          multi_turn: '多轮对话',
          few_turns: '少量多轮',
          code: '含代码',
          diff: '含 diff',
          stacktrace: '含堆栈',
          tool_error: '工具报错',
          tools: '带工具',
          many_tools: '工具较多',
          tool_turn: '工具轮'
        }
      },
      degraded: {
        classifier_error: '分类服务调用失败，已回退到启发式规则',
        classifier_timeout: '分类服务超时，已回退到启发式规则',
        circuit_open: '分类服务熔断中，已回退到启发式规则'
      },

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
    reloaded: '已刷新为服务端最新配置',
    advancedInvalid: '高级参数有误，请检查后重试'
  },

  empty: {
    title: '还没有可配置的模型',
    body: '请先在模型管理中发布模型，再回到本页配置候选池。',
    action: '前往模型管理'
  }
}
