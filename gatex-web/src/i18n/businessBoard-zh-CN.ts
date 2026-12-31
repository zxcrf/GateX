/**
 * Messages of 运营报表 (docs/gatex/design/business-token-board.md §6), merged into the catalogue as `businessBoard` by
 * ./index.ts. The page itself holds to two rules of the design: no technical troubleshooting wording and no guess about
 * what people use the gateway for, so every string below states a figure or where it comes from.
 *
 * The copy a pure function writes — the 速览 sentences and the 环比 labels — is here too, and
 * views/business/businessBoardState.ts reads this same object: one source for what the page says.
 */
export default {
  title: '运营报表',
  subtitle: '业务采用 · 成本归因 · 模型体验 · 实名治理',

  scope: { label: '范围', platform: '全平台', team: '团队', subtree: '含下级团队' },
  period: { label: '周期', mtd: '本月至今', lastMonth: '上月', wtd: '本周至今', custom: '自定义', start: '开始日期', end: '结束日期', edit: '调整自定义日期范围' },

  /** What the picker says before it leaves a custom window alone. */
  customError: { order: '结束日期不能早于开始日期', long: '自定义范围最多 93 天' },

  /** 环比: 同期 while the period still runs, the whole one before it once it has ended. */
  compare: { monthPartial: '较上月同期', month: '较上月', weekPartial: '较上周同期', week: '较上周', custom: '较上期' },

  window: {
    range: '{start} 至 {end}',
    partial: '进行中，已过 {days} 天',
    complete: '完整周期',
    snapshot: '快照 {at}',
    shortRange: '{start} ~ {end}',
    shortPartial: '已过 {days} 天',
    /** 运营报表按整点汇总出数 (#197)：窗口终点是已闭合的小时水位，不是当前时刻。 */
    watermark: '每小时更新 · 截止至 {at}',
    /** 工具条上的紧凑胶囊：只到整点，完整日期在水位 span 的 tooltip 里（1280 宽不折行）。 */
    watermarkShort: '每小时更新 · {at}',
    /** A running period whose first hour has no summary yet: a legal empty state, never a 400. */
    emptyHour: '本周期首小时汇总生成中，汇总完成后将按小时更新。',
    since: '{start} 起',
    sinceShort: '{start} 起'
  },

  /** 数据汇总完整性 (issue 198)：周期栏下方的提示条，全覆盖时静默。 */
  coverage: {
    title: '数据汇总完整性',
    pending: '所选周期内部分时段尚未完成汇总，系统会在下次调度时自动补全。',
    catchingUp: '部分时段正在补跑汇总，数字会随后更新。',
    stalled: '部分时段的汇总出现延迟，系统正在重试，稍后会自动更新。',
    complete: '所选周期已全部汇总。',
    days: '{n} 天受影响',
    dayList: '未完整汇总的日期：{days}',
    dayMissing: '{date}（未汇总）',
    dayPartial: '{date}（部分汇总）',
    gap: '{start} 至 {end}（{hours} 小时）',
    gapDetail: '缺失 {missing} 小时 · 部分 {partial} 小时',
    expand: '查看详情',
    collapse: '收起',
    jobsLink: '前往调度运维',
    nextRun: '下次汇总 {at}',
    schedule: { hourly: '小时汇总', daily: '日校准' },
    scheduleState: {
      running: '执行中',
      succeeded: '已成功',
      failed: '失败',
      blocked: '已阻塞',
      idle: '待命',
      unknown: '未知'
    },
    disabled: '已暂停',
    failures: '连续失败 {n} 次',
    lastError: '最近错误',
    trendNote: '未完整汇总，不作 0 计：{days}'
  },

  actions: {
    refresh: '刷新',
    retry: '重试',
    export: '导出运营报表',
    exportPivot: '导出全量',
    exporting: '正在导出…',
    exportFailed: '导出失败，请稍后重试',
    copyBrief: '复制速览',
    copied: '已复制本期运营速览',
    copyFailed: '当前环境不支持自动复制',
    exportShort: '导出',
    copyShort: '复制'
  },

  brief: {
    title: '本期运营速览',
    expand: '展开全部',
    collapse: '收起',
    empty: '当前范围与周期内暂无调用记录。',
    prev: '上一条事实',
    next: '下一条事实',
    pause: '暂停轮播',
    resume: '继续轮播',
    total: '总量与形态：累计 {tokens} Token（输入 {input} / 输出 {output}），输入复用率 {reuse}，调用 {calls} 次，平均输入 ISL {isl}、平均输出 OSL {osl}（{compare}）。',
    experience: '体验健康：流式 TTFT 均值 {ttft}，Token 加权输出吞吐 {tps}，共 {samples} 个延迟样本。',
    sla: '延迟达标率：快响应（TTFT ≤ 1000 ms）{fast}，慢请求（TTFT > 3000 ms）{slow}（{compare}）。',
    adoption: '组织活跃：在编活跃 {active} / {total} 人（渗透率 {penetration}），覆盖 {teams} 个部门，单日峰值 {peak} 人。',
    cost: '成本与单效：本期费用 {cost}，每百万 Token 均价 {perMillion}，日均 {daily}。'
  },

  kpi: {
    tokens: '总 Token 消耗',
    calls: '调用次数与形态',
    experience: '模型体验健康',
    experienceHelp: 'TTFT 均值为流式请求首 Token 时间的样本均值（右删失，与运营透视同一可加口径），不含客户端中断的请求。',
    activity: '组织活跃与渗透',
    cost: '成本与单效',
    input: '输入',
    output: '输出',
    reuseRate: '复用率',
    isl: '平均输入 ISL',
    osl: '平均输出 OSL',
    islShort: 'ISL',
    oslShort: 'OSL',
    tps: '输出吞吐',
    penetration: '渗透率',
    activeShort: '在编活跃',
    coveredTeams: '覆盖部门',
    totalCost: '总费用',
    perMillion: '每百万 Token',
    dailyAverage: '日均',
    faster: '更快',
    slower: '更慢',
    samples: '{n} 个延迟样本',
    fastRate: '快响应达标率',
    slowRate: '慢请求占比',
    fastRateShort: '快响应',
    slowRateShort: '慢请求',
    slaTitle: '快响应 = 右删失 TTFT ≤ 1000 ms；慢请求 = 右删失 TTFT > 3000 ms；分母为该窗口全部延迟样本。',
    slaCompare: '{label} 快响应 {fast} · 慢请求 {slow}',
  },

  empty: { panel: '当前范围与周期内暂无调用记录' },

  error: { panel: '这块数据加载失败', retry: '重试', timeout: '查询超时，请缩小统计范围后重试', range: '统计范围无效，请调整日期后重试' },

  trends: {
    tokens: '每日 Token 走势',
    cost: '每日费用走势',
    modeToken: 'Token',
    modeCost: '费用',
    dailyAverage: '日均（虚线）',
    dailyAverageShort: '日均',
    peakDay: '峰值 {day}',
    experience: '体验健康（TTFT / 吞吐）',
    experienceSub: '左轴 TTFT ms · 右轴 tok/s',
    ttft: 'TTFT 均值',
    tps: '输出吞吐',
    dau: '组织粘性（DAU）',
    peakDau: '单日峰值 {n} 人',
    elapsed: '已过 {days} 天',
    clickHint: '点击日期联动下钻',
    tiers: { low: '低频', regular: '常规', high: '高频' },
    tierDays: '{min}–{max} 天',
    tierDaysOne: '{min} 天',
    tierDaysOpen: '≥ {min} 天'
  },

  /** 多维运营透视 (#168): 6 维编排器、6 个预设、3 套列视图、层内分页与服务端全量导出。 */
  pivot: {
    title: '多维运营透视',
    subtitle: '统一承接部门 / API Key / 用户 / 模型 / 业务分类全部视角，通过快捷预设一键切换并支持逐层下钻',
    presetLabel: '快捷预设',
    /** 维度编排槽的第二排：芯片序列前的小标签（issue 208）。 */
    hierarchyLabel: '下钻层级',
    preset: {
      default: '默认运营 6 维',
      dept: '按部门',
      key: '按 API Key',
      user: '按用户',
      model: '按模型',
      task: '按业务分类'
    },
    dim: { day: '日', dept: '部门', user: '用户', api_key: 'API Key', model: '模型', task_category: '业务分类' },
    add: '添加维度',
    addHint: '最多 6 层，至少 1 层',
    remove: '移除该维度',
    left: '前移一层',
    right: '后移一层',
    expand: '展开下一层',
    collapse: '收起',
    expandFirst: '展开首层',
    expandFirstTitle: '展开前 10 个根行',
    collapseAll: '全部收起',
    empty: '当前范围与周期内暂无透视数据',
    zeroNote: '当前范围与周期内暂无调用记录，以下为在编部门的零用量行',
    emptyChildren: '该节点下无更细数据',
    truncated: '本层展示前 {shown} / 共 {total}',
    loadMore: '加载更多（已显示 {shown} / 共 {total} 项）',
    loadMoreBusy: '加载中…',
    totalRow: '总计',
    group: { usage: '用量与成本', shape: '请求形态', qoe: '体验与速度' },
    colsetLabel: '列视图',
    colset: { all: '全部指标', usage: '用量与成本', qoe: '体验与形态' },
    col: { requests: '调用次数', prompt: '输入 Token', output: '输出 Token', total: '总 Token', share: '占比', reuse: '输入复用率', activeUsers: '活跃人数', cost: '费用', isl: '平均输入 ISL', osl: '平均输出 OSL', ttft: '延迟 TTFT', tps: '输出吞吐' },
    shareParent: '占父级/总计',
    shareTotal: '占当前范围总计 {pct}',
    shareParentOf: '占上级「{parent}」{pct}',
    tokenUnit: 'tok/req',
    search: '搜索部门、实名用户、Key、模型或分类',
    /** 六个独立多选筛选器：模型 / 业务分类 / 日期（issue 200），部门 / 用户 / API Key（issue 201），与维度层级互不干扰。 */
    slicer: {
      /** 数据筛选行前的小标签（issue 208）。 */
      label: '筛选',
      model: '模型',
      taskCategory: '业务分类',
      day: '日期',
      department: '部门',
      user: '用户',
      apiKey: 'API Key',
      search: '搜索选项',
      clear: '清除',
      clearAll: '清除筛选',
      empty: '当前窗口暂无可选项'
    },
    special: { fallback: '历史兜底', selfHint: '直属成员（团队根自身的用量）' },
    task: {
      software: '编程',
      data: '数据',
      information: '信息',
      writing: '写作',
      assistance: '助理',
      creative: '创意',
      media: '媒体',
      retrieval: '检索',
      unknown: '未识别',
      unlabelled: '未打标'
    },
    note: '口径说明：输入 Token = 未缓存输入 + 缓存写入 + 缓存读取（Total Prompt）；TTFT 为右删失下界均值；输出吞吐 = Token 加权解码速度；业务分类对齐 tasktag 8 大类，并显式区分「未识别」与「未打标」。',
    retry: '重试'
  },

  health: {
    platformLabel: '服务可用率与响应：',
    teamLabel: '响应统计（当前范围）：',
    availability: '可用率 {rate}（不含客户端错误）',
    unavailable: '可用率暂不可用',
    response: '平均响应 {seconds}（基于 {n} 次调用）',
    responseNone: '平均响应 —'
  },

  method: {
    title: '数据口径说明：',
    range: '{start} 至 {end}（{timezone} 时区）',
    partial: '进行中周期仅统计已过 {days} 个自然日，环比对比上一周期等长前缀，日均按已过天数计算',
    complete: '完整自然周期，环比对比上一完整周期',
    dept: '部门按成员当前所属部门统计，含已移除、已软删与未归属账号的兜底行',
    token: '输入 Token＝Total Prompt（未缓存输入＋缓存写入＋缓存读取）',
    rate: '输入复用率＝复用 Token ÷ 全部输入 Token',
    shape: 'ISL／OSL 为有用量请求的平均输入／输出 Token；TTFT 为右删失下界口径的均值；输出吞吐＝Token 加权解码速度（Σ输出 Token ÷ 解码秒数）',
    task: '业务分类按 tasktag 八大类统计，并显式区分「未识别」与「未打标」',
    penetration: '渗透率＝在编活跃成员 ÷ 在编成员，无在编成员时显示 —',
    format: '数字统一采用 K / M / B 缩放，与全站一致',
    cost: '费用按平台模型配置单价估算',
    zeroCost: '当前为内部零计费环境，费用列已自动隐藏'
  }
}
