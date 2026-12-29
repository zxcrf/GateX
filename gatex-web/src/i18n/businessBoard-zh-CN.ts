/**
 * Messages of 业务用量看板 (docs/gatex/design/business-token-board.md §6), merged into the catalogue as `businessBoard`
 * by ./index.ts. The page itself holds to two rules of the design: no technical troubleshooting wording and no guess about
 * what people use the gateway for, so every string below states a figure or where it comes from.
 *
 * The copy a pure function writes — the 速览 sentences, the 环比 labels, the CSV headers — is here too, and
 * views/business/businessBoardState.ts reads this same object: one source for what the page says.
 */
export default {
  title: '业务用量看板',
  subtitle: 'Token 采用度、部门 / 应用 / 用户排行与使用形态',

  scope: { label: '范围', platform: '全平台', team: '团队', subtree: '含下级团队' },
  period: { label: '周期', mtd: '本月至今', lastMonth: '上月', wtd: '本周至今', custom: '自定义', start: '开始日期', end: '结束日期', edit: '调整自定义日期范围' },

  /** What the picker says before it leaves a custom window alone. */
  customError: { order: '结束日期不能早于开始日期', long: '自定义范围最多 93 天' },

  /** 环比: 同期 while the period still runs, the whole one before it once it has ended. */
  compare: { monthPartial: '较上月同期', month: '较上月', weekPartial: '较上周同期', week: '较上周', custom: '较上期' },

  window: { range: '{start} 至 {end}', partial: '进行中，已过 {days} 天', complete: '完整周期', snapshot: '快照 {at}', shortRange: '{start} ~ {end}', shortPartial: '已过 {days} 天' },

  actions: {
    refresh: '刷新',
    retry: '重试',
    export: '导出汇总数据',
    copyBrief: '复制速览',
    copied: '已复制本期数据事实速览',
    copyFailed: '当前环境不支持自动复制',
    search: '搜索部门、应用、Key 或人员',
    exportShort: '导出',
    copyShort: '复制'
  },

  mask: { off: '姓名脱敏', onShort: '已脱敏', hint: '开启后页面与导出 CSV 中的姓名与邮箱均按首尾保留脱敏，邮箱保留域名' },

  brief: {
    title: '本期数据事实速览',
    expand: '展开全部',
    collapse: '收起',
    empty: '当前范围与周期内暂无调用记录。',
    prev: '上一条事实',
    next: '下一条事实',
    pause: '暂停轮播',
    resume: '继续轮播',
    total: '累计 {tokens} Token（{compare}），调用 {calls} 次，单次均耗 {avg} Token。',
    adoption: '在编活跃 {active} / {total} 人（渗透率 {penetration}），覆盖 {teams} 个部门，单日峰值 {peak} 人。',
    reuse: '输入复用率 {rate}，复用 Token 占总量 {share}。',
    concentration: 'Top 5 用户占 Token 总量 {top5}，待标注 API Key {unnamed} 个。',
    peakHour: '高峰时段 {hour}。'
  },

  kpi: {
    tokens: '累计 Token 消耗',
    calls: '模型调用次数',
    avgPerCall: '单次请求均耗',
    dailyAverage: '日均',
    reuseRate: '输入复用率',
    penetration: '组织渗透率',
    activeMembers: '在编活跃成员',
    coveredTeams: '覆盖部门',
    cost: '预估使用费用'
  },

  empty: {
    panel: '当前范围与周期内暂无调用记录',
    depts: '当前范围暂无部门数据',
    keys: '当前范围暂无匹配的 API Key',
    users: '当前范围暂无活跃用户',
    models: '当前范围暂无模型调用'
  },

  error: { panel: '这块数据加载失败', retry: '重试', timeout: '查询超时，请缩小统计范围后重试', range: '统计范围无效，请调整日期后重试' },

  trends: {
    tokens: '每日 Token 消耗走势',
    calls: '每日调用次数走势',
    dailyAverage: '日均（虚线）',
    dailyAverageShort: '日均',
    peakDay: '峰值 {day}',
    dau: '每日活跃人数与活跃分档',
    peakDau: '单日峰值 {n} 人',
    elapsed: '已过 {days} 天',
    tiers: { low: '低频', regular: '常规', high: '高频' },
    tierDays: '{min}–{max} 天',
    tierDaysOne: '{min} 天',
    tierDaysOpen: '≥ {min} 天',
    weekdays: '周内分布',
    weekday: { d1: '周一', d2: '周二', d3: '周三', d4: '周四', d5: '周五', d6: '周六', d7: '周日' },
    hours: '24 小时分布',
    peakHour: '高峰时段',
    peakHourShort: '高峰'
  },

  rankings: {
    tab: { dept: '部门排行', key: '应用 / API Key 排行', user: '活跃用户排行', pivot: '数据透视' },
    deptSort: { tokens: '高消耗', lowPenetration: '低渗透待推广' },
    keyMode: { key: '按单个 API Key', app: '按应用合并' },
    scale: { sqrt: '均衡缩放', linear: '线性缩放' },
    topN: '展示 Top {shown} / 共 {total} {unit}',
    unit: { dept: '个部门', key: '项', user: '人' },
    others: '其他 {count} 个部门合计',
    concentration: 'Top 5 占 {top5} · Top 10 占 {top10}',
    fallback: '历史兜底',
    self: '直属成员',
    unnamed: '待标注应用',
    ownerKey: '{name} 的 API Key',
    allNamed: '全部活跃 Key 已标注',
    unnamedCount: '{n} 个活跃 Key 待标注应用',
    multiKey: '{n} 个 Key · {people} 人 · {teams} 个部门',
    multiKeyEdit: '多 Key 合并行需切回「按单个 API Key」逐个编辑',
    editApp: '编辑应用名称',
    editHint: '复用现有应用名字段（最长 64 字），保存后排行榜立即更新',
    saved: '已保存应用名'
  },

  /** 数据透视 v2 (#162): 快捷预设、5 维编排器、2D 交叉热力矩阵 / 多指标树形表与导出。 */
  pivot: {
    presetLabel: '快捷预设',
    preset: {
      deptModel: '部门 × 模型',
      deptDay: '部门 × 日',
      deptUserModel: '部门 → 用户 → 模型',
      modelDeptUser: '模型 → 部门 → 用户',
      custom: '自定义层级'
    },
    dim: { dept: '部门', user: '用户', api_key: 'API Key', model: '模型', day: '时间（日）' },
    rowLabel: '行维度',
    columnLabel: '列维度',
    column: { none: '无（多指标）', model: '模型', day: '时间（日）', dept: '部门' },
    metricLabel: '主指标',
    metric: { total_tokens: 'Token 总量', requests: '调用次数', context_reuse_rate: '输入复用率', avg_tokens_per_request: '单次均耗', active_users: '活跃人数', cost: '费用' },
    add: '添加维度',
    addHint: '最多 5 层，至少 1 层',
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
    columnsTruncated: '列数超出上限，已将其余 {folded} 列折叠为「{bucket}」',
    total: '合计',
    totalRow: '总计',
    rowTotal: '行合计',
    shareParent: '占总计/父级',
    shareTotal: '占当前范围总计 {pct}',
    shareParentOf: '占上级「{parent}」{pct}',
    special: { other: '其他', earlier: '更早', fallback: '历史兜底', selfHint: '直属成员（团队根自身的用量）' },
    cellTitle: '{value} · 调用 {requests} 次 · {tokens} Token · 单次均耗 {avg} · 复用率 {reuse} · {users} 人',
    export: '导出当前透视',
    retry: '重试',
    col: { name: '名称', sub: '辅助信息', owner: '负责人', activeUsers: '活跃人数' }
  },

  col: {
    rank: '名次',
    dept: '部门',
    app: '应用 / Key',
    user: '用户',
    requests: '调用次数',
    tokens: 'Token 总量',
    share: 'Token 占比',
    cost: '费用',
    active: '活跃成员',
    members: '在编成员',
    penetration: '渗透率',
    owner: '负责人',
    team: '所属部门',
    models: '模型数',
    avg: '单次均耗',
    activeDays: '活跃天数',
    model: '模型'
  },

  model: {
    title: '模型占比与明细',
    count: '共 {n} 类模型',
    reuseRate: '输入复用率',
    other: '其他模型',
    sizeTitle: '请求规模分布',
    profileSubtitle: '单次请求 Token 分档',
    size: { light: '≤ 2K', medium: '2K–10K', heavy: '10K–50K', ultra: '＞ 50K', zero: '零 Token 请求' },
    readWriteTitle: 'Token 读写构成',
    readWrite: { newInput: '新输入内容', reuse: '复用 Token', output: '模型生成输出' },
    readWriteNote: '三段条口径为占总 Token 比例；「输入复用率」口径为复用占全部输入比例'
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
    rate: '「输入复用率」＝复用 Token ÷ 全部输入 Token；「复用 Token 占总量」＝复用 Token ÷ 总 Token',
    size: '请求规模按单次请求 Token 数分档（≤2K / 2K–10K / 10K–50K / ＞50K），零 Token 请求单独计数',
    penetration: '渗透率＝在编活跃成员 ÷ 在编成员，无在编成员时显示 —',
    format: '数字统一采用 K / M / B 缩放，与全站一致',
    cost: '费用按平台模型配置单价估算',
    zeroCost: '当前为内部零计费环境，费用列已自动隐藏'
  },

  /** The exported file: three fixed tables under one header. The page composes it in businessBoardState.ts. */
  csv: {
    filename: '业务用量看板-{start}至{end}-快照{snapshot}.csv',
    title: '业务用量看板',
    rangeLabel: '统计范围',
    range: '{start} 至 {end}（{timezone} 时区）',
    periodLabel: '周期状态',
    partial: '进行中，已过 {days} 天',
    complete: '完整周期',
    snapshotLabel: '快照日期',
    deptSection: '部门排行',
    keySection: '应用 / API Key 排行',
    userSection: '活跃用户排行',
    deptHead: { code: '部门编码', name: '部门名称', requests: '调用次数', tokens: 'Token 总量', share: 'Token 占比', cost: '费用', active: '活跃成员', members: '在编成员', penetration: '渗透率', type: '类型' },
    keyHead: { app: '应用名', keyName: 'Key 名称', keyCount: 'Key 数量', owner: '负责人', team: '所属部门', requests: '调用次数', tokens: 'Token 总量', cost: '费用', masked: '脱敏 Key' },
    userHead: { name: '姓名', email: '邮箱', team: '所属部门', requests: '调用次数', tokens: 'Token 总量', avg: '单次均耗', activeDays: '活跃天数', models: '模型数', cost: '费用', type: '类型' },
    staffed: '在编',
    fallback: '历史兜底',
    people: '{n} 人',
    teams: '{n} 个部门',
    pivotFilename: '业务用量透视-{start}至{end}-{dims}.csv',
    pivotTitle: '业务用量透视 · {dims}',
    pivotMetricTitle: '业务用量透视 · {dims} · 列 {column}（{metric}）',
    pivotHead: { level: '层级', dim: '维度', name: '名称', sub: '辅助信息', owner: '负责人', requests: '调用次数', tokens: 'Token 总量', share: 'Token 占比', reuse: '输入复用率', avg: '单次均耗', active: '活跃人数', cost: '费用', rowTotal: '行合计' }
  }
}
