# GateX 调度策略与分层 QoS 测试报告（分级缺陷清单）

> **测试范围**：`feature/routing-policy-qos`（Stage 1 调度策略 + Stage 2 分层并发队列 QoS + 并发运行全景）
> **测试环境**：预览环境 `http://10.1.251.235:8021`（`global_mode=enforce`，11 个发布模型：5 原始 + 4 真实 ERP + `mock-flash`/`mock-pro` 两个测试桩模型）
> **测试方式**：真实 LLM 上游 + 管理 API 级验证 + 白盒计数审计（Redis 实时指标经 `/admin/qos/metrics` 核对）
> **对应计划**：[routing-qos-test-plan.md](./routing-qos-test-plan.md)
> **报告日期**：2026-12-07（Round 1~16 终版回归）

---

## 一、执行摘要

> 最终统计：2026-12-07（Round 1~16：A/B/C 全量回归 + 容量防抖/WS大小写加固收尾）

- **用例总数 70 项**：**✅ 通过 64 项（91%）**、**❌ 失败 0 项**、**⚠️ 工具/极值受限 3 项**（`UX-01`、`UX-03`、`PERF-08`）、**🚫 按产品决策关闭 1 项**（`OPS-01` 按 5B 方案不开放不限并发开关）、**⏳ 线上渠道暂缺 2 项**（`REAL-05`、`REAL-06` 已由 Handler 单元测试覆盖）。
- **未发现 P0 阻断级缺陷；全部确认缺陷、A/B/C 改动与高并发抖动隐患已验证闭环**：
  - **P1-4 / OPS-04 + FLOW-03（A-#2 / A-#4）**：`smooth-weight` 权重 `1:9 ↔ 9:1` 精准分流（`18:2 / 2:18 / 18:2`）、`openai_advanced_scheduler_enabled=false` 自动接管、同会话超容差逃逸与跨区粘滞清理、四模板正交维度（TTFT/TPOT/Weight/Default）100% 区分、双源健康遥测解耦、非流式不垄断、冷节点 1/10 单飞探测，全部实测通过。
  - **P1-5 / ABN-10（A-#1 + 1A 决策）**：Redis 停机故障期间 15/15 请求（OpenAI + Anthropic）全部 **200 Fail-Open**（解决 Round 14 的 3/3 503），30s 日志限频生效，恢复后零残余；单元测试覆盖 200ms 阻塞 Fail-Open 与 50ms 客户端取消不被掩盖；`OBS-4`（`docker pause` TCP 黑洞）按 **1A** 方案保留底座计费代码，建议生产配 Redis 高可用并按需调小 `redis.read_timeout_seconds`。
  - **P2-3 / SEC-02（A-#3 + 2A WS 补齐）**：HTTP 全端点 + OpenAI Responses WebSocket（首帧及后续轮次）严格区分大小写，不匹配直返原生 `404` / 关闭策略违规，零回退流量污染。
  - **P2-4 / REAL-04 + FLOW-07（B-#5 + 3A 规范）**：动态 TTFT P99 免疫冷样本 `<10`、`+500ms` 缓冲与 2 次偶发尖峰；连续 3 次超标立即溢出备源 `[14,14,14]`；125s 过新鲜度窗口后半开探针恢复 `[13,13,13]`；对延迟敏感核心模型按 **3A** 运维规范配固定阈值。
  - **B-#6（小 `C_m` 保底软化与 `hard_reserve` 隔离）**：`C_m=10` 实测 `default` 严守 `<=6` 且突发 3 路 `realtime-cs` 全 200 零排队；`C_m=1` 实测空闲借槽返 `200`，且并发排队时 `realtime-cs`（4.80s / rel 5.66s）抢先于先排队的 `default`（8.02s / rel 8.48s）优先出队。
  - **B-#7（`C_m=0` 跨模型回退 + `404→429` 修复）**：`C_m=0` 有可用回退返 `200`（`mock-flash`）、目标饱和 13.8ms 快拒返 **`429 qos_queue_timeout` + `Retry-After: 1`**、无回退返 **`503 qos_no_capacity`**；域内兜底保持现状。
  - **Round 16 防抖稳定性加固（隐患 1 修复）**：`CapacityTracker` 实现 **零容量（`C_m=0`）恢复免 30s 锁死**（`50→0→50` 实测 **10.18s** 恢复放行）且**分段向上恢复不重置原计时**（`10→25@t=0→50@t=15s` 在 `31.8s` 提交 `25`、`66.7s` 提交 `50`）。
  - **C-#9 / C-#10 / C-#11 / P1-2(5B)**：`/admin/qos/metrics` 暴露 `runtime_goroutines` 与 `health_dropped_samples`；前端热生效提示上线确认；WS 429 修复与 `REAL-05/06` 单测及 `previous_response_id` 强粘性（Case 5）全通过；**C-#8 / `OPS-01`** 按 **5B** 决策维持供应商 `1~10000` 显式并发上限，不开放直通开关。
- **环境已还原**：所有临时配置、临时文件与 `__pycache__` 已清理并复核基线一致；`frontend/` 与 `backend/migrations/` 零改动；未执行 `git commit`。

---

## 二、用例覆盖矩阵

| 用例 ID | 名称 | 优先级 | 结果 | 备注 |
| --- | --- | --- | :---: | --- |
| FLOW-01 | 真实模型全链路（非流式/流式 + 用量落库 + 实时指标） | P0 | ✅ | `deepseek-v4.1-flash` 与 ERP `deepseek-v4-1-flash` 均验证 |
| FLOW-04 | VIP 高速通道（`prefer_only` / `hard_filter`） | P0 | ✅ | fast 节点命中、normal 严格排除 |
| FLOW-05 | 内网隔离 `SensitiveHardFilter` 绝对优先 | P0 | ✅ | 外网备源 0 并发、268ms `503 qos_no_capacity` |
| FLOW-06 | 排队超时溢出切备源 | P0 | ✅ | `timeout=2/overflow=2/rejected=0` |
| FLOW-08 | 跨模型回退 | P1 | ✅ | 配置落库 ✅；**路由层触发已实测通过**：双源全挂 → 回退 mock-pro 返回 200 完整 SSE |
| FLOW-09 | 一键关闭/恢复排队（off↔enforce） | P1 | ✅ | ≤4s 生效，调用正常 |
| ABN-01 | 单 API Key `per_key_max` 防打爆 | P0 | ✅ | 3×200 + 3×429（含 Retry-After） |
| ABN-02 | 单队列洪峰（timeout / queue_full） | P0 | ✅ | 40 路 → 5×200 + 35×429；`28+7=35` 去重口径 |
| ABN-03 | VIP 插队下普通请求防饿死（老化） | P0 | ✅ | VIP 12 路连续占用下普通请求 983ms 放行，`enqueued=1/timeout=0/rejected=0` |
| FLOW-02 | 上下文优先级链（Key 绑定队列） | P0 | ✅ | 未绑计入 default（30→31）；绑定 realtime-cs 后仅计入该队列（0→1） |
| ABN-06 | 共享物理节点跨模型挤兑 | P1 | ✅ | 节点 9 被 GLM 打满 4/4 时，deepseek-v4-1-flash 1.24s 逃逸至备源节点 10，无挂死 |
| ABN-07 | 长排队 12s SSE 心跳 | P1 | ✅ | 1 槽队列 + 占槽 15s：12.26s 收到 `:` 心跳帧，20s 超时收到 `event: error`（Mock 解锁） |
| ABN-05 | 客户端流式中途断连（零泄漏） | P0 | ✅ | 槽位约 1s 后归 0，后续请求正常 |
| ABN-08 | 容量降容/恢复防抖（0s 降 / 30s 升） | P1 | ✅ | 4→0 立即；恢复后 30s+ 才回升 4 |
| ABN-09 | 运行中热停用队列（draining） | P1 | ✅ | 在途流式完成、新请求改走默认队列 |
| SEC-02 | 模型名规范化与畸形名 | P0 | ✅ | A-#3 + B-#7 后复核 + 2A WS 补齐：HTTP/WS 畸形名与大小写变体全直拒，零跨模型误回退 |
| SEC-03 | RBAC 越权 | P0 | ✅ | `team_member` 访问全部 `/admin/*` 被拒 |
| SEC-04 | RPM/TPM 限流保险丝隔离 | P1 | ✅ | RPM=2 → 2×200+4×429，QoS 计数零污染 |
| SEC-05 | 管理 API 边界 Fuzz | P1 | ✅ | 10 组非法输入全部规范 400/409，零 500 |
| OPS-02 | 乐观锁并发写冲突 | P0 | ✅ | 同版本双写 → 1×200 + 1×409 `GATEX_MODEL_CHANGED` |
| OPS-03 | 单模型覆写 + 全局队列增删联动 | P1 | ✅ | ∑min 恒 100%，新队列 min=0，清理还原 |
| OPS-01 | passthrough↔有限并发热切换 | P1 | 🚫 已决策(5B) | 按 5B 方案不开放“不限并发(0)”开关，全渠道强制 1~10000 显式上限 |
| UI-07（API 级） | 全景数据口径核验 | P0 | ✅ | 物理并发去重（cap=32≠逻辑 56）、拒载口径一致 |

---

## 三、分级缺陷清单

### P0（阻断级）—— 无

### P1（核心回归级）

| 编号 | 位置 | 问题描述 | 证据 | 建议 |
| --- | --- | --- | --- | --- |
| **P1-1** | QoS 配置热生效 | 队列绑定 / `per_key_max` / 策略覆写等**热变更存在 ≤10s 快照刷新窗口**（默认 `RefreshInterval=10s`，版本轮询 2s）。绑定后立即压测会出现“配置未生效”假象（曾 6 路全 200，等待 6s 后同参数量现 429 拦截）。 | Round 2 ABN-01 实测 | **✅ 已完成（C-#10）**：已在 `QoSQueueDrawer` 与 `CatalogQoSDrawer` 补充「保存后约数秒内全局生效」提示文案；测试脚本统一等待 `>2s` 轮询窗口后断言。 |
| **P1-2** | `internal/gatex/httpapi/handlers_providers.go` | **供应商无法配置「不限并发」**：`concurrency` 校验范围 `1~10000`，禁止 `0`；而上游账号接口设 `0` 不触发 QoS 快照刷新，导致 `passthrough` 直通模式在运营侧难以显式配置与即时生效。 | OPS-01 实测（供应商接口 400；accounts 接口 200 但 8s 后 `passthrough` 仍为 false） | **🚫 按 5B 决策结案**：为防止自建 GPU 被瞬间流量打爆及商业渠道混布绕过队列隔离，全渠道保持强制 `1~10000` 显式上限，不开放直通开关。 |
| **P1-3（代码审查发现）** | `internal/handler/gatex_qos.go` | **多跳跨模型回退槽位释放顺序**：`gatexCrossModelFallbackState.releasedPrev` 为单次布尔锁，导致 `A→B→C` 二跳回退时未在 `Admit(C)` 前先释放 `B` 的槽位，在 `per_key_max=1` 等场景下会误拒（429）。 | 代码审查确认 + `gatex_qos_hook_test.go` 补充多跳回归单测 | **✅ 已修复 + 单测通过 + 已部署**（移除 `releasedPrev`，统一以 `*userReleaseFunc != nil` 判定释放时机；新增多跳回归单测）。 |
| **P1-4（实测发现）** | `internal/gatex/routing/weight_credit.go` / `engine.go` / `openai_account_scheduler.go` | **`smooth-weight` 未按 `load_factor` 权重分流**：两节点同 `priority` 时，权重比 `1:9`、`9:1`、再 `1:9` 三阶段均 100% 落 `account_id` 较小的节点。 | Round 14 OPS-04 & FLOW-03 | **✅ 已修复并 Round 15 复验通过（A-#2 / A-#4）**：软粘滞走引擎 + `openai_advanced_scheduler_enabled=false` 自动接管 + 遥测解耦；Block 3 实测 `1:9→9:1→1:9` 分别命中 `18:2 / 2:18 / 18:2`，Block 4 四模板全区分。 |
| **P1-5（实测发现）** | 调度选号层（`gatex_routing.go` / `admitter.go`） | **Redis 故障时未按设计 Fail-Open**：停 Redis 后请求全部 `503`，失败点在选号阶段（`account_select_failed`）。 | Round 14 ABN-10 | **✅ 已修复并 Round 15 复验通过（A-#1）**：`gatexAcquireAccountSlot` 增设 200ms 超时兜底并 Fail-Open + 30s 日志限频；Block 8 停 Redis 实测 OpenAI/Anthropic 共 15/15 全 `200`，恢复零残余；单测覆盖 200ms 阻塞与 50ms 客户端取消（`docker pause` 行为见 OBS-4）。 |

