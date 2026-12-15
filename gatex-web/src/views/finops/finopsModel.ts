/**
 * FinOps 演示数据（只看硬件与算力侧）：12 台 8 卡 RTX 6000D 服务器跑 DeepSeek 推理 API，上一个自然月的账单、GPU 利用率
 * 与财务优化建议。
 *
 * 没有后端：GateX 不采集 GPU 遥测，也没有硬件成本台账，所以这是一份写在前端的确定性数据集（同一个账期每次生成的数完全一样，
 * 任何部署都能演示），页面上标明「演示数据」。页面上的每个数都由 `DEMO_ASSUMPTIONS` 和逐小时的利用率算出：卡时成本、闲置成本、
 * 每条建议的测算都一样，所以改一个假设，全页一起变，不会出现前后对不上的数字。
 *
 * 接真实数据时：逐小时利用率换成 DCGM（DCGM_FI_PROF_SM_ACTIVE）或 nvidia-smi 的采集值，账单换成财务的折旧台账、IDC 账单和电表读数，
 * `buildFinOpsReport` 的派生逻辑可以照用。
 */

/** 测算假设。金额单位都是人民币元。 */
export interface FinOpsAssumptions {
  nodes: number
  gpusPerNode: number
  gpuModel: string
  /** RTX 6000D：84 GB GDDR7（拆解与实测数据，NVIDIA 未公布官方规格）。 */
  gpuMemoryGB: number
  /** 额定板卡功耗（W）。 */
  gpuTdpW: number
  /** 每个推理副本占的卡数（单机 8 卡张量并行，一台一个副本）。 */
  gpusPerReplica: number
  modelName: string
  /** 整机采购价（含 8 张卡），元/台。 */
  serverPrice: number
  /** 直线折旧月数，无残值。 */
  depreciationMonths: number
  /** 硬件维保（延保与备件），占硬件原值的年费率。 */
  maintenanceRate: number
  /** 电价，元/kWh。 */
  electricityPrice: number
  pue: number
  /** 整机除 GPU 外的功耗（CPU、内存、网卡、风扇），W。 */
  hostPowerW: number
  /** 模型常驻、没有请求时的单卡功耗，W。 */
  gpuIdlePowerW: number
  /** 推理满载时的单卡功耗，W（实测推理负载到不了额定 600 W）。 */
  gpuBusyPowerW: number
  racks: number
  /** 高功率机柜月租，元/柜/月。 */
  rackPrice: number
  bandwidthMbps: number
  /** BGP 带宽，元/Mbps/月。 */
  bandwidthPrice: number
  /** 一台机器（一个副本）利用率 100% 时的吞吐，Token/s。输入含缓存命中。 */
  inputTpsAtFull: number
  outputTpsAtFull: number
  /** 账期的机群平均 GPU 利用率（生成数据时对齐到它）与上一账期的。 */
  targetUtil: number
  prevTargetUtil: number
  /** 合并副本后，峰时允许的目标利用率（GateX 资源队列与溢出策略兜住尖峰）。 */
  peakTarget: number
  /** 冗余台数（N+1）。 */
  redundancy: number
  /** 推理引擎提效（MTP 投机解码、Prefix Cache、调大批次）带来的单机吞吐提升，按保守值测算，须以压测为准。 */
  engineGain: number
  /** 低谷时段 [start, end)，小时。 */
  offPeakStart: number
  offPeakEnd: number
  /** 功耗封顶后 GPU 电耗下降的比例。 */
  powerCapSaving: number
  /** 功耗封顶值，W。 */
  powerCapW: number
}

