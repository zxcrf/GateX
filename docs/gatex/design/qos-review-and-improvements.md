# GateX 分层 QoS 资源队列评审与改造方案

> **状态**：全部评审定稿（7 项基础议题 + 2 项扩展议题均已拍板）  
> **日期**：2026-12-18（二轮深审定稿）  
> **依据文档**：[qos-yarn-queue-proposal.md](./qos-yarn-queue-proposal.md)、[routing-qos-tech-design.md](./routing-qos-tech-design.md)  
> **配套原理手册**：[qos-architecture-and-mechanism.md](./qos-architecture-and-mechanism.md)（架构原理、机制、场景与设计边界全景参考）  
> **目标部署形态**：多节点集群部署（生产需保证多副本一致性）

---

## 统一术语约定

为避免文档与沟通中“槽位 / 并发 / 队列 / 账号”混用产生歧义，全文及对外页面统一采用以下口径：

| 统一术语 | 含义说明 | 原代码 / 设计文档对应概念 |
| --- | --- | --- |
| **最大并发数 / 并发上限** | 模型或队列同一时刻允许同时处理的最高请求数 | 总槽位数 $C_m$、`max_slots` |
| **并发名额** | 单个请求占用的一份并发额度，即「1 个请求 = 1 个并发名额」 | 并发槽位（Slot） |
| **资源队列** | 面向不同业务场景的并发配额分配与排队通道（如实时队列、默认队列） | QoS Queue |
| **在途请求数 / 排队请求数** | 已拿到并发名额正在处理的请求数 / 暂未拿到名额正在队列中等待的请求数 | `Inflight` / `Waiting` |
| **模型供应商（节点）** | 底层接入的私有化部署推理集群或外部厂商 API 条目 | sub2api 中的 `accounts` / 上游账号 |

---

## 议题总览与讨论进度

| 序号 | 议题 | 状态 |
| :---: | --- | :---: |
| 1 | 排队深度、`fail_fast` 快速拒载与等待时长上限 | **已定稿** |
| 2 | 队列内限流粒度（API Key vs 用户）与 L1 多节点/跨模型阻塞 | **已定稿** |
| 3 | 双账本失配（$C_m$ 与底层模型供应商并发名额同步、多模型共享供应商、硬隔离混挂） | **已定稿** |
| 4 | 残留双重排队路径（强粘性会话 / 旧模型路由） | **已定稿** |
| 5 | 多节点容量防抖打架（`CapacityTracker` 内存状态互相覆盖 Redis） | **已定稿** |
| 6 | 多节点监控分裂、原队列告警失明与硬预留软化展示不一致 | **已定稿** |
| 7 | 运行边界与细节（`1 请求 = 1 并发名额` 长短上下文混跑约束；L1→L2 心跳重置已随议题 2 消除） | **已定稿** |
| 扩展 A | 队列计费倍率（0.5x / 1.0x / 1.5x）落地与实现 | **已定稿（纳入 Phase 2）** |
| 扩展 B | 层级子队列（类 YARN 二级租户队列）可行性与难度评估 | **已定稿（短期标签过渡，远期立项）** |

---

## 议题 1（已定稿）：排队深度、`fail_fast` 快速拒载与等待时长上限

### 1.1 现状与问题

1. **排队深度写死不可配**：当前逻辑写死每个队列的最大排队人数为 `max(32, 2 × max_slots)`（见 `backend/internal/gatex/qos/redis_lua.go`、`allocate.go`）。在大并发或小并发场景下均容易制造明知必超时的无效排队，且无法配置为“满额不排队直接拒载/切备源”。
2. **`fail_fast` 名不副实**：`overflow_mode = fail_fast` 在底层（`admitter.go`）与 `retry_pool` 走同一套逻辑，仍会先进入等待队列等满超时时间再返回 429，无法实现“快速拒载”。
3. **`max_wait_seconds` 缺乏上限保护**：`gatex_0031_qos_relax_max_wait.sql` 将原 `1 ~ 45` 秒约束放宽为 `>= 1` 后未设置安全上限，存在运维误配大数值（如数百秒）拖垮前置反代超时与网关连接的风险。
4. **表单配置分散、缺乏联动**：在 `QoSQueueDrawer.vue` 中，「最大排队等待秒数」和「溢出策略」混在基本信息区块内，缺乏直观顺序与互斥联动。

### 1.2 定稿改造方案

1. **排队深度可配置（百分比 / 固定人数二选一 + 单模型覆写）**
   - **按比例（%）**：配置本队列并发上限 `max_slots` 的百分比，整数范围 `0% ~ 500%`（与「保底比例 %」「借用上限 %」配置心智保持一致；默认值为 **`50%`**）。
     - 取整规则：`0%` = `0`（不排队）；`> 0%` 时采用向上取整 `ceil(max_slots × pct / 100)`，避免小并发模型因小数截断意外变为 `0`。
   - **固定人数**：支持直接填写非负整数（`0` = 不排队，`> 0` = 固定最大排队人数，例如 `20`）。
   - **单模型覆写与继承规则**：在模型目录「并发与 QoS 配置」抽屉（`CatalogQoSDrawer.vue`）开启单模型覆写时，支持按「模型 × 队列」覆写排队深度，并在分配预览表中实时换算展示具体排队人数（例如“上限 100 · 最多排 20”）；开启单模型覆写但未显式修改排队深度的队列，**继承其全局队列的排队深度配置**（区别于未列出非默认队列的 `min_pct` 归 `0%`）。

2. **`fail_fast` 真正语义化**
   - `fail_fast`（不排队，满额立刻返回 429）：并发名额不足时不进入等待队列，直接返回 HTTP 429（带 `Retry-After: 1`）；若遇零容量（`C_m == 0`），仍返回 **`503 qos_no_capacity`** 以区分上游完全不可用与高负载限流。
   - `retry_pool`（排队等待，超时/队满返回 429）：进入等待队列，等待超时或排队满额后返回 HTTP 429。
   - `fallback`（排队等待，超时/队满切备源）：进入等待队列，超时或队满后切换至同模型备源；若排队深度配为 `0`（或 `0%`），则满额不排队直接切备源。
   - **Shadow 试运行同步适配**：`Shadow` 模式下命中 `fail_fast` 或 `wait_depth == 0` 且并发名额不足时，必须正确计入 `shadow_would_block`。
   - **运行时热切换保护**：上线运行后管理员在线将队列改为 `fail_fast` 时，Lua 仅对新到达请求（`myWaitScore == false`）立刻拒载返回 429；已在等待队列中的在途请求放其自然排完或超时，不粗暴踢出。
   - **内置 `batch` 模板对齐**：因功能尚未上线无历史存量包袱，将原 `gatex_0030_qos_queues.sql` 内置「离线批量（`batch`）」预设模板（原配 `30s + fail_fast`）的默认溢出策略统一调整为 `retry_pool`（保留 `30s` 等待与默认 `50%` 排队深度），消除配置语义矛盾（若外部调度器自带重试池可在建队列时按需选 `fail_fast`）。

