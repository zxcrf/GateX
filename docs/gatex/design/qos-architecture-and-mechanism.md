# GateX 分层 QoS 资源队列：架构原理、实现机制与设计边界手册

> **文档定位**：GateX 分层 QoS 资源队列权威原理与实现手册（融合现状代码核实与评审定稿方案）  
> **版本与状态**：v2.2（Phase 1 + Phase 2 已落地，并补充按用户默认绑定队列与自定义计费倍率 0.10–10.00）  
> **日期**：2026-12-22  
> **配套文档**：[qos-review-and-improvements.md](./qos-review-and-improvements.md)（7+2 项改造清单与实施路线图）  
> **历史留档**：[qos-yarn-queue-proposal.md](./qos-yarn-queue-proposal.md)（早期 YARN 业务提案）、[routing-qos-tech-design.md](./routing-qos-tech-design.md)（Stage 1 + Stage 2 初版开发契约）

> **阅读提示**：本手册同时作为「日后理解现行原理」与「多节点改造对齐目标」的唯一权威参考。凡涉及与当前已上线代码存在差异的改造条款，文中均已显式标注 **`[当前实现]`** 与 **`[定稿待改]`**。

---

## 一、文档定位与统一术语表

### 1.1 四份设计文档的分工边界

| 文档 | 定位 | 适用读者与阅读时机 |
| --- | --- | --- |
| **[qos-architecture-and-mechanism.md](./qos-architecture-and-mechanism.md)**（本手册） | **权威原理与机制手册** | 需要理解 QoS 整体流程、调度算法、Redis 机制、监控口径、设计取舍与运营边界时首先阅读 |
| **[qos-review-and-improvements.md](./qos-review-and-improvements.md)** | **评审改造任务书与路线图** | 需要安排研发排期（Phase 1 / 2 / 3）、确认改造范围与数据库/前后端清单时查看 |
| [routing-qos-tech-design.md](./routing-qos-tech-design.md) | 历史 Stage 1+2 原始开发契约 | 仅作历史表结构、初期挂钩点追溯留档 |
| [qos-yarn-queue-proposal.md](./qos-yarn-queue-proposal.md) | 历史初期业务提案（87 KB） | 仅作早期 YARN 概念灵感与原型背景留档 |

### 1.2 统一术语约定

为避免“槽位 / 并发 / 队列 / 账号”混用产生理解歧义，本手册统一采用以下产品与运维口径（仅在第五章代码地图中保留括号对照）：

| 统一术语 | 含义说明 | 代码 / 数据库对应概念 |
| --- | --- | --- |
| **最大并发数 / 并发上限** | 某一对外模型或某一资源队列同一时刻允许同时处理的最高请求数 | 模型容量 $C_m$、队列上限 `max_slots` |
| **并发名额** | 单个请求占用的一份并发额度，即「1 个请求 = 1 个并发名额」 | 并发槽位（Slot） |
| **资源队列** | 面向不同业务场景的并发配额分配与排队通道（如实时队列、默认队列） | QoS Queue |
| **在途请求数 / 排队请求数** | 已拿到并发名额正在处理的请求数 / 暂未拿到名额正在队列中等待的请求数 | `Inflight` / `Waiting` |
| **模型供应商（节点）** | 底层接入的私有化部署推理集群或外部厂商 API 条目 | sub2api `accounts` 表 / 上游账号 |
| **底层防打爆门禁** | 为保护单台模型供应商不被压垮而保留的单机并发上限计数（不排队） | `concurrency:account:{id}` |

---

## 二、整体架构与请求全链路流程

GateX 采用 **「前段统一叫号排队（资源队列） + 后段动态择优下发（调度策略 + 单机门禁）」** 的两段接力架构，彻底取代早期的“固定单用户并发 + 盲抢随机等待”。

### 2.1 全链路执行流程图

```mermaid
flowchart TD
    Req["1. 客户端请求到达网关"] --> Live["live.Tracker 入口登记在途（暂记为 排队 阶段）"]
    Live --> SecAudit["2. 内容安全审核 checkSecurityAudit（含远期敏感分级小模型内部重定向）"]
    SecAudit --> ModeCheck{"3. 模型 QoS 运行模式判定"}

    ModeCheck -->|"off（关闭）"| LegacyFlow["走 sub2api 原生用户级排队与单机等待"]
    ModeCheck -->|"shadow（只读试运行）"| ShadowEval["只读评估是否拦截并记指标 → 仍走原生链路"]
    ModeCheck -->|"enforce（强制接管）"| L1Gate{"4. L1 防刷闸门：单 Key / 单用户（定稿新增）校验"}

    L1Gate -->|"超出自身上限"| RejectL1["立刻返回 HTTP 429（不单独排队）"]
    L1Gate -->|"未超限"| L2Check{"5. L2 模型资源队列：检查全局池与本队列空闲名额"}

    L2Check -->|"有空闲名额且无更高优队首"| Admit["获得并发名额（记为 在途 +1，锁定队列计费倍率）"]
    L2Check -->|"当前无空闲名额或有更高优等待者"| OvfCheck{"检查满额溢出策略与排队深度"}

    OvfCheck -->|"fail_fast 或排队已满 / 零容量"| OvfAct1{"是否允许切备源?"}
    OvfCheck -->|"可排队"| WaitLoop["进入 L2 有序队列等待（12s 流式 SSE 心跳保活，断开即退队）"]

    WaitLoop -->|"轮到并抢号成功"| Admit
    WaitLoop -->|"等待超时"| OvfAct1

    OvfAct1 -->|"fallback 且非敏感硬过滤"| SwitchFB["转入同模型备源或跨模型回退"]
    OvfAct1 -->|"retry_pool / fail_fast / 不可兜底"| Reject429["返回 429（Retry-After: 1）或 503 无可用容量"]

    Admit --> RouteSelect["6. 调度策略择优挑选健康模型供应商（亲和 / TTFT / 权重）"]
    RouteSelect --> SingleFuse{"7. 底层单台模型供应商防打爆门禁"}
    SingleFuse -->|"未满单机并发上限"| Upstream["8. 转发上游推理（执行期绑定流式 Drain 完才释放名额）"]
    SingleFuse -->|"该供应商已满"| SoftDrift["软漂移重选其他空闲供应商（或强粘性极短缓冲 3~5s 后 429）"]

    Upstream --> Billing["9. 计费结算（基础倍率 × 高峰倍率 × 队列倍率）"]
    Billing --> Release["10. 归还单机门禁与 L1/L2 并发名额 → 广播唤醒队首"]
```

### 2.2 三种运行模式与对 sub2api 原队列的接管关系

GateX 支持全局默认模式（`gatex_qos_settings.global_mode`）以及按模型目录单个模型覆写（`off` / `shadow` / `enforce` / `inherit`）：

