# GateX 调度策略与分层 QoS（Stage 1 + Stage 2）技术设计方案

> **状态**：已评审定稿（含 3 轮自审发现的 10 项隐患修正）
> **基线**：GateX (`Wei-Shaw/sub2api` v0.2.24, Go `1.27.4`)，分支 `feature/routing-policy-qos`
> **依据文档**：[qos-yarn-queue-proposal.md](./qos-yarn-queue-proposal.md)、[qos-queue-prototype.html](./qos-queue-prototype.html)、[p1-team-backend.md](./p1-team-backend.md)

---

## 一、设计原则与核心约束

1. **GateX 架构隔离原则**：
   - 新增后端能力全部收口在 `backend/internal/gatex/{routing,qos}/`（仅使用原生 `database/sql` + 内存 `atomic.Pointer` 快照），**不新增或修改上游 Ent Schema**；
   - 数据库迁移全部使用 `backend/migrations/gatex_NNNN_*.sql`（`gatex_0029`、`gatex_0030`），首行强制 `SET LOCAL lock_timeout = '5s';`，外键仅指向 `gatex_*` 表，**不给上游 `users` / `api_keys` / `accounts` / `groups` 表加列**；
   - 上游文件仅允许极简 `// GATEX-HOOK` 标记，全部登记在 `backend/internal/service/gatex_tripwire_test.go`；
   - 不改动 `backend/cmd/server/wire.go` / `wire_gen.go`（复用 `internal/gatex/wire.go` 现有依赖）；
   - 上游 `frontend/`（`/console/`）保持零改动；新页面全部在 `gatex-web/` 使用 Vue 3 + Tailwind + `Gx*` 组件实现，并通过 `styleGate.spec.ts` 令牌门禁。
2. **全协议统一接管**：
   - 第 2 站（QoS 并发队列）通过 `ConcurrencyHelper` 与 WS `BeforeTurn` 统一接管 **OpenAI（含 DeepSeek/Kimi/智谱/MiniMax/Grok/私有化）、Anthropic `/v1/messages`、Gemini `/v1beta`、OpenAI Realtime Live**；
   - 第 3 站（调度引擎 `internal/gatex/routing`）做成协议无关引擎，同时接入 `openai_account_scheduler.go`（OpenAI 系）与 `gateway_scheduling.go`（Anthropic/Gemini/Antigravity 系）。
3. **菜单与路由共存策略**：
   - 保留原 `/platform/routing` 页面（`RoutingView.vue` 与单测不动），仅将菜单文案改为 **`路由策略（废弃）`**；
   - 新增独立页面：**`场景并发队列`**（`/platform/qos-queues`）与 **`调度策略`**（`/platform/routing-policies`）。

---

## 二、全链路三段式执行流水线

