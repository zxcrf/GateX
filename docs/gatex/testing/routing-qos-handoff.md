# GateX 调度策略与分层 QoS 测试评估与交接文档

> **[状态更新 · 2026-12-07]**：本文档记录的是 2026-12-04（Round 14）交接时的历史问题清单。截至 Round 16（2026-12-07），**A 组 #1~#4、B 组 #5~#7（含饱和 404 修复）、C 组 #9~#11 以及“0 容量恢复免 30s 锁死 / 分段扩容不重置 / WS 严格大小写”加固均已完成开发、部署至 `http://10.1.251.235:8021` 并回归通过**；`OBS-4`（1A）、动态 TTFT 阈值规范（3A）与 `OPS-01` 不开放无限并发（5B）已拍板定案。最新全量结论与实测证据请以 [routing-qos-test-report.md](./routing-qos-test-report.md) 第 1、6、11、12 节为准。

> **分支**：`feature/routing-policy-qos`（Stage 1 调度策略 + Stage 2 分层并发队列 QoS）  
> **日期**：2026-12-04  
> **预览环境**：`http://10.1.251.235:8021`  
> **关联文档**：
> - 测试报告：[routing-qos-test-report.md](./routing-qos-test-report.md)
> - 测试计划与过程日志：[routing-qos-test-plan.md](./routing-qos-test-plan.md)
> - 技术设计：[routing-qos-tech-design.md](../design/routing-qos-tech-design.md)

---

## 一、执行总览与护栏

### 1.1 测试盘点（截至 Round 14 + 长跑收尾）

- **总用例约 70 项，已执行 68 项（97%）**：**✅ 通过 58 项（83%）、❌ 失败 2 项、⚠️ 受限 8 项、⏳ 未测 2 项**。
- **底座稳定**：核心 QoS 与网关契约（防超卖、整数平账、`hard_reserve` 零排队、波谷借用/回补、VIP 老化、双副本跨实例唤醒、2h SOAK 491/491 全成功、7.6h 前端挂机 JS heap 零增长、多跳跨模型释放、断流 SSE `error` 帧）均已实测通过。
- **尚未就绪点**：源码逐项复核发现，原报告存在 **4 处定性偏差/根因误判**，实际上隐藏了几处上线前必须修复的代码缺陷或高风险边界（见第二节与第三节）。

### 1.2 已交付并线上验证的修复（4 项修复 + 1 项撤案）

| 编号 | 内容 | 验证状态 |
| --- | --- | --- |
| **P1-3** | 多跳跨模型回退释放顺序（`backend/internal/handler/gatex_qos.go` 移除 `releasedPrev` 单次锁，统一按 `st.QoSExecution() && userReleaseFunc != nil && *userReleaseFunc != nil` 释放） | ✅ 单测通过 + 已部署验证 |
| **P2-1** | 规则卡 3 容量防抖文案修正（`gatex-web/src/i18n/qos-zh-CN.ts` 改为「节点故障或降容立即生效，恢复时延迟 30 秒再扩容」） | ✅ 已部署 + Chrome 实测通过 |
| **P2-2** | 抽屉未保存修改弹窗 i18n 缺失键修复（`QoSQueueDrawer.vue` / `QoSTemplateDrawer.vue` / `CatalogQoSDrawer.vue` 改用 `house.form.unsavedTitle` 等正确键） | ✅ 已部署 + Chrome 实测通过 |
| **Mock 桩** | `scripts/gatex/mock_llm.py` SSE 响应补充 `self.close_connection = True` + `Connection: close` | ✅ 已部署，解决截断悬挂假阳性 |
| **撤案** | 原「QoS 槽位泄漏（P1）」确认为旧 Mock 桩未关闭 SSE 连接导致的假阳性，后端 acquire/release 无缺陷 | ✅ 已结案 |

### 1.3 工程护栏（接手必守）

- `frontend/` 目录零改动（`git diff -- frontend/` 必须保持为空）。
- 数据库迁移仅限 GateX 专属表（`gatex_*`），不动上游表结构。
- 所有对上游代码的改动必须保留 `// GATEX-HOOK` 标记。
- 当前工作区未执行任何 `git commit`；未经明确确认前不要提交。

