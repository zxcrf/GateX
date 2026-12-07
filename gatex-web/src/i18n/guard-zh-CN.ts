/** 安全防护 (platform administrator) 的全部文案，以及 httpapi/errors.go 的 15 个 GATEX_GUARD_* 错误码。 */

/** The guard's error reasons, merged into `apiError` by ./index.ts. */
export const guardApiErrors = {
  GATEX_GUARD_NOT_FOUND: '对象不存在或已被删除',
  GATEX_GUARD_RULE_DUPLICATE: '这个规则已经存在（同类型同内容）',
  GATEX_GUARD_DETECTOR_DUPLICATE: '这个内置识别器已经绑定过规则',
  GATEX_GUARD_VERSION_CONFLICT: '这条记录刚被其他人修改过，请刷新后重试',
  GATEX_GUARD_BUILTIN_PROTECTED: '内置规则不可删除，也不可批量导入',
  GATEX_GUARD_INVALID_REGEX: '正则表达式无法编译，请检查语法',
  GATEX_GUARD_TOO_MANY_UNANCHORED_REGEX: '启用的无锚点正则已达上限（50 条），请填写锚点前缀或停用部分规则',
  GATEX_GUARD_BATCH_TOO_LARGE: '单批数量超出上限',
  GATEX_GUARD_INVALID_INPUT: '输入不合法',
  GATEX_GUARD_ACCOUNT_NOT_FOUND: '账号不存在',
  GATEX_GUARD_API_KEY_NOT_FOUND: 'API Key 不存在',
  GATEX_GUARD_ACCOUNT_STORE_UNAVAILABLE: '账号服务未接入，暂时无法读写账号合规属性',
  GATEX_GUARD_ACCOUNT_UPDATE_FAILED: '账号更新失败，请稍后重试',
  GATEX_GUARD_ENGINE_NOT_READY: '安全引擎尚未就绪（未加载到规则快照）',
  GATEX_GUARD_INPUT_TOO_LARGE: '输入超出上限',
  /** 审计行的完整报文在 ES 里查不到：请求日志没开、已过期或这条请求本来就没记。 */
  GATEX_GUARD_BODY_UNAVAILABLE: '该请求的完整报文已过期或未记录'
}