| 运行模式 | 用户级排队（sub2api） | 单台供应商等待（sub2api） | GateX 资源队列（L1+L2） | 适用阶段 |
| --- | --- | --- | --- | --- |
| **`off`（默认）** | **生效**（每人默认上限 500，约排 20 人 / 等 30s） | **生效**（粘性排 3 / 默认 120s；兜底排 100 / 30s） | 不介入 | 默认初始状态、异常一键回退 |
| **`shadow`** | **生效** | **生效** | **仅只读计算**并累计「预计拦截率」，绝不拦截任何请求 | 上线前灰度评估压测与参数校准 |
| **`enforce`** | **彻底停用**（由资源队列 L1+L2 接管） | **默认停用**（仅强粘性极短缓冲例外，见议题 4） | **强制生效**（按配额、优先级、排队/溢出规则放行或拒载） | 正式启用分层 QoS 保障 |

> **核心结论**：在 `enforce` 模式下，**系统内只存在 GateX 资源队列这一条排队队列**，不存在“所有请求都要排两次队”的情况。底层保留的只是**单台模型供应商的在途并发计数器（防打爆门禁）**，不排长队。正常情况下只要满足「模型总并发上限 $C_m \le$ 底层可用供应商并发上限之和」（抽屉原理），拿了资源队列入场券的请求走到选供应商这一步时，数学上必然能找到至少一台有空位的供应商，两层严丝合缝、不会互斥。

---

## 三、核心原理与调度规则详解

### 3.1 模型总并发上限 $C_m$ 的计算、手动封顶与不对称防抖

1. **三态计算规则**（`ModelSnapshot.ComputeRawCapacity`）：
   - 仅汇总「模型目录」中已启用的**主用（`primary`）且当前健康可调度**的模型供应商（排除备源 `fallback`、被暂停、被限流/过载/临时不可调度的节点）。
   - **情况 A（常规有限池）**：无“不限并发（`<= 0`）”的健康主用供应商 → 原始容量 `raw_cm` 等于所有健康主用供应商的并发上限之和；若模型配了手动封顶 `capped_cm > 0`，则取 `min(capped_cm, healthy_sum)`。
   - **情况 B（不限并发透传）**：存在并发填 `<= 0` 的健康主用供应商且 `capped_cm == 0` → 进入 `passthrough` 模式（放行不受 $C_m$ 限制，但仍需过 L1）。若同时配了 `capped_cm > 0`，则以 `capped_cm` 作为有限总上限。
   - **情况 C（无健康主用节点）**：无任何健康主用供应商（哪怕配了 `capped_cm > 0`）→ `raw_cm = 0`（绝不误透传），立即触发 `fallback` 切备源或返回 `503 qos_no_capacity`。

2. **不对称防抖状态机**（防闪断震荡）：
   - **缩容立即生效**：一旦 `raw_cm` 下降（如某台 GPU 节点故障），有效容量 $C_m$ **立即同步下调**，防止放行过多请求撞 503；
   - **从 0 恢复立即生效**：若原先 $C_m = 0$，只要恢复出任何健康节点，**立即解除 0 容量锁定**恢复放行；
   - **常规扩容观察 30 秒**：当健康容量从非 0 向上增长（例如从 80 恢复到 100），必须**持续稳定达到 30 秒**（`DefaultCapacityUpDebounce`）才把有效 $C_m$ 调高；若期间出现多阶段分批恢复，保留期间的最低持续水位作为基准，不回退计时起点。
   - `[当前实现]` 防抖状态保存在各网关实例本地内存 `CapacityTracker` 中，多节点滚动重启时会互相覆盖 Redis。
   - `[定稿待改 · Phase 1]` **采用双版本两步 CAS 将防抖状态机下沉进同槽 Redis Lua（`qos:{model}:meta`）：先由轻量 Lua `evaluateCapacityScript` 基于服务端统一时钟 `TIME` 原子推进防抖并返回 `(eff_cm, eff_pt, cap_epoch, pending)`，再由 Go 复用唯一算法 `AllocateSlots(eff_cm, specs)` 携带 `(cap_epoch, cfg_ver)` 执行 `syncMetaScript` 双版本守卫写回（仅当 `incoming_cap_epoch == stored_cap_epoch AND incoming_cfg_ver >= stored_cfg_ver` 时允许写入，防止容量不变时旧快照节点覆盖新配额，拒绝时触发本地 `Reload`）；同时复用 `account_repo.go` 现有统一快照同步出口 `syncSchedulerAccountSnapshot(s)`（排除纯 `LastUsed` 更新）接入供应商故障、限流（含 `SetModelRateLimit`）/ 过载 / 临时不可调度及手动恢复（`ClearRateLimit` 等）事件，异步合并防抖（200~300ms）触发 `QoS.Changed` 广播刷新，将 10 秒盲窗压到亚秒级**。

### 3.2 YARN 式配额分配：100% 恒等平账、闲时互借与硬预留

1. **100% 保底恒等平账**：
   - 系统内置一条不可删除、不可停用的**兜底默认队列**，所有未绑定到特定队列的 API Key 自动归属该队列。
   - 所有已启用非默认队列的「保底比例（`min_pct`）」之和不得超过 `100%`，默认队列的保底比例恒等于 `100% - Σ其他启用队列 min_pct`，从而在数学上锁死全局配额既不超卖也不留白。
   - 各队列可在「模型目录 → 并发与 QoS 配置」中按单个模型覆写 `min_pct / max_pct`（开启单模型覆写后，未显式列出的非默认启用队列该模型保底按 `0%` 计，默认队列同样吸收剩余配额）。

2. **三步整数守恒分配算法**（`AllocateSlots`）：
   - 面对离散整数并发名额（如 $C_m = 5$、$30\%$），按三步将百分比转为绝对名额 `min_slots` 与 `max_slots`：
     - **Step 1（向下取整）**：每个启用队列 `base = floor(C_m × min_pct / 100)`，保证所有队列基本盘之和 `≤ C_m`；
     - **Step 2（零名额补偿）**：若 `remainder = C_m - Σbase > 0`，优先补给配置了 `min_pct > 0` 但取整后变为 `0` 的队列（按优先级 P1→P4、同级按 QueueID 升序），避免小并发模型下重要队列直接饿死；
     - **Step 3（余数归默认）**：若仍有剩余整数名额，全部归入兜底默认队列，保证所有启用队列 `Σ min_slots == C_m`。
   - **借用上限**：`max_slots = max(min_slots, min(C_m, floor(C_m × max_pct / 100)))`（若 `max_pct > 0` 且取整为 0，则保底给 `1`）。

3. **闲时互借与「独占保底（硬预留）」**：
   - **默认软保底（允许互借）**：当高优队列空闲时，其他队列可以借用其闲置的保底名额，最多用到自己的 `max_slots`；高优队列流量突增时，不再强行踢掉正在运行的借用请求，而是靠自然归还后 Tier 1 优先回补兑现保底。
   - **硬预留（`hard_reserve = true`）**：严格禁止其他队列借用本队列未用完的保底名额。在准入公式中体现为扣减其他硬预留队列的当前缺口 `hrDeficit = Σ max(0, q.min_slots - q.u)`，可用全局剩余名额为 `globalAvail = C_m - U_total - hrDeficit`。
   - **极端小容量自动软化防死锁**：当 $C_m$ 极小（例如 $C_m = 1$）导致硬预留队列的 `min_slots` 之和已经占满 100% $C_m$、且平台上还存在非硬预留队列时，`AllocateSlots` 会**自动针对该模型临时软化硬预留**（允许非硬预留队列在空闲时借用，高优队列来时通过 Tier 1 优先回补），避免普通业务完全永久饿死。