---

## 二、对测试报告的 4 处关键源码纠偏

> 目的：防止接手研发/测试按原报告字面描述误判方向或漏掉隐藏暗雷。以下结论均已对照当前仓库源码核验。

### 纠偏 1：P1-4（`smooth-weight` 失效）—— 实为两处代码缺陷 + 一处测试脚本坑

原报告怀疑 `len(members)<=1` 短路或 `PolicyID` 回退；实际源码存在两处真实代码缺陷与一处测试脚本误用：

1. **缺陷 A（Layer 1 粘性短路绕过整个路由引擎）**：
   - OpenAI 兼容入口在 [openai_account_scheduler.go:457-472](../../backend/internal/service/openai_account_scheduler.go#L457-L472)（`!req.StickyWeighted` 分支）以及 Anthropic/Gemini 入口在 [gateway_scheduling.go:565-600](../../backend/internal/service/gateway_scheduling.go#L565-L600) 命中会话粘性绑定后，仅调用 [AllowSticky](../../backend/internal/gatex/routing/engine.go#L124-L170) 检查，命中即直接返回，**根本不进入 `Engine.RankCandidates`**。
   - 结果：[weight_credit.go:166-181](../../backend/internal/gatex/routing/weight_credit.go#L166-L181) 已实现的 `WeightAffinityTolerance` 粘性容差逃逸在默认 `StickyWeighted=false` 配置下成为**死代码**；且运维热切策略为 `weight` / `ttft` / `tpot` 时，也无法打破既有粘性绑定。
2. **缺陷 B（全新部署暗雷）**：
   - [getOpenAIAccountScheduler](../../backend/internal/service/openai_account_scheduler.go#L2094-L2100) 依赖上游开关 `openai_advanced_scheduler_enabled`，而该开关在 [setting_parse.go:257](../../backend/internal/service/setting_parse.go#L257) **默认为 `"false"`**。
   - 若新部署环境未手动打开此系统设置，OpenAI 兼容请求会退回旧函数 [selectAccountWithLoadAwareness](../../backend/internal/service/openai_gateway_scheduling.go#L1142)（该路径 **0 个 `GATEX-HOOK`**），静默绕过全部 GateX 路由策略。
3. **测试脚本坑**：
   - OPS-04 测试脚本通过变化请求体中的 `"user"` 字段构造“独立会话”，但 [GenerateSessionHash](../../backend/internal/service/openai_gateway_scheduling.go#L164-L184) 与 [deriveOpenAIContentSessionSeed](../../backend/internal/service/openai_content_session_seed.go#L24-L92) 根本不读取 `"user"` 字段（仅提取 `model`、`tools`、`functions`、`instructions`、`messages`/`input` 首条用户消息及显式 Session 头/字段）。导致 60 次请求全部命中了前序 OPS-05 留在 `account 9` 的粘性，刚好把缺陷 A 撞了出来。

### 纠偏 2：FLOW-03（`acct14` 无健康样本）—— 实为 2 处架构隐患，不只是“测试条件受限”

原报告将 `acct14` 健康样本空洞仅记为阻塞 FLOW-03 的观测问题，实际代码层面存在两个隐患：

1. **隐患 A（遥测写入寄生在计费成功路径）**：
   - [recordGatexRoutingSuccess](../../backend/internal/service/gatex_hook.go#L693-L703) 挂在 [applyUsageBilling](../../backend/internal/service/gateway_usage_billing.go#L357-L386) 的 `result.Applied == true` 分支之后。
   - 当处于 `RunModeSimple`（[openai_gateway_usage.go:507-512](../../backend/internal/service/openai_gateway_usage.go#L507-L512) 跳过 `applyUsageBilling`）、命中 `usage_billing_dedup` 去重或计费 DB 写失败时，成功请求的健康遥测（TTFT/TPOT）会静默丢失。
2. **隐患 B（无样本节点在 TTFT/TPOT 模板下永久垄断）**：
   - [rankByLatencyMetric](../../backend/internal/gatex/routing/engine.go#L480-L505) 将缺少有效 TTFT/TPOT 样本的节点标为 `probe = true`，并在排序时将 `probe = true` **绝对排在有样本节点之前**。
   - 一旦某个节点只承接非流式流量（`FirstTokenMs = nil`）、短输出（`outputTokens <= 1` 导致 `tpot = 0`）或因计费路径被跳过而未落样本，它就会长期保持 `probe = true`，持续吸走 100% 流量。

### 纠偏 3：报告 §9.4（`cm=1` 全 429）—— 报告归因写错，但问题真实存在

- **归因纠偏**：报告 §9.4 写成「4 个队列各补足 1 槽导致 `∑min_slots = 4 > C_m = 1`」，实际对照 [AllocateSlots](../../backend/internal/gatex/qos/allocate.go#L131-L162) 可知，Step 2 有严格 `if remainder <= 0 { break }` 守恒保护，**`∑min_slots` 恒等于 `C_m`（即 `1`），不可能超额分配**。
- **真实原因**：`cm=1` 时唯一的 1 个保底槽按优先级分配给了 `realtime-cs`（该队列开启了 `hard_reserve=true`）。于是 [redis_lua.go:371-384](../../backend/internal/gatex/qos/redis_lua.go#L371-L384) 的 `hardReserveDeficitExcept` 在计算其他队列的 `canRunTarget` 时，需要为 `realtime-cs` 预留出 `1` 个不可借用槽位，导致其他所有队列（包括 `default`）可用槽变为 `0`，请求全部排队至 `max_wait` 超时返回 429。
- **实际风险**：只要平台存在高优 `hard_reserve=true` 队列，任何**低并发模型**或**主用部分故障降容至小 `C_m` 的模型**，都会把其他所有队列彻底饿死。

### 纠偏 4：半程验证项与报告文本残留提醒

1. **两项标为 ✅ 的用例实际缺后半程验证**：
   - **FLOW-07**：仅验证了慢响应溢出到备源，**5 分钟新鲜度过期后的半开单探针恢复**未实测。
   - **REAL-02**：仅验证了软粘性满载漂移，**`previous_response_id` 强粘性严禁漂移**（`/v1/responses` 链式请求）未覆盖。
2. **报告自身同步遗漏**：
   - [routing-qos-test-report.md](./routing-qos-test-report.md) 的 §4.2、§6.5 与 §9.4 仍残留旧轮次文案（如 §6.5 对 FLOW-03 的描述未与 §10.4 / 计划 8.49 的 `acct14` 样本为空完全对齐，§9.4 仍为错误的超额分配归因），下次回归收尾需一并更新修正。

---

## 三、待决策与待修复清单（A / B / C 三组）

### A 组：明确缺陷（建议上线前全部修复）

#### #1 · P1-5：Redis 故障未按设计 Fail-Open（端到端 503）
- **现状与源码落点**：
  - 经过代码检查，QoS 准入、调度快照（`SchedulerSnapshotService`）、负载批读（[openai_account_scheduler.go:1496-1501](../../backend/internal/service/openai_account_scheduler.go#L1496-L1501)）及 `HealthStore`（`BatchGetL1` / `BatchGetFresh`）均已做 Redis Fail-Open。
  - **唯独漏掉了账号级并发槽获取**：[AcquireAccountSlot](../../backend/internal/service/concurrency_service.go#L342-L376) 在 Redis 报错时直接返回 `err`，随后 [gatex_routing.go:285-291](../../backend/internal/service/gatex_routing.go#L285-L291) 与 [gatex_routing.go:421-424](../../backend/internal/service/gatex_routing.go#L421-L424) 将其直接抛回外层导致 `503 account_select_failed`（且因默认 Redis 超时拖慢至 2~6s）。
- **可选方案**：
  - **方案 1A（推荐）**：在 GateX 调度选号路径（`gatex_routing.go` / `ConcurrencyService` 适配层）遇到 Redis 故障获取账号槽位失败时执行 Fail-Open（限频告警 + 返回 no-op release），并为该调用施加短超时（如 200ms），与技术设计自审修正 P1#8 保持一致。
  - **方案 1B**：不改 Fail-Open，明确声明 Redis 为不可降级单点，修改设计文档并要求生产部署 Redis Sentinel/Cluster。

#### #2 · P1-4：粘性短路绕过路由引擎 + 高级调度开关默认暗雷
- **现状与源码落点**：见第二节纠偏 1（`openai_account_scheduler.go:457-472`、`L2094-2100`、`gateway_scheduling.go:565-600`、`setting_parse.go:257`）。
- **修复建议（两处一并落实）**：
  1. 当 `gatexRoutingEngineInstalled()` 为真时，**软粘性统一交给 `Engine.RankCandidates` 决策**（仅 `previous_response_id` 强粘性保留前置短路），使 `WeightAffinityTolerance`、热切换策略（`weight`/`ttft`/`tpot`）与 VIP 规则真正生效。
  2. 在 `getOpenAIAccountScheduler` 中，当 `gatexRoutingEngineInstalled()` 为真时强制启用 `defaultOpenAIAccountScheduler`，不再因 `openai_advanced_scheduler_enabled` 默认 `"false"` 而静默退回无 Hook 旧路径。
- **回归注意**：复测 OPS-04 时，测试脚本需传独立 `Session-Id` / `prompt_cache_key` 请求头或不同消息内容，禁止仅修改 JSON `"user"` 字段。

#### #3 · SEC-02（原 P2-3，建议升格）：模型名大小写跨层分裂，请求 A 返回 B
- **现状与源码落点**：
  - 权限白名单 [groupAllowlistPatternMatches](../../backend/internal/service/group_model_allowlist.go#L119-L125)、QoS 池 [Admit](../../backend/internal/gatex/qos/admitter.go#L105) 与路由快照 [ModelView](../../backend/internal/gatex/routing/snapshot.go#L58-L67) 全部**大小写不敏感**；
  - 但上游账号模型支持检查**大小写敏感**，导致请求 `DeepSeek-V4.1-Flash` 时通过准入却找不到主用账号，进而触发 [tryCrossModelFallback](../../backend/internal/handler/openai_chat_completions.go#L229)，最终 HTTP 200 返回了跨模型回退结果 `minimax-m3.1-flash`（用户请求 A 模型实际得到 B 模型）。
- **可选方案（不能维持现状，二选一）**：
  - **方案 3A（推荐）**：在网关入口按已发布目录模型的规范 `code` 做大小写归一化，使目录/白名单/QoS/选号四层全链路统一大小写不敏感，直接命中原模型。
  - **方案 3B**：全链路严格大小写敏感（白名单/QoS/回退不做大小写折叠），大小写不匹配直接 404，绝不静默切往其他模型。

#### #4 · FLOW-03 暴露：健康采样解耦计费 + 防止无样本节点垄断
- **现状与源码落点**：见第二节纠偏 2（`gateway_usage_billing.go:357-386`、`gatex_hook.go:693-703`、`engine.go:480-505`）。
- **修复建议（两处一并落实）**：
  1. 将 `RecordOutcome` 从 `applyUsageBilling` 解耦到网关请求成功收尾处（与计费成败、`RunModeSimple`、去重解耦）；同时排查预览机 `acct14` 为何未落库（确认是 `usage_billing_dedup`、pricing 缺失还是 `RequestID` 冲突所致）。
  2. 修正 `rankByLatencyMetric`：不能让无 TTFT/TPOT 样本的节点无条件 `probe=true` 排第一。应对 `stale` 探针做单飞/限频保护；对近期已有成功调用（`HasErrorRate == true`）但无 TTFT/TPOT（如纯非流式或短输出）的节点，不应无限当作冷启动探针独占流量，应回落按 `load_rate` 排序。

---

### B 组：高风险策略/算法边界（强烈建议上线前拍板）

#### #5 · REAL-04（原 P2-4，建议升格）：动态 TTFT P99 过敏感且单点熔断 5 分钟
- **现状与源码落点**：[ttft_p99.go:82-98](../../backend/internal/gatex/routing/ttft_p99.go#L82-L98) 在 `ttft_p99_threshold_ms=0` 时，只要窗口样本数 `>= 2` 即启用 `1.1 × PrevP99` 阈值，并用**最近单次 `latest`** 与之比较。实测 120ms 基线注入 150ms（+25% / +30ms 抖动）即触发溢出（4/5 切备源）；一旦溢出主用停收流、无新样本刷新，主用会被**熔断整整 5 分钟**（`DefaultTTFTFreshnessMs`）。
- **讨论建议**：
  1. 增加最小基线样本数门槛（如 `>= 10`）与阈值绝对下限（如 `max(1.5~2.0 × PrevP99, PrevP99 + 300~500ms)`）。
  2. 避免单次毛刺触发：改为**连续 N 次（如 2~3 次）超阈**或对比近期滑动窗口均值/P90，而非单点 `latest`。
  3. 确认半开冷却时间是否从 5 分钟缩短（如 1~2 分钟）。

#### #6 · 小 `C_m` 下硬预留饿死其他队列（§9.4 修正版）
- **现状与源码落点**：[allocate.go:131-162](../../backend/internal/gatex/qos/allocate.go#L131-L162) + [redis_lua.go:371-384](../../backend/internal/gatex/qos/redis_lua.go#L371-L384)。`C_m=1` 且存在 `hard_reserve=true` 队列时，非硬预留队列（包括 `default`）可用槽为 `0`，请求全数排队至超时 429。
- **可选方案**：
  - **方案 6A（推荐）**：当某模型下所有 `hard_reserve=true` 队列的 `∑MinSlots >= C_m`（挤占全部容量）时，在 `C_m` 过小区间自动降级为软预留（允许空闲借用 + Tier 1 突发优先回补），保证 `default` 等队列在降容危机下不彻底瘫痪。
  - **方案 6B**：坚持硬预留的绝对隔离语义，不自动降级，仅在前端队列配置与模型水位面板展示明确告警提示。

#### #7 · OBS-1：`cm=0`（主用全挂）时能否触发跨模型回退
- **现状与源码落点**：[admitter.go:513-529](../../backend/internal/gatex/qos/admitter.go#L513-L529)。当主用节点全数故障/禁用/限流使 `cm=0` 时，若请求所在队列未配 `overflow_mode=fallback`（如默认 `default` 队列常为 `retry_pool` 或 `fail_fast`），QoS 在入口直接返回 `503 qos_no_capacity`，**不会进入 handler 的 `tryCrossModelFallback()`**，即使模型已配置健康的 `fallback_models` 也不触发。
- **可选方案**：
  - **方案 7A**：若策略允许 `ModelFallbackEnabled` 且模型配置了 `fallback_models`，遇到 `zero_capacity` 时允许放行至跨模型回退链路尝试切换目标模型。
  - **方案 7B**：维持现状（防止主模型零容量时引发全盘级联雪崩），明确文档约定「只有 `overflow_mode=fallback` 的队列才允许零容量溢出」。

---

### C 组：体验、可观测性与收尾补测（改动小，按需取舍）

#### #8 · OPS-01（P1-2）：供应商「不限并发」入口与 passthrough 防抖
- **现状与源码落点**：[providers.go:359](../../backend/internal/gatex/providers/providers.go#L359) 限制 `concurrency` 校验范围为 `1..10000`（禁止 `0`），而 QoS [ComputeRawCapacity](../../backend/internal/gatex/qos/snapshot.go#L77-L122) 原生支持 `Concurrency <= 0` 进入 `passthrough`；此外从有限并发切为 `passthrough` 在 [capacity.go:57](../../backend/internal/gatex/qos/capacity.go#L57) 会被视为扩容而触发 **30s 防抖**（OPS-01 仅等待了 8s）。
- **讨论点**：是否要在供应商管理抽屉放开「不限并发」开关（允许 `concurrency=0` 并在保存时同步触发 QoS 刷新），以及运维手工改配置切模式是否需要绕过 30s 扩容防抖。

#### #9 · 可观测性 2 个缺口（PERF-06 / PERF-08）
- **现状与源码落点**：
  1. `HealthStore.DroppedSamples()`（[health.go:224-229](../../backend/internal/gatex/routing/health.go#L224-L229)）全仓零调用，运维无法感知健康队列满载丢样本。
  2. `/debug/pprof/*` 被 [router.go:75-88](../../backend/internal/server/router.go#L75-L88) 全局 SPA 中间件拦截（返回 `index.html`），导致 PERF-06 无法读取 Goroutine 数量。
- **建议**：在 `/admin/qos/metrics` 顺手暴露 `health_dropped_samples` 与 `runtime.NumGoroutine()`（改动极小，同时补齐 PERF-06 审计）。

#### #10 · P1-1：配置热生效 ≤10s 窗口
- **现状**：单副本写入即时调 `Changed()` 刷新，双副本 DIST-03 实测 ≤3s 同步。
- **建议**：前端配置抽屉补充「保存后数秒内全局生效」提示文案即可（若需亚秒级，可让后台循环同时订阅已发布的 Redis `configReloadChannel`）。

#### #11 · 剩余未测 / 受限项收口计划
- **REAL-05（生图双锁顺序） & REAL-06（WS/Realtime BeforeTurn）**：预览环境无图像/WS 上游渠道，建议补齐对应 Go 单测/集成测试锁定代码路径（[openai_images.go:128](../../backend/internal/handler/openai_images.go#L128)、[openai_gateway_handler.go:3258](../../backend/internal/handler/openai_gateway_handler.go#L3258)）。
- **半程项补测**：下轮回归顺手补测 **FLOW-07 5 分钟半开恢复** 与 **REAL-02 `previous_response_id` 强粘性禁漂移**。
- **工具/桩受限项（不阻塞上线）**：UX-01/UX-03（依赖 `chrome_emulate` 扩展修复或改用 Playwright）、PERF-08 4096 异步队列打满（当前 Python 单进程桩 GIL 瓶颈仅 ~217 QPS，需 Go 桩或多桩压测）。

---

### 决策拍板确认表

| 编号 | 议题 | 推荐方案 | 拍板结论（待填） | 备注 / 负责人 |
| :---: | --- | --- | --- | --- |
| **#1** | P1-5 Redis 故障账号槽位 Fail-Open | **1A**（Fail-Open + 200ms 短超时） | ☐ 1A / ☐ 1B | |
| **#2** | P1-4 粘性绕过引擎 + 默认开关暗雷 | 软粘性入引擎 + 默认启用调度器 | ☐ 同意 / ☐ 调整 | |
| **#3** | SEC-02 模型名大小写跨层分裂 | **3A**（入口规范化大小写不敏感） | ☐ 3A / ☐ 3B | |
| **#4** | FLOW-03 健康采样解耦计费 + 探针垄断 | 解耦 + 限制无样本探针独占 | ☐ 同意 / ☐ 调整 | |
| **#5** | REAL-04 动态 TTFT P99 敏感与冷却 | 设样本门槛/缓冲下限/连续 N 次 | ☐ 同意 / ☐ 调整 | 具体系数： |
| **#6** | 小 `C_m` 下 `hard_reserve` 饿死其他队列 | **6A**（占满 `C_m` 时自动软化） | ☐ 6A / ☐ 6B | |
| **#7** | OBS-1 `cm=0` 能否触发跨模型回退 | 待产品明确语义（7A vs 7B） | ☐ 7A / ☐ 7B | |
| **#8** | OPS-01 供应商「不限并发」开关 | 待产品确认是否放开 `0` 并发 | ☐ 放开 / ☐ 暂缓 | |
| **#9** | 暴露 `DroppedSamples` 与 `NumGoroutine` | 在 `/admin/qos/metrics` 暴露 | ☐ 一并做 / ☐ 暂缓 | |
| **#10** | P1-1 热生效延迟提示 | 前端补提示文案 | ☐ 补文案 / ☐ 改订阅 | |
| **#11** | 未测/半程项单测与补测收口 | 补单测 + 补半开/强粘性 | ☐ 同意 / ☐ 调整 | |

---

## 四、环境基线、构建与复测踩坑速查

> **安全说明**：本文档不包含任何明文密码或完整 API Key 秘钥；凭证请向测试或运维负责人按权限获取。

### 4.1 预览环境当前基线（已清理还原）

- **服务入口**：`http://10.1.251.235:8021`（GateX 前端在根路径 `/` 路由 `/platform/*`，上游控制台在 `/console/`）。
- **部署基线**：镜像 `f44200fefb6b`（含 `-tags embed` 前端）、容器内二进制 `/app/sub2api` md5 `9993d04786f0757cc772fcf4f7b5d5aa`、`healthy`；第二副本 `gatex-replica-2` 已移除、`gatex-soak` 已结束。
- **QoS 与模型状态**：`global_mode=enforce`、在管模型 11 个（含 `mock-flash`(17) 与 `mock-pro`(18)）、4 队列 `∑min_pct=100`、全部模型 `inflight/waiting=0`。
- **Mock 桩与测试资产**：
  - `gatex-mock-llm`（端口 `18090` 快速桩）、`gatex-mock-llm-slow`（端口 `18091` 慢桩）运行中；`gatex-mock-llm-3`（`18092`）已 `disable --now`。
  - 保留测试 Key `qos-test-runner`（id `6`，已回绑 `default` 队列）。
  - 已知残留：临时模型 `mock-slow`(19)、`mock-fallback`(20) 已 `delisted`（已发布模型不可物理删除，仅下架），目录列表可见但不参与网关流量。

### 4.2 构建、部署与测试脚本高频踩坑

| 类别 | 坑点与正确做法 |
| --- | --- |
| **Go 编译 Tag** | 编译服务端**必须加 `-tags embed`**（`internal/web/embed_on.go` 受 build tag 约束），漏加会导致 `/` 与 `/console/` 全 404。 |
| **本地交叉编译** | 保留默认 `GOPATH`（模块缓存在宿主 `~/go`）并设 `GOPROXY=off`，仅将 `GOCACHE=/tmp/gatex-gocache` 重定向至可写目录。 |
| **预览机 Compose** | 预览机无 `docker compose` 子命令，使用 `docker-compose`（v2.24.1）。 |
| **产物中文校验** | `strings` 只识别 ASCII，检索内嵌中文文案需用字节级 `grep -a`。 |
| **崩溃与孤儿槽模拟** | `docker kill` 属管理操作，`unless-stopped` 不会自动重启；模拟进程崩溃必须用 `docker exec -u 0 <container> kill -9 1`。 |
| **Redis 活槽读数** | `ZCARD` 包含已过期成员，判槽位是否真正泄漏必须用 `ZCOUNT key (now +inf)`。 |
| **Vue 交互断言** | JS 合成 `element.click()` 可能触发 toast 但不修改状态，验证按钮状态变更必须使用真实鼠标点击。 |
| **Mock 桩特性** | ① `duration_ms` 实际约 `ttft + (duration_ms/16) × 12`（构造 >12s 排队需 ≥22000，>60s 长流需 ≥80000）；② 网关不转发 `X-Mock-*` 请求头，注入故障需调用桩的 `POST /ctrl`；③ 仅流式请求产生 TTFT/TPOT 样本，非流式请求 `FirstTokenMs=nil` 属正常设计。 |
| **构造独立会话** | `GenerateSessionHash` 不看 JSON `"user"` 字段；测试负载均衡/权重分流需变化 `Session-Id` / `prompt_cache_key` 或变化消息内容。 |
| **工具/端点已知限制** | ① `chrome_emulate` 扩展 v0.21.0 因 `timezoneId` 参数缺失报错；② 运维接口 `PATCH /admin/providers/:id` 返回 404，更新供应商需用 `PUT /admin/providers/:id`；③ 删除账号使用 `DELETE /api/v1/admin/accounts/:id`。 |