```text
API 请求入站（OpenAI / 国产 / Anthropic / Gemini / WS / Live）
  │
  ├─► [第 1 站 · 准入、安全与频次保险丝]
  │     1. apiKeyAuth + GatexModelGrants（成员白名单，顺带提取 Canonical model_code）
  │     2. SecurityAudit（提示词审计 / 传统风控；预留 SensitiveHardFilter / RequiredDataLevel 上下文位）
  │     3. CheckBillingEligibility + gatex/ratelimit（RPM/TPM 频次保险丝；Gemini 同步前移到 QoS 之前）
  │     4. 内存快照 O(1) 解析 EffectiveContext：
  │        • queue = api_key 绑定队列 ?? builtin default 队列
  │        • is_vip = gatex_users.is_vip || gatex_api_key_qos_bindings.is_vip
  │        • routing_policy = key 覆盖 ?? queue 关联策略 ?? 全局默认策略
  │
  ├─► [第 2 站 · 场景并发队列 QoS（internal/gatex/qos）]
  │     • 入口：ConcurrencyHelper.{AcquireUserSlotWithWait, TryAcquireUserSlotForAPIKey, TryAcquireUserSlot}
  │     • 严格位于 3 处显式生图锁 acquireImageGenerationSlot 之前
  │     • 若配置 per_key_max > 0：先在 {apiKeyID} 独立同槽取得单 Key 槽，再持剩余预算入 {model} 队列
  │     • 模式：off（旧逻辑）| shadow（旁路只记决策指标）| enforce（正式拦截）
  │     • 1 请求 = 1 并发；流式执行期释放严格绑定上游完成（wrapReleaseOnDone 禁止客户端断连提前退槽）
  │     • 超时/零容量溢出备源契约：退队后注入 GatexQoSOverflowFallback 上下文并返回 (release, nil) 进入第 3 站
  │
  └─► [第 3 站 · 全协议统一调度引擎（internal/gatex/routing）]
        • 入口：(A) openai_account_scheduler.go  (B) gateway_scheduling.go::SelectAccountWithLoadAwareness
        • 主备隔离：普通流量排除 fallback-only；OverflowFallback / 重试耗尽且开启 model_fallback 时切入备源
        • 安全预留过滤：SensitiveHardFilter 仅选 region='internal' 且取消跨区粘性；RequiredDataLevel 校验
        • 独立 TTFT P99 溢出：Redis 15min 滚动窗口 + 内网优先 + 全超限外溢 + 5min 半开单探测租约 + 内网兜底救援
        • 粘性满载软漂移：QoS 启用且非 previous_response_id 强链时，单机满载立即软漂移，禁止二次死等
        • 4 模板严格分层排序：Priority ASC → VIP 同层 fast 优先 → Default/TTFT/TPOT/Weight
        • 跨模型回退（gatex_model_fallback_models）：先释放原模型 QoS 槽位，再非阻塞准入目标模型
        • 全协议遥测：复用 gateway_usage_billing.go 上报 TTFT/TPOT/成功；失败在 ops_error_logger / failover 上报
```

---

## 三、自审修正的 10 项关键设计与边界（已全部落入实现契约）

| 级别 | 编号 | 问题与根因 | 定稿修正方案 |
| --- | --- | --- | --- |
| **P0** | #1 | `wrapReleaseOnDone` 注册 `context.AfterFunc(c.Request.Context(), ...)`，客户端断连会提前释放 QoS 在途槽位导致超卖 | `wrapReleaseOnDone` 检查 `service.IsGatexQoSExecutionRelease(ctx)`；进入执行期后禁止绑客户端 `ctx.Done()`，仅由 handler `defer` 释放 |
| **P0** | #2 | WS 第 2+ 轮走 `TryAcquireUserSlotForAPIKey`、Live 走 `TryAcquireUserSlot`；3 处 `acquireImageGenerationSlot` 跑在用户槽位前面；Gemini `CheckBillingEligibility` 在用户槽位后面 | 全在 `ConcurrencyHelper` 接管；3 处生图锁（`openai_gateway_handler.go`、`openai_images.go`、`grok_media.go`）全部挪到用户/QoS 槽之后；Gemini 先做计费与限流再排队 |
| **P0** | #3 | `catalog/publish.go` 校验同平台与 `model_mapping` 匹配，无法直接承载跨平台/跨模型回退；且未校验至少 1 个启用 `primary` 源 | `gatex_model_sources` 增加 `source_role ('primary'\|'fallback')` 处理同模型备源并强制至少 1 个启用 `primary`；新增 `gatex_model_fallback_models` 承载跨平台跨模型回退 |
| **P1** | #4 | Handler 收到准入 `err != nil` 会中止请求，无法进入第 3 站执行溢出兜底备源 | 判定应走「溢出兜底备源」时：退队后向 `c.Request` 写入 `WithGatexQoSOverflowFallback(ctx)` 并返回 `(apiKeyRelease, nil)`，放行至第 3 站选备源 |
| **P1** | #5 | `concurrency:api_key:{id}` 与 `{model}` 不在同一 Hash Slot，不能同放一个 Cluster Lua | `per_key_max > 0` 采用两级固定加锁序：先在 `{apiKeyID}` 独立同槽取得单 Key 槽，再持剩余预算入 `{model}` 队列，反序释放 |
| **P1** | #6 | Lua 脚本内部动态拼接键名会在 Redis Cluster / 云代理下触发 `non local key` 报错 | 所有队列 Key 由内存快照显式拼入 `KEYS[]` 传入 Lua，Lua 内零动态构造 Key |
| **P1** | #7 | `RequestedPublicModelFromContext` 仅在 `composite` 分组写入，非复合分组第 2 站会拿不到模型名 | 在 `GatexModelGrants` 中间件提取模型名时同步写入 `service.WithGatexRequestedModel(ctx, model)` |
| **P1** | #8 | 共享 Redis 客户端未开 `ContextTimeoutEnabled` 时超时失效；多副本写 `meta` 会覆盖 `draining` 队列 | 使用独立 `ContextTimeoutEnabled=true` 客户端（`AdmitTimeout=200ms` / `HealthReadTimeout=100ms`），Redis 故障 Fail-Open；`syncMetaLua` 原子保留未归零 `draining` 队列 |
| **P2** | #9 | 离线 `go generate ./cmd/server` 缺少 `google/subcommands` | 复用 `internal/gatex/wire.go` 现有依赖 + `service.SetGatex*` 安装钩子，零修改 `cmd/server/wire*.go` |
| **P2** | #10 | `gatex-web` `styleGate.spec.ts` 禁止裸色值、默认色板、手写表格/提示框 | 全量采用 `tokens.ts` 语义变量、`GxDataTable`、`GxAlert`、`GxSkeleton` |