### 3.3 三层优先级与无锁防饿死老化

当一个并发名额释放或空闲时，多个队列里都在排队的请求由 Redis Lua 脚本按严格的三层优先级统一裁决放谁进场：

| 层级 | 裁决目标 | 排序规则 |
| --- | --- | --- |
| **Tier 1** | **优先兑现“欠保底”队列** | 当前在途数 `u < min_slots` 的活跃队列，绝对优先于已吃满保底（`u >= min_slots`）的队列；若多个队列同时欠保底，按**保底满足率 `u / min_slots` 从小到大**排序（交叉整数相乘防浮点误差） |
| **Tier 2** | **队列优先级与负载均衡** | 在同一层级的队列之间，按 `Priority` **P1（最高）→ P4（最低）** 排序；同优先级若均有紧急请求（VIP 或已老化），按**上限饱和度 `u / max_slots` 从小到大**排序，最后按较早虚拟截止时间、QueueID 升序 |
| **Tier 3** | **队列内 VIP 插队 + 无锁老化** | 队列内使用 Redis ZSET 按「虚拟截止时间」升序出队：<br>- **VIP 请求**（账号或 Key 标为 VIP）：`Score = t_now`（入队即生效，排在未老化的普通请求前）；<br>- **普通请求**：`Score = t_now + min(10s, 0.5 × max_wait_seconds)` |

- **为什么普通请求不会永远被 VIP 饿死？**
  - 假设某队列 `max_wait_seconds = 10s`，普通请求 A 在 `0s` 入队时 `Score = 5s`。前 5 秒新来的 VIP 确实可以插到 A 前面；但一旦时间过到第 `6s`，新来的 VIP `Score = 6s > 5s`，此时已经熬过半程老化时间的普通请求 A 自然排到了新 VIP 前面——无需任何后台定时任务扫描改分。
- **非中断式软抢占原则**：正在生成的推理请求**绝不中途掐断**；因此突发流量到来时，保底名额回补时间满足近似公式：**回补时长 ≈ 保底缺口 ÷ 平均自然释放速率**（其中 `释放速率 ≈ C_m ÷ 平均单请求耗时`）。

### 3.4 排队界定、三种溢出策略与超时规则

1. **队列排队深度界定**：
   - `[当前实现]` 写死在代码中：`waitDepth = max(32, 2 × max_slots)`，不可配置，容易在长耗时或小并发模型下制造必超时的无效排队，且不支持“满额不排队”。
   - `[定稿待改 · Phase 2]` **改为队列级可配置（二选一 + 单模型覆写）**：
     - **按百分比（%）**：本队列并发上限 `max_slots` 的 `0% ~ 500%`（默认 **`50%`**；`0%` 表示不排队，`> 0%` 采用**向上取整 `ceil(max_slots × pct / 100)`**，避免小并发模型因截断变成 0）；
     - **固定人数**：非负整数（`0` 表示不排队，`> 0` 为固定排队上限）；
     - 模型目录单模型覆写抽屉支持按「模型 × 队列」覆写并实时预览换算人数；未显式覆写排队深度的队列**继承其全局队列配置**（区别于 `min_pct` 归 0%）。

2. **三种溢出策略语义**：
   - **`retry_pool`（排队等待，超时/队满返回 429）**：满并发时进队列等待；超过队列深度或等待超时后返回 HTTP 429（响应头带 `Retry-After: 1`，网关无内部异步重试池，由调用方决定是否重试）。
   - **`fallback`（排队等待，超时/队满切备源）**：满并发时进队列等待（若排队深度设为 `0`，则满额不排队直接切备源）；超时/队满/零容量时自动切入同模型备源（若仍不可用且路由策略开启跨模型回退，则继续以非阻塞方式尝试回退模型）。**硬安全约束**：若请求携带**内网敏感硬过滤**标记，绝对禁止切向非内网备源，改为返回 429/503。
   - **`fail_fast`（不排队，满额立刻返回 429）**：
     - `[当前实现]` 底层暂与 `retry_pool` 走同一逻辑（仍会先排队等超时）。
     - `[定稿待改 · Phase 2]` **真正语义化**：并发名额不足时不进入等待队列，立刻返回 HTTP 429（前端选中该项时自动隐藏/禁用最大等待时间与排队深度输入框）；在线热切换队列为 `fail_fast` 时，Lua 仅对新到达请求（`myWaitScore == false`）立刻拒载，已在排队中的在途请求放其自然排完或超时；遇到零容量（`C_m == 0`）仍返回 `503 qos_no_capacity`，并在 `Shadow` 模式下计入 `shadow_would_block`。同步通过新增迁移脚本将 `gatex_0030` 内置 `batch`（离线批量）模板默认溢出策略改回 `retry_pool`（保留 30s 等待），消除配置矛盾。

3. **最大排队等待时间与心跳保活**：
   - `[当前实现]` `gatex_0031_qos_relax_max_wait.sql` 放宽了早期 45 秒上限，目前允许 `>= 1` 任意正整数（默认 10 秒）。
   - `[定稿待改 · Phase 2]` 收口安全上限为 **`1 ~ 300` 秒**（数据库迁移添加 CHECK 约束前须先将存量 `> 300` 的记录清洗截断为 `300`）；配置 **`> 45` 秒** 时前端明确提示：流式请求可保活，但非流式请求无法保活，可能先触发客户端或前置网关（如 Nginx）默认超时断开。
   - **流式保活机制**：若请求为流式且等待时间配置 `> 12s`，等待超过 `StreamPingDelay = 12s` 后，网关每 12 秒向下游发送一个 SSE 心跳帧（`: ping`）并 Flush 响应头，防止被代理或客户端切断；排队期间若客户端主动断开（`ctx.Done()`），请求立刻退出等待队列，若退出后使池子出现空闲会补发一次唤醒广播。

### 3.5 L1（单 Key / 单用户）与 L2（模型队列）的协同规则

GateX 把请求的准入拆成前后两道闸门：
- **L1（第一道闸门 · 个人/单 Key 防刷闸门）**：管单个调用方的最大并发，防单人或单应用打爆共享队列。
  - `[当前实现]` 仅支持队列级 `per_key_max`（默认 0 不限；数据库已预留单 Key 覆写 `per_key_max_override` 但前端无入口），且 L1 超限后会在当前网关节点本地内存中再排一次 `max(16, 2 × per_key_max)` 人的队（导致 3 节点部署放大 3 倍、且引发 L1→L2 流式心跳重新计时）。
  - `[定稿待改 · Phase 2]` **① 队列级并列提供 `per_key_max` + 可选 `per_user_max`（默认均 `0 = 不限`），在「绑定 API Key」抽屉开放 `per_key_max_override` 配置（与 `per_user_max` 同时存在时严格取交集）；② 用户维度按跨团队自然人 `gatex_user_id`（与 VIP 身份口径统一，无映射时回落 `native_user_id`）按本队列隔离建键（`concurrency:guser:{gatexUserID}:q:{dyedQID}`，迁 Key 时按染色队列释放），L1 仅做 Redis 共享在途原子校验，超限立刻返回明确错误码 429（不再误报 timeout，双 L1 键后失败立即回滚前者，后台 20s 心跳同步续租用户级租约），`Shadow` 同步校验；③ 维持跨模型共享统计，前端文案明确说明「统计包含执行中 + 模型队列排队中的请求总数」**。
