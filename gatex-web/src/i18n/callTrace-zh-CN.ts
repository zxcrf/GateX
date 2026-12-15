export const callTraceApiErrors = {
  GATEX_CALL_TRACE_FORBIDDEN: '无权查看其他团队的调用轨迹',
  GATEX_CALL_TRACE_NOT_FOUND: '未找到对应的调用轨迹',
  GATEX_CALL_TRACE_INVALID_SAMPLING_MODE: '采样模式仅支持全部采样、异常采样或关闭采样'
}

export default {
  settings: {
    title: '调用轨迹采样',
    subtitle: '控制网关请求 5 阶段调用轨迹的异步采样持久化策略（写入失败或满队列自动丢弃，不阻塞转发热路径）。',
    loadFailed: '读取调用轨迹配置失败：{message}',
    saved: '调用轨迹采样策略已更新',
    saveFailed: '保存调用轨迹采样策略失败：{message}',
    modes: {
      all: {
        label: '全部采样',
        desc: '全量记录所有网关请求的 5 阶段轨迹，适合联调排查或短期全链路追踪。'
      },
      abnormal: {
        label: '异常采样（推荐）',
        badge: '默认',
        desc: '仅保存异常 / 排队 / 切源 / 慢请求（状态码 ≥ 400、排队等待、重试换号、跨模型或耗时 ≥ {slow}），兼顾排障与存储。'
      },
      off: {
        label: '关闭采样',
        desc: '停止收集与写入调用轨迹，热路径零分配；已落盘的未过期记录仍可查询。'
      }
    },
    meta: {
      retention: '保留周期：{days} 天',
      slowThreshold: '慢请求阈值：{ms} ms',
      enqueued: '累计入队：{n}',
      written: '累计落盘：{n}',
      dropped: '满队列丢弃：{n}',
      errors: '写入错误：{n}'
    }
  },
  entry: {
    label: '调用轨迹'
  },
  drawer: {
    title: '调用轨迹',
    copy: '复制',
    copied: '已复制 {id}',
    roleTeam: '团队视图 · 已隐藏上游供应商详情',
    time: '时间',
    caller: '调用者',
    apiKey: 'API Key',
    streamLabel: '调用方式',
    stream: '流式',
    sync: '非流式',
    model: '请求模型',
    totalMs: '总耗时',
    expandAll: '展开全部',
    collapseAll: '全部收起',
    loadFailed: '读取调用轨迹失败：{message}',
    forbiddenTitle: '403 · 无权限查看调用轨迹',
    forbiddenDesc: '仅平台管理员与对应团队的管理员可查看调用轨迹，普通成员隐藏入口并被后端拒绝。',
    expiredTitle: '未记录本次调用轨迹',
    expiredDescAbnormal: '当前系统默认采用「异常采样」模式，仅记录异常、排队、切源或耗时 ≥ {slow}ms 的慢请求。',
    expiredDescOff: '当前系统处于「关闭采样」模式，网关暂未采集调用轨迹。',
    expiredDescAll: '未查询到该请求的调用轨迹明细（可能是历史记录或入队满载丢弃）。',
    expiredRetention: '已采集的轨迹默认保留 {days} 天，超过保留期的历史记录也会自动清理。',
    gotoSettings: '前往系统设置切换为「全部采样」',
    timelineTitle: '耗时拆解（共 {ms}ms）',
    timelineHint: '各环节耗时按比例展示',
    pathLabel: '调用路径',
    shortCircuit: '请求终止于：{msg}',
    endNoteUnreached: '后续步骤因请求提前终止，未执行',
    stages: {
      s1Short: '1. 请求接入',
      s1Title: '1. 请求接入与校验',
      s2Short: '2. 安全审核',
      s2Title: '2. 安全审核',
      s3Short: '3. 准入预检',
      s3Title: '3. 并发准入与额度预检',
      s4Short: '4. 路由选源',
      s4Title: '4. 路由选源',
      s5Short: '5. 上游调用',
      s5Title: '5. 上游调用',
      s5TitleRetry: '5. 上游调用与重试'
    }
  }
}