3. **最大排队等待时间安全上限与前端提示**
   - 上限收口为 **`1 ~ 300` 秒**（数据库 CHECK 约束、后端参数校验、前端表单校验以及预设模板同步收口）。
   - 当配置值 **`> 45` 秒** 时，前端页面给出明确提示：
     > 「超过 45 秒时，流式请求会通过心跳保活继续等待；但**非流式请求无法保活**，可能先触发客户端或前置网关（如 Nginx）的默认超时断开。」

4. **前端配置分组与联动**
   - 在新建/编辑队列抽屉（`QoSQueueDrawer.vue`）及预设模板抽屉（`QoSTemplateDrawer.vue`）中，将「满额处理方式（溢出策略）」「最大排队等待时间」「最大排队深度」合并为独立的**「排队与溢出策略」**区块，按生效顺序自上而下排列（满额处理方式放在最前作为总控）。
   - 当满额处理方式选择 `fail_fast` 时，自动隐藏或置灰「最大排队等待时间」与「最大排队深度」，消除配置矛盾。

### 1.3 涉及改造范围（预估）

- **数据库迁移**：
  - 为 `gatex_qos_queues`、`gatex_qos_templates`、`gatex_qos_model_overrides` 增加排队深度模式及数值字段；其中 `gatex_qos_model_overrides` 的排队深度覆写模式与数值列**必须允许 `NULL`（代表继承全局队列设置）**，且通过 CHECK 约束保证两列成对全空或全非空，避免 `store.go` 在新增/禁用全局队列自动补插覆写行时破坏继承语义；
  - 在新增 Phase 2 迁移脚本中补充 `UPDATE gatex_qos_templates SET default_overflow_mode = 'retry_pool' WHERE code = 'batch' AND is_builtin = TRUE;`（不修改旧迁移文件 `gatex_0030_qos_queues.sql`）；并在添加 `<= 300` CHECK 约束**之前**，先对开发/测试库可能存在的超限记录做安全截断清洗（`UPDATE gatex_qos_queues SET max_wait_seconds = 300 WHERE max_wait_seconds > 300` 及模板对应字段），防止迁移建约束失败。
- **Redis 滚动升级兼容（硬约束）**：`qos:{model}:meta` 中原有 `q:{qid}` 值的解析使用了严格锚定 8 段的正则（`redis_lua.go:284`）。**严禁修改原有 8 段拼接格式**，新增排队深度必须作为独立 Hash 字段（如 `wd:{qid}`）写入，保障 3 节点滚动升级时新旧实例混跑兼容。
- **后端**：`backend/internal/gatex/qos/`（`types.go`、`store.go`、`allocate.go`、`redis_lua.go`、`admitter.go`、`service.go`）及 `backend/internal/gatex/httpapi/handlers_qos.go`。
- **前端**：`gatex-web/src/views/platform/qos/QoSQueueDrawer.vue`、`QoSTemplateDrawer.vue`、`QoSQueuesView.vue`、`gatex-web/src/views/platform/catalog/CatalogQoSDrawer.vue`、`gatex-web/src/api/qos.ts`、`gatex-web/src/i18n/qos-zh-CN.ts`。

---

## 议题 2（已定稿）：队列内限流粒度（API Key vs 用户）与 L1 多节点/跨模型阻塞

### 2.1 现状与核实背景

1. **非队列位置只有用户级并发设置**：目前除资源队列外，系统默认并发（`default_concurrency = 500`）以及「团队 → 成员限额」均只存在用户/成员级并发字段，但在开启资源队列 `enforce` 后即失效；API Key 创建/编辑页面当前无并发设置项，唯一并发控制入口为资源队列内的 `per_key_max`（默认 `0` 不限；数据库已预留单 Key 覆写字段 `per_key_max_override`，但前端尚未开放）。
2. **不能靠硬限制单人建 Key 数来防绕过**：各客户/团队对单用户可建 API Key 数量的限制要求不同（部分场景会放开到 10~20 个，后续需做成平台可配置项）。
3. **L1 排队在多节点下放大且跨模型占名额**：现有 L1（单 Key 限流）排队人数上限记在单节点本地内存（`wakeup.RegisterKey`），3 节点部署下实际排队上限会放大 3 倍且跨节点无序；同时 L1 先占并发名额再排 L2 会跨模型计入上限。

### 2.2 定稿改造方案

1. **限流粒度：队列级并列提供 `per_key_max` + 可选 `per_user_max`（默认均 `0 = 不限`）+ 开放单 Key 覆写**
   - 在资源队列中新增可选字段 **单用户并发上限（`per_user_max`，`0 = 不限`）**，与 `per_key_max` 并列：
     - 个人开发 / 公共默认队列可配置 `per_user_max`（如 `10`），避免用户多建 Key 绕过并发限制；
     - 企业业务应用队列可保持 `per_user_max = 0`（不限人，按需只配 `per_key_max`），避免误伤同一管理员名下代建的多个业务系统 Key。
   - 将数据库与后端已预留的单 Key 特殊覆写字段 `per_key_max_override` 在前端「绑定 API Key」抽屉（`QoSQueueKeysDrawer.vue`）中开放配置，方便为个别重点应用单独放宽或收紧单 Key 上限。
   - **与单 Key 覆写的冲突口径**：若某 Key 的 `per_key_max_override` 与所属队列的 `per_user_max` 同时存在，**严格取交集**（两者均须满足，防止通过单 Key 覆写绕过个人总并发上限），前端在覆写值大于 `per_user_max` 时给出提醒。
   - 「成员限额」页的并发字段维持现有定位（仅在未开启资源队列时生效）；单用户可创建 API Key 数量上限作为独立平台配置项后续按需演进。