- **L2（第二道闸门 · 模型资源队列大堂）**：所有受保护模型的排队行为统一收敛在 L2 的 Redis 共享有序队列中，全集群共用同一等待截止时间。

### 3.6 队列计费倍率规则（`[定稿待改 · Phase 2]`）

- `[当前实现]` 数据库与队列表单已存在 `billing_multiplier`（`0.50` 经济档 / `1.00` 标准档 / `1.50` 高优档），但计费链路尚未读取。
- `[定稿待改 · Phase 2]` 按以下口径接入后端：
  1. **乘法叠加与 0 倍率保护**：`最终倍率 = 现有基础倍率（系统/分组/用户覆写） × 高峰时段倍率 × 队列倍率`（单测锁死免费分组 `0 × 队列倍率 = 0`）；
  2. **开关与异常/溢流边界**：仅在请求实际处于 `enforce` 模式且非透传、非未纳管模型透传（`unmanaged_passthrough`）、非 Redis **Fail-Open 降级放行（`Degraded = true`）**时乘以队列倍率（含通过该高优队列触发的同模型备源兜底；遇 `need_sync` 切换队列时以最终实际放行队列为准）；`off`、`shadow`、`passthrough`、`unmanaged_passthrough` 及 Fail-Open 降级均恒按 **`1.0x`** 处理；
  3. **准入锁定、穿透异步池与旁表留痕**：`loadSnapshot` 补读 `billing_multiplier`；在通过资源队列 `Admit` 时刻锁定 `(QueueID, BillingMultiplier)` 写入 `ctx` 共享对象 **`GatexRequestSlotState`**，并在后台异步计费搬运函数 **`usageRecordContext`** 中显式快照拷贝为不可变值穿透异步计费池（避免新建 `context.Background()` 时剥离队列倍率）；在 `computePeakAwareMultipliers`（补传 `ctx`）及同步推理计费（`gateway_usage_billing.go`、`openai_gateway_usage.go`）/余额预扣/利润控制入口统一乘算（当前免费的 `openai_live` 及异步批量生图等保持 `1.0x`），并严格通过 **GateX 独立旁表 `gatex_qos_usage_meta`**（按 `request_id` 关联，不直接修改原生 `usage_logs` 表）与调用追踪留痕。

---

## 四、典型运行场景与异常边界推演

### 场景 1：低峰波谷借用（闲时算力不浪费）
- **配置**：`deepseek-r1` 总并发 `100`；实时队列（P1，`min=40%, max=80%` → 保底 `40`、上限 `80`）；离线队列（P4，`min=0%, max=30%` → 保底 `0`、上限 `30`）；默认队列（P3，自动吸收剩余 `60%` → 保底 `60`、上限 `100`）。
- **运行**：凌晨实时与默认队列合计只有 `10` 个在途，离线队列突增并发 `50`。
- **结果**：前 `30` 个离线请求直接借用空闲并发放行（吃满自己的 `max_slots = 30`）；第 `31~50` 个离线请求触发离线队列自身上限，进入离线队列排队或按溢出策略处理，即使大盘还空着 `60` 个名额也不会让离线任务把集群吃死。

### 场景 2：高峰突发与非中断保底回补
- **接续上例**：离线队列正在跑 `30` 个（借用了默认队列配额），默认队列也在跑 `60` 个（大盘占用 `90 / 100`）；此时实时队列瞬间涌入 `40` 个请求。
- **运行**：前 `10` 个实时请求立刻拿到最后 `10` 个空闲名额；其余 `30` 个进入实时队列排队（实时队列此时 `u = 10 < min_slots = 40`，进入 **Tier 1 欠保底状态**）。
- **结果**：GateX **不会掐断**离线或默认队列正在吐字的在途请求。接下来每当任意一个离线/默认请求结束释放 1 个名额，Redis 唤醒队列中等待的请求，因为实时队列处于 Tier 1（且 `10/40 = 0.25` 远低于已吃满保底的队列），**所有释放出来的名额全部优先回补给实时队列**，直到实时恢复 `40` 个保底；离线与默认队列在此期间的新请求全部被实时队列压住排队。若单请求平均耗时 10s，100 并发下释放速率约 `10 req/s`，30 个缺口约 **3 秒** 回补完成。

### 场景 3：并发 100 时第 101 个请求怎么处理？（排队深度 & 溢出对比）
假设某模型总并发 = `100`，单一队列 `max_pct = 100%`（上限 `100`），`max_wait_seconds = 10s`，按定稿后的「排队深度 = 百分比 `20%`（即最多排 `20` 个）」推演：

| 到达序号 | `overflow_mode = retry_pool` | `overflow_mode = fallback`（有健康备源） | `overflow_mode = fail_fast`（定稿语义） |
| --- | --- | --- | --- |
| **第 1 ~ 100 个** | 立刻放行，0 等待 | 立刻放行，0 等待 | 立刻放行，0 等待 |
| **第 101 ~ 120 个** | 进入队列等待（最多等 10s）；等超时返回 `429 qos_queue_timeout` | 进入队列等待（最多等 10s）；等超时自动切入同模型备源 | **不排队**，立刻返回 `429` |
| **第 121 个起** | 队列已满 20 人，**立刻返回 `429 qos_queue_full`** | 队列已满 20 人，**不等待立刻切备源** | **不排队**，立刻返回 `429` |

### 场景 4：VIP 插队与普通请求防饿死老化
- **配置**：某队列 `max_wait_seconds = 10s`，则普通请求老化偏移 `AgeDelayMs = min(10s, 0.5 × 10s) = 5s`。
- **过程**：
  - `t = 0s`：普通请求 `N1` 入队，`Score = 0 + 5000 = 5000`；
  - `t = 2s`：VIP 请求 `V1` 入队，`Score = 2000 + 0 = 2000` → **`V1` 排在 `N1` 前面优先出队**；
  - `t = 6s`：`N1` 已经等了 6 秒还没出队；此时又来一个新 VIP 请求 `V2`，`Score = 6000` → 因为 `5000 < 6000`，**`N1` 排在 `V2` 前面**，确保 `N1` 不会被源源不断的新 VIP 永久插队饿死。

