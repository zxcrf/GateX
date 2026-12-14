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
    rolePlatform: '平台管理员 · 全量视图',
    roleTeam: '团队管理员 · 后端脱敏视图',
    time: '时间',
    model: '请求模型',
    totalMs: '总耗时',
    expandAll: '全部展开',
    onlyAbnormal: '仅看异常与决策',
    loadFailed: '读取调用轨迹失败：{message}',
    forbiddenTitle: '403 · 无权限查看调用轨迹',
    forbiddenDesc: '仅平台管理员与对应团队的管理员可查看调用轨迹，普通成员隐藏入口并被后端拒绝。',
    expiredTitle: '暂无可展示的轨迹明细',
    expiredDesc: '该请求未落盘：可能已超过 {days} 天保留期被清理，或受当前「异常采样 / 关闭采样」策略影响未采集该正常直通请求。',
    timelineTotal: '总耗时 {ms}ms',
    shortCircuit: '请求终止于：{msg}',
    stages: {
      s1Title: '入口校验与模型解析',
      s2Title: '输入安全审核',
      s3Title: '准入控制（QoS 队列 + 计费预检）',
      s4Title: '路由筛选与选择依据',
      s5Title: '南向执行与重试链'
    },
    s1: {
      reqModel: '请求模型 (reqModel)',
      channelMapping: '渠道映射 (ChannelMapping)',
      channelDirect: '未映射 (直通)',
      billingSource: '计费模型来源：{src}',
      composite: '复合路由解析',
      compositeMatched: '已命中',
      compositeNone: '未触发',
      compositeRedacted: '复合路由已命中（拓扑细节对团队管理员隐藏）',
      allowlist: '分组模型白名单'
    },
    s2: {
      disabledHint: '当前分组/全局未启用输入安全审核，跳过检测。',
      moderation: '内容审核 (ContentModeration)',
      promptGuard: '提示词审计 (PromptGuard)',
      cyberSession: '会话级封禁校验',
      cyberBlocked: '已封禁拦截',
      cyberPass: '正常通过'
    },
    s3: {
      queue: '归属队列 (dyedQID)',
      vipTag: 'VIP 快速通道',
      normalTag: '标准队列成员',
      path: '最终准入路径',
      wait: '排队耗时 / 上限',
      rank: '入队排位：{rank}',
      overflow: '溢出策略',
      meterTitle: '队列额度快照：已占 {u} · 保底 {min} · 上限 {max}',
      poolTotal: '模型总池：{uTotal} / {cm}',
      guaranteed: '保底额度',
      borrowed: '借用空闲额度',
      billingTitle: '计费与在途余额预检：',
      billingPass: '通过',
      billingFail: '拦截'
    },
    s4: {
      teamRedactedHint: '团队管理员视角已由后端自动脱敏：隐藏上游供应商账号名称与完整候选对比明细（本轮评估共 {count} 个候选，已选定最优健康节点）。',
      modeLabel: '排序模式：',
      colStatus: '状态',
      colAccount: '候选账号',
      colPrio: '优先级 / 区域',
      colReason: '选中 / 剔除依据',
      statusSelected: '选中',
      statusBackup: '备选',
      statusExcluded: '剔除',
      col1: {
        ttft: 'TTFT EWMA / 分档 (Band)',
        tpot: 'TPOT EWMA / 分档 (Band)',
        weight: '有效权重 / SWRR Credit',
        def: 'LoadRate (负载率)'
      },
      col2: {
        latency: 'LoadRate / ErrorRate',
        weight: '粘性差值 / 状态',
        def: 'ErrorRate / 冷却'
      }
    },
    s5: {
      upstreamModel: '实际发送模型 (UpstreamModel)',
      endpoint: '上游协议端点 (Endpoint)',
      latency: '三段耗时 (TTFT / 流式 / 总计)',
      cyberPolicy: '上游策略标记 (CyberPolicy)'
    }
  }
}