2. **L1（单 Key / 单用户闸门）超限直接返回 429，不再单独排队**
   - L1 仅做 Redis 共享在途并发名额原子校验，不再维护本地等待队列；真正的并发排队统一收敛到 **L2（模型资源队列）**，顺带彻底消除 L1 多节点排队上限放大 3 倍、跨节点无序，以及 L1→L2 切换导致流式 SSE 心跳重置的问题。
   - **用户级键作用域与染色释放**：用户维度按**跨团队自然人（`gatex_user_id`，与 VIP 身份口径完全一致，彻底防同一人跨团队多建 Key 绕过）**统计，按本队列维度建键 `concurrency:guser:{gatexUserID}:q:{dyedQID}`（无 `gatex_user_id` 映射时回落 `concurrency:user:{nativeUserID}:q:{dyedQID}`；只统计本队列，不跨队列串扰，在线迁 Key 时按染色 `dyedQID` 精准释放）。
   - **双 L1 键回滚与 60 秒续租心跳**：当某队列同时配置 `per_key_max > 0` 与 `per_user_max > 0` 时，两个键处于不同 Redis Cluster 槽——若先占住了 `api_key` 名额、后校验用户级名额超限被 429，**必须立刻回滚释放刚抢占的 `api_key` 名额**；后台每 20 秒续租心跳（`leaseHeartbeat`）必须同步给用户级租约续期，防止运行超过 60 秒的长流式请求丢失用户级并发计数。
   - **错误码语义与 Shadow 同步**：L1 非阻塞超限直接拒载时返回明确错误码与文案（如 `qos_key_limit_exceeded` / `qos_user_limit_exceeded` 或 `qos_queue_full`，避免沿用现有的 `qos_queue_timeout` 误导调用方）；`evaluateShadow` 同步校验 `per_user_max`。

3. **跨模型共享上限，保持总并发约束原意**
   - `per_key_max` 与 `per_user_max` 维持**跨模型共享**统计（不按 `Key + 模型` 拆开，避免用户同时调多个模型时把单 Key / 单用户总并发上限倍增稀释）。
   - 页面文案明确说明：**单 API Key / 单用户并发上限统计包含「执行中 + 在模型队列排队中」的请求总数**。

### 2.3 涉及改造范围（预估）

- **数据库迁移**：为 `gatex_qos_queues`、`gatex_qos_templates` 增加 `per_user_max` 字段（`INT NOT NULL DEFAULT 0 CHECK (per_user_max >= 0)`）。
- **后端**：`backend/internal/gatex/qos/`（`types.go`、`store.go`、`snapshot.go`、`admitter.go` 移除 L1 等待循环改为非阻塞抢占并发名额、增加用户级校验与双键回滚/续租心跳、`wakeup.go` 清理不再需要的本地 key waiter 逻辑、`service.go`）及 `backend/internal/gatex/httpapi/handlers_qos.go`。
- **前端**：`gatex-web/src/views/platform/qos/QoSQueueDrawer.vue`、`QoSTemplateDrawer.vue`（增加 `per_user_max` 输入及明确统计口径文案）、`QoSQueueKeysDrawer.vue`（开放 `per_key_max_override` 配置）、`gatex-web/src/api/qos.ts`、`gatex-web/src/i18n/qos-zh-CN.ts`。

---

## 议题 3（已定稿）：双账本失配（$C_m$ 与底层模型供应商并发名额同步、多模型共享供应商、硬隔离混挂）

### 3.1 现状与核心原理

1. **概念对齐**：底层 sub2api 的 `accounts` 表对应 GateX 管理台中的「模型供应商」（私有化部署节点或外部供应商）。
2. **只有一条排队队列，但记了两本并发账**：开启 GateX 资源队列（`enforce`）后，sub2api 原有的用户级排队与单供应商兜底排队均已停用，系统只保留 GateX 资源队列这一条排队队列；但底层仍保留每台模型供应商的**单机并发上限计数器**（`concurrency_service.go`，防止把单台机器打爆）。
3. **正常不会互斥，打破不等式才会失配**：按抽屉原理，只要满足「资源队列按模型算出的总并发上限 $C_m \le$ 底层实际可用模型供应商的单机并发上限之和」，两层严丝合缝；但当遇到**故障同步滞后、多模型共享固定并发外部供应商、同模型混挂硬隔离节点**时，资源队列会多放请求进来，底层又没有排队机制，从而直接报错 `503 No available accounts`。

### 3.2 定稿改造方案

1. **故障同步 10 秒盲窗 → 复用统一快照出口即时刷新（含模型级限流、主动恢复与防风暴合并）**
   - 复用 `backend/internal/repository/account_repo.go` 现有统一快照同步出口 **`syncSchedulerAccountSnapshot` / `syncSchedulerAccountSnapshots`**（排除纯 `LastUsed` 更新）挂载事件触发 `QoS.Changed`，并通过 Redis Pub/Sub 广播至所有网关节点。一处接入即可同时覆盖 12+ 处账号/模型级故障与恢复状态变更（包括 `SetRateLimited` / `SetRateLimitedIfLater` / `SetRateLimitedIfUnchanged` / `SetOverloaded` / `SetTempUnschedulable` / `SetError`、模型维度 `SetModelRateLimit`，以及手动恢复 `ClearRateLimit` / `ClearTempUnschedulable` / `SetSchedulable`），避免零散埋点漏改，将容量刷新延迟由最多 10 秒压缩至亚秒级。
   - **防雪崩保护**：在统一事件触发入口采用**异步触发 + 200~300ms 时间窗合并防抖**，不阻塞当前请求的错误响应路径，并防止上游突发 429 风暴引发高频重复查库（`loadSnapshot`）与 Pub/Sub 广播雪崩。

2. **多模型共享外部供应商 → 兼容双模式 + 自动求和校验防呆**
   - 私有化部署天然一机一模型；外部供应商同时兼容两种运维方式：① 按模型拆分为独立供应商条目（推荐常规做法，各自独立计并发）；② 1 条外部供应商挂多个对外模型，并在「模型目录 → 并发与 QoS」中为各模型分别配置手动封顶 `capped_cm`。
   - 只要满足不等式：**「共享同一供应商的各主用模型有效并发上限之和 $\le$ 该供应商的最大并发」**，即可兼容不超卖、不撞 503。
   - 系统在模型目录与并发拓扑页自动计算并校验该不等式：一旦超限则标红告警，明确提示「调大供应商总并发、下调各模型封顶 `capped_cm` 使总和达标，或拆分为独立供应商」。