### 场景 5：流式请求客户端中途断连（防泄露与防超卖双边界）
- **阶段 A（还在排队等号时，客户端点了“停止生成”）**：网关监听到请求 `ctx.Done()`，立刻从 Redis 等待队列中移除该请求，并补发唤醒信号，不浪费上游资源。
- **阶段 B（已经拿到并发名额并开始接收上游流时，客户端点了“停止生成”）**：此时网关仍需继续把上游响应流读完（Drain）以完成精确 Token 扣费，上游 GPU 物理并发也确实仍被这条连接占用着。因此通过 `WithGatexQoSExecutionRelease(ctx, true)` 绕过 `wrapReleaseOnDone` 的 `ctx.Done()` 提前退锁，**必须等下游流 Drain 彻底关闭后才释放并发名额**，严防“客户端断开→网关误以为空闲提前放新请求→实际上游并发翻倍超卖”。

### 场景 6：3 节点集群并发抢号与节点宕机自愈
- **并发防超卖**：3 个网关实例共接 1 个 Redis（或 Redis Cluster），同模型所有 Key 共享 Hash Tag `{model}`，抢号全在单次 Lua 脚本内完成，绝不因 3 节点并发放大名额。
- **跨节点实时唤醒**：节点 1 释放 1 个名额后，向 `qos:wakeup:{model}` 发布 Pub/Sub 消息，节点 2、3 上本地等待中的协程立刻收到唤醒尝试抢号；即使极端情况 Pub/Sub 丢包，也有带随机抖动的 `100ms ~ 500ms` 定时轮询兜底。
- **排队节点宕机自愈**：等待中的协程每 100~600ms 轮询刷新 Redis `wait_exp` 活跃截止时间（默认活度窗 `WaitLivenessTTL = 3s`）；一旦节点 1 突然断电崩溃，其名下未完成的排队者会在 **~3 秒内**被其他节点在抢号或清理时从队首自动剔除（`SweepExpiredWaiters`），不会阻塞后面排队的人。
- **执行节点宕机自愈**：正在运行的请求每隔 `20s` 续租一次（默认租约 `LeaseTTL = 60s`）；若节点 1 在执行中崩溃，在途名额最迟在 **60 秒** 后过期自动被 `ZREMRANGEBYSCORE` 清理回收。

### 场景 7：涉密分级与未来小模型透明分流
- **背景**：若同一对外模型名下混挂“内网涉密 GPU（40 并发）”与“外网公有云（60 并发）”，当内网跑满 40 时，资源队列按总盘 100 仍会放行涉密请求，导致在路由内网硬过滤阶段撞墙报 `503`。
- **现阶段策略**：将涉密池单独发布为独立对外模型（如 `deepseek-r1-intranet`），使资源队列总上限 `40` 与内网可用供应商并发 `40` 实现 1:1 对齐。
- **远期无感演进**：因为 GateX 流水线中 `checkSecurityAudit`（内容安全审核）永远跑在资源队列并发准入之前（已由单元测试 `TestPromptAuditGatePrecedesAccountBillingAndUpstreamSideEffects` 锁死），未来接入**敏感分级小模型**后，业务调用方仍只需传同一个对外模型名，由网关在安全审核阶段识别涉密后自动内部重定向至 `deepseek-r1-intranet`，既对调用方透明，又无需将队列重构为复杂的子池模型。

---

## 五、底层工程实现机制与代码地图

### 5.1 Redis 数据结构全景表

同模型键全部采用 `{model}` Hash Tag 强制同槽（小写规范化编码 `canonicalModelKeyPart`），确保在 Redis Cluster 模式下单 Lua 脚本原子执行：

| Redis Key / Channel | 类型 | 作用说明 | TTL / 清理机制 |
| --- | --- | --- | --- |
| `qos:{model}:meta` | Hash | 存总容量 `cm`、`passthrough`、`ver` 及各队列 8 段压缩规格 `q:{qid}`（严禁破坏原有 8 段正则）；`[定稿待改]` 新增独立 Hash 字段存排队深度 `wd:{qid}` 及防抖/配置状态 `eff_cm / pending_cm / pending_at_ms / cap_epoch / cfg_ver`，保障 3 节点滚动升级兼容 | 随配置/容量同步刷新，永久持久 |
| `qos:{model}:active_queues` | Set | 该模型当前追踪的队列 ID 集合（含 `active` 与 `draining`） | 排空结束后自动清理 |
| `qos:{model}:inflight` | ZSET | 模型级全平台在途请求集合（member=`"{dyedQID}:{reqID}"`, score=租约到期毫秒） | 每次准入前清过期租约；Key TTL `max(3×TTL, 180s)` |
| `qos:{model}:q:{qid}:inflight` | ZSET | 单队列在途请求集合（member=`reqID`, score=租约到期毫秒） | 同上 |
| `qos:{model}:q:{qid}:wait` | ZSET | 单队列有序等待集合（member=`reqID`, score=VIP/普通虚拟截止毫秒） | 每次抢号前清过期队首；Key TTL `>= 180s` |
| `qos:{model}:wait_exp` | Hash | 记录各等待请求最近一次活跃心跳到期时间，防 Pod 崩溃留下“幽灵排队者” | 与 wait ZSET 同步清理 |
| `concurrency:api_key:{id}` | ZSET | L1 单 API Key 在途并发租约集合（兼容原生键）；`[定稿待改]` 新增 L1 单用户租约键 `concurrency:guser:{gatexUserID}:q:{dyedQID}`（无映射回落 `nativeUserID`） | 每次获取前清过期租约 |
| `qos:stats:{model}:YYYYMMDD` | Hash | `[定稿待改 · Phase 2]` 多节点每 5 秒异步刷写的聚合计数与固定耗时分桶直方图（仅 `{model}` 带花括号避免 Cluster 单分片热点，与 `meta` 同槽，按固定时区如 `Asia/Shanghai` 自然日切分） | **强制 TTL 2~7 天自动过期** |
| `qos:active_models` | ZSET | 全平台活跃模型索引（供 `SweepExpiredWaiters` 与监控读取） | 随配置同步刷新 |
| `qos:wakeup:{model}` / `qos:config:reload` | Pub/Sub | 释放名额/取消等待时的跨节点唤醒频道 / 配置变更广播频道 | 实时广播，无持久占用 |

### 5.2 四大核心工程保障

1. **单脚本同槽原子闭环**：`admitOrEnqueueScript` 在一次 Lua 原子执行中完成「清理过期租约与队首幽灵 → 读取各队列实时水位数 → 校验全局剩余、硬预留缺口、队列上限 → 裁决 Tier 1/2/3 是否有更高优等待者 → 扣减并写入在途或入队」，彻底消除分布式 TOCTOU 竞态。
2. **释放只删不过户 + 防唤醒间隙偷槽**：释放名额时，`releaseSlotScript` 只删除自己的在途记录后广播唤醒，**绝不把名额私下过户给特定某个人**（避免接收方正好断连造成漏槽）；同时 `ownHeadOK` 规定：**当队列已有等待者时，只有排名在当前可用余量之内（`myRank < availForTarget`）的队首才能拿走名额**，彻底堵死“队首刚被唤醒还没抢到，新来的请求插队偷走名额”的漏洞。
3. **在线改绑平滑迁 Key（快照染色 + `draining` 状态）**：
   - 当某 API Key 从队列 A 改绑至队列 B 时，队列 A 上**已经拿到名额的旧请求**在入队/放行时已被“染色”记录为 `dyedQID = A`（存储在 `inflight` member 与释放闭包中），释放时仍从队列 A 精准扣除；
   - 当队列被停用/删除时，若队列里仍有未排完或未结束的请求，系统自动将其在 Redis 中标记为 `draining`（`min_slots = 0`，允许存量等待者排完并安全释放，拒绝新请求入队），直到完全归零再清除。