export const DEMO_ASSUMPTIONS: FinOpsAssumptions = {
  nodes: 12,
  gpusPerNode: 8,
  gpuModel: 'RTX 6000D',
  gpuMemoryGB: 84,
  gpuTdpW: 600,
  gpusPerReplica: 8,
  modelName: 'DeepSeek',
  serverPrice: 580_000,
  depreciationMonths: 36,
  maintenanceRate: 0.03,
  electricityPrice: 0.85,
  pue: 1.35,
  hostPowerW: 900,
  gpuIdlePowerW: 95,
  gpuBusyPowerW: 470,
  racks: 6,
  rackPrice: 8_500,
  bandwidthMbps: 200,
  bandwidthPrice: 80,
  inputTpsAtFull: 9_000,
  outputTpsAtFull: 1_800,
  targetUtil: 0.352,
  prevTargetUtil: 0.322,
  peakTarget: 0.8,
  redundancy: 1,
  engineGain: 0.3,
  offPeakStart: 0,
  offPeakEnd: 8,
  powerCapSaving: 0.08,
  powerCapW: 450
}

/** 账期：一个自然月。 */
export interface BillMonth {
  year: number
  /** 1–12 */
  month: number
  days: number
  /** `2026-11` */
  label: string
  /** `2026-11-01` */
  start: string
  /** `2026-11-30` */
  end: string
}

const pad = (n: number) => String(n).padStart(2, '0')

export function monthOf(year: number, month: number): BillMonth {
  const days = new Date(year, month, 0).getDate()
  const label = `${year}-${pad(month)}`
  return { year, month, days, label, start: `${label}-01`, end: `${label}-${pad(days)}` }
}

/** 上一个自然月（本地时间）：账单只出已结束的月份。 */
export function lastMonth(now: Date): BillMonth {
  const y = now.getFullYear()
  const m = now.getMonth() // 0-based: the previous month, 1-based
  return m === 0 ? monthOf(y - 1, 12) : monthOf(y, m)
}

/* ------------------------------------------------------------------ 逐小时利用率 */

/** mulberry32：种子相同，序列相同。 */
function rng(seed: number): () => number {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

/** 标准正态（Box-Muller）。 */
function gauss(next: () => number): number {
  const u = Math.max(next(), 1e-12)
  return Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * next())
}

/** 工作日 24 小时的负载形状：白天两个高峰（上午 10–11 点、下午 3 点），午休回落，夜里低谷。 */
const WEEKDAY_SHAPE = [
  0.21, 0.18, 0.16, 0.15, 0.15, 0.16, 0.19, 0.25, 0.35, 0.45, 0.5, 0.51, 0.45, 0.47, 0.5, 0.52, 0.51, 0.47, 0.41, 0.38, 0.39, 0.37, 0.33, 0.27
]
/** 周末：夜里与工作日相近，白天只剩 60% 的起伏。 */
const WEEKEND_FLOOR = 0.14
const WEEKEND_SWING = 0.6
/**
 * 各节点相对机群平均的负载系数（均值 1）：网关按会话粘性和 Prefix Cache 亲和选机，负载天然不均。
 * 12 号机是后加入的，权重最低。
 */
const NODE_SKEW = [1.17, 1.12, 1.08, 1.06, 1.04, 1.02, 0.99, 0.97, 0.95, 0.92, 0.88, 0.8]
/** 账期内流量的增长：月初到月末约 +6%。 */
const MONTH_GROWTH = 0.06
/** 显存占用：推理引擎启动时按 gpu_memory_utilization≈0.9 预留 KV Cache，和负载几乎无关。 */
const MEMORY_BASE = 0.885

export interface UtilSeries {
  month: BillMonth
  hours: number
  /** util[node][hour]，0..1。 */
  util: Float64Array[]
  /** 显存占用 [node]，0..1。 */
  memory: number[]
}

/** 星期几，周一 = 0 … 周日 = 6。 */
const weekday = (month: BillMonth, day: number) => (new Date(month.year, month.month - 1, day + 1).getDay() + 6) % 7

function shapeAt(month: BillMonth, hour: number): number {
  const day = Math.floor(hour / 24)
  const h = hour % 24
  const base = WEEKDAY_SHAPE[h]
  const s = weekday(month, day) >= 5 ? WEEKEND_FLOOR + (base - WEEKEND_FLOOR) * WEEKEND_SWING : base
  return s * (1 + MONTH_GROWTH * (day / Math.max(1, month.days - 1) - 0.5))
}