### 3.1 实测评审后补充的 7 项运行时契约（2026-12-05 定稿）

| 编号 | 议题 | 最终约定与实现契约 |
| :---: | --- | --- |
| **A-#1** | 账号并发槽位 Redis Fail-Open | `OpenAIGatewayService` 与 `GatewayService` 的 `tryAcquireAccountSlot` 在 GateX 引擎启用时经 `gatexAcquireAccountSlot` 施加 **`200ms`** 超时；Redis 报错或超时且调用方 `ctx` 未取消时，限频告警并 Fail-Open 返回 `Acquired=true` + no-op release，避免 Redis 故障导致全站 503。 |
| **A-#2** | 软粘性入引擎与默认调度开关 | 安装 GateX 路由引擎后，`getOpenAIAccountScheduler` 强制启用高级调度器（不再受 `openai_advanced_scheduler_enabled` 默认 `"false"` 影响）；OpenAI 与 Anthropic/Gemini 的普通软粘性不再在 Layer 1 / Layer 1.5 提前短路，统一交由 `Engine.RankCandidates` 决策（仅 `previous_response_id` 与 `DisableStickyEscape` 强粘性保留前置短路），并在 `CancelCrossRegionSticky` 时清理旧粘性绑定。 |
| **A-#3** | 模型名大小写全链路严格匹配 | 对齐 OpenAI / DeepSeek / Kimi 官方规范，在 `GatexModelGrants` 入口对授权模型做**严格大小写精确匹配**；大小写不匹配（如 `DeepSeek-V4.1-Flash` vs `deepseek-v4.1-flash`）直接按协议原生格式返回 **404**，绝不静默流向下游或误触发跨模型回退，保证日志/计费/统计口径零歧义。 |
| **A-#4** | 健康遥测解耦与防探针垄断 | `recordGatexRoutingUsageSuccess` 从 `applyUsageBilling` 解耦，前移至 `recordUsageCore` 与 OpenAI `RecordUsage` 入口（不受 `RunModeSimple`、计费去重或写库失败影响，跳过 `CyberBlocked`）；`rankByLatencyMetric` 中对近期已有成功调用（`HasErrorRate=true`）但无 TTFT/TPOT 样本的节点（如非流式/短输出）不再当作冷启动探针置顶，对真正冷启动/过期节点通过 `ProbeLeaseManager` 实施单飞租约保护。 |
| **B-#5** | 动态 TTFT P99 慢响应稳健化 | 固定阈值与动态阈值均要求**最近连续 3 次**超阈才触发溢出（防单次毛刺误切）；动态阈值（`ttft_p99_threshold_ms=0`）要求前置基线至少 **10 个样本**，阈值公式为 **`max(1.5 × PrevP99, PrevP99 + 500ms)`**；半开冷却时间从 5 分钟缩短为 **2 分钟**（`120s`）。 |
| **B-#6** | 极端小 `C_m` 下硬预留自动软化 | `AllocateSlots` 保持严格整数守恒；正常容量（硬预留 `∑min_slots < C_m`）严格执行硬预留不外借；仅当某模型所有硬预留队列的 `∑min_slots >= C_m` 且存在非硬预留队列（如 `C_m=1` 整数取整占满）时，该模型自动将 `HardReserve` 软化为 `false`（允许空闲借用 + P1 优先回补），并同步落盘到 Redis 元数据与监控指标，避免模型空转饿死且监控与行为一致。 |
| **B-#7** | `C_m=0` 时允许已配置的跨模型回退 | 当主模型 `C_m=0`（无健康主用容量）时，只要当前生效策略开启 `ModelFallbackEnabled` 且该模型已配置 `fallback_models`，即使队列 `overflow_mode != fallback`，QoS 也允许放行进入回退链路尝试切换目标模型；切入目标模型时经 `SwitchModelSlot` 执行目标模型自身的非阻塞 QoS 准入（`NonBlocking=true`），由目标模型独立防雪崩。 |