4. **Redis 故障 Fail-Open 降级保可用性**：每次热路径 Redis 抢号设独立短超时 `DefaultAdmitTimeout = 350ms`；若 Redis 连接失败或超时，自动记录节流告警日志并触发 **Fail-Open 降级放行**（标记 `Degraded = true`），确保缓存中间件抖动时不把所有推理流量全部打挂。*(注：若在等待过程中被拒绝/超时，那是主动流量治理，绝不触发 Fail-Open。)*

### 5.3 监控看板与告警口径全景对照表

目前管理台存在三处看起来都有“排队”或“并发”的视图，口径与多节点表现如下（已包含定稿改造后的最终口径）：

| 视图位置 | 数据源与统计口径 | 多节点一致性 | 开启 QoS `enforce` 后表现 |
| --- | --- | --- | --- |
| **运维监控 →「实时在途 · 排队」**（`LiveInflight.vue`） | GateX `live.Cluster` 汇总全实例在途请求的当前阶段（未选定供应商即记为 `PhaseQueued`） | **准确**（集群实时合并） | **天然准确**（自动包含在 QoS 排队与请求体/审核阶段中的请求），无需改动 |
| **运维监控 →「协程」卡片右下角 `队列` & 告警规则 `concurrency_queue_depth`** | `[当前实现]` 仅汇总 sub2api 底层账号 `WaitingCount`<br>`[定稿待改 · Phase 1]` 升级为 **QoS 全平台实时 `WaitingTotal` + 底层残留 `WaitingCount`**（由 Leader 每 **60 秒**采样一次快照，与 5 秒刷新的「实时在途」存在最长 60s 时间差） | **升级后准确**（读自 Redis） | `[当前实现]` **恒为 0（失明）**<br>`[定稿后]` **准确反映资源队列排队深度并正常触发告警** |
| **资源队列 →「并发拓扑」**（`QoSPanoramaView.vue`） | **实时水位（`Inflight` / `Waiting`）**：直读 Redis；<br>**今日全集群累计指标 / Shadow 拦截率 / P50&P95**：`[当前实现]` 单 Pod 内存；`[定稿待改 · Phase 2]` 每 5 秒异步汇总至 Redis（`qos:stats:{model}:YYYYMMDD`） | 实时水位准；累计指标改造后**全集群一致且重启不丢当天数据** | 准确展示各模型 × 队列水位与全链路；`[Phase 1]` 同步修复 `Metrics()` 与 `GetModelCapacityDetail()` 的 `HardReserve` 自动软化展示 |

### 5.4 核心代码文件速查地图

| 领域 | 关键文件 | 核心职责 |
| --- | --- | --- |
| **QoS 核心算法与准入** | [admitter.go](../../../backend/internal/gatex/qos/admitter.go) | L1 / L2 两级准入主流程、流式心跳、等待循环、Fail-Open 与跨模型切换 `SwitchModelSlot` |
| **Redis Lua 原子脚本** | [redis_lua.go](../../../backend/internal/gatex/qos/redis_lua.go) | Redis Key 定义、`admitOrEnqueueScript`、`releaseSlotScript`、防孤儿扫描及元信息同步 |
| **配额整数平账与老化** | [allocate.go](../../../backend/internal/gatex/qos/allocate.go) | `AllocateSlots` 三步守恒取整、小容量软化硬预留、`AgeDelayMs` 无锁老化计算 |
| **容量防抖与状态** | [capacity.go](../../../backend/internal/gatex/qos/capacity.go) / [service.go](../../../backend/internal/gatex/qos/service.go) | $C_m$ 缩容/扩容防抖、`reconcileCapacities`、`Metrics()` 与集群同步 |
| **不可变内存快照** | [snapshot.go](../../../backend/internal/gatex/qos/snapshot.go) | `ComputeRawCapacity`、运行模式判定 `EffectiveMode`、Key/VIP/Policy 上下文解析 |
| **异步指标与跨节点唤醒** | [metrics.go](../../../backend/internal/gatex/qos/metrics.go) / [wakeup.go](../../../backend/internal/gatex/qos/wakeup.go) | 累计计数、P50/P95 等待样本、Redis Pub/Sub 链式唤醒与本地等候注册 |
| **网关接入与路由协同** | [gatex_qos.go](../../../backend/internal/handler/gatex_qos.go) / [gateway_helper.go](../../../backend/internal/handler/gateway_helper.go) / [gatex_routing.go](../../../backend/internal/service/gatex_routing.go) | 入口拦截、`IsGatexQoSExecutionRelease` 断连防提前释放、`gatexShouldSkipPerAccountWait` |
| **计费倍率统一收口** | [group.go](../../../backend/internal/service/group.go) / [billing_token_cost_request.go](../../../backend/internal/service/billing_token_cost_request.go) / [openai_gateway_handler.go](../../../backend/internal/handler/openai_gateway_handler.go) / [store.go](../../../backend/internal/gatex/qos/store.go) | `computePeakAwareMultipliers` 统一乘算、`usageRecordContext` 异步透传快照、`loadSnapshot` 读取 `billing_multiplier` 及在途预扣/利润控制协同 |
| **实时在途与运维采集** | [tracker.go](../../../backend/internal/gatex/live/tracker.go) / [summary.go](../../../backend/internal/gatex/live/summary.go) / [ops_metrics_collector.go](../../../backend/internal/service/ops_metrics_collector.go) | 运维「实时在途」阶段汇总 与 `concurrency_queue_depth` 采集 |
| **管理端前端页面** | [QoSQueuesView.vue](../../../gatex-web/src/views/platform/QoSQueuesView.vue) / [QoSQueueDrawer.vue](../../../gatex-web/src/views/platform/qos/QoSQueueDrawer.vue) / [QoSQueueKeysDrawer.vue](../../../gatex-web/src/views/platform/qos/QoSQueueKeysDrawer.vue) / [QoSGuideModal.vue](../../../gatex-web/src/views/platform/qos/QoSGuideModal.vue) / [QoSTemplateDrawer.vue](../../../gatex-web/src/views/platform/qos/QoSTemplateDrawer.vue) / [CatalogQoSDrawer.vue](../../../gatex-web/src/views/platform/catalog/CatalogQoSDrawer.vue) / [QoSPanoramaView.vue](../../../gatex-web/src/views/platform/QoSPanoramaView.vue) | 队列管理、双 Tab 绑定（API Key / 用户）、配置指南弹窗、模板与单模型配额覆写及并发拓扑全景 |
| **增量数据库迁移** | [gatex_0044_qos_user_bindings.sql](../../../backend/migrations/gatex_0044_qos_user_bindings.sql) / [gatex_0045_qos_custom_billing_multiplier.sql](../../../backend/migrations/gatex_0045_qos_custom_billing_multiplier.sql) | 按用户默认绑定表 `gatex_user_qos_bindings` 与自定义计费倍率 `[0.10, 10.00]` CHECK 约束放宽 |