/** 一个账期的逐小时、逐节点利用率，机群平均对齐到 `target`。 */
export function generateUtil(month: BillMonth, target: number, nodes = NODE_SKEW.length): UtilSeries {
  const hours = month.days * 24
  const next = rng(month.year * 100 + month.month)
  // 机群层面的形状与小时级扰动（同一小时所有节点一起动）
  const fleet = new Float64Array(hours)
  for (let i = 0; i < hours; i++) fleet[i] = shapeAt(month, i) * (1 + 0.04 * gauss(next))
  const mean = fleet.reduce((s, x) => s + x, 0) / hours
  const scale = target / mean
  const util: Float64Array[] = []
  for (let n = 0; n < nodes; n++) {
    const row = new Float64Array(hours)
    const skew = NODE_SKEW[n % NODE_SKEW.length]
    for (let i = 0; i < hours; i++) row[i] = clamp(fleet[i] * scale * skew * (1 + 0.07 * gauss(next)), 0.03, 0.97)
    util.push(row)
  }
  // 节点噪声与截断让均值稍有偏离，再对齐一次，账单与利用率口径一致。
  const got = util.reduce((s, row) => s + row.reduce((a, x) => a + x, 0), 0) / (hours * nodes)
  for (const row of util) for (let i = 0; i < hours; i++) row[i] = clamp(row[i] * (target / got), 0.03, 0.97)
  const memory = Array.from({ length: nodes }, () => clamp(MEMORY_BASE + 0.012 * gauss(next), 0.85, 0.92))
  return { month, hours, util, memory }
}

const clamp = (x: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, x))

/** 第 p 分位（0..1），线性插值。 */
export function percentile(values: ArrayLike<number>, p: number): number {
  const a = Array.from(values).sort((x, y) => x - y)
  if (a.length === 0) return 0
  const pos = (a.length - 1) * p
  const lo = Math.floor(pos)
  const hi = Math.ceil(pos)
  return a[lo] + (a[hi] - a[lo]) * (pos - lo)
}

/* ------------------------------------------------------------------ 账单 */

export type BillItemKey = 'depreciation' | 'electricity' | 'colocation' | 'bandwidth' | 'maintenance'

export interface BillItem {
  key: BillItemKey
  amount: number
  prevAmount: number
  /** 计费依据里的参数（页面文案的插值）。 */
  basis: Record<string, string | number>
}

interface MonthCost {
  items: BillItem[]
  total: number
  gpuHours: number
  energyKWh: number
  gpuEnergyKWh: number
  /** 平均单卡功耗，W。 */
  avgGpuPowerW: number
  inputTokens: number
  outputTokens: number
  avgUtil: number
}

function costOf(series: UtilSeries, a: FinOpsAssumptions): Omit<MonthCost, 'items'> & { amounts: Record<BillItemKey, number> } {
  let gpuWh = 0
  let hostWh = 0
  let utilSum = 0
  let inTok = 0
  let outTok = 0
  for (const row of series.util) {
    for (let i = 0; i < series.hours; i++) {
      const u = row[i]
      utilSum += u
      gpuWh += a.gpusPerNode * (a.gpuIdlePowerW + u * (a.gpuBusyPowerW - a.gpuIdlePowerW))
      hostWh += a.hostPowerW
      inTok += u * a.inputTpsAtFull * 3600
      outTok += u * a.outputTpsAtFull * 3600
    }
  }
  const nodes = series.util.length
  const gpuHours = nodes * a.gpusPerNode * series.hours
  const energyKWh = ((gpuWh + hostWh) * a.pue) / 1000
  const hardware = nodes * a.serverPrice
  const amounts: Record<BillItemKey, number> = {
    depreciation: hardware / a.depreciationMonths,
    electricity: energyKWh * a.electricityPrice,
    colocation: a.racks * a.rackPrice,
    bandwidth: a.bandwidthMbps * a.bandwidthPrice,
    maintenance: (hardware * a.maintenanceRate) / 12
  }
  return {
    amounts,
    total: Object.values(amounts).reduce((s, x) => s + x, 0),
    gpuHours,
    energyKWh,
    gpuEnergyKWh: (gpuWh * a.pue) / 1000,
    avgGpuPowerW: gpuWh / gpuHours,
    inputTokens: inTok,
    outputTokens: outTok,
    avgUtil: utilSum / (nodes * series.hours)
  }
}