3. **同模型混挂硬隔离节点 → 同质化发布 + 远期前置小模型重定向扩展**
   - **现阶段**：强安全隔离（如内网涉密 vs 外部公有云）按独立对外模型发布（例如 `deepseek-r1-intranet` 仅挂内网节点），保证模型总容量与底层可用节点 1:1 对齐；VIP 高速节点默认采用「优先高速、满载自动降级普通」，若管理员在混挂模型上强行开启「内网硬过滤」或「VIP 严格排除」，页面给出明确的风险告警提示。
   - **远期扩展（无感兼容敏感分级小模型）**：充分利用 GateX 已有且由 `security_audit_order_test.go` 保证的执行顺序——**内容安全审核（`checkSecurityAudit`）永远跑在资源队列并发准入之前**。未来接入敏感分级小模型时，业务调用方始终只传同一个对外模型名，由前置小模型在进入资源队列**之前**判定是否涉密并执行内部目标模型重定向（例如涉密自动改写为 `deepseek-r1-intranet`），既做到调用方完全无感，又避免将资源队列重构为复杂的「模型 × 子池」多池架构。
   - **顺带体验修复**：外部供应商接入表单（`VendorDrawer.vue`）新建时，「节点区域（`region`）」默认改为 `external`（外网），避免外部厂商（如 OpenAI）误用默认 `internal`（内网）导致后续内网硬过滤误判。

### 3.3 涉及改造范围（预估）

- **后端**：复用 `backend/internal/repository/account_repo.go` 的 `syncSchedulerAccountSnapshot` / `syncSchedulerAccountSnapshots`（排除纯 `LastUsed` 更新）接入事件回调驱动 `QoS.Changed`（带 200~300ms 异步合并防抖 + Redis 广播）；在模型目录/全景接口补充共享供应商并发求和校验与混挂硬过滤风险提示字段。
- **前端**：`CatalogAdminView.vue`、`CatalogQoSDrawer.vue`、`QoSPanoramaTopology.vue` / `QoSPanoramaDetail.vue` 展示超卖/混挂防呆告警；`gatex-web/src/views/platform/providers/onboardForm.ts` 中 `blankVendor` 默认 `region` 调整为 `'external'`。

---

## 议题 4（已定稿）：残留双重排队路径（强粘性会话 / 旧模型路由）

### 4.1 现状与问题

1. **开/关资源队列的分流原则**：关闭资源队列（`off` / `shadow`）时完整沿用 sub2api 原有逻辑（用户级排队 + 单台模型供应商等待）；开启资源队列（`enforce`）时应由 GateX 资源队列全权接管排队，通过 `gatexShouldSkipPerAccountWait` 跳过 sub2api 原有的「单台供应商等待（`AccountWaitPlan`）」。
2. **现存漏网路径**：当前主干路径已跳过，但仍有两类分支会返回 `AccountWaitPlan`，导致请求在已占用 GateX 资源队列（L2）并发名额的前提下，又进入 sub2api 单台供应商门口白等（`StickySessionWaitTimeout` 默认 120 秒、无配置兜底 45 秒），既退回双重排队，又长期空占全模型并发名额：
   - **可漂移的漏网旧路径**：`gateway_scheduling.go` 中的旧版模型路由分支、`openai_gateway_scheduling.go` 的 Layer 3 兜底等待、`openai_account_scheduler.go` 的普通/加权粘性回退等未全量检查 `gatexShouldSkipPerAccountWait` / 软漂移；
   - **不可漂移的强粘性请求**：经全量核对 14 处 `&AccountWaitPlan{}` 返回点，确认为两处强粘性分支——`openai_ws_forwarder_support.go`（`previous_response_id` 强粘性）与 `openai_account_scheduler.go`（`DisableStickyEscape = true`），原供应商满载时仍返回长达 45~120 秒的 `AccountWaitPlan`。

### 4.2 定稿改造方案

1. **漏网的可漂移旧路径 → 全量补齐开关（方案 A）**
   - 对全量 14 处 `&AccountWaitPlan{}` 返回点中除两处强粘性外的全部路径（含 `gateway_scheduling.go` 旧模型路由分支、`openai_gateway_scheduling.go` Layer 3 兜底等待、`openai_account_scheduler.go` 普通/加权粘性回退等）全量补齐 `gatexShouldSkipPerAccountWait`，在开启 GateX 资源队列 `enforce` 时一律实现零二次排队，原供应商满载直接软漂移选择其他空闲供应商（或走备源兜底）。

2. **不可漂移的强粘性请求 → 极短限时缓冲（方案 A）**
   - 当开启 GateX 资源队列 `enforce` 且命中上述两处强粘性分支（`openai_ws_forwarder_support.go` 的 `previous_response_id` 与 `openai_account_scheduler.go` 的 `DisableStickyEscape = true`）遇到原供应商满载时，不再沿用 45~120 秒的长等待，而是将单机等待超时收紧为 **3 ~ 5 秒**（可配置，默认建议 3 秒）；若在极短缓冲内仍未抢到原供应商名额，立刻释放资源队列并发名额并返回 HTTP 429，避免长期空占全局并发名额。
   - 关闭资源队列（`off` / `shadow`）时保持 sub2api 原行为完全不变。

### 4.3 涉及改造范围（预估）

- **后端**：`backend/internal/service/gatex_routing.go`、`gateway_scheduling.go`、`openai_account_scheduler.go`、`openai_gateway_scheduling.go`、`openai_ws_forwarder_support.go` 及配套单测（覆盖 `QoSEnforced = true` 下旧模型路由 / 加权粘性不返回 `AccountWaitPlan`，以及强粘性超时收紧为 3~5 秒）。

---

## 议题 5（已定稿）：多节点容量防抖打架（`CapacityTracker` 内存状态互相覆盖 Redis）

### 5.1 现状与问题

1. **防抖规则**：为避免故障供应商反复闪断引发配额震荡，模型总容量 $C_m$ 采用不对称防抖——缩容立即生效（及从 0 恢复立即生效），扩容需稳定观察 30 秒才生效。
2. **多节点互相覆盖**：目前防抖计时器 `CapacityTracker` 维护在各网关节点的进程内存中（`capacity.go`），但每个节点刷新快照时都会把各自内存算出的容量直接写入共享 Redis 的 `qos:{model}:meta`（`service.go`），且本地 `metaVer` 在 Redis 端不做单调性校验。多节点部署或滚动发版时，新启动的内存为空节点会直接覆盖其他节点正在 30 秒防抖观察中的容量，导致 $C_m$ 与各队列并发名额在 Redis 中来回横跳。