---

## 六、核心设计取舍与系统边界速查（ADR 决策记录）

下表完整沉淀了评审期间对 **7 项基础议题 + 2 项扩展议题** 的架构取舍、放弃方案理由及当前约束边界，方便日后追溯“为什么当时这么设计”：

| 议题 | 定稿方案（我们选了什么） | 放弃的备选方案及原因 | 系统边界 / 注意事项 | 落地阶段 |
| --- | --- | --- | --- | --- |
| **1. 排队深度、`fail_fast` 与等待上限** | 排队深度支持「百分比（0~500%，默认 50%，非零向上取整）/ 固定人数」二选一 + 单模型覆写可空列（`NULL`）继承全局；`fail_fast` 满载不排队立刻 429（在线热切不踢已在队请求，零容量仍返 503），内置 `batch` 模板改回 `retry_pool`；等待上限收口 `1~300s` + >45s 提示；表单合并联动 | 放弃继续写死 `max(32, 2×max_slots)`；放弃倍率小数；放弃修改 `q:{qid}` 8 段结构（防滚动升级兼容破坏）；放弃保留 `batch` 模板 `30s + fail_fast` 矛盾默认 | 非流式请求无法发 SSE 心跳，超 45s 易先被前置 Nginx/SLB 掐断；新增 `wd:{qid}` 须作独立 Hash 字段；覆写表成对可空 CHECK | Phase 2 |
| **2. 限流粒度与 L1 机制** | 队列级并列 `per_key_max` + 可选 `per_user_max`（默认 0，按跨团队自然人 `gatex_user_id` 本队列统计，无映射回落 `native_user_id`）；单 Key 覆写与 `per_user_max` 严格取交集；L1 超限直接明确 429（双键回滚+20s续租心跳）；维持跨模型共享统计 | 放弃硬限制单人建 Key 数（各团队放开程度不同）；放弃 L1 独立排队；放弃按「Key+模型」拆开统计（稀释总并发上限）；放弃按 `native_user_id` 孤立统计（防跨团队绕过） | 文案须明确包含「执行中 + 排队中」总数；双 L1 键跨槽须严格保证先抢后拒即回滚 | Phase 2（建 Key 数配置留远期） |
| **3. 双账本对齐（$C_m$ vs 单机门禁）** | ① 复用 `account_repo.go` 统一快照同步出口 `syncSchedulerAccountSnapshot(s)`（排除纯 `LastUsed`），覆盖故障限流（含 `SetModelRateLimit`）与主动恢复，异步合并防抖（200~300ms）触发 `QoS.Changed`；② 兼容独立供应商与多模型共享 + 自动求和校验告警；③ 同模型同质化，远期用前置敏感分级小模型重定向 | 放弃合并两层队列；放弃同步高频触发 DB 刷新（防 429 风暴雪崩）；放弃零散埋点触发刷新（易漏改）；放弃按「模型×子池」拆多池 | 必须守住「共享同一供应商的模型封顶之和 ≤ 供应商总并发」；混挂硬隔离时靠独立模型拆分 | ① Phase 1；②③ Phase 2；小模型 Phase 3 |
| **4. 残留双重排队路径** | 核对全量 14 处 `&AccountWaitPlan{}`，除两处强粘性（`openai_ws_forwarder_support.go`、`openai_account_scheduler.go`）收紧至 3~5 秒外，其余漏网可漂移路径全量补齐 `enforce` 跳过单机等待 | 放弃保留 45~120s 长单机等待（会占死全模型并发名额）；放弃强粘性 0 秒零缓冲（避免高并发多轮会话瞬间重试率过高） | 仅针对必须回原机的两处强粘性保留 3~5s 缓冲，其余路径在 `enforce` 下零二次排队 | Phase 1 |
| **5. 多节点容量防抖** | 双版本两步 CAS：轻量 Lua `evaluateCapacityScript` 用 Redis `TIME` 推进防抖返回 `cap_epoch`，Go 复用 `AllocateSlots` 携带 `(cap_epoch, cfg_ver)` CAS 写回 `meta`（并覆盖 `Metrics / TeamSummary / GetModelCapacityDetail`） | 放弃单机内存防抖（3 节点滚动发版互相覆盖）；放弃仅校 `cap_epoch`（容量不变时改配额会被旧快照反写覆盖）；放弃把 `AllocateSlots` 重写进 Lua | `cfg_ver` 落后被拒时触发本节点异步 `Reload`；Redis 不可用时保留本地内存降级兜底 | Phase 1 |
| **6. 多节点监控与告警** | ① 累计指标与固定分桶直方图每 5 秒异步刷入 `qos:stats:{model}:YYYYMMDD`（固定时区自然日，只存汇总/无高基数/强制 TTL）+ 可选 `/metrics`；② 升级 `concurrency_queue_depth` 汇总 QoS 实时排队（Leader 60s 采样）；③ 同步修复 `Metrics()` 与 `GetModelCapacityDetail()` 的 `HardReserve` 软化展示 | 放弃只露 Prometheus 导致管理台分裂或仅留单机内存；放弃 `qos:stats:{YYYYMMDD}:{model}` 键名（避免 Redis Cluster 单分片热点） | 异步刷盘与并发准入键完全隔离，**监控写入故障绝不影响业务并发判断**；`队列` 卡片与「实时在途」存在最长 60s 采样差；页面标注「今日全集群累计」 | ②③ Phase 1；① Phase 2 |
| **7. 长短上下文混跑边界** | 维持「1 请求 = 1 并发名额」+ 低借用上限/硬预留/TTFT 溢出规范 + 表单长输入（`profile_isl >= 16384`）高借用温和提示 | 放弃网关按长度动态占多份名额（易造成短请求进不来或大请求饥饿，且长短算力隔离更适合在推理引擎侧解决） | 极端长文与短对话混跑同批 GPU 时，须靠配置低 `max_pct` 或拆分节点隔离，不能单靠并发名额守恒保证 TTFT | 规范即刻生效；提示 Phase 2；多额留远期 |
| **扩展 A. 队列计费倍率** | 乘法叠加（基础 × 高峰 × 队列倍率）、仅 `enforce`（含同模型备源）生效、快捷档位 `0.5x / 1.0x / 1.5x` + 自定义范围 `0.10–10.00`（最多两位小数，`gatex_0045`）、`loadSnapshot` 补读倍率、经 `GatexRequestSlotState` + `usageRecordContext` 显式不可变拷贝穿透异步计费池并联动预扣/利润控制、独立旁表 `gatex_qos_usage_meta` 留痕 | 放弃仅静态展示；放弃 Fail-Open/透传/`unmanaged_passthrough` 收高优倍率；放弃直接 `ALTER` 原生 `usage_logs` 表；移除免费的 `openai_live.go` | `off`/`shadow`/`passthrough`/`unmanaged_passthrough`/Fail-Open 回落 `1.0x`；`need_sync` 切队列以最终放行队列为准；免费 `0` 倍率保护；异步任务不乘 | Phase 2（自定义倍率已落地） |
| **扩展 B. 层级子队列** | 短期保持扁平一级队列，如有按部门分类诉求先用「队列归属部门/分组标签」过渡；中远期按「最多两级（父池管配额+子队列绑 Key）」单独立项 | 放弃短期直接做 YARN 式树形子队列（中小并发下两级百分比会被整数取整切碎，且 Lua/监控/拓扑重构成本极高） | 仅当单模型并发普遍 ≥ 100+ 且确需部门级管理权下放时再启动立项 | 短期标签 Phase 2；两级队列 Phase 3 |