/* ------------------------------------------------------------------ 报告 */

export interface DailyUtil {
  /** `11-01` */
  label: string
  avg: number
  p95: number
}

export type NodeRole = 'always' | 'tidal' | 'release'

export interface NodeRow {
  name: string
  avg: number
  p95: number
  memory: number
  powerW: number
  cost: number
  idleCost: number
  /** 执行全部建议后这台机器的去向。 */
  role: NodeRole
}

export type AdviceKey = 'rightsize' | 'engine' | 'tidal' | 'powerCap' | 'showback' | 'deferCapex'
/** cash：账上直接少花的钱；capacity：腾出来的算力按卡时成本折算的价值（转给新业务、避免新购）；governance：不直接产生金额；capex：采购时点。 */
export type AdviceKind = 'cash' | 'capacity' | 'governance' | 'capex'
export type Effort = 'low' | 'medium' | 'high'

export interface Advice {
  key: AdviceKey
  kind: AdviceKind
  /** 每月的金额（元）；governance 与 capex 没有。 */
  monthly: number | null
  effort: Effort
  /** 文案插值：证据与测算。 */
  params: Record<string, string | number>
}

export interface PlanSide {
  /** 峰时在线台数。 */
  peakNodes: number
  /** 低谷时段在线台数。 */
  offPeakNodes: number
  apiGpuHours: number
  apiCost: number
  costPerMTokens: number
  /** API 池的平均利用率（提效后同样的请求只用更少的算力）。 */
  avgUtil: number
}

export interface FinOpsReport {
  assumptions: FinOpsAssumptions
  month: BillMonth
  prevMonth: BillMonth
  bill: {
    items: BillItem[]
    total: number
    prevTotal: number
    gpuHours: number
    costPerGpuHour: number
    prevCostPerGpuHour: number
    costPerNodeMonth: number
    inputTokens: number
    outputTokens: number
    totalTokens: number
    costPerMTokens: number
    prevCostPerMTokens: number
    effectiveCost: number
    idleCost: number
    energyKWh: number
  }
  util: {
    avg: number
    prevAvg: number
    /** 机群小时均值的 P95：判断峰时容量用。 */
    p95: number
    /** 机群小时均值的最大值。 */
    peak: number
    offPeakAvg: number
    offPeakP95: number
    memoryAvg: number
    avgGpuPowerW: number
    daily: DailyUtil[]
    /** heatmap[weekday 周一..周日][hour]：账期内该格的机群平均利用率。 */
    heatmap: number[][]
    /** 最忙与最闲节点的平均利用率。 */
    busiest: { name: string; avg: number }
    idlest: { name: string; avg: number }
  }
  nodes: NodeRow[]
  advice: Advice[]
  plan: { before: PlanSide; after: PlanSide; releasedGpuHours: number; releasedShare: number; releasedValue: number }
}

const nodeName = (i: number) => `gpu-node-${pad(i + 1)}`

/** 承载峰时 `p95` 需要的台数：按目标利用率折算再加冗余，不超过机群。 */
function nodesFor(a: FinOpsAssumptions, p95: number, gain: number): number {
  return Math.min(a.nodes, Math.ceil((a.nodes * p95) / (a.peakTarget * (1 + gain)) - 1e-9) + a.redundancy)
}

