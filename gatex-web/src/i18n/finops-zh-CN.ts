/** Messages of the FinOps page (platform administrator, 用量与计费 → FinOps): merged into the catalogue as `finops` by ./index.ts. */
export default {
  demoTag: '演示数据',
  demoNote: '本页是演示数据：由确定性模型按下方假设生成，同一账期每次打开都一样。接入真实数据时，利用率换成 DCGM 采集值，账单换成折旧台账、IDC 账单与电表读数。',
  scope: '账期 {start} ~ {end} · {nodes} 台 × {gpus} 卡 {gpu}（共 {total} 卡）· {model} 推理 API',
  assumptionsButton: '测算假设',
  kpi: {
    total: '上月算力总成本',
    totalHint: '环比 {change} · 卡时成本 {gpuHour}',
    util: '平均 GPU 利用率',
    utilHint: '环比 {change} · 峰时 P95 {p95}',
    utilHelp: '机群 96 张卡逐小时 SM 利用率（DCGM SM Active）的平均值。',
    idle: '闲置算力成本',
    idleHint: '占总成本 {share}，按利用率折算',
    idleHelp: '闲置成本 = 总成本 × (1 − 平均利用率)：没有在算的那部分 GPU 时间所对应的成本。',
    unit: '单位 Token 成本',
    unitValue: '{cost} / 百万',
    unitHint: '环比 {change} · 上月 {tokens} Token',
    flat: '持平',
    up: '+{v}',
    down: '−{v}',
    pointsUp: '+{v} 个百分点',
    pointsDown: '−{v} 个百分点'
  },
  potential: {
    title: '优化潜力',
    body: '按下方建议执行：API 峰时只需 {peak} 台、夜间 {night} 台，可腾出 {share} 的卡时（折合 {value}/月）承接新业务；单位 Token 成本从 {before} 降到 {after} / 百万（{change}）。'
  },
  bill: {
    title: '上月账单',
    subtitle: '{month} · 已出账 · 硬件与算力侧成本（不含人力与软件）',
    colItem: '费用项目',
    colBasis: '计费依据',
    colAmount: '金额',
    colShare: '占比',
    colChange: '环比',
    total: '合计',
    compositionAria: '上月账单构成',
    item: {
      depreciation: '硬件折旧',
      electricity: '电费',
      colocation: '机柜托管',
      maintenance: '硬件维保',
      bandwidth: '网络带宽'
    },
    basis: {
      depreciation: '原值 {hardware}（{nodes} 台 × {price}）÷ {months} 个月直线折旧',
      electricity: '{kwh} kWh × {price} 元/kWh（含 PUE {pue}）',
      colocation: '{racks} 个高功率机柜 × {price}/月',
      maintenance: '硬件原值 {hardware} × {rate}% / 年',
      bandwidth: 'BGP {mbps} Mbps × {price}/Mbps'
    },
    usefulTitle: '这笔钱有多少在干活',
    useful: '有效算力',
    idle: '闲置算力',
    usefulAria: '有效算力 {useful}，闲置算力 {idle}',
    unitGpuHour: '卡时成本',
    unitNode: '单机月成本',
    unitTokens: '处理 Token',
    unitTokensValue: '{total}（输入 {input} / 输出 {output}）',
    unitEnergy: '用电量',
    insight: '折旧占 {share}：这部分钱在买机器时就花出去了，省电只是小头。真正的杠杆是把利用率提上去：同样的成本跑更多 Token，或者腾出机器承接新业务、推迟新采购。'
  },
  util: {
    title: 'GPU 资源利用率',
    subtitle: '{month} · {gpus} 张卡逐小时采样',
    avg: '平均利用率',
    p95: '峰时 P95',
    p95Help: '机群逐小时平均利用率的 P95：一个月里最忙的 5% 小时达到的水平，判断要留多少台在线用它。',
    offPeak: '夜间均值（{start}–{end} 点）',
    memory: '显存占用',
    memoryHelp: '推理引擎启动时就按约 90% 预留 KV Cache，显存占用高不代表算力忙，看负载要看 SM 利用率。',
    power: '平均单卡功耗',
    powerValue: '{w} W',
    powerHint: '额定 {tdp} W',
    trendTitle: '每日利用率',
    trendSubtitle: '日均与日内 P95；周末明显回落',
    trendAvg: '日均',
    trendP95: '日内 P95',
    trendAria: '每日 GPU 利用率',
    heatTitle: '一周 × 24 小时利用率',
    heatSubtitle: '账期内同一星期几、同一小时的机群平均；颜色越深越忙',
    heatAria: '按星期与小时的 GPU 利用率热力图',
    heatCell: '{day} {hour}:00 · {value}',
    heatWindow: '低谷 {start}:00–{end}:00 · 潮汐调度窗口',
    heatLow: '低',
    heatHigh: '高',
    weekdays: { d1: '周一', d2: '周二', d3: '周三', d4: '周四', d5: '周五', d6: '周六', d7: '周日' },
    nodesTitle: '节点明细',
    nodesSubtitle: '最忙 {busiest}，最闲 {idlest}：负载不均，峰时也没有一台跑满',
    colNode: '节点',
    colAvg: '平均利用率',
    colP95: 'P95',
    colMemory: '显存',
    colPower: '单卡功耗',
    colCost: '月成本',
    colIdle: '闲置成本',
    colRole: '优化后',
    role: {
      always: '全天在线',
      tidal: '夜间转离线',
      release: '可释放'
    }
  },
  advice: {
    title: '财务优化建议',
    subtitle: '按实施顺序排列，后一条在前一条的基础上测算；金额按卡时成本折算',
    planTitle: '执行前后对比',
    planBefore: '现在',
    planAfter: '执行后',
    planRow: {
      peakNodes: '峰时在线台数',
      offPeakNodes: '夜间在线台数',
      apiGpuHours: 'API 占用卡时 / 月',
      apiCost: 'API 算力成本 / 月',
      costPerMTokens: '单位 Token 成本 / 百万',
      avgUtil: 'API 池平均利用率'
    },
    planReleased: '腾出 {hours} 卡时（{share}），折合 {value}/月，可承接新模型、离线任务或新业务，不必新购机器',
    nodesUnit: '{n} 台',
    kind: {
      capacity: '释放算力',
      cash: '现金节省',
      governance: '管理措施',
      capex: '采购节奏'
    },
    effort: {
      low: '实施难度 低',
      medium: '实施难度 中',
      high: '实施难度 高'
    },
    perMonth: '{v}/月',
    capexValue: '延后 {v}',
    noAmount: '—',
    evidence: '现状',
    actions: '怎么做',
    basis: '测算',
    showbackLink: '去调用明细看各团队用量',
    item: {
      rightsize: {
        title: '合并在线副本：{nodes} 台 → {keep} 台',
        evidence: '峰时（机群小时均值 P95）利用率只有 {p95}，{nodes} 个副本全天在线，白天也有近一半算力空转。',
        actions: {
          a1: '按峰时 P95 {p95} ÷ 目标利用率 {target}，再加 {redundancy} 台冗余，在线保留 {keep} 台即可承载当前流量',
          a2: '在 GateX「调度策略」把选机方式改为最少在途，消除节点负载不均（最忙 {busiest}，最闲 {idlest}）',
          a3: '开启「资源队列」保底与慢响应溢出：尖峰时排队或溢出，不靠多开机器兜底'
        },
        basis: '{release} 台 × 单机月成本 {nodeCost}'
      },
      engine: {
        title: '推理引擎提效：{from} 台 → {keep} 台',
        evidence: '要几台机器取决于单机吞吐。当前引擎配置偏保守，同样的请求占用了更多 GPU 时间。',
        actions: {
          a1: '开启 MTP 投机解码与 Prefix Cache（多轮对话、长系统提示词的命中率高）',
          a2: 'KV Cache 改用 FP8，调大最大并发批次，提高解码阶段的批处理效率',
          a3: '按吞吐提升 {gain} 测算（以压测为准），在线台数 {from} → {keep}'
        },
        basis: '{release} 台 × 单机月成本 {nodeCost}'
      },
      tidal: {
        title: '潮汐调度：夜间 {tidal} 台转离线任务',
        evidence: '{start}:00–{end}:00 机群平均利用率 {offPeakAvg}，P95 也只有 {offPeakP95}。',
        actions: {
          a1: '低谷时段在线只留 {keep} 台，其余 {tidal} 台切到离线批处理：模型评测、数据合成、Embedding 回刷',
          a2: '为不着急的调用提供错峰（Batch）接口和夜间折扣，把白天的尖峰往夜里挪',
          a3: '早高峰前 1 小时自动扩回，网关按健康检查摘挂节点，切换对调用方无感'
        },
        basis: '{gpuHours} 卡时 × 卡时成本 {gpuHourCost}'
      },
      powerCap: {
        title: 'GPU 功耗封顶 {cap} W',
        evidence: '推理负载下单卡平均功耗 {avgPower} W，远低于额定 {tdp} W，只在尖峰时段冲高。',
        actions: {
          a1: '用 nvidia-smi -pl {cap} 统一设功耗上限，削掉尖峰功耗，对推理吞吐影响很小',
          a2: '和机房确认按实际用电计费，评估能否下调高功率机柜的配电规格'
        },
        basis: 'GPU 用电 {gpuEnergy} kWh × 电价 × {saving}'
      },
      showback: {
        title: '按团队分摊算力成本（Showback）',
        evidence: '算力是一个共享池，用得多的团队不知道自己花了多少，低价值的调用没人管。',
        actions: {
          a1: '用 GateX 调用明细里各团队的 Token 用量，按 {mTokenCost} / 百万 Token 把月度算力成本分到团队',
          a2: '每月给业务方发成本账单，设预算与限额，超额预警',
          a3: '先 Showback（只展示），跑顺后再 Chargeback（内部结算）'
        },
        basis: '不直接产生金额：抑制无效调用，并为扩容决策提供依据'
      },
      deferCapex: {
        title: '暂缓 GPU 扩容采购',
        evidence: '流量环比增长 {growth}。照现在的用法，约 {now}后峰时需求会超出现有机器的承载。',
        actions: {
          a1: '先执行上面的 1–3 条，再决定要不要采购',
          a2: '执行后扩容时点推迟到约 {after}后，多出约 {gain}的缓冲',
          a3: '扩容前先看腾出的算力能不能承接新业务；一台整机约 {price}'
        },
        basis: '推迟的是整机采购的资本支出与随之而来的新增折旧'
      }
    }
  },
  assumptions: {
    title: '测算假设',
    intro: '页面上每个数都由这些假设和逐小时利用率算出；改一个假设，全页一起变。',
    groupHardware: '硬件与部署',
    groupCost: '成本',
    groupModel: '测算参数',
    gpu: 'GPU',
    gpuValue: '{gpu} · {mem} GB GDDR7 · 额定 {tdp} W',
    gpuNote: 'RTX 6000D 规格来自公开拆解与实测，NVIDIA 未公布官方规格',
    fleet: '机群',
    fleetValue: '{nodes} 台 × {gpus} 卡，共 {total} 卡',
    deploy: '部署方式',
    deployValue: '每台 1 个 {model} 副本，{tp} 卡张量并行',
    server: '整机价格',
    serverValue: '{price}/台（含 8 卡）',
    depreciation: '折旧',
    depreciationValue: '{months} 个月直线折旧，无残值',
    maintenance: '维保',
    maintenanceValue: '硬件原值的 {rate}% / 年',
    electricity: '电价与 PUE',
    electricityValue: '{price} 元/kWh · PUE {pue}',
    power: '功耗模型',
    powerValue: '单卡空闲 {idle} W、满载 {busy} W，整机其余 {host} W',
    rack: '机柜',
    rackValue: '{racks} 个 × {price}/月',
    bandwidth: '带宽',
    bandwidthValue: 'BGP {mbps} Mbps × {price}/Mbps/月',
    throughput: '单机吞吐（利用率 100%）',
    throughputValue: '输入 {input} Token/s，输出 {output} Token/s',
    peakTarget: '峰时目标利用率',
    redundancy: '冗余',
    redundancyValue: 'N+{n}',
    engineGain: '引擎提效',
    engineGainValue: '吞吐 +{gain}（保守值，须压测验证）',
    offPeak: '低谷时段',
    offPeakValue: '{start}:00–{end}:00',
    powerCap: '功耗封顶',
    powerCapValue: '{cap} W，GPU 用电 −{saving}',
    formulas: '口径',
    formulaUtil: '利用率：DCGM SM Active 的小时均值',
    formulaIdle: '闲置成本 = 总成本 × (1 − 平均利用率)',
    formulaNodes: '在线台数 = ⌈台数 × 峰时 P95 ÷ (目标利用率 × (1 + 提效))⌉ + 冗余',
    formulaValue: '释放算力价值 = 腾出卡时 × 卡时成本'
  }
}