---

## 四、数据库表结构（DDL 概要）

### 4.1 `gatex_0029_routing_and_catalog_sources.sql`（Stage 1）
- `gatex_routing_policies`：模板表（`code`, `name`, `selection_mode IN ('default','ttft','tpot','weight')`, `strategy_params`, `ttft_p99_fallback_enabled`, `model_fallback_enabled`, `vip_fast_tier_enabled`, `sensitive_hard_filter_enabled`, `enabled`, `is_default`, `is_builtin`），预置 4 套内置模板（`default-affinity` 默认、`fast-ttft`、`throughput-tpot`、`smooth-weight`）。
- `gatex_providers` 扩展：`region ('internal'|'external')`、`performance_tier ('normal'|'fast')`、`ttft_p99_threshold_ms`、`max_data_level`。
- `gatex_model_sources` 扩展：`source_role ('primary'|'fallback')`、`fallback_priority`。
- `gatex_models` 扩展：`capped_cm`、`qos_mode ('inherit'|'off'|'shadow'|'enforce')`、`qos_override_enabled`。
- `gatex_model_fallback_models`：跨模型回退顺序表 `(model_id, priority, fallback_model_id)`。

### 4.2 `gatex_0030_qos_queues.sql`（Stage 2）
- `gatex_qos_settings`：全局开关单行表（`global_mode IN ('off','shadow','enforce')`，默认 `'off'`）。
- `gatex_users` 扩展：`is_vip`、`vip_granted_at`（按自然人跨团队生效）。
- `gatex_qos_templates`：场景预设模板表，预置 `realtime` / `agent` / `general` / `batch` 4 套。
- `gatex_qos_queues`：全局场景队列（`priority 1..4`, `max_wait_seconds 1..45`, `overflow_mode`, `min_pct`, `max_pct >= min_pct`, `hard_reserve`, `per_key_max`, `routing_policy_id`, `profile_isl/osl/cache_hit_pct`, `enabled`, `is_default`），预置不可删/不可停用的 `default` 队列（`min=100, max=100`）。写事务持 PostgreSQL Advisory Lock `0x4741544558000010` 恒等保证 `∑min_pct == 100` 及 `default.max_pct >= default.min_pct`。
- `gatex_api_key_qos_bindings`：API Key 归属队列、Key 级 VIP、单 Key 并发覆写与路由覆盖旁表。
- `gatex_qos_model_overrides`：单模型例外配额表（Stage 2 提前建表与事务联动，Stage 3 开放 UI）。

---

## 五、上游最小挂钩清单（`// GATEX-HOOK`）

| 上游文件 | 新增钩子 | 作用 |
| --- | ---: | --- |
| `internal/service/gatex_hook.go` *(自有)* | 0 | 定义 `GatexRoutingEngine`、`GatexQoSAdmitter` 与上下文标记读写 |
| `internal/service/openai_account_scheduler.go` | +3 | 注入路由上下文、粘性满载软漂移、委派 `GatexRoutingEngine.RankCandidates` |
| `internal/service/gateway_scheduling.go` | +3 | Anthropic/Gemini Layer 1.5 软漂移、Layer 2 委派排序、Layer 3 跳过单机等待 |
| `internal/service/gateway_usage_billing.go` | 0 | 复用现有 2 处钩子同步上报全协议 TTFT/TPOT/成功 |
| `internal/handler/gateway_helper.go` | +4 | `wrapReleaseOnDone` 断连保护 + `AcquireUserSlotWithWait`/`TryAcquireUserSlotForAPIKey`/`TryAcquireUserSlot` |
| `internal/handler/openai_gateway_handler.go` | +1 | `acquireImageGenerationSlot` 移至 QoS 准入之后 |
| `internal/handler/openai_images.go`、`grok_media.go` | +2 | `acquireImageGenerationSlot` 移至 QoS 准入之后（各 1 处） |
| `internal/handler/gemini_v1beta_handler.go` | +1 | `CheckBillingEligibility` 前移至 `AcquireUserSlotWithWait` 之前 |
| `internal/handler/gateway_handler.go` | +1 | QoS 429/503 与 `qos_queue_timeout` SSE 错误帧渲染 |
| `internal/handler/ops_error_logger.go` | +1 | 识别 QoS 拒绝为本地限流 + 上报上游失败到路由健康度 |