### 5.2 定稿改造方案（方案 A：防抖状态机下沉至 Redis Lua 双版本两步 CAS，Go 保持唯一配额计算源）

> 为避免把 `AllocateSlots` 三步整数平账与软化逻辑在 Redis Lua 里重写一遍导致 Go / Lua / 前端 TS 三端漂移，同时严格保持 `q:{qid}` 8 段格式向后兼容，采用**双版本守卫两步 CAS** 同步方案：

1. **Step 1（轻量 Lua 原子推进防抖状态机）**：在 `qos:{model}:meta`（与准入同 `{model}` Hash Tag）中以独立 Hash 字段持久化防抖状态：`eff_cm`、`eff_pt`、`pending_cm`、`pending_pt`、`pending_at_ms`、`cap_epoch`、`cfg_ver`。各节点提交 `(raw_cm, raw_pt, debounce_ms)` 给 `evaluateCapacityScript`，脚本内基于 `redis.call('TIME')` 统一时钟原子执行“缩容即生效 / 0 恢复即生效 / 扩容 30 秒持续观察”状态机，并递增返回 `(eff_cm, eff_pt, cap_epoch, pending)`。
2. **Step 2（Go 复用唯一算法 + 双版本 CAS 写回）**：每个内存 `Snapshot` 绑定加载时的集群配置版本号 `cfg_ver`（源自 `gatex:qos:version`）。Go 侧继续调用唯一的 `AllocateSlots(eff_cm, specs)` 计算各队列整数配额与软化硬预留，随后携带 `(cap_epoch, cfg_ver)` 执行 `syncMetaScript` CAS 写回 `cm`、`cfg_ver` 与 `q:{qid}`（保持原有 8 段格式不变）——**仅当 `incoming_cap_epoch == stored_cap_epoch AND incoming_cfg_ver >= stored_cfg_ver` 时才允许写回**，从而防止「容量未变但管理员刚修改队列配额比例时，停留在旧快照的节点反写覆盖新配额」；若因 `cap_epoch` 过期或 `cfg_ver` 落后被拒，则丢弃本次过期写入（`cfg_ver` 落后时同时触发本节点异步 `Reload`）。
3. **读写视图全集群统一**：无单点、无需 Leader 选举；任意节点重启或扩缩容加入都不会重置集群防抖倒计时。同时 **`Metrics()`、`TeamSummary()`、`GetModelCapacityDetail()`** 等查询接口（涵盖模型目录抽屉预览）均优先从 Redis 读取全集群一致的 `EffectiveCM` 与 `DebouncePending`，消除单机 `capTracker.Peek` 视角偏差（Redis 不可用时降级回本地内存计算）。

### 5.3 涉及改造范围（预估）

- **后端**：`backend/internal/gatex/qos/snapshot.go`（记录集群配置版本 `cfg_ver`）、`redis_lua.go`（新增 `evaluateCapacityScript` 与带 `cap_epoch + cfg_ver` 双版本 CAS 校验的 `syncMetaScript`）、`service.go`（改造 `syncSnapshotModelsLocked`、`reconcileCapacities`、`SyncModelMeta`、`Metrics`、`TeamSummary`、`GetModelCapacityDetail` 等读写路径）、`capacity.go`（保留为 Redis 不可用时的本地降级逻辑），并补充多实例并发同步、两步 CAS 竞争（含同容量改配额防覆盖）与滚动重启场景单测。

---

## 议题 6（已定稿）：多节点监控分裂、原队列告警失明与硬预留软化展示不一致

### 6.1 现状与核实结论

1. **运维监控页两处“排队”口径核实**：
   - 「实时在途」卡片（`LiveInflight.vue` / `backend/internal/gatex/live/`）通过 `live.Cluster` 跨集群实例汇总请求生命周期，只要请求未选定上游供应商（`AccountID == 0`）即归入 `PhaseQueued`，**开启 QoS 后天然准确反映资源队列排队**，无需改写；
   - 真正会失明的是其上方「协程」系统卡片右下角的 `队列` 字段（`OpsSystemCards.vue`）及运维「并发排队深度」告警规则（`alertRules.ts` / `ops_alert_evaluator_service.go`），两者始终读取 sub2api 底层账号 `WaitingCount`（`concurrency_queue_depth`），开启 QoS `enforce` 后会恒为 `0`。
2. **并发拓扑页累计指标单节点分裂**：实时在途（`Inflight`）与实时排队（`Waiting`）读自 Redis，但累计放行、超时、切备源、429 拒载、Shadow 预计拦截率、等待 P50/P95 仅保存在单节点内存（`metrics.go`），3 节点负载均衡下刷新跳变、重启清零。
3. **硬预留自动软化展示不一致**：`Metrics()`（`service.go:859`）以及驱动模型目录抽屉预览的 **`GetModelCapacityDetail()`**（`service.go:593-633`）均返回数据库配置值 `q.HardReserve`，而非 `AllocateSlots` 在小并发下自动软化后的生效值 `a.HardReserve`。

### 6.2 定稿改造方案

1. **多节点累计指标 → 异步批量汇聚至 Redis + 可选暴露 Prometheus（方案 A）**
   - 各网关节点热路径维持本地内存无锁累加（对大模型请求零网络开销）；后台独立协程每 5 秒通过 Redis Pipeline 将非零增量异步刷入独立统计键 **`qos:stats:{model}:YYYYMMDD`**（仅 `{model}` 带花括号，避免 Redis Cluster 按第一对花括号路由导致全平台所有模型挤入同一分片热点，且与 `qos:{model}:meta` 天然同槽；与并发准入键完全隔离，刷写失败或超时仅影响监控，**绝不影响并发判断与业务放行**）。
   - 统计按**固定时区（如 `Asia/Shanghai` 自然日）**切分，前端文案明确标注**「今日全集群累计」**，避免跨零点归零引发误解；等待耗时采用 8~10 个固定分桶直方图（如 `≤100ms / 500ms / 1s / 3s / 5s / 10s / 30s / 60s / >60s`）跨节点累加合并计算 P50/P95。
   - **3 条性能与容量安全边界**：① 只存聚合计数与固定分桶，绝不存单条请求明细；② 维度仅限「已发布模型 × 启用队列」，不引入用户 / API Key 高基数维度；③ 强制按固定时区自然日分 Key 并设置 TTL（保留 2~7 天自动过期，50 模型 × 5 队列总内存控制在 2 MB 内），刷写设短超时（如 1s）且失败不积压。
   - 按需同步暴露 `/metrics` 供外部 Prometheus / Grafana 采集。

