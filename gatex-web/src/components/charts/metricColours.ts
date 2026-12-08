import type { SeriesClasses } from './scale'

/**
 * One colour per metric on every chart of the dashboards (全平台, 团队, 我的, the model / user drill-downs, the provider
 * drawer) and of 运维监控, so a colour means the same thing wherever it is seen. Colour follows the metric, never the
 * position of its series in a chart. Families by hue, within the house palette (brand / success / warning / danger /
 * ink only):
 *  - blue, usage: navy the requests (请求, QPS), blue the tokens (输入, 总 Token, TPS, Prefill 输入), light blue the
 *    cache (缓存命中 solid, 缓存写入 dashed): the cache is part of the input;
 *  - green, output: 输出 and the output rate;
 *  - orange, time: TTFT dark, the request duration (平均响应, 请求耗时, 延迟分布) light;
 *  - red, errors and nothing else: dark the SLA errors, red the upstream's (the 错误分布 card's 上游);
 *  - grey, what is no count of its own: the cache hit rate (dashed, right axis), the switch rate, 业务限制 (as in 错误分布);
 *  - dark green, money: the team dashboard's cost (no other trend has one).
 * Variants of one metric keep its colour and differ by the line only (`dashed`): P90 dashed beside a solid P50
 * or average, the cache write dashed beside the solid cache hits, the upstream errors dashed under the SLA errors they
 * are part of.
 *
 * Every set of series that share a chart was checked with the dataviz validator (OKLab ΔE ×100, normal vision and
 * protan / deutan, all pairs): input / output / cache 19.9, QPS / TPS 19.7, TTFT / duration 15.7, tokens / TTFT 29.5.
 * Two pairs are closer and are told apart by the line as well: the SLA and upstream errors (11.3, upstream dashed) and
 * the cache hit rate beside the cache hits (11.6, the rate dashed, on the right axis).
 * The navy of the requests sits below the light-mode lightness band (it reads dark, never grey); the light shades
 * (cache, duration) are under 3:1 on white, so their values are always written out: the hover card and the readout.
 */
export const METRIC_COLOURS = {
  /** 请求, QPS. */
  requests: { stroke: 'stroke-brand-700', bg: 'bg-brand-700', fill: 'fill-brand-700', text: 'text-brand-700' },
  /** Token counts: 输入 (cache included), 总 Token, TPS, Prefill 输入. */
  tokens: { stroke: 'stroke-brand-500', bg: 'bg-brand-500', fill: 'fill-brand-500', text: 'text-brand-500' },
  /** 缓存命中 (solid), 缓存写入 (dashed). */
  cache: { stroke: 'stroke-brand-300', bg: 'bg-brand-300', fill: 'fill-brand-300', text: 'text-brand-300' },
  /** 输出, 输出速率. */
  output: { stroke: 'stroke-success-500', bg: 'bg-success-500', fill: 'fill-success-500', text: 'text-success-500' },
  /** TTFT: the average, P50 (solid) and P90 (dashed). */
  ttft: { stroke: 'stroke-warning-600', bg: 'bg-warning-600', fill: 'fill-warning-600', text: 'text-warning-600' },
  /** The request duration: 平均响应, 请求耗时, 延迟分布. */
  duration: { stroke: 'stroke-warning-400', bg: 'bg-warning-400', fill: 'fill-warning-400', text: 'text-warning-400' },
  /** Errors counted against the SLA. */
  slaErrors: { stroke: 'stroke-danger-700', bg: 'bg-danger-700', fill: 'fill-danger-700', text: 'text-danger-700' },
  /** The upstream's errors (an account's failed attempts; the ops trend's 上游, without 429 / 529). */
  errors: { stroke: 'stroke-danger-500', bg: 'bg-danger-500', fill: 'fill-danger-500', text: 'text-danger-500' },
  /** No count of its own: the cache hit rate, the switch rate, 业务限制. */
  neutral: { stroke: 'stroke-ink-400', bg: 'bg-ink-400', fill: 'fill-ink-400', text: 'text-ink-400' },
  /** Money (the team dashboard's cost trend). */
  cost: { stroke: 'stroke-success-700', bg: 'bg-success-700', fill: 'fill-success-700', text: 'text-success-700' }
} as const satisfies Record<string, SeriesClasses>
// (`text` is the line's own shade: it rings a dashed series' legend dot and writes a right axis, so both match the line.)

export type MetricColour = keyof typeof METRIC_COLOURS