---

## 七、日常运维配置规范与多节点上线检查清单

### 7.1 四条必守配置红线

1. **多模型共享外部供应商并发不等式**：
   - 若 1 条外部供应商条目勾选了多个模型（而非按模型拆分独立供应商），必须在「模型目录 → 并发与 QoS」中为各模型配好封顶 `capped_cm`，且严格保证：**各主用模型有效并发上限之和 ≤ 该供应商的最大并发**。
2. **安全隔离与节点标签规范**：
   - 接入外部云供应商时，务必将「节点区域」设为 **外网**（避免误标内网）；
   - 业务上要求“涉密请求绝不出内网”时，应将内网涉密节点发布为独立的对外模型（如 `*-intranet`），不要与外部云供应商混挂在同一模型下当主用；VIP 高速节点默认优先使用「优先高速、满载降级普通」。
3. **长短上下文混跑约束**：
   - 长文 / 离线批处理队列建议设 P3/P4 低优先级与 `20% ~ 30%` 较低借用上限；核心实时队列可按需开启独占保底（硬预留）并开启调度策略的 TTFT P99 慢响应自动溢出备源。
4. **等待时间与反代超时匹配**：
   - 等待时间配超过 `45` 秒时，须确认对应接入方以**流式调用**为主；对于非流式接口，需确保最大等待时间明显低于前置 Nginx / SLB 与客户端 HTTP 超时阈值。

### 7.2 多节点生产灰度上线四步法

1. **Step 1（代码前置就绪）**：完成路线图 **Phase 1（P0）** 四项必改项（Redis Lua 防抖、故障事件即时刷新、漏网双排队收口、运维 `concurrency_queue_depth` 升级与软化展示修复），并通过多副本并发单测。
2. **Step 2（开启 `shadow` 试运行）**：将全局或试点模型切换为 `shadow` 模式运行 1~3 个业务高峰周期，在并发拓扑与调用追踪中核对「预计拦截率」、各队列保底分布是否符合预期（此阶段不影响任何真实请求）。
3. **Step 3（单模型灰度 `enforce`）**：挑 1~2 个非核心或主/备源齐备的模型在「模型目录」单独切为 `enforce`，观察运维卡片 `队列` 指标、503/429 比例、TTFT 与备源溢出情况。
4. **Step 4（全平台切换 & 应急回退）**：确认稳定后将全平台切为 `enforce`。**紧急应急方案**：若上线后发现任何异常，管理员只需在界面一键将全局或对应模型切回 `off`，数秒内全集群即可无损退回 sub2api 原生链路，无需发版重启。

---

## 八、Phase 2 增量能力补充（2026-12-22 已落地）

### 8.1 按用户默认绑定资源队列（`gatex_0044`）

- **数据表设计**：新增独立表 `gatex_user_qos_bindings`（[gatex_0044_qos_user_bindings.sql](../../../backend/migrations/gatex_0044_qos_user_bindings.sql)），以跨团队自然人 `gatex_user_id` 为主键，不建立指向共享库 `users` 表的跨模块外键；`queue_id` 关联 `gatex_qos_queues(id) ON DELETE SET NULL`，删除队列时自动清空绑定并回落默认队列。
- **生效优先级**：运行时快照解析（`ResolveEffectiveContext`）严格遵循 **`API Key 显式绑定 > 用户默认绑定（跨团队） > 兜底默认队列`**；用户新建 API Key 零延迟自动继承所属用户的默认队列，单 Key 显式绑定始终可覆盖用户默认绑定。
- **停用队列行为**：停用队列后，来自用户默认绑定的请求自动向下回落至兜底默认队列；管理台「绑定管理 → 按 API Key 绑定」仍保留**显式绑定**到该停用队列的 Key 列表供管理员查看与移出，同时隐藏继承 Key 以免误导。
- **成员热刷新**：通过管理台新建团队成员或人员时主动触发 `QoS.ScheduleChanged()`，避免跨团队新建 Key 等待快照周期刷新。
- **管理员接口**（前缀 `/api/v1/gatex/admin/qos`）：
  - `GET /users`：支持 `queue_id`、`unbound`、`assignable_for_queue_id` 服务端过滤及按用户姓名 / 邮箱 / 团队名称模糊搜索。
  - `POST /queues/:id/users`：批量绑定用户默认队列（拒绝绑定停用队列，返回 `400`；不存在用户返回 `404`）。
  - `DELETE /queues/:id/users/:user_id`：移出用户默认绑定并回落默认队列。
  - `GET /keys?assignable_for_queue_id=...`：服务端排除已显式绑定本队列的 Key，保留继承自用户绑定或其他队列的 Key 供覆写。

### 8.2 自定义队列计费倍率（`gatex_0045`）

- **范围与精度**：通过 [gatex_0045_qos_custom_billing_multiplier.sql](../../../backend/migrations/gatex_0045_qos_custom_billing_multiplier.sql) 将 `gatex_qos_queues.billing_multiplier` 与 `gatex_qos_usage_meta.qos_billing_multiplier` 的 `CHECK` 约束统一放宽为 **`>= 0.10 AND <= 10.00`**（复用 `NUMERIC(4,2)`，支持最多两位小数）。
- **前后端校验与规范化**：后端 `ValidBillingMultiplier` / `validateBillingMultiplier` 与前端 `isQoSBillingMultiplier` 校验有限数值、区间 `[0.10, 10.00]` 及最多两位小数，并在校验时统一四舍五入至两位小数；越界或超精度输入返回 `400`。
- **交互与展示口径**：保留 `0.5x` / `1.0x` / `1.5x` 三个快捷档位并新增「自定义」输入（`0.10 ~ 10.00`）；管理台列表、实时「效果试算」及调用追踪详情均同步展示自定义倍率（如 `1.25x 自定义` / `2.0x 自定义`）。计费倍率仅影响 `enforce` 模式下成本分账与余额预扣/利润控制，不影响调度优先级；`off` / `shadow` / 透传 / Fail-Open 仍回落 `1.0x`。