2. **原「并发排队深度」运维卡片与告警 → 升级采集口径（方案 A）**
   - 在 `ops_metrics_collector.go` 的 `collectConcurrencyQueueDepth` 中，将统计口径升级为 **「GateX 资源队列全平台实时 `WaitingTotal` + 底层账号残留 `WaitingCount`」**，使「协程」卡片中的 `队列` 数字与原有 `concurrency_queue_depth` 告警规则在开启 QoS 后直接生效。
   - 注：`ops_metrics_collector.go` 由 Leader 每 **60 秒**采样一次瞬时快照，因此「协程」卡片右下角 `队列` 数字与「实时在途」（5 秒刷新）存在最长 60 秒的时间差。
   - 后续按需在告警体系中补充 QoS 专属指标（如队列拒载率、排队超时次数）。

3. **硬预留软化展示修复**
   - **`Metrics()` 与 `GetModelCapacityDetail()`** 一并改为返回实际生效状态 `a.HardReserve`（可同时附带 `hard_reserve_configured` 标识），当小并发下被自动软化时在并发拓扑页与模型目录抽屉预览中明确标注“小容量下已自动软化”。

### 6.3 涉及改造范围（预估）

- **后端**：`backend/internal/gatex/qos/metrics.go`、`service.go`（异步增量刷写 `qos:stats:{model}:YYYYMMDD` 与读取合并、同步修复 `Metrics()` 与 `GetModelCapacityDetail()` 的 `a.HardReserve` 返回）、`backend/internal/service/ops_metrics_collector.go`（`collectConcurrencyQueueDepth` 汇总 QoS 实时排队数）、`backend/internal/gatex/module.go`（注入 QoS 实时排队读取钩子）。
- **前端**：`gatex-web/src/views/platform/QoSPanoramaView.vue` / `QoSPanoramaDetail.vue` / `QoSPanoramaMatrix.vue` / `CatalogQoSDrawer.vue`（文案由“本节点累计”更新为「今日全集群累计」，同步展示硬预留自动软化提示）。

---

## 议题 7（已定稿）：运行边界与细节（`1 请求 = 1 并发名额` 长短上下文混跑约束）

### 7.1 现状与问题

1. **已随议题 2 消除的问题**：原议题 7 涉及的「L1→L2 切换导致流式 SSE 心跳重置」已因取消 L1 独立排队而一并消除。
2. **长短上下文混跑的物理挤兑边界**：GateX 资源队列按「1 个请求 = 1 个并发名额」计数；但在 32K~128K 超长上下文离线任务与 2K 实时短对话共用同一批 GPU 节点时，长文 Prefill 对显存与算力的挤兑远高于短请求。

### 7.2 定稿改造方案（方案 A：保持 1:1 简洁模型 + 运维规范 + 表单温和提示；加权占多额留待远期）

1. **核心准入保持「1 请求 = 1 并发名额」**：不引入请求级多份名额加权扣减。
2. **记录为何暂不采用网关层多额加权（方案 B）**：
   - 按输入长度动态占用多份名额（如长文一次占 2~4 个名额）不仅实现与配额换算复杂度高，还容易在队列中引发长短请求互相阻塞与饥饿（短请求进不来或长请求长期被小请求插空饿死）；
   - 长短上下文算力隔离更适合在推理引擎侧（如 Chunked Prefill、PD 分离）或通过独立推理节点解决，而非在网关层粗粒度折算；后续如有强业务诉求再单独评估。
3. **落地运维规范**：
   - 离线 / 长文本队列设置较低的借用上限（如 `max_pct` 20%–30%）和较低优先级（P3 / P4）；
   - 核心实时队列按需开启硬预留，或物理拆分为独立的模型供应商节点；
   - 配合调度策略已有的 **TTFT P99 慢响应自动溢出备源** 兜底实时交互体验。
4. **前端温和提示**：
   - 复用队列抽屉（`QoSQueueDrawer.vue`）中已有的「预估平均输入长度（`profile_isl`）」字段，当 `profile_isl >= 16384` 且 `max_pct > 50` 时展示温和提醒（与现有高缓存命中提示样式一致），建议调低借用上限或配合硬预留 / 独立节点部署。

---

## 实施优先级与分阶段路线图（含全部 7 项基础议题 + 2 项扩展议题）

### Phase 1（P0 · 多节点上线前必改）
> 目标：消除错报 503、双重排队、多节点容量抖动与运维告警失明，保证多节点开启 `enforce` 的线上稳定性。

- **议题 5**：将模型总容量防抖状态机迁入 Redis Lua（基于 `redis.call('TIME')` + `cap_epoch + cfg_ver` 双版本两步 CAS 守卫），同步改造 `Metrics()`、`TeamSummary()`、`GetModelCapacityDetail()` 读取集群视图，消除多节点与滚动发版时的互相覆盖抖动；
- **议题 3（①）**：复用 `account_repo.go` 的 `syncSchedulerAccountSnapshot(s)` 统一快照同步出口，覆盖底层供应商 429 限流（含 `SetModelRateLimit`）/ 过载 / 临时不可调度 / 故障及手动恢复，异步 200~300ms 合并防抖触发 `QoS.Changed` 并广播集群，消除 10 秒刷新盲窗；
- **议题 4**：对全部 14 处 `&AccountWaitPlan{}` 中除两处强粘性（`openai_ws_forwarder_support.go`、`openai_account_scheduler.go`）外的漏网路径全量补齐跳过单机等待，并将两处强粘性单机等待收紧至 3~5 秒；
- **议题 6（②、③）**：升级 `concurrency_queue_depth` 汇总 GateX 资源队列实时 `WaitingTotal`（恢复运维卡片数字与排队告警）+ 同步修复 `Metrics()` 与 `GetModelCapacityDetail()` 返回实际软化后的 `a.HardReserve`。

### Phase 2（P1 · 核心产品能力与多节点可观测性补齐）
> 目标：补齐排队控制细粒度、多节点累计监控准确性、计费倍率闭环及防呆体验。