### P2（体验/边界建议级）

| 编号 | 位置 | 问题描述 | 证据 | 建议 |
| --- | --- | --- | --- | --- |
| **P2-1** | `gatex-web/src/i18n/qos-zh-CN.ts:386` | 规则卡片文案「上游节点偶发抖动时**延迟 30 秒再缩容**」与后端行为相反：实际为**降容/故障立即生效、恢复时延迟 30 秒再扩容**。 | 源码 `qos/capacity.go` 注释 + ABN-08 实测（4→0 立即，0→4 需 30s+）；UI-08 运行时确认 | **✅ 已修复并部署回归通过**（2026-12-03 预览机 `150fbf5f9bc7`）：文案已改为「节点故障或降容立即生效，恢复时延迟 30 秒再扩容，避免频繁波动」，`rg` 静态检索 0 残留。 |
| **P2-2** | `QoSQueueDrawer.vue` / `QoSTemplateDrawer.vue` / `CatalogQoSDrawer.vue` | 三个抽屉「放弃未保存修改」确认框引用 `common.discardChanges`，该 i18n 键在 `src/i18n/` 中不存在（正确键为 `house.form.unsavedTitle` / `house.form.discard`）。 | 静态引用 + `rg` 全量检索无定义；UI-08 运行时确认弹窗标题原样显示 `common.discardChanges` | **✅ 已修复并部署回归通过**（2026-12-03）：三抽屉统一改为 `house.form.unsavedTitle` / `house.form.unsavedMessage` / `house.form.discard` / `house.form.keepEditing`，`rg` 检索 `common.discardChanges` 0 残留。 |
| **P2-3** | 网关模型名匹配 | **大小写变体未被规范化命中**：请求 `DeepSeek-V4.1-Flash`（仅大小写不同）未匹配真实模型 `deepseek-v4.1-flash`，反而经跨模型回退返回 `minimax-m3.1-flash`（HTTP 200）。 | Round 14 SEC-02 | **✅ 已修复并 Round 15 复验通过（A-#3）**：按策略改为严格区分大小写，不匹配直返协议原生 `404`（OpenAI `invalid_request_error`/`model_not_found`，Anthropic `not_found_error`），不触发回退与 `mock-pro` 流量溢出。 |
| **P2-4（实测发现）** | `internal/gatex/routing/ttft_p99.go`（`TTFTP99Threshold`） | **动态 TTFT 阈值 `ttft_p99_threshold_ms=0` 时对正常抖动过于敏感**：阈值仅 `1.1×PrevP99`，+25% 抖动即触发误切。 | Round 14 REAL-04 | **✅ 已修复并 Round 15 复验通过（B-#5）**：已调整为 `max(1.5×PrevP99, PrevP99+500ms)` + 冷样本门槛（至少 10 基线+3 连续超标）；Block 5 实测 `<10` 不切、`300ms` 缓冲不切、2 尖峰免疫、连续 3 超标切备源 `[14,14,14]`、125s 后半开恢复 `[13,13,13]`。 |

### 观察/待复核项

| 编号 | 说明 |
| --- | --- |
| OBS-1 | FLOW-08 跨模型回退在 `cm=0` 时**已按 B-#7 方案升级为允许经 `AllowZeroCapacityFallback` 触发跨模型非阻塞回退**：Round 15 Block 7 实测 `C_m=0` 有可用回退返 `200`、目标饱和 13.8ms 返 `429 qos_queue_timeout`（已于当轮修复 `404 model_not_found` 漏传缺陷）、无回退返 `503 qos_no_capacity`；其中域内（internal-only）兜底路径按评审结论保持现状不变。 |
| OBS-2 | ABN-05 严格语义（“上游仍活跃时禁止提前退槽”）需要可控断流 Mock 复核；真实 LLM 在客户端断连后会随网关取消，只能验证零泄漏半程。 |
| OBS-3 | 原缺口用例（PERF-03/04/05/06/07、SOAK、DIST、FLOW-03/07、REAL-04 等）已于 Round 14~15 补齐实测；仅 `UX-01`/`UX-03` 依赖扩展修复、`PERF-08` 4096 饱和队列、`REAL-05/06` 真实多模态渠道仍受环境限制（`REAL-05/06` 已补全 Handler 单元测试）。 |
| OBS-4 | **Redis `docker pause`（TCP 黑洞不拒连）场景下上游 `BillingCacheService` 阻塞（已按 1A 定案）**：Round 15 Block 8 初次实测 `docker pause` 时，GateX 自身 `acquire_key_slot`（+202ms）、`admit_model`（200ms）、`HealthStore`（100ms）与 `gatexAcquireAccountSlot`（200ms）均按设计在 ~200ms 内 Fail-Open；但上游 `sub2api` `BillingCacheService` / `SchedulerCache` 直接以请求原始 `ctx` 调用 `go-redis`（默认 `redis.read_timeout_seconds=3`、`MaxRetries=3`，单次挂起可达 ~12s），导致 8s 客户端超时返回 `499`。**最终 1A 决策**：不修改底座计费缓存代码，生产部署 Redis 主从/哨兵高可用并按需调小 `redis.read_timeout_seconds`（如 1s）。 |

---

## 四、待办与前置条件

### 4.1 遗留/已决策项

| 编号 | 事项 | 现状 |
| --- | --- | --- |
| P1-2（C-#8） | 供应商是否支持显式「不限并发」开关（当前 `concurrency` 禁 0） | **已决策并结案（5B）**：维持 `1~10000` 显式上限，不开放直通开关 |
| P2-3（A-#3 + 2A） | 模型名大小写变体 | **已决策并闭环**：HTTP 全端点 + WS 首帧/后续轮次统一严格大小写匹配（Round 15~16 复验） |
| §9.4（B-#6 + Round 16） | `C_m` < 启用队列数时的保底与队列抢占 + 0 恢复防抖 | **已解决并闭环**：`C_m=1` 可借槽 200 且 `realtime-cs` 抢占胜出 `default`；`0→50` 10.18s 立即恢复、`10→25→50` 分段不重置计时 |
| P1-1（C-#10） | 热变更 ≤10s 窗口 | **已解决并闭环**：前端 QoS/目录抽屉「保存后约数秒内全局生效」文案已上线验证 |

### 4.2 仍受环境/工具限制的用例前置条件

| 分组 | 剩余受限说明 |
| --- | --- |
| `PERF-08`（⚠️ 部分） | 已完成 13003 请求 / 217 QPS 并发验证与 `MaxTTFTWindowSamples=500` 滚动，且 C-#9 已将 `health_dropped_samples` 暴露至 `/admin/qos/metrics`（全压测期间为 `0`）；仅「>4096 异步队列打满触发真实丢弃增量」需超高压发包机 |
| `REAL-05/06`（⏳ 线上 / ✅ 单测） | 预览环境仍无真实生图渠道与 OpenAI Realtime WebSocket 上游，但已于 `gatex_qos_hook_test.go` 与 `gatex_model_grants_ws_test.go` 补全双锁释放、WS `1013` 与 WS 大小写单测并全通过，待接真实渠道冒烟 |
| `UX-01`、`UX-03`（⚠️ 受限/部分） | 受本地 Chrome 扩展 `chrome_emulate` 序列化问题限制（限速与三档切换未在浏览器插件执行），功能核心视口 1456×889 与本地 Vitest 132 文件 2232 用例全部通过，可人工 DevTools 抽查 |

---

## 五、环境状态与卫生（Round 16 收尾复核）

- **基线（2026-12-07 复核，全部还原）**：供应商 **12** 个、4 队列（`realtime-cs 40/80 hard_reserve=true`、`rd-agent 30/60`、`batch-qa 10/30`、`default 20/100`，`∑min_pct = 100`）、`global_mode=enforce`、网关在管模型 **11** 个、`mock-flash cm=50`、`mock-pro cm=50`、全部模型 `inflight_total=0` / `waiting_total=0`、`health_dropped_samples=0`、`debounce_pending=false`。
- **模型与账号基线**：`mock-flash` = `[13 primary prio0, 14 fallback prio1]`、`mock-pro` = `[15 primary prio0]`，两者 `fallback_models` 与 `capped_cm` 均已清空归位；账号 `13/14/15` 均为 `concurrency=50, priority=3, schedulable=true`（`13` 保持 `ttft_p99_threshold_ms=2000`）；`qos-test-runner`（Key 6）已还原绑定至 `default` 队列（`queue_id=1`）；PG `openai_advanced_scheduler_enabled=true`；Mock 桩 18090/18091 已全量 reset。
- **临时产物清理**：本地 `/tmp/gatex-sub2api-20261207`、`scripts/gatex/__pycache__/` 与预览机 `/tmp/gatex-e2e-r16` 已全部删除（仅保留预览机回滚备份；仓库根目录无关文件 `宁波银行统一模型运营管控项目-需求评估.html` 未触碰）。
- **代码护栏**：`git diff --stat -- frontend/ backend/migrations/` 输出为空；**未执行任何 `git commit`**。
- **部署基线**：镜像 `gatex-preview:local`（`172aae3b08dc`）、linux/amd64 `-tags embed` 二进制 md5 `7b0d523f8842f18f6b9fd34de40b6599`、三个容器 `gatex-app` / `gatex-postgres` / `gatex-redis` 均处于 `healthy`。

---

## 六、全量用例状态总表（截至 Round 16，2026-12-07）

> 图例：✅ 通过 · ⚠️ 部分/受限（附原因）· 🚫 按决策关闭（非缺陷）· ⏳ 线上待渠道（单测已覆盖）
> 数据来源：本会话 Round 1~16 对 `10.1.251.235:8021` 的真实 LLM / API / 白盒级实测 + 单元测试全集。

### 6.1 前台功能与交互（UI / UX）