export function buildFinOpsReport(now: Date, a: FinOpsAssumptions = DEMO_ASSUMPTIONS): FinOpsReport {
  const month = lastMonth(now)
  const prevMonth = lastMonth(new Date(month.year, month.month - 1, 1))
  const series = generateUtil(month, a.targetUtil, a.nodes)
  const prevSeries = generateUtil(prevMonth, a.prevTargetUtil, a.nodes)
  const cur = costOf(series, a)
  const prev = costOf(prevSeries, a)
  const hardware = a.nodes * a.serverPrice

  const items: BillItem[] = [
    { key: 'depreciation', amount: cur.amounts.depreciation, prevAmount: prev.amounts.depreciation, basis: { hardware, months: a.depreciationMonths, nodes: a.nodes, price: a.serverPrice } },
    { key: 'electricity', amount: cur.amounts.electricity, prevAmount: prev.amounts.electricity, basis: { kwh: Math.round(cur.energyKWh), price: a.electricityPrice, pue: a.pue } },
    { key: 'colocation', amount: cur.amounts.colocation, prevAmount: prev.amounts.colocation, basis: { racks: a.racks, price: a.rackPrice } },
    { key: 'maintenance', amount: cur.amounts.maintenance, prevAmount: prev.amounts.maintenance, basis: { rate: a.maintenanceRate * 100, hardware } },
    { key: 'bandwidth', amount: cur.amounts.bandwidth, prevAmount: prev.amounts.bandwidth, basis: { mbps: a.bandwidthMbps, price: a.bandwidthPrice } }
  ]
  const total = cur.total
  const costPerGpuHour = total / cur.gpuHours
  const totalTokens = cur.inputTokens + cur.outputTokens
  const costPerMTokens = total / (totalTokens / 1e6)
  const prevCostPerMTokens = prev.total / ((prev.inputTokens + prev.outputTokens) / 1e6)

  // ---- 利用率
  const hours = series.hours
  const fleetHourly = new Float64Array(hours)
  for (const row of series.util) for (let i = 0; i < hours; i++) fleetHourly[i] += row[i] / a.nodes
  const isOffPeak = (i: number) => i % 24 >= a.offPeakStart && i % 24 < a.offPeakEnd
  const offPeak = Array.from(fleetHourly).filter((_, i) => isOffPeak(i))
  const daily: DailyUtil[] = Array.from({ length: month.days }, (_, d) => {
    const day = fleetHourly.subarray(d * 24, d * 24 + 24)
    return { label: `${pad(month.month)}-${pad(d + 1)}`, avg: day.reduce((s, x) => s + x, 0) / 24, p95: percentile(day, 0.95) }
  })
  const sums = Array.from({ length: 7 }, () => new Array<number>(24).fill(0))
  const counts = Array.from({ length: 7 }, () => new Array<number>(24).fill(0))
  for (let i = 0; i < hours; i++) {
    const w = weekday(month, Math.floor(i / 24))
    sums[w][i % 24] += fleetHourly[i]
    counts[w][i % 24] += 1
  }
  const heatmap = sums.map((row, w) => row.map((s, h) => (counts[w][h] ? s / counts[w][h] : 0)))
  const p95 = percentile(fleetHourly, 0.95)
  const offPeakP95 = percentile(offPeak, 0.95)

  // ---- 台数（按实施顺序累计：先合并副本，再提效，再潮汐，逐步收紧）
  const keepRightsized = nodesFor(a, p95, 0)
  const keepEngine = nodesFor(a, p95, a.engineGain)
  const keepOffPeak = Math.min(keepEngine, nodesFor(a, offPeakP95, a.engineGain))
  const nodeMonthCost = total / a.nodes

  // ---- 节点：按负载从高到低，前 keepOffPeak 台全天在线，接着到 keepEngine 台日间在线、夜间转离线，其余可释放
  const order = series.util.map((row, n) => ({ n, avg: row.reduce((s, x) => s + x, 0) / hours })).sort((x, y) => y.avg - x.avg)
  const roleOf = new Map<number, NodeRole>(order.map((o, rank) => [o.n, rank < keepOffPeak ? 'always' : rank < keepEngine ? 'tidal' : 'release']))
  const nodes: NodeRow[] = series.util.map((row, n) => {
    const avg = row.reduce((s, x) => s + x, 0) / hours
    const powerW = a.gpuIdlePowerW + avg * (a.gpuBusyPowerW - a.gpuIdlePowerW)
    return { name: nodeName(n), avg, p95: percentile(row, 0.95), memory: series.memory[n], powerW, cost: nodeMonthCost, idleCost: nodeMonthCost * (1 - avg), role: roleOf.get(n) ?? 'always' }
  })
  const busiest = nodes.reduce((x, y) => (y.avg > x.avg ? y : x))
  const idlest = nodes.reduce((x, y) => (y.avg < x.avg ? y : x))

  // ---- 建议：每条的金额是它在上面累计顺序里的增量，三条「释放算力」相加正好是执行前后腾出的卡时价值
  const offPeakHoursPerDay = a.offPeakEnd - a.offPeakStart
  const releasedRightsize = a.nodes - keepRightsized
  const releasedEngine = keepRightsized - keepEngine
  const tidalNodes = keepEngine - keepOffPeak
  const tidalGpuHours = tidalNodes * offPeakHoursPerDay * month.days * a.gpusPerNode
  const powerCapCash = cur.gpuEnergyKWh * a.electricityPrice * a.powerCapSaving

  // 增速：月均利用率环比；扩容时点：峰时需求超过机群（留出冗余）还要几个月
  const growth = cur.avgUtil / prev.avgUtil - 1
  const monthsUntilFull = (gain: number) => {
    const room = ((a.nodes - a.redundancy) * a.peakTarget * (1 + gain)) / (a.nodes * p95)
    return growth > 0 && room > 1 ? Math.log(room) / Math.log(1 + growth) : room > 1 ? Infinity : 0
  }
  const runwayNow = monthsUntilFull(0)
  const runwayAfter = monthsUntilFull(a.engineGain)

  const advice: Advice[] = [
    {
      key: 'rightsize',
      kind: 'capacity',
      monthly: releasedRightsize * nodeMonthCost,
      effort: 'low',
      params: {
        p95: pct(p95),
        target: pct(a.peakTarget, 0),
        keep: keepRightsized,
        release: releasedRightsize,
        nodes: a.nodes,
        redundancy: a.redundancy,
        nodeCost: money(nodeMonthCost),
        busiest: `${busiest.name} ${pct(busiest.avg)}`,
        idlest: `${idlest.name} ${pct(idlest.avg)}`
      }
    },
    {
      key: 'engine',
      kind: 'capacity',
      monthly: releasedEngine * nodeMonthCost,
      effort: 'medium',
      params: { gain: pct(a.engineGain, 0), from: keepRightsized, keep: keepEngine, release: releasedEngine, nodeCost: money(nodeMonthCost) }
    },
    {
      key: 'tidal',
      kind: 'capacity',
      monthly: tidalGpuHours * costPerGpuHour,
      effort: 'medium',
      params: {
        start: pad(a.offPeakStart),
        end: pad(a.offPeakEnd),
        offPeakAvg: pct(offPeak.reduce((s, x) => s + x, 0) / offPeak.length),
        offPeakP95: pct(offPeakP95),
        keep: keepOffPeak,
        tidal: tidalNodes,
        gpuHours: int(tidalGpuHours),
        gpuHourCost: money(costPerGpuHour, 2)
      }
    },
    {
      key: 'powerCap',
      kind: 'cash',
      monthly: powerCapCash,
      effort: 'low',
      params: { cap: a.powerCapW, tdp: a.gpuTdpW, saving: pct(a.powerCapSaving, 0), avgPower: Math.round(cur.avgGpuPowerW), gpuEnergy: int(cur.gpuEnergyKWh) }
    },
    {
      key: 'showback',
      kind: 'governance',
      monthly: null,
      effort: 'low',
      params: { gpuHourCost: money(costPerGpuHour, 2), mTokenCost: money(costPerMTokens, 2) }
    },
    {
      key: 'deferCapex',
      kind: 'capex',
      monthly: null,
      effort: 'low',
      params: {
        growth: pct(growth),
        now: runwayText(runwayNow),
        after: runwayText(runwayAfter),
        gain: runwayText(runwayAfter - runwayNow),
        price: money(a.serverPrice)
      }
    }
  ]

  // ---- 执行前后
  const peakHoursPerDay = 24 - offPeakHoursPerDay
  const apiGpuHoursAfter = (keepEngine * peakHoursPerDay + keepOffPeak * offPeakHoursPerDay) * month.days * a.gpusPerNode
  const apiCostAfter = apiGpuHoursAfter * costPerGpuHour - powerCapCash
  const workUtilHours = cur.avgUtil * cur.gpuHours
  const before: PlanSide = { peakNodes: a.nodes, offPeakNodes: a.nodes, apiGpuHours: cur.gpuHours, apiCost: total, costPerMTokens, avgUtil: cur.avgUtil }
  const after: PlanSide = {
    peakNodes: keepEngine,
    offPeakNodes: keepOffPeak,
    apiGpuHours: apiGpuHoursAfter,
    apiCost: apiCostAfter,
    costPerMTokens: apiCostAfter / (totalTokens / 1e6),
    avgUtil: workUtilHours / (1 + a.engineGain) / apiGpuHoursAfter
  }
  const releasedGpuHours = cur.gpuHours - apiGpuHoursAfter

  return {
    assumptions: a,
    month,
    prevMonth,
    bill: {
      items,
      total,
      prevTotal: prev.total,
      gpuHours: cur.gpuHours,
      costPerGpuHour,
      prevCostPerGpuHour: prev.total / prev.gpuHours,
      costPerNodeMonth: nodeMonthCost,
      inputTokens: cur.inputTokens,
      outputTokens: cur.outputTokens,
      totalTokens,
      costPerMTokens,
      prevCostPerMTokens,
      effectiveCost: total * cur.avgUtil,
      idleCost: total * (1 - cur.avgUtil),
      energyKWh: cur.energyKWh
    },
    util: {
      avg: cur.avgUtil,
      prevAvg: prev.avgUtil,
      p95,
      peak: Math.max(...fleetHourly),
      offPeakAvg: offPeak.reduce((s, x) => s + x, 0) / offPeak.length,
      offPeakP95,
      memoryAvg: series.memory.reduce((s, x) => s + x, 0) / series.memory.length,
      avgGpuPowerW: cur.avgGpuPowerW,
      daily,
      heatmap,
      busiest: { name: busiest.name, avg: busiest.avg },
      idlest: { name: idlest.name, avg: idlest.avg }
    },
    nodes,
    advice,
    plan: { before, after, releasedGpuHours, releasedShare: releasedGpuHours / cur.gpuHours, releasedValue: releasedGpuHours * costPerGpuHour }
  }
}

/* ------------------------------------------------------------------ 文案用的格式 */

/** `35.2%` */
export const pct = (x: number, digits = 1) => `${(x * 100).toFixed(digits)}%`
/** `¥25,408` */
export const money = (x: number, digits = 0) => `¥${x.toLocaleString('en-US', { minimumFractionDigits: digits, maximumFractionDigits: digits })}`
/** `5,760` */
const int = (x: number) => Math.round(x).toLocaleString('en-US')
/** `1,182 亿` */
export const yi = (x: number) => `${Math.round(x / 1e8).toLocaleString('en-US')} 亿`
/** `¥30.5 万` */
export const wan = (x: number, digits = 1) => `¥${(x / 1e4).toFixed(digits)} 万`
/** 月数：`2.8 个月`；不会用满时为 `—`。 */
const runwayText = (m: number) => (Number.isFinite(m) ? `${Math.max(0, m).toFixed(1)} 个月` : '—')