export default {
  guard: {
    title: '安全防护',
    subtitle: '全局入站安全：识别、分级、处置与旁路审计',
    tabs: {
      policy: '策略配置',
      rules: '规则与词表',
      compliance: '合规路由与豁免',
      events: '安全审计'
    },
    runtime: {
      title: '运行态',
      refresh: '刷新',
      ready: '运行中',
      readyDisabled: '未启用',
      notReady: '未就绪',
      notReadyHint: '引擎尚未加载到规则快照，网关按失效模式处理请求。',
      lastError: '最近错误',
      snapshot: '生效快照',
      snapshotNone: '尚未发布',
      policyVersion: '策略版本',
      failMode: '失效模式',
      failOpen: '故障放行',
      failClosed: '故障阻断',
      loadedRules: '规则总数',
      rulesTotal: '规则总数',
      keywordCount: '词表',
      whitelistCount: '白名单',
      builtinCount: '内置',
      regexCount: '正则',
      acNodes: 'AC 节点',
      buildMS: '构建耗时',
      keyPolicyCount: 'Key 例外',
      lastReloadAt: '最近加载',
      auditQueue: '审计队列',
      auditInFlight: '在途 {n} 条',
      auditDropped: '已丢弃 {n} 条',
      auditErrors: '写入失败 {n} 条',
      auditInFlightLabel: '审计队列在途',
      auditDroppedLabel: '审计已丢弃',
      auditErrorsLabel: '审计写入失败',
      cacheHits: '字段缓存命中（L1 / L2 / 未命中）',
      auditWarning: '审计队列出现丢弃或写入失败，请检查数据库与队列容量。',
      publish: '发布生效',
      engineDetail: '引擎详情',
      engineDetailTitle: '引擎运行详情',
      engineDetailHint: '底层引擎指标，用于排查加载与审计队列问题。',
      unpublished: '有未发布变更',
      unpublishedHint: '规则草稿已保存，点击「发布生效」后才会对网关生效。',
      dryRun: '演练测试',
      snapshots: '发布历史'
    },
    publish: {
      title: '发布规则快照',
      hint: '发布后，所有实例会在数秒内切换到新版本。规则的新增、修改与删除在此之前只保存为草稿。',
      note: '发布说明',
      notePlaceholder: '例如：新增 120 条业务密级词',
      noteTooLong: '发布说明不能超过 {max} 个字符',
      confirm: '发布',
      success: '已发布快照 v{version}',
      failed: '发布失败：{message}'
    },
    policy: {
      title: '全局策略',
      subtitle: '总开关、分级阈值、多模态输入管控与审计参数',
      quickStart:
        '快速上手：1. 开启安全防护并保存（立即生效）→ 2. 在「规则与词表」勾选需要启用的规则 → 3. 点击右上角「发布生效」让规则上线',
      quickStartDismiss: '不再提示',
      common: '常用配置',
      commonSubtitle: '控制网关入站检测的核心开关，保存后立即生效',
      advanced: '高级配置',
      advancedSubtitle: '密级阈值、请求头密级、多模态管控、阻断提示与审计留存',
      expand: '展开',
      collapse: '收起',
      basic: '基础开关',
      enabled: '启用安全防护',
      enabledHint: '关闭后网关不做任何检测，也不写审计。',
      failMode: '失效模式',
      failModeHint: '引擎不可用时：故障放行让请求通过，故障阻断直接拒绝。',
      piiEnabled: '启用内置 PII 检测',
      piiEnabledHint: '关闭后跳过全部内置个人隐私（PII）识别器；密钥类不受影响。',
      grading: '分级与合规联动',
      threshold: '敏感等级阈值',
      thresholdHint: '命中密级达到或超过该值时，将触发上方常用配置中的「敏感请求兜底动作」。',
      defaultAction: '敏感请求兜底动作',
      defaultActionHint:
        '遵循从严取重：若命中的规则本身已配「阻断」，则直接阻断，不会被此项放行。此项仅对达到敏感密级（默认 ≥ L4）但规则未阻断的请求生效，且全部 100% 写入审计并透出响应头。纯内网部署建议选「正常放行（不限账号）」或「直接阻断」。',
      sensitiveActions: {
        hard_filter: '仅放行至内网合规账号',
        warn: '正常放行（不限账号）',
        block: '直接阻断'
      },
      recalculate: '遮挡后重新评估等级',
      recalculateHint:
        '开启后，采用「整体替换」彻底脱敏的命中项不再计入密级（例如身份证替换为 *** 后可降级放行公网模型）；「保留前 3 后 4」等部分遮挡仍保留原密级。',
      headerLevelEnabled: '信任请求头密级',
      headerLevelEnabledHint:
        '开启后读取请求头中的 1–7 级参与定级（只升不降，无法用于降级绕过）；仅建议在内网可信上游透传密级时开启。',
      headerLevelName: '请求头名称',
      attachment: '多模态输入管控',
      attachmentEnabled: '多模态输入管控',
      attachmentEnabledHint:
        '检测到请求直传图片、PDF、音频时按策略管控（不解析内容；Agent 已转文本的文档由文本规则检测），具体动作与类型可在下方「高级配置」中调整。',
      mimePrefixes: 'MIME 前缀',
      mimePrefixesHint: '例如 image/、application/pdf、audio/，回车添加。',
      extensions: '扩展名',
      extensionsHint: '例如 .pdf、.png、.mp3，回车添加。',
      attachmentAction: '多模态处置动作',
      attachmentActionHint: '命中多模态输入同样遵循「从严取重」：取多模态处置动作、文本规则动作与敏感兜底动作中最严的一项。',
      attachmentLevel: '多模态密级',
      block: '阻断响应',
      blockStatus: 'HTTP 状态码',
      blockStatusHint: '400–499，默认 403。',
      blockMessage: '阻断提示文案',
      audit: '审计与保留期',
      sampleRate: '审计采样率',
      sampleRateHint:
        '仅控制「未命中任何规则的放行请求」抽样保留前 256 字用于漏报排查（默认 100%）；若要求严格零原文落库请设为 0。命中请求始终 100% 记录（且已脱敏）。',
      retentionDays: '审计保留天数',
      retentionDaysHint: '1–3650 天，默认 90 天。',
      excerptMode: '审计内容留存模式',
      /**
       * 三档按「留存多少原文」排序。`raw_excerpt` 是默认档位：它靠内容哈希去重 + 二次请求留痕
       * 来控制代价，不是「危险选项」；另外两档留给要求零原文落库的强合规部署按需切换。
       */
      excerptModes: {
        strict_redacted: '严格脱敏（零原文）',
        masked_context: '脱敏上下文',
        raw_excerpt: '原始片段留存（默认）'
      },
      excerptModeHints: {
        strict_redacted: '零原文：只记录命中的规则、位置与动作，审计表里不保存任何原文。适合要求零原文落库的强合规部署。',
        masked_context: '只保存命中点前后各约 100 字的脱敏上下文，命中内容替换为标记，不落原文。适合不希望原文入库的强合规部署。',
        raw_excerpt:
          '默认档位：命中字段的原文按内容哈希去重存储，同一段历史文本跨事件只存一份；查看需二次请求并留痕；受上面的保留天数约束。'
      },
      excerptModeInvalid: '留存模式取值不合法，请重新加载策略后再改。',
      excerptModeRisk:
        '原文会落库：命中的敏感内容（如 API Key、手机号）以明文写入审计表，任何平台管理员都能在审计详情里展开查看（每次展开都会留痕）。这是默认档位，建议同时缩短保留天数。',
      save: '保存配置',
      saved: '策略已保存',
      conflict: '策略已被其他人修改',
      conflictHint: '当前表单基于旧版本，直接保存会覆盖他人的修改。请重新加载最新策略后再改。',
      reload: '重新加载最新策略',
      loadFailed: '加载策略失败：{message}'
    },
    rules: {
      title: '检测规则',
      draftHint: '新增、修改、删除或批量导入规则仅保存为草稿，需点击右上角「发布生效」后方对网关实时生效。',
      segments: {
        builtin: '内置识别器',
        regex: '正则规则',
        keyword: '敏感词表',
        whitelist: '白名单'
      },
      segmentLabel: '规则类型',
      searchWordlist: '搜索词条',
      addWord: '+ 新增词条',
      addWhitelist: '加白名单',
      whitelistName: '白名单: {pattern}',
      toggleSaved: '草稿已保存，请点击右上角「发布生效」',
      toggleFailed: '切换失败：{message}',
      categoryAll: '全部分类',
      categoryFilter: '分类',
      categoryCards: '词表分类',
      categoryCardsHint: '点击分类只看该类词条，再次点击取消筛选。',
      /**
       * 按分类一键启停：只改草稿的 enabled，不自动发布。按钮文案随该分类当前状态切换
       * （全部启用 → 停用，否则 → 启用）。
       */
      categoryToggle: {
        label: '分类：{category}',
        enable: '启用本分类',
        disable: '停用本分类',
        confirmTitleEnable: '启用本分类',
        confirmTitleDisable: '停用本分类',
        confirmBodyEnable: '将启用「{category}」分类下的全部词条。只影响草稿，需点右上角「发布生效」才对网关生效。',
        confirmBodyDisable: '将停用「{category}」分类下的全部词条。只影响草稿，需点右上角「发布生效」才对网关生效。',
        doneEnabled: '已启用「{category}」{n} 条草稿规则，请点击右上角「发布生效」',
        doneDisabled: '已停用「{category}」{n} 条草稿规则，请点击右上角「发布生效」',
        failed: '按分类启停失败：{message}'
      },
      detectorColumn: '识别器',
      wordlistEmpty: '这个词表分类下还没有词条',
      create: '新增规则',
      import: '批量导入',
      batchDelete: '批量删除',
      selected: '已选 {n} 条',
      filter: {
        ruleType: '类型',
        category: '分类',
        action: '动作',
        dataLevel: '密级',
        enabled: '状态',
        keyword: '搜索名称或内容',
        all: '全部',
        enabledOnly: '启用',
        disabledOnly: '禁用'
      },
      columns: {
        type: '类型',
        category: '分类',
        name: '名称',
        pattern: '内容',
        wordlist: '词条',
        remark: '备注',
        action: '动作',
        level: '密级',
        priority: '优先级',
        enabled: '状态',
        updatedAt: '更新时间',
        actions: '操作'
      },
      builtinProtected: '内置规则不可删除',
      builtinHint: '内置规则由迁移预置，只能调整动作、遮挡样式、密级、优先级与启用状态。',
      whitelistForced: '白名单规则的动作为「放行」，不可修改。',
      anchorHint: '填写字面锚点前缀可走 AC 加速；全库启用的无锚点正则上限 50 条。',
      deleteConfirm: '删除规则',
      deleteConfirmBody: '确定删除这条规则吗？删除后需要重新发布快照才会生效。',
      batchDeleteConfirm: '批量删除规则',
      batchDeleteBody: '将删除 {n} 条规则。',
      batchDeleteExcluded: '已自动排除 {n} 条内置规则，将删除其余 {m} 条规则。',
      batchDeleteAllBuiltin: '选中的全部是内置规则，内置规则不可删除。',
      batchDeleteTooMany: '单次最多删除 {max} 条，当前选中 {n} 条。',
      deleted: '已删除 {n} 条规则',
      empty: '没有符合条件的规则',
      loadFailed: '加载规则失败：{message}'
    },
    ruleForm: {
      createTitle: '新增规则',
      editTitle: '编辑规则',
      type: '规则类型',
      typeHint: '内置规则由迁移预置，不能在这里新建。',
      category: '分类',
      categoryHint: '选择或输入业务分类，用于词表分组与 Key 按分类豁免。',
      name: '名称',
      pattern: '内容',
      patternHint: '关键词或正则表达式；内置规则没有内容。',
      detectorCode: '识别器',
      anchorPrefix: '锚点前缀',
      matchMode: '匹配方式',
      matchModeAuto: '自动（纯英文按词边界，含中文按子串）',
      action: '动作',
      maskStyle: '遮挡样式',
      maskReplacement: '替换文本',
      maskReplacementHint: '仅「替换」样式生效，留空默认 ***。',
      dataLevel: '密级',
      /** 内容合规类规则没有密级：表单里用这行说明替代密级下拉。 */
      contentLevelHint: '内容合规类规则按动作处置，不参与 L1–L7 数据密级评定。',
      priority: '优先级',
      priorityHint:
        '数值越小优先级越高；仅在多条「遮挡」规则命中重叠文本时决定采用哪条样式，不影响「阻断优先」的仲裁原则。',
      enabled: '启用',
      remark: '备注',
      save: '保存',
      saved: '规则已保存',
      versionConflict: '这条规则刚被其他人修改过，请刷新后重试',
      invalidRegex: '正则表达式无法编译，请检查语法'
    },
    importForm: {
      title: '批量导入规则',
      mode: '导入方式',
      modeLines: '粘贴词表',
      modeJSON: '粘贴 JSON',
      lines: '词表',
      linesHint: '每行一个词，空行忽略。',
      linesCount: '共 {n} 条',
      json: 'JSON 数组',
      jsonHint: '完整规则数组，最多 {max} 条。',
      common: '公共字段',
      tooLarge: '单批最多 {max} 条，当前 {n} 条',
      invalidJSON: 'JSON 无法解析',
      submit: '导入',
      success: '新增 {inserted} 条，更新 {updated} 条',
      successHint: '导入的是草稿，请点击右上角「发布生效」后才会生效。',
      failed: '导入失败：{message}'
    },
    snapshots: {
      title: '快照发布',
      subtitle: '每次发布生成一个新版本，所有实例据此对齐',
      publish: '立即发布新快照',
      columns: {
        version: '版本',
        ruleCount: '规则数',
        checksum: '校验和',
        status: '状态',
        note: '说明',
        publishedAt: '发布时间'
      },
      active: '生效中',
      published: '已发布',
      rolledBack: '已回滚',
      copyChecksum: '复制完整校验和',
      copied: '已复制',
      empty: '还没有发布过快照',
      loadFailed: '加载快照失败：{message}'
    },
    dryRun: {
      title: '在线演练',
      subtitle:
        '基于当前「已发布生效」的快照试跑，不写审计日志；若刚修改过规则或词表，请先点击「发布生效」再演练。',
      input: '测试输入',
      text: '测试文本',
      textHint: '最多 256 KiB。',
      attachments: '多模态输入',
      addAttachment: '添加多模态输入',
      filename: '文件名',
      filenamePlaceholder: '例如 report.pdf 或 screenshot.png',
      mimeType: 'MIME 类型',
      mimeTypePlaceholder: '例如 application/pdf 或 image/png',
      advanced: '高级参数',
      apiKeyID: 'API Key ID',
      apiKeyIDHint: '填写后按该 Key 的豁免策略演练，留空表示不关联。',
      headerLevel: '请求头密级',
      headerLevelHint: '0 表示不提供。',
      submit: '开始演练',
      emptyInput: '请填写测试文本或添加多模态输入',
      policyDisabled: '当前线上总开关处于关闭状态；演练模式已强制执行检测（不写入审计日志）。',
      ignoreEnabled: '演练模式忽略总开关',
      result: '演练结果',
      finalAction: '最终动作',
      dataLevel: '数据等级',
      sensitive: '判定为敏感',
      attachmentHit: '命中多模态管控',
      exempt: '豁免策略',
      latency: '耗时',
      snapshotVersion: '快照版本',
      maskedText: '遮挡后文本',
      copyMasked: '复制',
      hits: '命中明细',
      noHits: '没有命中',
      columns: {
        rule: '规则',
        type: '类型',
        category: '分类',
        action: '动作',
        level: '密级',
        range: '位置',
        preview: '脱敏预览'
      },
      failed: '演练失败：{message}'
    },
    compliance: {
      title: '豁免与合规',
      keyPolicies: 'API Key 豁免与默认等级',
      keyPoliciesHint: '只针对极少数特殊 Key 配置默认密级与豁免模式。保存后立即生效，无需发布快照。',
      addKeyPolicy: '新增 Key 例外',
      columns: {
        apiKeyID: 'API Key ID',
        defaultLevel: '默认密级',
        exemptMode: '豁免模式',
        categories: '豁免分类',
        remark: '备注',
        updatedAt: '更新时间'
      },
      exemptModes: {
        none: '不豁免',
        full_bypass: '完全跳过',
        shadow_only: '仅审计不拦截（灰度观察）',
        category_exempt: '按分类豁免'
      },
      keyForm: {
        createTitle: '新增 Key 例外',
        editTitle: '编辑 Key 例外',
        apiKeyID: 'API Key ID',
        apiKeyIDHint: '编辑时不可修改。',
        defaultLevel: '默认密级',
        defaultLevelHint: '作为该 Key 所有请求的最低起步密级（只升不降；例如高密业务专属 Key 可设为 L5 强制走内网）。',
        exemptMode: '豁免模式',
        categories: '豁免分类',
        categoriesHint: '点击下方常用分类快捷添加，或输入自定义分类标识后回车。',
        categoriesPlaceholder: '输入自定义分类后回车',
        categoriesRequired: '按分类豁免时必须填写至少一个分类',
        remark: '备注',
        save: '保存',
        saved: 'Key 例外已保存',
        keyNotFound: 'API Key 不存在，请检查 ID'
      },
      deleteKeyPolicy: '删除 Key 例外',
      deleteKeyPolicyBody: '确定删除这个 Key 的例外配置吗？',
      accounts: '供应商账号合规属性',
      accountsHint: '约定账号能承载的最高密级，以及是否属于内网合规账号。保存后立即生效，无需发布快照。',
      accountSearch: '搜索账号',
      accountColumns: {
        account: '账号',
        platform: '平台',
        id: 'ID',
        maxLevel: '最高密级',
        internal: '内网合规',
        loading: '读取中…',
        actions: '操作'
      },
      configure: '合规配置',
      accountForm: {
        title: '账号合规属性',
        maxLevel: '最高密级',
        maxLevelHint: '缺省按 1 级处理。',
        isInternal: '内网合规账号',
        isInternalHint: '开启后，命中「限定内网合规账号」策略的请求才会路由到该账号。',
        configured: '已配置',
        notConfigured: '未配置（按默认值）',
        save: '保存',
        saved: '账号合规属性已保存',
        unavailable: '账号服务未接入，暂时无法读写账号合规属性。'
      },
      loadFailed: '加载失败：{message}'
    },
    events: {
      title: '安全审计',
      subtitle: '旁路记录每一次命中与处置，只读',
      filter: {
        requestID: '请求 ID',
        action: '最终动作',
        dataLevel: '密级',
        apiKey: 'API Key',
        user: '用户',
        range: '时间范围',
        all: '全部',
        /** 远程搜索的 placeholder / 空态 / 失败态：三种状态都要说清楚，别留白。 */
        userSearch: '搜索姓名或邮箱',
        userEmpty: '没有匹配的用户',
        userSearchFailed: '用户搜索失败，请重试',
        apiKeySearch: '搜索 Key 名称、前缀或 ID',
        apiKeyEmpty: '没有匹配的 API Key',
        apiKeySearchFailed: 'API Key 搜索失败，请重试',
        /** 搜索框里是纯数字时给出的显式选项：选中即按 ID 精确筛选。 */
        userByID: '按上游用户 ID {id} 精确筛选（非自然人）',
        apiKeyByID: '按 Key ID {id} 精确筛选',
        /** 已选值不在当前搜索结果里时的兜底文案：两种 ID 空间分开写，别混成一个「用户」。 */
        userFallback: '上游用户 #{id}',
        personFallback: '自然人 #{id}',
        apiKeyFallback: 'API Key #{id}',
        apiKeyDeleted: '（已删除）'
      },
      rangeTooLong: '时间跨度不能超过 93 天',
      /**
       * 存储模式状态条：说明这份审计数据的能力边界，不是本次列表的来源（列表永远读 PG）。
       * es_full 是正向语义，pg_fallback 是警示语义，两者都必须把「能做什么」说清楚。
       */
      storage: {
        label: '存储模式',
        es_full: '完整强审计（PG 索引 + ES 完整报文）',
        es_fullHint: '可按字段查看原文高亮，并可展开完整报文',
        pg_fallback: '基础兜底模式（PG 索引 + 命中摘录，未开启 ES）',
        pg_fallbackHint: '完整报文与字段高亮不可用'
      },
      /** 聚合视图 / 明细视图的切换与说明。 */
      views: {
        label: '审计视图',
        grouped: '聚合视图',
        detail: '明细视图',
        /** 聚合视图旁边的口径说明：分组会随策略/规则版本变化而重算。 */
        groupedHint: '仅展示安全命中记录，策略/规则版本变更后会重新分组',
        /** 切到聚合视图时时间范围超过 7 天的拦截提示。 */
        groupedBlocked: '聚合视图仅支持最近 7 天',
        groupedRangeTooLong: '聚合视图仅支持最近 7 天的时间范围，请缩小时间范围或切换到明细视图'
      },
      /** 聚合行的重复触发标签与入口。 */
      groupCount: '×{n} 次',
      groupCountLabel: '该分组共 {n} 次触发，查看同组记录',
      viewGroup: '查看同组记录',
      /** 同组记录（在同一个抽屉里换内容，不嵌套抽屉）。 */
      group: {
        title: '同组记录',
        summary: '共 {n} 次触发 · 首次 {first} · 最近 {last}',
        backToGrouped: '返回聚合视图',
        crumbRoot: '聚合视图',
        crumbGroup: '同组记录',
        empty: '这一组没有记录',
        loadFailed: '加载同组记录失败：{message}',
        columns: {
          createdAt: '时间',
          requestID: '请求 ID',
          action: '最终动作',
          level: '密级',
          hitCount: '命中数',
          actions: '操作'
        }
      },
      /** 完整报文：只在 es_full 下可用。 */
      body: {
        view: '查看完整报文 JSON',
        download: '下载完整报文 JSON',
        title: '完整报文',
        /** pg_fallback 时按钮置灰的原因，直接写在按钮旁边，不藏在 tooltip 里。 */
        disabled: '未开启请求日志（ES），无法获取完整报文',
        loadFailed: '获取完整报文失败：{message}',
        copy: '复制完整报文',
        empty: '这份报文没有内容'
      },
      columns: {
        createdAt: '时间',
        owner: '用户 / API Key',
        source: '来源',
        protocolEndpoint: '协议 / 入口',
        action: '最终动作',
        level: '密级',
        sensitive: '敏感',
        hitCount: '命中数',
        actions: '操作'
      },
      sources: {
        gateway: '网关',
        moderation_api: '检测 API'
      },
      detail: '详情',
      empty: '没有符合条件的审计记录',
      loadFailed: '加载审计记录失败：{message}',
      drawer: {
        title: '审计详情',
        /** 四段式：请求与身份 / 安全处置意见 / 原文与命中高亮 / 命中规则明细。 */
        sections: {
          request: '请求与身份',
          verdict: '安全处置意见',
          excerpt: '原文与命中高亮',
          hits: '命中规则明细'
        },
        request: '请求信息',
        requestID: '请求 ID',
        /** 请求 ID 的去向：调用明细 · 全平台，按这条请求的 id 与当天日期打开。 */
        toUsage: '在调用明细中查看这条请求',
        copyRequestID: '复制请求 ID',
        source: '来源',
        protocol: '协议',
        endpoint: '入口',
        model: '模型',
        apiKey: 'API Key',
        user: '用户',
        team: '团队',
        groupID: '分组 ID',
        createdAt: '时间',
        verdict: '判定',
        finalAction: '最终动作',
        dataLevel: '密级',
        sensitive: '敏感内容',
        hitCount: '命中数',
        latency: '耗时',
        snapshotVersion: '快照版本',
        policyVersion: '策略版本',
        attachment: '附件命中',
        /** 豁免状态与两级默认密级：后端没下发时整行不渲染，不用「—」冒充「未豁免」。 */
        exempt: '豁免状态',
        headerLevel: '请求头密级',
        excerpt: '输入摘要',
        /** reveal 返回的原文来自哪一份存储：ES 才有字段级高亮。 */
        revealSource: '原文来源',
        revealSources: {
          es_full: 'ES 完整报文',
          pg_fallback: 'PG 兜底'
        },
        /** PG 兜底没有字段级原文，只有摘录 + 命中明细里的脱敏预览。 */
        revealPgFallbackHint: 'PG 兜底模式只提供命中摘录，没有字段级原文与高亮。',
        /** 有命中的脱敏上下文：存的是命中点前后的窗口，block 行也是窗口，不再是 [BLOCKED]。 */
        excerptHint: '已脱敏上下文：命中点前后各约 100 字，命中内容已替换为标记。',
        /** 有命中的原始片段：存的是命中处的明文。 */
        excerptHintRaw: '原始片段：命中内容未脱敏，明文保存在审计表中，默认隐藏。',
        /** 零命中的原始片段：存的是请求原文前 256 字，跟「命中内容」无关。 */
        excerptHintRawClean: '原始片段：该请求未命中任何规则，此处保留的是请求原文的前 256 字，默认隐藏。',
        /** 零命中的纯净放行抽检行存的是请求原文前 256 字，不能跟着说「已脱敏」。 */
        excerptHintClean: '纯净放行抽检片段：该请求未命中任何规则，此处保留的是请求原文的前 256 字。',
        /** 严格脱敏一个字都不存，只剩两种标记。 */
        excerptHintStrict: '严格脱敏：只记录命中的规则与位置，不保存任何原文；阻断请求记为 [BLOCKED]，其余命中记为 [REDACTED]。',
        /** 摘录区的留存模式标签。历史行（excerpt_mode 为空）按「脱敏上下文」兜底。 */
        excerptModes: {
          strict_redacted: '严格脱敏',
          masked_context: '脱敏上下文',
          raw_excerpt: '原始片段',
          /** 迁移前的行：写入时还没有留存模式，只落了标记。 */
          legacy: '历史记录'
        },
        /** 历史行只存了标记，没有原文，也没有上下文——不能套用 masked_context 的说法。 */
        excerptHintLegacy: '该事件写入时还没有留存模式，只记录了标记，未保存原文。',
        excerptMaskedHint: '原文未脱敏，已遮罩',
        /** 遮罩态里的占位文案：原文根本没下发，靠这句话撑起「有内容但被遮住」的观感。 */
        excerptPlaceholder: '原文已隐藏，点击展开查看',
        excerptReveal: '展开查看原文',
        excerptRevealFailed: '展开失败：{message}',
        /**
         * 命中字段原文卡片区：reveal 拿回 `fields` 后逐张渲染，每张卡片是一个字段窗口。
         * 段由后端切好，前端只把 `hit` 有值的段包进 <mark>。
         */
        fields: {
          /** 卡片区的标题与提示：有卡片时替换掉「输入摘要」那一句。 */
          sectionTitle: '命中字段原文',
          hint: '按字段展示命中点附近的原文（{n} 个字段）。高亮处为命中内容，悬停可看规则、密级与动作。',
          /** 卡片头部的三项事实：多少处命中、窗口多大。 */
          hitCount: '命中 {n} 处',
          /**
           * 写入时记录的命中数 ≠ 窗口里能定位的高亮段数时补的括号说明。
           * 常见原因：同一段文本被两条规则命中会合并成一个 <mark>；窗口被截断也会少算。
           */
          hitCountLocatable: '命中 {hits} 处（可定位 {marks} 处）',
          size: '{size} KiB',
          /** 字段比扫描预算还长时，这个数字只是已存前缀的大小，不是字段全文。 */
          sizeTruncated: '{size} KiB / 已截断',
          /**
           * 截断是扫描预算造成的，保留的是网关**实际检查过**的部分——这是安全语义，不是存储缺陷，
           * 所以文案说「扫描预算 / 已检查」，不说「我们只存了一段」。
           */
          truncated: '该字段超过网关单请求 256 KiB 的扫描预算，仅保留已检查的前 256 KiB。',
          /** 保留期已过，窗口被清理：整卡换成空态，不渲染任何原文。 */
          expired: '原文已被保留期清理',
          /** 全部字段都被清理时的兜底说明：下面的摘要不是原文，是写入时留下的摘录。 */
          allExpired: '{n} 个命中字段的原文均已清理，以下是事件写入时保留的摘要。',
          expand: '展开',
          collapse: '收起',
          /** 长文本卡片内的定位联动。 */
          prev: '上一处',
          next: '下一处',
          position: '{index}/{total}',
          /** <mark> 的悬浮提示：规则名 · 密级 · 动作。 */
          markTitle: '{rule} · 密级 L{level} · {action}',
          /** 内容合规类规则没有企业密级，提示里不出现 L1。 */
          markTitleNoLevel: '{rule} · 密级不适用 · {action}',
          /** 角色标签；未知角色回退显示原值。 */
          roles: {
            user: '用户',
            assistant: '助手',
            tool: '工具',
            system: '系统'
          }
        },
        hits: '命中明细',
        /** 命中明细行可点时的提示：点一行就跳到对应字段的那处命中。 */
        hitsLocateHint: '点任意一行，展开对应字段卡片并定位到那处命中。',
        /** 历史行的 hits_json 没有 rule_name / field_path / role，两列显示 — 是正确降级，说一句免得被当成 bug。 */
        hitsLegacyHint: '历史记录未保存规则名称与触发位置。',
        noHits: '没有命中明细',
        columns: {
          ruleName: '规则名称',
          ruleID: '规则 ID',
          type: '类型',
          category: '分类',
          action: '动作',
          level: '密级',
          location: '触发位置',
          range: '位置',
          preview: '脱敏预览'
        }
      }
    },
    enums: {
      ruleType: {
        keyword: '关键词',
        whitelist: '白名单',
        builtin: '内置识别器',
        regex: '正则表达式'
      },
      /**
       * 规则的 category 是自由文本（词表导入会写入 content_* 系列），这里只覆盖已知取值；
       * 未知分类由调用方回退显示原值，绝不把英文原词直接摊到界面上。
       */
      category: {
        pii: '个人隐私',
        secret: '密钥凭证',
        classified: '密级公文',
        infra: '内网设施',
        content_illegal: '违法违禁',
        content_abuse_en: '英文辱骂',
        content_politics: '涉政敏感',
        content_violence: '暴恐极端',
        content_porn: '色情低俗',
        prompt_injection: '提示词注入',
        general: '通用'
      },
      /**
       * 密级的中文说明。运维不该背 1–7 的含义，所以每个密级控件都用完整文案；
       * 表格与筛选栏用 dataLevelShort，避免把列撑宽。
       */
      dataLevelOptions: {
        0: '不提供（不通过请求头提级）',
        1: 'L1 · 公开（普通对话、公开信息，不限模型）',
        2: 'L2 · 内部一般（一般内部沟通资料）',
        3: 'L3 · 内部受限（邮箱、车牌、统一社会信用代码）',
        4: 'L4 · 敏感（手机号、内网 IP，默认触发兜底阈值）',
        5: 'L5 · 高敏（身份证、银行卡、多模态输入）',
        6: 'L6 · 机密（JWT、数据库连接串、云 AK、机密公文）',
        7: 'L7 · 绝密（PEM 私钥、核心云凭证、绝密公文）'
      },
      /** 网关协议：列表与详情抽屉都显示这个友好名，未知协议回退原值。 */
      protocol: {
        openai_chat: 'OpenAI Chat',
        openai_responses: 'OpenAI Responses',
        anthropic: 'Anthropic Messages',
        gemini: 'Gemini',
        openai_media: 'OpenAI 媒体'
      },
      dataLevelShort: {
        1: 'L1 · 公开',
        2: 'L2 · 内部一般',
        3: 'L3 · 内部受限',
        4: 'L4 · 敏感',
        5: 'L5 · 高敏',
        6: 'L6 · 机密',
        7: 'L7 · 绝密'
      },
      action: {
        allow: '放行',
        shadow: '影子记录',
        warn: '放行并记录',
        mask: '遮挡',
        hard_filter: '限定内网合规账号',
        block: '阻断'
      },
      maskStyle: {
        replace: '整体替换',
        keep_3_4: '保留前 3 后 4',
        keep_last_4: '保留后 4 位',
        keep_domain: '保留邮箱域名'
      },
      matchMode: {
        auto: '自动',
        word_boundary: '词边界',
        substring: '子串'
      },
      failMode: {
        fail_open: '故障放行',
        fail_closed: '故障阻断'
      },
      exemptMode: {
        none: '不豁免',
        full_bypass: '完全跳过',
        shadow_only: '仅审计不拦截（灰度观察）',
        category_exempt: '按分类豁免'
      },
      source: {
        gateway: '网关',
        moderation_api: '检测 API'
      },
      detectorNames: {
        phone_cn: '中国大陆手机号',
        id_card_cn: '18位身份证号',
        bank_card: '银行卡号',
        email: '电子邮箱',
        private_key: '私钥块(PEM)',
        cloud_ak_sk: '云/AI平台AK-SK',
        uscc_cn: '统一社会信用代码',
        jwt_token: 'JWT 令牌',
        db_conn_uri: '数据库/中间件连接串',
        internal_ip: '内网 IPv4 地址',
        cn_plate: '中国大陆车牌号',
        cn_travel_id: '中国护照/港澳台通行证'
      },
      /**
       * 每个内置识别器的一句话说明，显示在规则表的中文名下方。研发凭证类（jwt_token /
       * db_conn_uri）默认关闭，因为 Agent 经常需要把配置原样透传，开启会误伤。
       */
      detectorDesc: {
        phone_cn: '识别中国大陆 11 位手机号，命中后按规则遮挡或阻断。',
        id_card_cn: '识别 18 位身份证号，校验位与出生日期都通过才命中。',
        bank_card: '识别通过 Luhn 校验的银行卡号，排除时间戳等纯数字串。',
        email: '识别电子邮箱地址，可按域名保留遮挡。',
        private_key: '识别 PEM 私钥块，默认直接阻断（若改为遮挡则整段密钥材料一并替换）。',
        cloud_ak_sk: '识别云厂商与 AI 平台的 AK/SK，按字符熵判断是否为真密钥。',
        uscc_cn: '识别统一社会信用代码，校验 GB 32100 校验位。',
        jwt_token: '识别 JWT 令牌，校验头部算法与签名熵。默认关闭，避免影响 Agent 传递配置，可按需开启。',
        db_conn_uri: '识别数据库与中间件连接串里的密码。默认关闭，避免影响 Agent 传递配置，可按需开启。',
        internal_ip: '识别 RFC 1918 内网 IPv4 地址，排除版本号语境。默认关闭，可按需开启。',
        cn_plate: '识别中国大陆车牌号，含新能源 6 位号牌。默认关闭，可按需开启。',
        cn_travel_id: '识别护照、港澳台通行证号，需邻近出现证件语境词。默认关闭，可按需开启。'
      }
    },
    common: {
      yes: '是',
      no: '否',
      cancel: '取消',
      confirm: '确定',
      save: '保存',
      delete: '删除',
      edit: '编辑',
      close: '关闭',
      loading: '加载中…',
      retry: '重试',
      level: 'L{level}',
      /**
       * 内容合规类规则没有密级：表格里显示 `—`（复用 none），title 用这句解释为什么不是数字。
       * 事件级密级（整条请求的评级）照常显示 L1–L7，不要套这句。
       */
      levelNotApplicable: '内容合规规则不参与数据密级评定',
      none: '—'
    }
  }
}