| 用例 | 优先级 | 状态 | 说明 |
| --- | :---: | --- | --- |
| UI-01 权限与导航门禁 | P0 | ✅ | 侧边栏无废弃路由策略；6 页可达；仪表盘数据真实（75 请求/6.9K Token/TTFT 1.0s） |
| UI-02 供应商全字段与真实负载回显 | P0 | ✅ | 7 节点字段齐备（区域/档位/实时并发/可调度），ERP 节点正确 |
| UI-03 模型目录主/备源与发布 | P0 | ✅ | 9 模型含备源/跨模型回退计数与并发模式，与 API 一致 |
| UI-04 调度策略抽屉与引用拦截 | P0 | ✅ | 6 策略徽章/引用齐全；抽屉编辑（含未保存弹窗复核）后续可补 |
| UI-05 并发队列平账/开关/绑 Key | P0 | ✅ | 4 KPI/100% 平衡条/4 队列表格/default 锁定/实时列均正常 |
| UI-06 VIP 名单与模板闭环 | P0 | ✅ | VIP 用户列表完整；VIP Key 新增/移除闭环（API 复核一致）；4 预设模板套用正确（wait/max 自动填充、min 受额度约束） |
| UI-07 全景指标真实性与零错算 | P0 | ✅ | API 级 + 浏览器级：物理去重/拒载口径一致；聚焦/详情三级链/跨模型回退标签/上下文槽位均正常 |
| UI-08 i18n 与规则文案巡检 | P0 | ✅ | P2-1/P2-2 已修复并线上复验：新文案生效、弹窗中文正常、`common.discardChanges` 零残留 |
| UI-09 全景大图多模型自适应 | P1 | ✅ | 13 模型实测：拓扑视图折叠至 Top8（横幅「已默认展示负载最高的 8 个 / 共 13 个」）+「展开全部 13 个」/「仅看前 8 个」闭环；矩阵视图 **13 行 × 4 队列**渲染正常 |
| UI-10 跨页配置引导闭环 | P1 | ✅ | 模型目录/备源引导链接均可达 |
| UX-01 弱网/快切竞态 | P1 | ⚠️ 受限 | `chrome_emulate` 扩展缺陷（timezoneId 序列化失败）无法限速；见计划 8.36 |
| UX-02 局部接口故障降级 | P1 | ✅ | chrome_mock 拦截 `/admin/providers` 500：降级横幅出现、不白屏、其余数据正常 |
| UX-03 多分辨率排版 | P1 | ⚠️ 部分 | 当前 1456×889 无横向溢出、已用 sm/md 断点；三档切换因同一扩展缺陷未执行 |
| UX-04 长时挂机稳定性 | P2 | ✅ | 实际挂机 **7.6 小时**：JS heap 7MB **零增长**、数据正常刷新、零 JS 错误 |

### 6.2 正常业务流 / 真实 AI 形态 / 流式边界（FLOW / REAL / FB）

| 用例 | 优先级 | 状态 | 说明 |
| --- | :---: | --- | --- |
| FLOW-01 真实模型全链路 | P0 | ✅ | 非流式/流式 200 + 用量 + inflight 0→1→0 |
| FLOW-02 上下文优先级链 | P0 | ✅ | Key 绑定队列 vs default 计数验证 |
| FLOW-03 4 种调度模板 | P0 | ✅ | Round 15 Block 4：双源遥测均入库、非流式不垄断（`{13:10}`）、冷启动单飞（`{13:9,14:1}`）；正交拓扑下 TTFT `{14:8}` / TPOT `{13:8}` / Weight `{14:9,13:3}` / Default `{13:7,14:1}` 100% 区分命中 |
| FLOW-04 VIP 高速通道 | P0 | ✅ | prefer_only 命中 fast；hard_filter 严格排除 |
| FLOW-05 内网隔离 | P0 | ✅ | 外网备源 0 并发、268ms 503 |
| FLOW-06 排队超时切备源 | P0 | ✅ | timeout=2/overflow=2/rejected=0 |
| FLOW-07 慢响应溢出+半开恢复 | P1 | ✅ | Round 14 慢主用自动切备源（9.91s→1.2s）+ Round 15 Block 5（125s 过 2min 新鲜度后半开探针恢复 `[13,13,13]`, TTFT 102ms）全闭环 |
| FLOW-08 跨模型回退 | P1 | ✅ | **已补全**：双源全挂 + `fallback_models=[mock-pro]` → **200 / `returned_model=mock-pro` / 完整 SSE**，跨模型回退正常 |
| FLOW-09 一键降级 | P1 | ✅ | off/enforce ≤4s 生效 |
| REAL-01 Agent 多轮工具调用 | P0 | ✅ | 同会话 5/5 `tool_calls` 全命中 account9（粘性）；满载后 2/3 切走 account10；恢复后粘性跟随最新节点（未回原节点，属跟随语义） |
| REAL-02 强/软粘性漂移 | P0 | ✅（软+强粘性闭环） | Round 14 主节点 C=1 第 2 路软漂移（6.11s→4.04s）；Round 15~16 实测 `/v1/responses` 200（`deepseek-v4.1-flash` 返回非 `resp_` UUID），并由 `TestOpenAIScheduler_GatexRoutingHooks` Case 5 单测锁定 `previous_response_id` 繁忙时绝不漂移 |
| REAL-03 超长流式续租 | P0 | ✅ | 90.2s 流：5~85s `inflight/ZCARD` 恒为 1（超 LeaseTTL 60s 未误回收），完成即归零 |
| REAL-04 深度思考模型 TTFT 阈值 | P1 | ✅ | Round 15 Block 5（B-#5）：冷窗 `<10` 不切、`+500ms` 缓冲不切、2 尖峰免疫、连续 3 次 1202ms 切 `[14,14,14]`、125s 恢复 `[13,13,13]` |
| REAL-05 生图双锁顺序 | P1 | ⏳（单测已覆盖） | 预览无真实图像渠道；已在 `gatex_qos_hook_test.go` 完成双锁加/逆序释放回归单测并通过 |
| REAL-06 WS/Realtime BeforeTurn | P1 | ⏳（单测已覆盖） | 预览无真实 WS 上游；已修复 QoS 429 映射 `1013 TryAgainLater` 并完成多轮 + 429 单测 |
| REAL-07 多协议共享池 | P1 | ✅ | 3×Anthropic + 3×OpenAI 并发：两池 `inflight` 峰值各 3、6/6 200、结束双归零，无串扰 |
| FB-01 仅心跳后切换回退 | P0 | ✅ | 排队 14s 收到 `:` ping 帧后双源 503 → **回退 mock-pro 成功 200 + 完整 SSE**（日志 account13/503 → account16/200） |
| FB-02 已吐首字后禁拼接 | P0 | ✅ | `fail_after_chunks=3`：3 个内容 chunk 后收到 **`event: error` + `upstream_stream_truncated`**，0.58s 结束；无 `[DONE]`、无 `finish_reason:stop`、无拼接 |
| FB-03 三级链式回退中途失败 | P0 | ✅ | `mock-flash → [mock-pro, deepseek-v4-1-flash]`，A/B 全挂时 **200+完整SSE**（切 C 成功）；B 与 Key 槽零泄漏 |
| FB-04 备源也挂时逃生 | P1 | ✅ | 回退目标也全挂：**20ms 干净 502**，不死循环、无负扣减 |
| FB-05 排队中取消+补偿唤醒 | P1 | ✅ | 取消后 `waiting 3→2`（清理生效），两个排队者**同时**放行，结束零残留 |

### 6.3 性能与算法（PERF / SOAK）

| 用例 | 优先级 | 状态 | 说明 |
| --- | :---: | --- | --- |
| PERF-01 TTFT 额外开销基准 | P0 | ✅ | 确定性桩 20 次：`enforce` P50 412ms vs `off` P50 410ms → 准入额外开销 **≈2ms**（红线 ≤3ms） |
| PERF-02 防超卖/整数平账 | P0 | ✅ | `cm=20` 200 并发：50ms 高频采样 500 点 `max_inflight=12` 无超卖（12=20−硬预留8）；`∑min_slots=20=C_m` |
| PERF-03 波谷借用与归还 | P0 | ✅ | `hard=false` 借用峰值 **20=max_slots**（对照 hard=true 仅 12）；突发让位 8 路全 200，总并发峰值恰 20 |
| PERF-04 硬预留零排队 | P0 | ✅ | 借用死锁 12=20−8；突发 8 路全 200，`wait_p50=p95=0`，延迟≈纯执行时长 |
| PERF-05 100ms 轮询风暴 | P1 | ✅ | 300 并发 × 120s：`inflight` 稳 12、`waiting` 稳 40、Redis CPU 峰值 **47.1%**（<75%）、**零 Fail-Open 误触发**、慢日志仅 10.5ms |
| PERF-06 长流 Goroutine 审计 | P1 | ✅ | Round 15 Block 1（C-#9）：`/admin/qos/metrics` 暴露 `runtime_goroutines`；150 路长流峰值 `989`/`inflight=120`，收尾 20s 归位至 `211`（基线 `178`），内存 `94.16MiB` 无泄漏 |
| PERF-07 PG 锁竞争审计 | P1 | ✅ | 20 并发写队列 **0.3s 全成功**（20/20），`∑min_pct=100` 保持，零 5xx/死锁，PG 无锁残留 |
| PERF-08 HealthStore 队列饱和 | P1 | ⚠️ 部分 | 13003 请求 100% 成功、`waiting` 峰值 86、`ttft_samples` 0→500（滚动）；C-#9 已暴露 `health_dropped_samples`（全压测期间为 `0`），超 4096 丢弃实测仍待发包机 |
| SOAK 2h 工作日剧本 | - | ✅ | 27 窗口 / **491 请求 100% 成功**；内存 100.6→103.3 MiB（+2.7%），零错误、零计数漂移 |

### 6.4 异常混沌 / 热变更 / 多副本 / 安全（ABN / OPS / DIST / SEC）