- **议题 1**：排队深度支持「百分比 %（默认 50%，非零向上取整）/ 固定人数」二选一及单模型覆写预览（以独立 Redis Hash 字段存储保持 8 段兼容；`gatex_qos_model_overrides` 可空列继承全局；DB 迁移把内置 `batch` 模板改回 `retry_pool` 并先截断 `>300` 记录）；`fail_fast` 真正语义化（新请求不排队直接 429，在线热切时已在队请求放其排完，零容量 503，适配 Shadow）；`max_wait_seconds` 收口 `1 ~ 300s` + 超 45s 非流式保活提示；合并为「排队与溢出策略」联动区块；
- **议题 2**：队列级新增可选 `per_user_max`（按跨团队自然人 `gatex_user_id` 统计，默认 0，无映射回落 `native_user_id`）并开放单 Key 覆写 `per_key_max_override`（交集生效）；L1 超限直接返回明确 429 不再单独排队（含双键回滚与 20s 续租心跳）；明确跨模型共享（执行中 + 排队中）文案口径；
- **议题 6（①）**：多节点累计指标与固定分桶直方图每 5 秒异步批量汇聚到 Redis（键名 `qos:stats:{model}:YYYYMMDD`，按固定时区自然日切分，严格遵守只存汇总/无高基数维度/强制 TTL 3 条安全边界；前端标注「今日全集群累计」）+ 按需暴露 `/metrics`；
- **议题 3（②、③）& 议题 7**：共享外部供应商并发求和防呆告警、混挂硬过滤风险提示、`VendorDrawer` 默认区域改 `external`、`profile_isl` 长输入高借用温和提示；
- **扩展 A（队列计费倍率落地）**：按乘法叠加（基础倍率 × 高峰倍率 × 队列倍率）、仅 `enforce`（含高优触发的同模型备源兜底）生效、`loadSnapshot` 补读 `billing_multiplier`、准入时刻锁定存入 `GatexRequestSlotState` 并经 `usageRecordContext` 显式不可变拷贝穿透异步计费池、同步用于余额预扣/利润控制、通过独立旁表 `gatex_qos_usage_meta` 与调用追踪留痕（不入侵原生 `usage_logs` 表）；
- **扩展 B（短期轻量过渡）**：为一级资源队列增加「归属部门 / 业务分组」标签，满足分类筛选与分账统计诉求（零算法改动）。

### Phase 3（远期演进预留）
> 目标：随平台规模扩大与 AI 安全能力接入按需平滑扩展。

- **议题 3 远期**：接入敏感分级小模型后，利用已有的「内容安全审核先于资源队列」顺序，在进入资源队列前按分级结果内部重定向至涉密/非涉密独立模型池；
- **议题 2 远期**：按客户/团队可配置的「单成员最多可创建 API Key 数量上限」；
- **议题 7 远期**：如有极强多租户算力折算需求，再单独评估基于 token/算力预估的加权名额机制；
- **扩展 B（远期立项）**：待单模型并发规模普遍 ≥ 100+ 且多部门自治需求成熟后，单独立项实现「严格限制最多两级（父队列管配额池 + 叶子子队列绑 Key）」的精简层级子队列。

### 分阶段验收测试基线

- **Phase 1 必过验收**：
  1. 3 节点并发同步与滚动重启模拟单测：验证防抖观察期扩容不因新实例启动回跳，两步 CAS 丢弃过期写入，且「容量不变时改队列比例，旧快照节点因 `cfg_ver` 落后写回被拒并触发 `Reload`」；
  2. 新旧节点 `qos:{model}:meta` 8 段格式混跑兼容测试；
  3. 供应商突发 429 风暴（含 `SetModelRateLimit`）200~300ms 合并防抖压测，以及手动恢复（`ClearRateLimit`）触发刷新验证：验证亚秒级同步且无 `loadSnapshot` DB 雪崩；
  4. `QoSEnforced = true` 下全部漏网路径（含旧模型路由、Layer 3 兜底与普通/加权粘性）零 `AccountWaitPlan` 返回、强粘性两处分支单机等待收紧至 3~5 秒单测；
  5. 3 节点环境端到端验证运维 `concurrency_queue_depth` 告警准确触发与 `Metrics() / GetModelCapacityDetail()` 小容量 `HardReserve` 软化展示。
- **Phase 2 必过验收**：
  1. `gatex_qos_model_overrides` 可空列继承全局设置、内置 `batch` 模板迁至 `retry_pool` 及超 `max_wait_seconds > 300` 测试数据截断与约束建立测试；
  2. `fail_fast` 满载立刻 429、在线热改队列为 `fail_fast` 时新请求立即 429 而已在队请求自然排完、零容量仍返 503 `qos_no_capacity`、以及 `Shadow` 计入 `shadow_would_block` 单测；
  3. L1 `per_key_max + per_user_max` 双键碰撞回滚释放、`> 60s` 长流式续租心跳、同一自然人（`gatex_user_id`）跨团队多 Key 合并受 `per_user_max` 约束及与 `per_key_max_override` 交集校验单测；
  4. 多节点每 5 秒异步统计刷盘（Redis Cluster 分片键 `qos:stats:{model}:YYYYMMDD` 验证）、分桶直方图合并 P50/P95 及统计 Key 7 天 TTL 自动过期验证；
  5. 计费倍率乘法叠加、免费分组 `0` 倍率保护、经异步计费池 `usageRecordContext` 正确保留 0.5x/1.5x 倍率、`unmanaged_passthrough` 与 Redis Fail-Open 回落 `1.0x`、`need_sync` 切队列以最终放行队列为准、同模型备源按队列倍率计费与 `gatex_qos_usage_meta` 旁表对账集成测试。

---

## 扩展议题 A（已定稿）：队列计费倍率（`billing_multiplier`）落地分析

> 现状：`gatex_0033_qos_billing_multiplier.sql` 已在数据库与前端队列抽屉增加 `0.50x`（经济）/ `1.00x`（标准）/ `1.50x`（高优）计费倍率字段，但网关计费链路尚未读取。

### A.1 合理性结论

**合理，且属于分层 QoS 运营非常关键的经济杠杆。**
若无价格差异，所有业务方都会倾向争抢 P1 高优先级和硬预留保障；通过「经济档 0.5x 换低成本、高优档 1.5x 买确定性低延迟」，可以让优先级与配额真正形成资源调节闭环。

### A.2 定稿的业务与财务口径（已确认纳入 Phase 2）

1. **与现有倍率的叠加规则**：
   - GateX 计费链已有「系统/分组/用户分组覆写基础倍率 × 订阅分组高峰倍率」。采用**乘法叠加**：`最终 token 倍率 = 基础倍率 × 高峰时段倍率 × 队列倍率`，并在独立旁表中记录 `qos_queue_id` 与 `qos_billing_multiplier`，确保财务对账透明可溯源；同时通过单测锁死 **0 倍率/免费分组保护**（`基础倍率 0 × 队列倍率 = 0`）。