---

## 六、HTTP API 与 `gatex-web` 前端规划

- **API 前缀**：`/api/v1/gatex/admin/...`（限定 `platform_admin`）与 `/api/v1/gatex/team/qos/summary`（团队只读）：
  - Stage 1：`/admin/routing-policies` CRUD/启停（带引用拦截 `409 GATEX_ROUTING_POLICY_IN_USE`）/设默认；扩展 `/admin/providers`（`region`, `performance_tier`, `ttft_p99_threshold_ms`, `max_data_level`）与 `/admin/catalog/models`（主/备源、`capped_cm`, `qos_mode`, `primary_cm`, `passthrough`, `fallback-models`）。
  - Stage 2：`/admin/qos/settings`、`metrics`、`queues`（+ 批量绑 Key）、`templates`、`vips`；`/admin/users/:id/vip`；`/admin/api-keys/:id/qos`。
- **`gatex-web` 菜单与路由**：
  - `模型供应商` `/platform/providers`
  - `模型目录` `/platform/models`（含并发汇总与单模型配比抽屉）
  - `场景并发队列` `/platform/qos-queues`（队列 / VIP 名单 / 预设模板三页签 + 四步抽屉）
  - `调度策略` `/platform/routing-policies`（4 模板管理 + 引用队列 + 删停拦截）
  - `限流策略` `/team/limits`
  - `路由策略（废弃）` `/platform/routing`（保留原页面与单测）

---

## 七、7 层测试与验收矩阵

1. **L1 纯算法与状态机单测** (`-tags=unit -race`)：三步整数平账（`C_m=0..1000`）、4 模板排序与平滑权重收敛、TTFT P99 溢出/半开/救援、主备源隔离与安全预留滤网。
2. **L2 Redis 同槽 Lua 压测** (`miniredis` + 真实 Redis `-race`)：200 协程防超卖、唤醒间隙防偷槽、Tier 1→2→3 抢占、VIP 插队与 `T_age` 无锁老化、硬预留、`per_key_max` 两级锁、`wait_exp` 剔孤儿、染色快照在线迁 Key、停用队列 `draining`、直通记账切换、Redis 200ms Fail-Open。
3. **L3 PostgreSQL 迁移与并发锁集成测试** (`-tags=integration -p 1`)：`gatex_0029` + `gatex_0030` 全量迁移、20 协程 Advisory Lock 100% 平账、策略引用 409 拦截、备源 `concurrency>0` 成本闸门、RBAC 与多团队隔离。
4. **L4 全协议网关端到端测试** (Mock Upstream HTTP/WS)：客户端断连不提前退槽、OpenAI/Anthropic/Gemini 统一调度与粘性软漂移、12s SSE `: ping` 与 `fallback`/`429`/SSE `error`、生图锁顺序、WS `BeforeTurn`、跨模型回退先释槽与权限校验、`off/shadow/enforce` 一键回退。
5. **L5 上游安全门禁**：`go build ./...`、`go vet`、`TestGatexTripwire_*`、`git diff -- frontend/` 为空。
6. **L6 `gatex-web` 前端测试**：`vue-tsc --noEmit`、`lint:check`、`vitest`（含 `styleGate.spec.ts`、新增各视图/抽屉单测及 `AppSidebar.spec.ts`/`menu.test.ts`）、`pnpm build`。
7. **L7 本地假上游 4 队列沙盘压测**：波谷借用、突发保底回补时间偏差 ≤ 20%、硬预留 0 排队、VIP 0ms 优先与缩容防抖。