| 用例 | 优先级 | 状态 | 说明 |
| --- | :---: | --- | --- |
| ABN-01 单 Key 防打爆 | P0 | ✅ | 3×200+3×429（Retry-After） |
| ABN-02 单队列洪峰 | P0 | ✅ | 40 路 → 5×200+35×429；28+7=35 口径 |
| ABN-03 VIP 老化防饿死 | P0 | ✅ | 普通请求 983ms 放行 |
| ABN-04 慢长流借用+高优逃生 | P0 | ✅ | 三场景：fallback 3.89s 切备源 200；fail_fast 3.01s 返 429；`hard_reserve=true` 时 Q1 直接 200、`wait_p95=0` |
| ABN-05 断连零泄漏 | P0 | ✅ | 槽位约 1s 后归 0（严格语义需 Mock） |
| ABN-06 共享节点跨模型挤兑 | P1 | ✅ | 4/4 打满时 1.24s 逃逸备源 |
| ABN-07 12s SSE 心跳 | P1 | ✅ | 12.26s 心跳帧 + 20s 超时 `event: error` 帧（Mock 驱动） |
| ABN-08 容量防抖 | P1 | ✅ | 0s 降 / 30s+ 升 |
| ABN-09 热停用队列 | P1 | ✅ | draining 平滑、新请求改走 default |
| ABN-10 Redis Fail-Open | P1 | ✅ | Round 15 Block 8 + 单测：停 Redis 下 OpenAI/Anthropic 共 15/15 全 `200`、30s 限频各 2 条、恢复零残余；单测证实 200ms 阻塞 Fail-Open 与 50ms 取消不掩盖（`docker pause` 行为见 OBS-4） |
| ABN-11 kill -9 孤儿自愈 | P2 | ✅ | 容器内 `kill -9 1` → 8s 自动恢复；孤儿活槽 3 → **T+10s 归 0**，无永久泄漏 |
| OPS-01 passthrough 热切换 | P1 | 🚫 已决策(5B) | 按 5B 方案不开放“不限并发(0)”开关，全渠道强制显式上限 1~10000，避免绕过队列隔离与打爆自建节点 |
| OPS-02 乐观锁 | P0 | ✅ | 1×200 + 1×409 GATEX_MODEL_CHANGED |
| OPS-03 覆写+队列联动 | P1 | ✅ | ∑ 恒 100% |
| OPS-04 权重热改信用清零 | P1 | ✅ | Round 15 Block 3（A-#2）：`1:9→9:1→1:9` 精确 `18:2/2:18/18:2`；`openai_advanced_scheduler_enabled=false` 自动接管；同会话逃逸 `[13,13,14...]` |
| OPS-05 紧急内网隔离剔粘性 | P1 | ✅ | 外网粘性 3/3 建立 → 开 `sensitive_hard_filter` → 同一会话 3/3 强制切回内网 |
| OPS-06 热改策略生效时延 | P1 | ✅ | 策略热改后 **1.9s 生效**（10524ms 慢请求 → 改策略 → 894ms 溢出备源），远小于 10s 窗口 |
| DIST-01 双副本防超卖/跨实例唤醒 | P0 | ✅ | 40 并发（A20+B20）：全 200，Redis 活槽峰值 **12**（=20−8 硬预留）无超卖；两侧 inflight 口径一致；**跨实例唤醒 9.53s**（3.53s 等待+6s 执行） |
| DIST-02 双副本 30s 防抖收敛 | P1 | ✅ | 扩容 20→40：T+33s B 先生效、T+36s 两侧收敛（**~3s 窗口不一致**，分布式预期）；降容 40→10 两侧 T+2s 立即一致 |
| DIST-03 双副本配置热同步 | P1 | ✅ | 从 A 侧改配置，两侧 `raw_cm` 在 **≤3s** 内同步（优于 10s 窗口） |
| DIST-04 双副本探针/指标观测 | P2 | ✅ | 两副本 `metrics` 的 cm/inflight/waiting/debounce 全部采样点一致，无重复计数 |
| SEC-01 恶意 400 隔离 | P0 | ✅ | 100 次 400：`err_ewma` 零变化（0.590→0.590 / 0.370→0.370），节点未摘除，正常用户 200 |
| SEC-02 模型名规范化 | P0 | ✅ | Round 15 Block 2 + B-#7 后复核 + Round 16 2A WS 补齐：HTTP/WS 畸形名与大小写变体严格拦截，零跨模型误回退 |
| SEC-03 RBAC 越权 | P0 | ✅ | 全部 /admin/* 被拒 |
| SEC-04 RPM 保险丝 | P1 | ✅ | 2×200+4×429，QoS 零污染 |
| SEC-05 API 边界 Fuzz | P1 | ✅ | 10 组全部规范 400/409，零 500 |

### 6.5 汇总

- 总用例：**约 70 项**（含 2 小时 SOAK 剧本）
- **✅ 已通过 64 项（91%）**（Round 1~16 累计，含 Mock 驱动补测、A/B/C 与 Round 16 防抖/WS 加固回归）
  - UI/UX 14 项中 12 项：UI-01~10、UX-02/04
  - FLOW/REAL/FB 21 项中 19 项：FLOW-01~09、FB-01~05、REAL-01/02/03/04/07
  - PERF/SOAK 9 项中 8 项：PERF-01~07、SOAK
  - ABN/OPS/DIST/SEC 26 项中 25 项：ABN-01~11、OPS-02~06、SEC-01~05、DIST-01~04
- **⚠️ 工具/极值受限 3 项**：`UX-01`（`chrome_emulate` 扩展缺陷）、`UX-03`（三档切换受扩展限制，主视口与 2232 前端单测通过）、`PERF-08`（217 QPS 与 `MaxTTFTWindowSamples=500` 及 `health_dropped_samples=0` 已验，4096 丢弃待高压）
- **🚫 按产品决策关闭 1 项**：`OPS-01`（已按 5B 方案定案不开放供应商 `0` 并发直通开关）
- **⏳ 线上渠道暂缺 2 项**：`REAL-05`、`REAL-06`（预览无真实图像/WS 渠道，**Round 15~16 已补齐 Handler 双锁、WS 429 与 WS 大小写全套单元测试**）
- **❌ 失败 0 项**：全部缺陷已清零。

---

## 七、QoS 槽位泄漏 —— **已结案：测试桩缺陷导致的假阳性（后端无缺陷）**

### 结案判定（2026-12-03 复验通过）

> **结论：后端的 QoS 槽位释放逻辑无缺陷。** 本节现象由测试桩 `scripts/gatex/mock_llm.py` 的 HTTP/1.1 SSE 响应缺陷引起：旧桩声明 `Connection: keep-alive`、既不发 `Content-Length`/`Transfer-Encoding: chunked`，也不在 `[DONE]` 或注入断流后关闭连接，导致网关侧 `for scanner.Scan()` 一直等不到上游 EOF、请求长时间悬挂，`defer userReleaseFunc()` 迟迟不执行 → 表现为 `inflight` 只增不减。

修桩（`Connection: close` + `self.close_connection = True`）并重新部署后实测（详见 §八）：

| 复验项 | 方法 | 结果 |
| --- | --- | --- |
| 主用 503 → 同模型备源兜底（5 次） | 慢桩 `status=503`，连续流式调用 | 5 次全部 `200`，`inflight` **恒为 0**，无累积 ✅ |
| 请求进行中槽位占用 | `mock-pro` 拉长到 6s，每 0.5s 采样 | `0 → 1 → 1 → … → 0`，请求结束即归还 ✅ |
| 同规格请求耗时 | 主用正常 200 | 正常结束，无悬挂 ✅ |

因此本节原「P1 高」定级 **撤销**，不再作为待修缺陷；保留本节作为「测试基础设施缺陷」的复盘记录。

### 现象（实测复现，2026-12-03）
- 拓扑：`mock-flash` 主用=慢桩（18091）+ 同模型备源=快桩（18090）。
- 慢主用持续返回 `503` 时，每次「主用失败 → 重试/兜底到同模型备源成功」的请求，`mock-flash.inflight_total` **净 +1 且不随请求完成归还**（实测 `5 → 6 → 7`，逐次递增）。
- **对照**：主用正常 200 的 3 次调用，inflight 稳定（6 → 5 → 5 → 5，净 0）——成功路径无泄漏。
- 泄漏槽位仅靠 `LeaseTTL=60s` 租约过期缓慢回收（采样 25s 仅回收 2 个），**故障期间会快速打满模型并发池**（cm=50 约 50 次 503 即满），后续请求被排队/拒载；上游恢复后也需最多 60s 才逐步清理。

### 严重性与影响
- **P1（高）**：上游持续故障 + 存在同模型备源时，每个失败重试请求泄漏 1 槽 → 模型池被打满 → 级联拒载；恢复滞后（60s）。
- 影响面：所有「主用上游错误后同模型备源兜底」场景（与队列 `overflow_mode=fallback` 无关，是调度/重试路径的槽位归还问题）。

### 最终根因（已确认）
- **测试桩缺陷（非产品缺陷）**：`scripts/gatex/mock_llm.py` 旧版 SSE 响应使用 `HTTP/1.1` + `Connection: keep-alive`，且未设置 `Content-Length`/`Transfer-Encoding: chunked`，正常结束与 `fail_after_chunks` 注入断流后都**没有关闭连接**，客户端（网关）永远等不到 EOF。
- 网关流式透传 `internal/service/openai_gateway_chat_completions_raw.go` 的 `for scanner.Scan()` 以「读到 EOF」作为结束条件（这是正确设计：需完整读取上游以补全 usage 计费），因此请求悬挂 → `defer userReleaseFunc()` 延迟执行 → `inflight` 长时间不归还。
- 同一根因也解释了 **FLOW-07 未触发**（TTFT 样本因请求未正常收尾而未落库）与 **FB-02 无 SSE error 帧**（断流未被识别为「上游截断」）。
- **代码侧修复**：`mock_llm.py` SSE 改为 `Connection: close` + `self.close_connection = True`（正常结束与断流分支均生效）。**后端 QoS 释放逻辑无需改动。**

### 对后续用例的阻塞影响（**已解除**）

> 修桩并复验通过后，`mock-flash` 池可正常用于兜底类断言（FLOW-07/FLOW-08/FB-01 等），无需再规避。以下为当时的历史记录。

- **受影响池**：`mock-flash` 模型池（及其上所有「主用 503 → 兜底」类用例：FLOW-07 慢响应、FLOW-08 兜底复核、FB-01 心跳后回退）在缺陷修复前**残留 inflight 会叠加**（每次 503 兜底 +1，60s 才回收），断言会被污染。
- **规避策略（本轮采用）**：为后续确定性用例发布独立模型（`mock-pro` 用快桩 18090、`mock-slow` 用慢桩 18091），与泄漏池 `mock-flash` 隔离；泄漏修复前不再对 `mock-flash` 做兜底类断言。
- **修复后回归**：修复 handler 槽位释放后，用第 7 节复现步骤验证 `inflight` 不再 +1。

### 复现方式（可固化 regression）
1. 部署 Mock 桩（18090 快 / 18091 慢，见测试计划 8.18）。
2. `mock-flash` 主用指向慢桩、备源指向快桩（同上游名）。
3. 慢桩 `POST /ctrl {"status":503}`。
4. 连续调用 `mock-flash`（流式），每次观察 `GET /admin/qos/metrics` 的 `inflight_total` 单调 +1。

---

## 八、缺陷修复部署与三项复验（2026-12-03）

### 8.1 部署内容

| 项目 | 内容 |
| --- | --- |
| 后端二进制 | 本地交叉编译 `linux/amd64`：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build **-tags embed** -trimpath -ldflags "-s -w" ./cmd/server`，md5 `9993d04786f0757cc772fcf4f7b5d5aa` |
| ⚠️ 部署要点 | ① **必须带 `-tags embed`**：`internal/web/embed_on.go` 受 `//go:build embed` 约束，漏加 tag 会编成 `embed_off` 版 → 前端不嵌入、`/` 与 `/console/` 全 404（首轮已踩坑并修正）；② 服务器只有 `docker-compose`（v2.24.1），**无 `docker compose` 子命令**；③ Go 交叉编译需保留默认 `GOPATH`（模块缓存 3.4G 在 `~/go`）+ `GOPROXY=off`，仅重定向 `GOCACHE` 到可写目录 |
| 镜像 | 服务器 `docker build -f Dockerfile.runtime -t gatex-preview:local .` → `150fbf5f9bc7`，`docker-compose up -d --force-recreate gatex-app` 重建 |
| 容器校验 | 最终镜像 `f44200fefb6b`（先 `150fbf5f9bc7` 为无前端版，已重建）；`docker inspect` Image 匹配；容器内 `/app/sub2api` md5 与宿主一致；`/health` = 200 |
| Mock 桩 | `mock_llm.py` 新版（`Connection: close` + `self.close_connection = True`）替换 `/opt/aistack/gatex-preview/mock-llm/`，`systemctl restart gatex-mock-llm gatex-mock-llm-slow` |
| 备份 | `sub2api.bak-20261203-172050` / `mock_llm.py.bak-20261203-172050` / 镜像 `gatex-preview:local.bak-20261203-172050` |

### 8.2 桩层验证（绕开网关，直接压桩）

| 场景 | 结果 |
| --- | --- |
| 正常流式（`ttft=20ms`, `duration=50ms`） | 0.065s 干净结束，含 `data: [DONE]` ✅（旧桩会悬挂） |
| 注入断流（`fail_after_chunks=3`） | 0.035s 结束，3 个 content chunk，无 `[DONE]`/无 `finish_reason:stop` ✅ |

### 8.3 经网关的三项复验

**① QoS 槽位泄漏（原 §七）—— 无泄漏**

| 步骤 | 观测 |
| --- | --- |
| 基线 | `mock-flash.inflight_total = 0` |
| 慢主用 `status=503`，连续 5 次流式调用 | 5×HTTP 200（自动兜底备源），`inflight` **每次均为 0** |
| 请求进行中采样（`mock-pro` 拉长 6s，每 0.5s） | `0 → 1 → 1 → 1 → 1 → 1 → 0 → 0 → 0`（结束即归还） |

**② FLOW-07 慢响应溢出 —— 生效**

| 调用 | 耗时 | 说明 |
| --- | --- | --- |
| #1 | 9.91s | 慢主用（TTFT 5000ms + duration 6000ms），TTFT 样本入库 |
| #2~#5 | **1.19~1.21s** | 自动溢出到快备源（18090，默认 120ms） |

> 阈值：`account 13`（Mock-慢主用）`ttft_p99_threshold_ms=2000`；策略 `customer-service-vip`(id=5) `ttft_p99_fallback=true`；测试 Key 临时绑定 `realtime-cs` 队列（policy 5）后生效，测毕已解绑还原至 `default`。
> 备注：半开恢复（5min 新鲜度过期后单探针回归）需跨 5 分钟窗口，列为后续补充项。

**③ FB-02 断流 SSE error 帧 —— 正确转发**

请求 `mock-pro`（单源 `18090`，无备源可切），桩注入 `fail_after_chunks=3`：

```
data: {…"delta": {"content": "Mock LLM"}…}
data: {…"delta": {"content": " upstrea"}…}
data: {…"delta": {"content": "m works."}…}
event: error
data: {"error":{"code":"upstream_stream_truncated","message":"Upstream response stream ended before completion","type":"upstream_error"}}
```

- HTTP 200、0.58s 结束（**不依赖客户端读超时**）
- 无 `[DONE]`、无 `finish_reason: stop`、无跨模型拼接 ✅
- 结论：网关已正确识别上游截断并下发 SSE error 帧

### 8.4 前端修复产物校验（二进制内嵌）

> 注意：`strings` 只识别 ASCII，**中文搜不到**；需用字节级 `grep -a`。

| 检查项 | 结果 |
| --- | --- |
| 新文案「节点故障或降容立即生效」 | `grep -a` 命中 **1** ✅ |
| 旧文案「延迟 30 秒再缩容」 | **0** ✅ |
| `common.discardChanges`（缺失键） | **0** ✅ |
| `house.form.unsavedTitle`（正确键） | 命中 **5** ✅ |

### 8.5 UI 层复验（Chrome 实机，`http://10.1.251.235:8021/platform/qos-queues`）

> 入口说明：GateX 新前端挂在**根路径 `/`**（`appHandler` 兜底 + 前端路由 `/platform/*`）；`/console/` 是上游控制台 SPA；`/gatex/*` 仅服务静态资源、缺失即 404 不 fallback。首次验证时误用 `/console/platform/...` 得到 404，已更正。

| 检查项 | 结果 |
| --- | --- |
| GateX 页面可达 | `title=并发队列 · AIStack`，侧边栏 6 大分组齐全，4 队列 / 4 KPI / 保底 100% 平衡条数据与 API 一致 ✅ |
| **P2-1 文案** | 「预设模板」页规则卡 3 实际渲染：**「3. 独占保底、波谷借用与容量防抖」+「节点故障或降容立即生效，恢复时延迟 30 秒再扩容，避免频繁波动」**；旧文案「延迟 30 秒再缩容」DOM/文本均 0 命中 ✅ |
| **P2-2 i18n 键** | 新建场景队列 → 改「队列名称」→ 取消 → 确认弹窗显示中文 **「放弃未保存的修改？」「放弃修改」「继续编辑」**；`common.discardChanges` 未出现在 DOM ✅ |
| 控制台健康 | 全程 XHR 全部 200（qos/settings、metrics、vips、routing-policies、catalog/models、queues、keys 等），无 JS Error ✅ |

### 8.6 本轮结论

1. **原 P1「QoS 槽位泄漏」撤销**：后端槽位 acquire/release 逻辑正确，问题是测试桩 SSE 缺 EOF。
2. **FLOW-07 / FB-02 由「⏳ 待执行 / ⚠️ 观察项」转为 ✅ 通过**。
3. 一并交付的修复：P2-1 文案、P2-2 i18n 键、P1-3 多跳回退释放顺序（含单测）。
4. 环境已还原：测试 Key 6 回 `default` 队列，全部模型 `inflight/waiting = 0`，`global_mode=enforce`。
5. 仍待产品/后续决策：P1-1（热变更 ≤10s 窗口提示）、P1-2（供应商「不限并发」开关）、P2-3（模型名大小写口径）。

---

## 九、第十四轮完整测试数据（Mock 驱动，2026-12-03）

> 本轮共执行 **11 条用例**，全部通过；另发现 1 项配置边界问题待评估。测试当日 `mock_llm.py` 已完成 SSE EOF 修复并部署（见 §八）。

### 9.1 QoS 算法核心（PERF）

| 用例 | 构造 | 数据 | 判定 |
| --- | --- | --- | --- |
| PERF-02 防超卖 | `cm=20`，200 并发（10×）齐射，50ms×500 点采样 | `max_inflight = 12`，**超 C_m 次数 = 0**；12 = `20 − realtime-cs.min_slots(8)`；`∑min_slots = 8+6+2+4 = 20 = C_m` | ✅ |
| PERF-03 波谷借用 | `hard_reserve=false`，Q3(default) 独占后 Q1 突发 8 路 | 借用峰值 **20 = max_slots**（对照 hard=true 仅 12）；Q1 全 200、等待 2.56s（容差 6s）；全程总峰值 **20** | ✅ |
| PERF-04 硬预留零排队 | `hard_reserve=true`，default 满压时 Q1 突发 8 路 | default 死锁 **12 = 20−8**；Q1 **8/8 全 200**；`wait_p50 = wait_p95 = 0`；延迟 5017~5028ms ≈ 纯执行 | ✅ |

### 9.2 回退与逃生链路（FLOW / FB）

| 用例 | 构造 | 数据 | 判定 |
| --- | --- | --- | --- |
| FLOW-08 跨模型回退 | `mock-flash` 双源 503，`fallback=[mock-pro]`，mock-pro 走独立桩 18092 | **200**、`returned_model='mock-pro'`、含 `[DONE]`、907ms | ✅ |
| FB-03 三级链 | `fallback=[mock-pro(prio0), deepseek-v4-1-flash(prio1)]`，A/B 全挂 | **200 + 完整 SSE**、1002ms；A/B 槽位全程 `(0,0)` **零泄漏** | ✅ |
| FB-04 全挂逃生 | A 挂 + 回退目标亦全挂 | **20ms 返回 `502 upstream_error`**，无死循环、无负扣减；恢复后 200 | ✅ |
| FB-01 心跳后回退 | 临时队列 `max_wait=20s`；4 路占槽使第 5 路排队 | 排队 **14s**（采样 `waiting=1` 持续）→ 首行 **`:` ping 帧**；t=12s 双源 503；t=15s 准入后 **回退 mock-pro 200 + `[DONE]`**；日志 `account13/503 → account16/200`；总 15.52s | ✅ |
| FB-05 取消+唤醒 | `cm=8`，占满 5 槽后 3 路排队，取消其一 | `waiting 3→2`（清理生效）；首批释放瞬间两路**同时**放行（完成时刻一致）；结束 `waiting=inflight=0` | ✅ |

### 9.3 混沌与安全（ABN / SEC / REAL）

| 用例 | 构造 | 数据 | 判定 |
| --- | --- | --- | --- |
| ABN-04 慢长流借用+逃生 | Q3 6 路长流占满；Q1 三档配置 | ①`fallback`：**3.89s → 200**（3s 超时后切备源）②`fail_fast`：**3.01s → 429 `qos_queue_timeout`**（不切备源）③`hard_reserve=true`：Q1 **直接 200**（16.63s 纯执行、该轮 `enqueued` 无增量、`wait_p50=p95=0`），Q3 借用被压至 4 槽 | ✅ |
| SEC-01 恶意 400 隔离 | 18090/18092 强制 400，发 100 次 | 100/100 = `400`；`err_ewma` **零变化**（acct15 `0.590→0.590`、acct16 `0.370→0.370`）；节点未摘除；同期 `mock-flash`(18091) **200 零影响** | ✅ |
| REAL-03 超长流续租 | `duration_ms=120000`（实际 90.2s），每 5s 采样 | 5~85s **17 个采样点 `inflight=1` 且 Redis `ZCARD=1` 恒定**（**远超 LeaseTTL=60s**）；90s 完成 `200 + [DONE]` 后归零 | ✅ |

### 9.4 本轮新发现（**已通过 B-#6 方案修复并复验关闭**）

**`C_m` 小于启用队列数时的保底超额分配**

- Round 14 复现：`capped_cm=1` 时因所有启用队列均补足 1 槽，导致 `∑min_slots = 4 > C_m = 1` 全阻塞 429。
- Round 15 闭环（B-#6）：采用保底软化分配；实测 `capped_cm=1` 下 `realtime-cs=1/1`、`default=0/1`，`default` Key6 顺利借槽返回 **`200`（1244.6ms）**；同时在 `C_m=10` 下 `default` 仍严守 `<=6`（不触碰 `realtime-cs` 的 4 槽硬预留）。

### 9.5 测试桩行为备注（避免后续误判）

| 特性 | 说明 |
| --- | --- |
| `duration_ms` 非精确定时 | 实际 ≈ `ttft + (duration_ms/16) × 12`（12 个 chunk）。构造 >12s 排队需 ≥22000；>60s 长流需 ≥80000 |
| SSE EOF | 已修复（`Connection: close` + `self.close_connection=True`）；此前缺失 EOF 曾导致槽位泄漏/FLOW-07/FB-02 三项假阳性 |
| `X-Mock-*` 头 | 网关不转发客户端自定义头，逐请求注入只能经 `/ctrl` 全局设置 |
| `/ctrl` 端口 | 快桩 18090、慢桩 18091（第三桩 18092 已停用） |

### 9.6 本轮验证方法学沉淀

1. **频采样优于单点**：防超卖必须用容器内 50ms 级 `ZCARD` 采样（`docker exec` 逐次调用约 50-80ms 开销，直接循环会低估峰值）。
2. **对照实验定位语义**：`hard_reserve` 的 12 vs 20 差异是最强证据，比单独断言更有说服力。
3. **时序对手方**：`wait_p95=0` + 「总耗时 ≈ 纯执行时长」联合判定零排队，比单看响应码可靠。
4. **日志链路闭环**：`account_id + upstream_status` 日志能把「200/502」还原成完整回退路径，避免误判。

---

## 十、第十四轮补充批次（2026-12-03 晚）

> 本批次共尝试 3 项：**2 项通过、1 项受限**。期间预览机曾完全不可达约 1h50m（ping 100% 丢包、全端口超时，本机外网正常），复联后状态完好。

### 10.1 结果汇总

| 用例 | 级别 | 结果 | 一句话结论 |
| --- | :---: | :---: | --- |
| REAL-02 强/软粘性漂移 | P0 | ✅（软漂移部分） | 主节点 C=1 占满时第 2 路立即漂移，不二次死等 |
| ABN-11 kill -9 孤儿自愈 | P2 | ✅ | 进程崩溃 8s 自愈，孤儿活槽 10s 内归零 |
| FLOW-03 四模板分布 | P0 | ⚠️ 受限 | 拓扑使"9 全维度最优"，任何模板选它都正确，无法区分模板 |
| OPS-05 紧急内网隔离剔粘性 | P1 | ✅ | 外网粘性 3/3 → 开 filter → 同一会话 3/3 切回内网 |
| OPS-04 权重热改信用清零 | P1 | ❌ **FAIL（缺陷 P1-4）** | 权重 1:9 与 9:1 均 100% 落 account 9，`smooth-weight` 未生效 |
| REAL-04 动态阈值冷启动 | P1 | ⚠️ 受限（P2-4） | 120ms 基线注入 150ms 即误切，4/5 转备源 |
| OPS-06 策略热改时延 | P1 | ✅ | 热改后 **1.9s 生效**（10524ms→894ms），远小于 10s 窗口 |
| UI-06 VIP 名单与模板闭环 | P0 | ✅ | VIP 用户列表完整；VIP Key 增删闭环（API 复核一致）；4 模板套用正确 |
| UX-01 弱网/快切竞态 | P1 | ⚠️ 受限 | `chrome_emulate` 扩展缺陷（`timezoneId` 序列化失败），无法限速 |
| UX-03 多分辨率排版 | P1 | ⚠️ 部分 | 1456×889 无横向溢出、已用 sm/md 断点；三档切换受同一缺陷阻塞 |
| REAL-01 多轮工具调用 | P0 | ✅ | 5/5 `tool_calls` 固定 account9；满载切走 2/3；恢复后跟随最新节点 |
| ABN-10 Redis Fail-Open | P1 | ❌ **FAIL（缺陷 P1-5）** | 停 Redis 期间 3/3 503（选号层依赖），未按设计 Fail-Open |
| PERF-07 PG 写锁竞争 | P1 | ✅ | 20 并发写队列 0.3s 全成功，平账保持，零死锁 |
| UI-09 全景多模型自适应 | P1 | ✅ | 13 模型：折叠 Top8 + 展开/收起闭环；矩阵 13 行 × 4 队列 |
| REAL-07 多协议共享池 | P1 | ✅ | 3+3 跨协议并发，两池 inflight 各 3，6/6 200 |
| PERF-08 HealthStore 饱和 | P1 | ⚠️ 部分 | 13003 请求 100% 成功，samples 0→500 达上限滚动；217 QPS 未压满异步队列 |

### 10.2 REAL-02 粘性软漂移

**构造**：`glm-5.3-flash` 双主用 account 9(fast, prio1) / account 10(normal, prio2)；临时把 **account 9 `concurrency` 降为 1**（模型 `cm` 由 8 → 5）；第 1 路打入占住该唯一槽，间隔 1.2s 发第 2 路。

| 观测 | 数据 |
| --- | --- |
| 第 1 路 | `200` / **6.11s** / 命中 account 9 |
| 第 2 路 | `200` / **4.04s** / 命中 **account 10** |
| 本轮节点分布 | `{9: 1, 10: 1}` |
| 判定 | 第 2 路未排队等 9（耗时反而更短），**软漂移成立** |

**未覆盖**：强粘性（`previous_response_id`）应严禁漂移，需 `/v1/responses` 链式场景，本轮未测。

**还原**：account 9 `concurrency` 回 4（`glm-5.3-flash cm` 回 8，因扩容防抖约 30s 后生效）。

### 10.3 ABN-11 崩溃后孤儿槽自愈

**关键方法学**：`docker kill <容器>` 属**显式管理操作**，Docker `unless-stopped` 重启策略**对其不生效**——实测容器 `Exited(137)` 且不自动重启（本次一度导致预览机中断，需人工 `docker start`）。模拟「进程崩溃」必须用**容器内杀 PID 1**：`docker exec -u 0 <c> kill -9 1`。

| 时间点 | 活槽位 `ZCOUNT (now,+inf)` |
| --- | --- |
| 基线 | 0 |
| 3 路长流占槽后 | 3 |
| `kill -9 1` 后容器恢复 | **healthy，用时 8s** |
| 重启瞬时 | 3（孤儿残留，符合预期） |
| **T+10s** | **0** |
| T+20~60s（6 次采样） | 持续 0，无永久泄漏 |

**读数陷阱**：`ZCARD` 会把已过期成员计入（本次`ZCARD` 恒为 3 而实际活槽已 0），必须用 `ZCOUNT key (now +inf)`。

### 10.4 FLOW-03 四模板分布（受限，已定位原因）

**两轮实测**

| 轮次 | 构造 | 结果 |
| --- | --- | --- |
| 1 | account9 `prio1` / account10 `prio2`（**跨层**） | 4 模板 **全部 8/8 命中 account 9** |
| 2 | 临时把 account10 `prio` 改为 `1`（**同层**） | 4 模板 **仍 8~10/10 全命中 account 9**；即使每请求注入独立 `user` 打断会话亲和，仍固定 9 |

| 模板 | 队列 | 分布 |
| --- | --- | --- |
| TTFT | realtime-cs(policy5) | `{9: 10}` |
| Default | rd-agent(policy1) | `{9: 10}` |
| TPOT | batch-qa(policy3) | `{9: 10}` |
| Weight | default(policy6) | `{9: 10}` |

**判定：符合设计，非缺陷。** 理由：

1. 跨层无差异正确——`Priority ASC` 是第一排序键，9 优于 10 且健康未满载，流量自然全给 9；模板差异只在同层内生效。
2. 同层仍固定 9，因 account 9 在**三个维度全面占优**（`fast` 档位、`last_used` 更新、TTFT 更低），任何模板选它都属于正确决策。

**关联缺陷**：本项的 `Weight` 模板异常已由 `OPS-04` 独立复现并登记为 **P1-4**（§三 / §10.7）。

**后续正确复测方式**：需构造**维度互斥**拓扑（A：TTFT 优 / TPOT 差；B：反之），用两个行为可控的桩做成双主用，才能观测到 `Default / TTFT / TPOT / Weight` 的排序差异。

### 10.5 本批次还原项与环境终态

| 还原项 | 结果 |
| --- | --- |
| account 9 `concurrency` | 1 → **4**（cm 回 8） |
| account 10 `priority` | 1 → **2**（原值） |
| Key6 队列绑定 | → **default** |
| 桩 `/ctrl` 覆盖 | 18090/18091 均 `reset` |
| 容器 | 崩溃演练后 `docker start` 恢复，现 **healthy** |

**终态核验**：供应商 12、4 队列 `∑min_pct=100`、`enforce`、`mock-flash/mock-pro cm=50`、全部模型 `inflight/waiting=0`、`mock-flash fallback=[]`、`mock-pro sources=[15]`、Key 数 7、两桩 `active`、`gatex-mock-llm-3` `inactive`。

### 10.6 新增方法学沉淀（补充 §9.6）

5. **管理操作 ≠ 崩溃**：验证 restart policy / 自愈能力，必须杀容器内 PID 1，而非 `docker kill/stop`。
6. **ZSET 读数分两种**：`ZCARD` = 总成员（含过期），`ZCOUNT (now,+inf)` = 活槽；判泄漏只看后者。
7. **"无差异"要能自证**：当所有模板结果相同，先检查拓扑是否让某个节点在所有排序维度上全面占优——若是，则"无差异"本身就是正确行为。

### 10.7 OPS-05 通过 / OPS-04 发现缺陷（P1）

| 用例 | 结果 | 数据 |
| --- | :---: | --- |
| OPS-05 紧急内网隔离剔粘性 | ✅ | 外网粘性 3/3 建立（固定会话全落 account 10）→ 开 `sensitive_hard_filter` → **同一会话 3/3 强制切回内网 account 9** |
| OPS-04 权重热改信用清零 | ❌ **FAIL** | 同 `priority=1`，`load_factor` 权重 `1:9` / `9:1` / 再 `1:9` 三个阶段，**均 20/20 全落 account 9**；`smooth-weight` 未按权重分流 |

**缺陷要点（P1，待研发确认）**

- **现象**：`smooth-weight`（policy 6，default 队列当前策略）在同优先级双节点下，无论 `load_factor` 比例如何，流量 100% 集中在 `account_id` 较小的节点。
- **交叉印证**：`FLOW-03` 的 `Weight` 模板同样 10/10 全落 account 9（§10.4），两条独立用例指向同一问题。
- **排除项**：`load_factor` 确已落库、`sensitive_hard_filter=false`（外网未被滤）、两节点同 `priority`、20 次**独立会话**排除粘性。
- **代码线索**：`engine.go:rankTiers` 的 `ModeWeight` 分支 `len(members)<=1` 短路；`weight_credit.go:Reserve` 的 `credits[first] -= total` 与 `sort.SliceStable` 的 `AccountID` 兜底；`stateLocked` 权重变更会清零 credits（设计正确）。需重点确认 `WeightCreditKey{GroupID, ModelCode, Tier}` **作用域是否每次请求都变化**（若变化则信用永远从 0 开始 → 恒选最小 ID），以及 `Settle` 是否真正保留跨请求扣减。
- **影响**：若确认，「多节点加权均衡」在多节点场景下退化为**单节点热点**，其余节点闲置，与设计目标不符；建议上线前修复或明确限制该模板适用范围。

### 10.8 Chrome 走查批次（UI-06 / UX-01 / UX-03）

| 用例 | 结果 | 数据 |
| --- | :---: | --- |
| UI-06 | ✅ | VIP 用户：李伟 / 智能客服部 / 2026-12-02 12:06:40；VIP Key 增删后 API `/admin/qos/vips` 与 UI 完全一致；模板「实时生产」套用后 `max_wait 10→3`、`max_pct 60→80`、`aria-pressed` 高亮，`min_pct` 受剩余额度收敛 40→20 |
| UX-01 | ⚠️ 受限 | `chrome_emulate` 全部调用失败：`EMULATION_FAILED: Failed to deserialize params.timezoneId - mandatory field missing`（扩展 v0.21.0 缺陷）；`window.resizeTo` 被浏览器阻止 |
| UX-03 | ⚠️ 部分 | 视口 1456×889：`scrollWidth == clientWidth`（0px 横向溢出）；实际使用 `sm:`/`md:` 断点、`grid-cols-*`、`flex-wrap`；1280/1440/1920 三档未能切换 |

**重要方法学纠错（已避免一次误判）**

用 JS `element.click()` 触发「取消 VIP」时，页面弹出「VIP 状态已更新」toast，但 `/admin/qos/vips` 查询 `is_vip` 仍为 `true` —— 极易误判为产品缺陷。改用**真实鼠标点击**（`chrome_click`）后 API 立即清空。

> 结论：Vue 组件的合成 `click()` 不触发其处理逻辑；验证交互必须用真实点击。该条已纳入方法学沉淀。

### 10.9 第四批：REAL-01 / ABN-10 / PERF-07（2026-12-03）

#### REAL-01 Agent 多轮工具调用 + Prompt Cache 粘性 —— ✅ 通过

**构造**：`glm-5.3-flash`（account9 fast / account10 normal），固定会话 `user=real01-agent-session-01`，带 `tools=[get_weather]`。

| 阶段 | 动作 | 结果 |
| --- | --- | --- |
| 1 | 同会话连续 5 轮 | 5/5 均 `finish_reason=tool_calls`，**全部命中 account 9**（1284~2035ms）→ 粘性保持 |
| 2 | 带 `role=tool` 结果回传 2 轮 | 均走 account 9（`length` 截断因 `max_tokens=64`，正常） |
| 3 | account9 `priority` 压到 99 | 仍全走 9 → **粘性优先于优先级**（共享节点可用时不漂移） |
| 4 | account9 `concurrency=1`，并发 3 路 | 节点 `[10, 10, 9]` → **2 路切走**（软漂移生效） |
| 5 | 恢复 `concurrency=4` 后再发 1 轮 | 仍落 account 10，**未回原节点** |

**判定**：核心「多轮缓存粘性 + 满载切走」成立；第 5 步符合「粘性绑定跟随最近成功节点」的常见语义，非缺陷。若产品要求「异常恢复回原节点」，需额外保留原始绑定字段（增强需求）。

#### ABN-10 Redis Fail-Open —— ❌ FAIL（缺陷 P1-5）

| 阶段 | 结果 |
| --- | --- |
| 基线（Redis 正常） | 2/2 `200`（1023 / 1052ms） |
| **Redis 停止** | **3/3 `503`**（6326 / 2224 / 2086ms） |
| Redis 恢复（6s healthy） | 2/2 `200`（1017 / 1060ms） |

**日志根因**：

```
openai_chat_completions.account_select_failed
  error: "dial tcp: lookup gatex-redis on 127.0.0.11:53: server misbehaving"
[Scheduler] outbox watermark read failed: dial tcp: lookup gatex-redis ...
```

失败在**选号阶段**（`SelectAccountWithScheduler` / 调度快照），QoS 的 `warnFailOpen` 尚未执行。与设计 P1#8「Redis 故障 Fail-Open」不符 → **Redis 是单点硬依赖**。

#### PERF-07 PG 写锁竞争 —— ✅ 通过

| 观测 | 数据 |
| --- | --- |
| 20 并发 `PUT /admin/qos/queues/3`（Advisory Lock 事务） | **0.3s**，`{'ok': 20}` 全部成功 |
| 5xx / 409 / 死锁 | **0 / 0 / 0** |
| `∑min_pct` | **100**（并发写后仍平账） |
| PG 锁残留 | 无（advisory 空、无长事务） |

> **排障记录（避免误判）**：首跑挂起 5 分钟，一度怀疑并发死锁；诊断发现 PG 无锁等待、网关近 5 分钟零队列请求 —— 真相是 SSH heredoc 未闭合导致挂起、脚本未落盘。改 `scp` 上传后 0.3s 完成。**结论：Advisory Lock 串行化正确，无锁竞争。**

**还原**：`rd-agent per_key_max` 回 3；account9 `concurrency` 回 4、`priority` 回 1；Redis 已恢复 healthy。

### 10.10 第五批：PERF-08 HealthStore 饱和（部分验证）

| 指标 | 数据 |
| --- | --- |
| 构造 | `mock-pro`（桩 `ttft=60ms / duration=100ms`），100 线程**流式**持续 60s |
| 总请求 / 成功率 | **13003 / 100%**（全 200） |
| 延迟 | P50 361ms / P95 1349ms / P99 1464ms |
| 实际 QPS | ≈ **217**（受 `cm=50` 与桩延迟限制，未达 500 目标） |
| 峰值 `inflight / waiting` | **60 / 86**（排队与唤醒正常） |
| `ttft_samples` | **0 → 500**，达 `MaxTTFTWindowSamples=500` 后滚动（设计行为） |

**判定**：QoS 高压下 100% 成功、排队链路正常、样本正常写入并按窗口上限滚动。但 217 QPS **未压满 `healthAsyncQueueSize=4096`**，故「异步队列饱和丢样本」未验证 → 部分验证。

**新发现（观察项）**：`HealthStore.DroppedSamples()` 已实现但**零调用点**（全仓 grep 无 API/日志引用），运维无法观测丢样本。建议在 `/admin/qos/metrics` 或 Ops 面板暴露。

**方法论纠错**：首轮误用非流式请求导致 `ttft_samples` 恒 0（`FirstTokenMs=nil` 属正确行为），易误判为「样本不写入」；改流式后正常。

**还原**：`capped_cm` 回 0、account15 `concurrency` 回 50，全局 `inflight/waiting` 归零。

### 10.11 第六批：PERF-05 通过 / PERF-06 部分

| 用例 | 结果 | 数据 |
| --- | :---: | --- |
| PERF-05 轮询风暴 | ✅ | 300 并发 × 120s：`inflight` 稳 12、`waiting` 稳 40、**Redis CPU 峰值 47.1%**（<75%）、**零 Fail-Open 误触发**、SLOWLOG 唯一 10.5ms（非 QoS 脚本） |
| PERF-06 Goroutine 审计 | ⚠️ 部分 | 200 路 45s 长流：内存 **180.4 → 180.5 MiB（+0.06%）** 无泄漏；**Goroutine 数无法获取** |

**新发现（观察项）**：`/debug/pprof/goroutine?debug=1` 返回 **SPA index.html**（`text/html`, 3049B），说明 **pprof 未真正挂载、被前端 fallback 拦截**。生产无法做 Goroutine/堆诊断。建议显式挂载 pprof（或仅测试环境开放），并至少把 `NumGoroutine`/`MemStats` 暴露到 `/admin/qos/metrics`。

**方法论备注**：PERF-05 的 2.6% 成功率是「300 并发 vs `cm=20`」的预期背压结果，判定应看「Redis CPU / Fail-Open / waiting 稳定性」而非成功率。

### 10.12 第七批：UI-09 通过（13 模型自适应）

| 视图 | 观测 | 结论 |
| --- | --- | --- |
| 拓扑（13 模型） | 横幅「已默认展示负载最高的 **8** 个模型（共 **13** 个）」+ 按钮「展开全部 13 个模型」 | 折叠阈值 `TOPOLOGY_COLLAPSE_MODELS=8` 正确 ✅ |
| 展开/收起 | 点击后横幅消失、按钮变「仅看前 8 个热点模型」 | 闭环正常 ✅ |
| 矩阵（13 模型） | **13 行 × 4 队列**，表头「对外模型与总水位」「上游供给节点」齐全 | 渲染正常 ✅ |

**还原**：临时模型 `mock-slow`(19)、`mock-fallback`(20) 已 `delisted`（已发布模型不可物理删除，仅能下架）；**网关在管模型回到 11 个**，不影响流量。

### 10.13 第八批：SOAK / UX-04 长跑（均通过）

| 用例 | 结果 | 关键数据 |
| --- | :---: | --- |
| **SOAK** 2h | ✅ | 27 窗口、**491 请求 100% 成功（零失败）**；内存 100.6 → 103.3 MiB（**+2.7%**）；非零 inflight 仅 1 次（人为配置变更所致，次窗口归零） |
| **UX-04** 挂机 | ✅ | 实际 **7.6 小时**（要求 1h）：JS heap **7MB 零增长**、数据持续刷新、零 JS 错误 |

**SOAK 内存峰值说明**：`max 221.5 MiB` 出现在 T+45~50，是我同期执行 PERF-08（cm=300、300 并发）造成的挤压，非 SOAK 自身；SOAK 自身稳定在 **88~105 MiB**。

---

## 十一、第十五轮：A/B/C 改动全量部署与端到端回归（2026-12-06）

> 本轮围绕 [routing-qos-ab-fixes-verification.md](./routing-qos-ab-fixes-verification.md) 的 A/B 组方案及评审确认的 C 组改造（**C-#9 可观测指标 / C-#10 热生效提示 / C-#11 WS 429 修复与 `REAL-05/06` 单测**，B-#7 域内保持现状，C-#8 放下一期），完成本地测试、交叉编译 `-tags embed` 部署至 `10.1.251.235:8021`，并逐项完成 8 个 Block 的端到端实测；期间在 Block 7 发现并当场修复 B-#7 目标模型饱和时的 404 漏传缺陷，随后重新编译部署并通过全量复验。

### 11.1 构建、单测与部署校验

| 阶段 | 范围与命令摘要 | 结果 |
| --- | --- | --- |
| C 组前端（C-#10） | `gatex-web` `pnpm test`（132 文件 / 2232 用例）+ `pnpm build`（含 `vue-tsc --noEmit` 与内嵌产物刷新）；上线 JS chunk 验证包含 `保存后约数秒内全局生效` | **全部通过** ✅ |
| Go 单元测试（-race） | `internal/gatex/qos/...`（`7.183s`）、`internal/gatex/httpapi/...`（`2.986s`）、`internal/gatex/routing/...`（`3.287s`）、`internal/gatex`（`3.234s`）、`internal/handler/...` 定向（`2.536s`，含 `REAL-05/06` 与新增 `TestGatexCrossModelFallback_NoAccountErrorClassification`）、`internal/service -run TestGatex`（`21.978s`，含 `TestGatexTripwire_HookMarkerTable`）及 `TestGatexAccountSlotFailOpen_StallTimeoutAndCallerDeadline`（`2.989s`） | **全部 PASS** ✅ |
| 产物与预览部署 | 最终部署镜像 `gatex-preview:local`（`fde1d994e7b1`）、linux/amd64 `-tags embed` 二进制 md5 `88950ac58f08da853c59e9566098aa0e`、`/health` 返回 `{"status":"ok"}`、`/admin/qos/metrics` 正常返回 `runtime_goroutines` 与 `health_dropped_samples` | **健康在线** ✅ |

### 11.2 Block 1~8 端到端实测总览

| Block | 对应项 | 构造要点 | 核心实测数据 | 判定 |
| --- | --- | --- | --- | :---: |
| **Block 1** | C-#9 / PERF-06 | `mock-pro` 扩容至 `effective_cm=200`（等 >30s 升容防抖），150 并发 ~11s 流式请求 | HTTP `{200: 120, 429: 30}`；峰值采样 `inflight=120 / waiting=30 / runtime_goroutines=989`（基线 `178`）；结束 20s 归位 `inflight=0 / waiting=0 / runtime_goroutines=211 / health_dropped_samples=0`，内存 `53.45→94.16 MiB`（/ 31.34 GiB） | **✅ 通过** |
| **Block 2** | A-#3 / SEC-02 | `mock-flash` 挂 `fallback_models=[mock-pro]`；分别测试合法小写名及 4 组大小写变体（OpenAI + Anthropic）；B-#7 修补后再度复跑 | 小写正例 `200`；`Mock-Flash` / `MOCK-FLASH` / `DeepSeek-V4.1-Flash` / `MINIMAX-M3-ANTHROPIC` 全直返原生 **`404`**；`mock-pro` `admitted_total delta = 0`（零回退溢出） | **✅ 通过** |
| **Block 3** | A-#2 / OPS-04 / REAL-02 | PG 强设 `openai_advanced_scheduler_enabled=false`（等 >5s 缓存）；`smooth-weight` 三阶段切换；同会话粘滞超容差逃逸；开启再关闭同区过滤验证跨区清理；`/v1/responses` 探针 | `false` 下自动走引擎：`1:9` → `{14: 18, 13: 2}`，`9:1` → `{13: 18, 14: 2}`，`1:9` → `{14: 18, 13: 2}`；超容差序列 `[13, 13, 14×18]`；跨区过滤 `[14, 14] → [13, 13, 13]`，关闭后保持 `[13]` 不反弹；`/v1/responses` 返回 `200 completed` | **✅ 通过** |
| **Block 4** | A-#4 / FLOW-03 | 双源流式入库审计 → `acct13` 流式 + `acct14` 非流式 → 清空 14 并发 10 路冷探针 → 正交拓扑（13=[TTFT 1203ms, TPOT 10.356ms], 14=[TTFT 81.644ms, TPOT 109.341ms]）跑 4 策略模板 | `health:13/14` 均写入；无样本非流式 `acct14` 不垄断（`{13: 10}`）；冷节点 10 并发仅 1 路探测（`{13: 9, 14: 1}`）；4 模板分布：TTFT `{14: 8}`、TPOT `{13: 8}`、Weight 1:3 `{14: 9, 13: 3}`、Default `{13: 7, 14: 1}` | **✅ 通过** |
| **Block 5** | B-#5 / REAL-04 / FLOW-07 | 设 `acct13 ttft_p99_threshold_ms=0`：①冷窗 `100ms×5+1000ms×4` ②`100ms×12` 后 `300ms×5` 缓冲与 `1200ms×2+100ms×1` 尖峰 ③清窗重新建立 `100ms×12` 基线后连续 3 次 `1200ms` ④恢复慢桩至 `100ms` 并静置 `125s`（>120s 新鲜度） | ① `[13]×9` 无误切；②缓冲 `[13]×5`、2 尖峰 `[13,13] [13]` 均不切；③连续 3 次 1202ms 后溢出备源 **`[14, 14, 14]`**；④静置 125s 后半开恢复 **`[13, 13, 13]`**（TTFT `[102, 102, 102]ms`） | **✅ 通过** |
| **Block 6** | B-#6 | Scene B `mock-pro capped_cm=10`：8 并发 `default`（12.1s）+ 1.5s 后突击 3 并发 `realtime-cs`；Scene A `capped_cm=1` 发 `default` 请求 | `C_m=10`：`@1.5s` `default inflight=6 / waiting=2`（4 槽硬预留纹丝不动），`@3.5s` `realtime-cs=(3,0) / default=(6,2)`；最终 `default={200: 6, 429: 2}`、`realtime-cs={200: 3}`（耗时 `12138.9~12143.2ms`，`wait≈0`）。`C_m=1`：`default` 返回 **`200`（1244.6ms）** | **✅ 通过** |
| **Block 7** | B-#7（含当轮修复） | `acct15` 设为不可调度（`mock-pro effective_cm=0`）：Scene A 配回退 `[mock-flash]`；Scene B 占满 `mock-flash(cm=1)`（Holder 7.6s）后再调 `mock-pro`；Scene C 清空回退配置后再调 `mock-pro` | 修补后全闭环：Scene A `200`（168.0ms，落 `account_id=13, model='mock-flash'`）；Scene B（`qos:{mock-flash}:inflight=1`）13.8ms 快拒返 **`429 qos_queue_timeout` + `Retry-After: 1`**（Holder 200）；Scene C 4.6ms 返 **`503 qos_no_capacity`** | **✅ 通过** |
| **Block 8** | A-#1 / ABN-10 | 预览机 `docker stop` Redis 并发 3 OpenAI + 2 Anthropic + 10 连续 OpenAI（共 15 路），核对日志节流与 `docker start` 后恢复归零；配合 `TestGatexAccountSlotFailOpen_StallTimeoutAndCallerDeadline` 覆盖 200ms 阻塞 / 50ms 取消 | 基线 `200` → 停 Redis 后 OpenAI(3)、Anthropic(2)、连续 OpenAI(10) **15/15 全 `200`**；30s 日志限频生效（`account_slot=2` 间隔 ~30.1s，`qos=2` 间隔 ~29.3s）；恢复后 `PONG`、`200`、全部模型 `inflight=0 / waiting=0` | **✅ 通过** |

### 11.3 当轮缺陷发现、根因与修补记录

1. **B-#7 目标模型饱和误返 `404 model_not_found`（已当轮闭环）**
   - **现象**：Block 7 Scene B 首跑中，`mock-pro` 因唯一账户 `acct15` 不可调度而以 `AllowZeroCapacityFallback=true` 准入后，尝试通过 `SwitchModelSlot` 非阻塞切换至已满载的 `mock-flash(C_m=1)`；网关在 14.3ms 却向客户端返回 `HTTP 404 Model "mock-pro" is not supported by any configured account in this group`。
   - **根因**：`gatexTrySwitchCrossModelFallback` 在 `SwitchModelSlot` 返回 `*service.GatexQoSError` 时直接 `continue` 吞掉了错误，`openai_chat_completions.go` 随后用原始 `mock-pro` 的选号失败原因查询 `DiagnoseModelAvailabilityForPlatform` 而误判 `404`。
   - **修复**：在 `GatexRequestSlotState`（`service/gatex_hook.go`）记录 `lastFallbackQoSErr`；`gatexTrySwitchCrossModelFallback` 保存并发拒载错误并在成功切换时清零；`classifyNoAccountErrorFromGin` 挂接 `gatexClassifyNoAccountError // GATEX-HOOK`，优先透传 QoS `429`/`503` 及 `Retry-After`（并将 `OverflowFallback=true` 的误判 `404` 兜底为 `503 qos_no_capacity`，同时保留未知/大小写不匹配模型 `404` 语义）；补齐 `TestGatexCrossModelFallback_NoAccountErrorClassification` 并同步更新 `TestGatexTripwire_HookMarkerTable` 标记数后重新部署通过。
2. **动态 TTFT P99 测试窗污染复盘与 A-#1 `docker pause` 观察**
   - Block 5 首轮未清空前序“2 尖峰免疫（1203ms×2）”历史样本即在同一 20 样本窗内发起“3 连续超标”，因 `TTFTPrevP99Ms` 取 `samples[:len-3]` 的 99 分位恰好落在前序 1203ms 尖峰上（动态阈值抬升至 `1804.5ms`），清理后建立纯净 `100ms×12` 基线复测全通过（属 P99 统计窗口正常语义）。
   - Block 8 首跑 `docker pause gatex-redis` 期间观察到 `acquire_key_slot` 按设计在 `+202ms` Fail-Open，但上游 `sub2api` `BillingCacheService` 以请求原始 `ctx` 访问黑洞 TCP（受 `redis.read_timeout_seconds=3` 与重试影响超过 8s）触发客户端 `499`，已记录为 **OBS-4** 并使用 `docker stop/start`（真实断连）+ 模拟阻塞单元测试完成 A-#1 全口径验证。

---

## 十二、第十六轮：防抖加固、WS 大小写补齐与收尾补测（2026-12-07）

> 本轮围绕用户对高并发防打爆与抖动可用性的最终评审定案（**隐患 1 防抖优化** + **1A/2A/3A/4a/5B/6 全部收口项**）完成代码修复、全量单测、重新部署与线上实测。

### 12.1 本轮工程改动与单测验证

| 事项 | 改动文件与内容 | 验证结果 |
| --- | --- | --- |
| **隐患 1：容量从 0 恢复免 30s 锁死 + 分段恢复不重置计时** | [capacity.go](../../backend/internal/gatex/qos/capacity.go)、[capacity_test.go](../../backend/internal/gatex/qos/capacity_test.go)：`!passthrough && cm == 0` 恢复立即提交；非 0 扩容期间更新 `pending = capMin(pending, target)` 且不重置 `pendingAt`，到点先提交已稳定下限 | `TestCapacityTracker_ImmediateDecreaseAnd30sUpwardDebounce` + `TestCapacityTracker_ZeroRevivalImmediateAndStagedUpwardNoReset` 全 PASS |
| **2A：WS 严格大小写拦截** | [gatex_model_grants.go](../../backend/internal/server/middleware/gatex_model_grants.go)、[openai_gateway_handler.go](../../backend/internal/handler/openai_gateway_handler.go)、[gatex_model_grants_ws_test.go](../../backend/internal/handler/gatex_model_grants_ws_test.go)：导出 `GatexBlockedExactModelCandidate` 并在 `blockedModelAllowlistCandidate` 中强制公共分组大小写精确匹配 | `TestGatexWSCaseMismatchClosesSession`（passthrough / dedicated 双模式）PASS |
| **4a-2：`previous_response_id` 强粘性单测** | [gatex_routing_hook_test.go](../../backend/internal/service/gatex_routing_hook_test.go)：`TestOpenAIScheduler_GatexRoutingHooks` 新增 Case 5（`PreviousResponseID` 绑定 Busy 账号 101 时不走引擎、不漂移至空闲 102、返回 `WaitPlan`） | `-race` PASS |
| **第 6 项代码精简 & 标记表** | [gateway_scheduling.go](../../backend/internal/service/gateway_scheduling.go) 清理 `!gatexRoutingEngineInstalled()` 块内 2 处不可达钩子；[gatex_routing.go](../../backend/internal/service/gatex_routing.go) `ctx.Err()` 及时跳出循环；同步更新 [gatex_tripwire_test.go](../../backend/internal/service/gatex_tripwire_test.go) | `./internal/gatex/...`（15 包）、`./internal/server/middleware/...`、`./internal/handler/...` 定向、`./internal/service -run TestGatex...` 全部 PASS，0 race 告警 |

### 12.2 预览机部署与 E2E 实测数据（`http://10.1.251.235:8021`）

- **部署核验**：镜像 `172aae3b08dc`，容器 `/app/sub2api` md5 `7b0d523f8842f18f6b9fd34de40b6599`，`/health` `{"status":"ok"}`，线上前端包 `/assets/index-DaauObNL.js` 验证包含 `保存后约数秒内全局生效`。

| 实测项 | 构造与过程 | 核心实测数据 | 判定 |
| --- | --- | --- | :---: |
| **Test 1A（0 恢复免锁死）** | 禁用 `acct15` 等 `mock-pro cm=0` → 启用 `acct15` | **`0 → 50` 仅用 `10.18s` 恢复放行**（1~2 轮 5s 同步即生效，无 30s 锁死）；恢复后首调 `HTTP 200`（`162.1ms`） | **✅ 通过** |
| **Test 1B（分段扩容不重置）** | `50 → 10`，`t=0` 升 `25`，`t=15s` 再升 `50` | `@2.6s cm=10 pending=True` → `@17.6s cm=10 pending=True` → **`@31.8s` 提前提交 `25`（未重置到 `15+30=45s`）** → **`@66.7s` 提交 `50`** | **✅ 通过** |
| **Test 4a-1（`C_m=1` 队列抢占）** | `mock-pro capped_cm=1`（持槽流 2.84s）；`0.45s` 入队 `default #2`，`0.85s` **后入队** `realtime-cs` | 3 路全部 `HTTP 200`；后入队的 `realtime-cs` 在 **`5.66s`（耗时 `4805.4ms`）优先出队完成**，早于先入队的 `default #2`（`8.48s` / 耗时 `8024.3ms`） | **✅ 通过** |
| **Test 4a-2（`/v1/responses`）** | `mock-flash` 与真实模型 `deepseek-v4.1-flash` 调 `/v1/responses` | 均返回 `HTTP 200 completed`（实测 `deepseek-v4.1-flash` 响应 ID 为 UUID，非 `resp_` 前缀；`previous_response_id` 强粘性由 Case 5 单测完整锁定） | **✅ 通过** |