2. **生效开关与异常/溢流边界**：
   - 仅当请求经过 GateX 资源队列且**实际处于 `enforce` 模式**（非 `off` / `shadow`、非 `passthrough` / 未纳管模型透传 `unmanaged_passthrough`、非 Redis 故障 **Fail-Open 降级放行** `Degraded = true`）时才乘以队列倍率；`off`、`shadow`、`passthrough`、`unmanaged_passthrough` 与 Fail-Open 降级放行均恒按 **`1.0x`** 处理；
   - 若准入瞬间遇 `need_sync` 切换队列，锁定倍率以**最终实际放行队列**为准；
   - **溢流备源与跨模型回退（按方案 A 定稿）**：通过该队列准入保障后溢流至同模型备源（`ActionOverflowFallback`），仍按原队列倍率计费；若触发跨模型回退（`SwitchModelSlot`）重跑目标模型准入且目标模型为 `off` / `passthrough`，则按目标模型实际生效状态回落为 `1.0x`。
3. **锁定时机与在途预扣联动**：
   - 按请求**准入（`Admit`）时刻**锁定的队列倍率计费，避免请求在途期间管理员修改队列倍率引发计费漂移；
   - 前置的**在途余额预扣**（`billing_inflight_reservation.go`）与**利润控制**（`gateway_profit_control.go` / `openai_profit_control.go`）同步乘入该倍率，防止高优 1.5x 请求出现额度预估不足或赔本放行。

### A.3 后端实现路径（难度低~中，改动高度收敛）

1. **快照读取与准入穿透异步计费池**：
   - 在 `store.go` 的 `loadSnapshot` 查询中补齐 `SELECT billing_multiplier`；
   - `qos.Admit` 返回的 `GatexQoSAdmitResult` 携带锁定后的 `QueueID` 与 `BillingMultiplier`（`Degraded`/`off`/`shadow`/`passthrough`/`unmanaged_passthrough` 时为 `1.0`）；
   - 因非阻塞入口 `gatexTryAcquireUserSlot` 值传递 `ctx` 无法替换 `c.Request`，锁定后的 `(QueueID, BillingMultiplier)` 统一写入 `ctx` 内已有的共享对象 **`GatexRequestSlotState`**（若走跨模型回退则替换为目标模型准入值），并在后台异步计费搬运函数 **`usageRecordContext`**（`backend/internal/handler/openai_gateway_handler.go`）中**显式快照拷贝为不可变值**传给异步计费线程池，避免构造新 `context.Background()` 时静默剥离队列倍率导致 0.5x/1.5x 落空；
2. **统一计费收口与覆盖范围**：为 `computePeakAwareMultipliers`（`backend/internal/service/group.go`）补充 `ctx` 参数，在其中及利润控制入口（`gateway_profit_control.go` / `openai_profit_control.go`）统一乘入 `ctx` 中的队列倍率。**作用范围**：所有走同步推理资源队列且计费的协议链路（`gateway_usage_billing.go`、`openai_gateway_usage.go`、`billing_inflight_reservation.go`）纳入队列倍率；当前免费的实时音频入口（`openai_live.go`）与不经过同步推理队列的异步任务（如批量生图结算 `batch_image_settlement.go`）不进入队列倍率链路（保持 `1.0x`）；*(注：图片/视频按次计费默认与分组口径一致或同步乘入，需在流水显式留痕)*；
3. **上游隔离旁表与追踪留痕**：严格遵守 GateX 不直接修改 sub2api 原生 `usage_logs` 表结构的规范，**新建独立旁表 `gatex_qos_usage_meta`**（通过 `request_id` 与 `usage_logs.request_id` 关联）记录队列 ID 与实际使用的队列倍率，并在调用追踪（Stage 3）中同步展示，方便用户端与运维端核对账单。

---

## 扩展议题 B（已定稿）：层级子队列（类 YARN 二级租户队列）可行性与难度评估

### B.1 合理性边界评估

| 评估维度 | 大集群多部门自治场景 | 当前中小并发 / 少数业务队列场景 |
| --- | --- | --- |
| **适用性** | **合理**：如平台单模型并发 ≥ 100+，存在多个一级部门（研发部、客服部），部门内部还要拆“实时/批处理”且需要部门内优先互借、再跨部门互借 | **性价比低**：若单模型最大并发只有 20~50，两级百分比（如 50% × 30% = 15% → 3 个名额）会被整数取整切碎，保底与互借失去弹性 |
| **管理诉求** | 需要把一级部门配额下的子队列管理权下放给部门管理员 | 目前主要按全局业务场景划分队列，队列总数较少 |

### B.2 工程难度评估（总体难度：**高**）

1. **Redis Lua 准入与借用算法重构（最核心难点）**：
   - 现有 `redis_lua.go` 按扁平队列设计；引入父子两级后，每次准入需同时原子校验 `子队列上限`、`父队列上限` 与 `模型总并发`，并实现**树形层次欠额还债与“同父子队列优先互借”**，以及**父/子两级硬预留叠加语义**。
2. **数据模型与 100% 平衡约束翻倍**：
   - 不仅顶级队列保底之和需恒等于 100%，每个父队列下的子队列保底之和也需恒等于 100%，且**每个非叶子父队列都要自动维护一个内置默认兜底子队列**，还要禁止有绑定 API Key 的队列下再挂子队列（或强制做在线迁移）。
3. **全链路管理界面与监控改造**：
   - 模型目录单模型覆写抽屉需升级为树形配额编辑与两级整数取整预览；并发拓扑图从 3 层变为 4 层；`draining` 迁移与多副本同步逻辑全部需要同步改造与重测。

### B.3 定稿结论（短期标签过渡，中远期两级立项）

1. **短期不建议直接做真·树形子队列**：建议先保持扁平一级队列完成 Phase 1 + Phase 2 稳定性与基础能力改造；
2. **若当前只是为了按部门/业务线分类查看、筛选或分账**：给一级队列增加轻量的**「归属部门 / 业务分组」标签**即可，零调度算法改动、成本极低；
3. **中远期演进路线**：若后续集群规模与多部门自治诉求成熟，再单独立项实现「**严格限制最多两级**（父队列只作配额容器不直接绑 Key，叶子子队列负责排队与绑 Key）」的精简两级树形队列，规避无限层级树带来的复杂度爆炸。
