# GateX 路由策略与 QoS — A/B 组改动清单与回归验证指南

> **适用对象**：接手执行构建、单测、部署与端到端回归测试的测试智能体 / QA 工程师  
> **代码仓库**：`/Users/shangtao/project/git/git-dacp/aistack-github/gatex`（分支 `feature/routing-policy-qos`，当前改动位于工作区，尚未 `git commit`）  
> **关联设计文档**：`docs/gatex/design/routing-qos-tech-design.md`（见 `### 3.1 实测评审后补充的 7 项运行时契约（2026-12-05 定稿）`）  
> **前置说明**：由于当前开发机环境未安装 `go` 工具链，本次 A 组（#1–#4）与 B 组（#5–#7）代码及新增单元测试均已编写完成但**尚未运行 `go test` / `go build`**。请务必先完成第 2 节的编译、单测与工程红线校验，再部署至预览环境执行第 3 节 E2E 回归。

---

## 1. 改动总览（A 组 #1–#4 & B 组 #5–#7）

| 编号 | 原报告项 | 定稿策略 | 核心改动摘要 | 修改文件 |
| --- | --- | --- | --- | --- |
| **A-#1** | ABN-10 / P1-5 | 1A：Redis 故障 200ms 超时 + Fail-Open | 新增 `gatexAcquireAccountSlot`（200ms 超时、30s 限频告警、异常时 Fail-Open 返回 `Acquired: true` + no-op 释放；客户端主动取消时透传 `ctx.Err()` 不放行），分别接入 OpenAI 与 Anthropic/Gemini 调度器 | `backend/internal/service/gatex_routing.go`<br>`backend/internal/service/openai_gateway_scheduling.go`<br>`backend/internal/service/gateway_scheduling.go`<br>`backend/internal/service/gatex_routing_hook_test.go` |
| **A-#2** | OPS-04 / P1-4 | 软粘滞进引擎 + 引擎安装后强制启用高级调度器 | `gatexRoutingEngineInstalled()` 为真时强制返回 `defaultOpenAIAccountScheduler`（消除 `openai_advanced_scheduler_enabled="false"` 静默旁路）；软粘滞（`session_hash`）直接走 `Engine.RankCandidates` 统一评判同 Region/健康度/成本；保留强粘滞（`previous_response_id` / `DisableStickyEscape`）前置短路；当引擎返回 `CancelCrossRegionSticky` 时清理跨 Region 粘滞键 | `backend/internal/service/openai_account_scheduler.go`<br>`backend/internal/service/gateway_scheduling.go`<br>`backend/internal/service/gatex_routing.go`<br>`backend/internal/service/gatex_routing_hook_test.go` |
| **A-#3** | SEC-02 / P2-3 | 3B：严格区分模型名大小写，不匹配直返 404 | 在 `gatexProjectGroup` 之后执行 `gatexCheckExactModelCase` / `gatexExactAllowlistAllows` / `gatexExactPatternMatches`，对大小写不匹配（如 `DeepSeek-V4.1-Flash` vs `deepseek-v4.1-flash`）在进入 QoS、路由和跨模型降级之前立即返回协议原生 `404` | `backend/internal/server/middleware/gatex_model_grants.go`<br>`backend/internal/server/middleware/gatex_model_grants_test.go` |
| **A-#4** | FLOW-03 | 健康遥测与计费解耦 + 消除无指标活跃节点垄断 + 冷/陈旧探测单飞 | 将 `recordGatexRoutingUsageSuccess` 从 `addGatexRateTokens` 解耦，提前至 `RunModeSimple` 早返回与 `applyUsageBilling` 之前调用（OpenAI 侧跳过 `input.CyberBlocked`）；`rankByLatencyMetric` 将“近期活跃但无 TTFT/TPOT（`HasErrorRate=true` 且 `UpdatedAtMs` 新鲜）”的节点归入 `noMetric`（排在有实测指标的节点之后），仅对真正冷/陈旧节点通过 `ProbeLeaseManager` 申请单飞租约并透传 `out.ProbeClaimedIDs` | `backend/internal/service/gatex_hook.go`<br>`backend/internal/service/gateway_usage_billing.go`<br>`backend/internal/service/openai_gateway_usage.go`<br>`backend/internal/gatex/routing/engine.go`<br>`backend/internal/gatex/routing/engine_test.go`<br>`backend/internal/service/gatex_routing_hook_test.go` |
| **B-#5** | REAL-04 / FLOW-07 | 内置稳健动态 TTFT P99 + 2 分钟半开冷却 | `DefaultTTFTFreshnessMs = 120_000`（2m），新增 `DefaultTTFTP99MinSamples = 10`、`DefaultTTFTP99ConsecutiveBreaches = 3`、`DefaultTTFTP99DynamicRatio = 1.5`、`DefaultTTFTP99DynamicBufferMs = 500.0`；固定与动态阈值均要求尾部连续 3 次超限；动态阈值需至少 10 个基线样本（共 13 个样本）并取 `max(1.5 * PrevP99, PrevP99 + 500ms)`；无新增 UI 配置项 | `backend/internal/gatex/routing/policy.go`<br>`backend/internal/gatex/routing/ttft_p99.go`<br>`backend/internal/gatex/routing/ttft_p99_test.go`<br>`backend/internal/gatex/routing/engine_test.go` |
| **B-#6** | §9.4 / 6A | `hard_reserve` 吞满 100% `C_m` 时自动软化 | `AllocateSlots` 在 `hasNonHardReserve && sumHardReserveMin >= cm`（典型如 `C_m = 1` 取整场景）时，自动对该模型将 `HardReserve` 降级为 `false`，允许空闲槽被普通队列借用，高优队列到达时仍按 Tier 1/P1 优先回收；正常容量（`C_m >= 2` 且未吞满）保持严格硬预留；无新增 UI 配置项 | `backend/internal/gatex/qos/allocate.go`<br>`backend/internal/gatex/qos/allocate_test.go` |
| **B-#7** | OBS-1 / 7A | `C_m = 0` 允许触发已配置的跨模型降级 | `AdmitRequest` 新增 `AllowZeroCapacityFallback bool`，在两处 `zero_capacity` 分支放行进入降级；`qos_adapter.go` 仅在 `Admit` 阶段按 `policy.ModelFallbackEnabled && mv != nil && len(mv.FallbackModelCodes) > 0` 置位；`SwitchModelSlot` 目标模型严格保持 `NonBlocking = true` 防止级联雪崩 | `backend/internal/gatex/qos/admitter.go`<br>`backend/internal/gatex/qos_adapter.go`<br>`backend/internal/gatex/qos_adapter_test.go` |
| **文档** | 设计同步 | 7 项运行时契约落盘 | 在设计文档新增 `### 3.1` 完整记录上述 7 项决策与边界 | `docs/gatex/design/routing-qos-tech-design.md` |

---

## 2. 第一步：编译、单元测试、工程红线与预览部署

### 2.1 工程红线校验（必须为 0 变更）

```bash
cd /Users/shangtao/project/git/git-dacp/aistack-github/gatex

# 1. 前端与上游数据库迁移必须 0 改动（输出必须为空）
git diff --stat -- frontend/ backend/migrations/

# 2. 检查上游 Go 文件改动是否全部带有 // GATEX-HOOK 标记
git diff -- backend/internal/service/openai_gateway_scheduling.go \
            backend/internal/service/gateway_scheduling.go \
            backend/internal/service/openai_account_scheduler.go \
            backend/internal/service/gateway_usage_billing.go \
            backend/internal/service/openai_gateway_usage.go
```

> **注意**：回归完成前**不要**执行 `git commit`。

### 2.2 编译与单元测试（在具备 Go 工具链的构建机执行）

```bash
cd /Users/shangtao/project/git/git-dacp/aistack-github/gatex/backend

# 1. 全量编译检查
GOCACHE=/tmp/gatex-gocache GOPROXY=off go build ./...

# 2. 定向运行本次 A/B 组关联的全部单元测试（含竞态检测）
GOCACHE=/tmp/gatex-gocache GOPROXY=off go test -v -race -tags unit \
  ./internal/gatex \
  ./internal/gatex/routing/... \
  ./internal/gatex/qos/... \
  ./internal/server/middleware/... \
  ./internal/service/... \
  -run "TestTTFTP99|TestEvaluateTTFTP99|TestEngine_|TestAllocateSlots|TestQoSAdapter|TestGatexGrants|TestGatexRouting|TestOpenAIScheduler_Gatex|TestGatewayService_SelectAccountWithLoadAwareness_Gatex|TestGatexAccountSlotFailOpen|TestGatexTripwire"

# 3. 建议再跑一遍 gatex 相关包的完整单测，确认无回归
GOCACHE=/tmp/gatex-gocache GOPROXY=off go test -race -tags unit \
  ./internal/gatex/... ./internal/server/middleware/...
```

**通过标准**：全部编译与测试退出码为 `0`，无 `-race` 告警。如遇编译或测试失败，请直接记录精确报错行号与堆栈并反馈。

### 2.3 预览环境构建与部署注意事项

1. **必须带 `-tags embed` 编译 Linux 二进制**，否则前端静态资源缺失会导致 `/` 和 `/console/` 返回 `404`：
   ```bash
   cd backend
   GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags embed -o /tmp/gatex-server ./cmd/server
   ```
2. 预览服务器使用 **`docker-compose`**（v2.24.1），**不是** `docker compose`。
3. 部署完成后先确认 `/health`、`/console/` 返回 `200`，且现有模型（`mock-flash`、`mock-pro`、`deepseek-v4.1-flash`、`minimax-m3.1-flash`）与 4 个队列（`realtime-cs` 40/80 `hard_reserve=true`、`rd-agent` 30/60、`batch-qa` 10/30、`default` 20/100）处于就绪状态。

---

## 3. 第二步：端到端（E2E）回归测试用例

> **通用测试避坑提示（必读）**：
> - OpenAI 接口的 `GenerateSessionHash`（`openai_content_session_seed.go`）**不读取**请求体中的 JSON `"user"` 字段！构造相互独立的会话时，**必须**通过不同的 `X-Session-Id` 请求头或不同的首条 `messages[0].content` 来区分会话。
> - 验证流式 TTFT/TPOT 指标时，务必使用 `"stream": true`（非流式请求不会上报 TTFT 样本，但 A-#4 修复后仍会上报健康成功次数）。

---

### 用例 A-#1（ABN-10 / P1-5）：Redis 故障时 200ms 超时 + Fail-Open

**目标**：验证 Redis 不可达/挂起时，账户并发槽获取在 ~200ms 内超时并 Fail-Open 放行，而不是阻塞请求或误返 500/429；且客户端主动断连时不被错误放行。

**步骤**：
1. **Redis 暂停/断网场景**：
   - 在预览环境临时暂停 Redis（`docker-compose pause redis` 或通过防火墙/网络规则丢弃 Redis 端口包模拟超时）。
   - 向 `/v1/chat/completions`（OpenAI）和 `/v1/messages`（Anthropic）各发 3 个有效请求（模型如 `mock-flash`）。
2. **日志限频校验**：
   - 在 10 秒内连续发送 10 个请求，检查后端日志中的 Fail-Open 告警频率。
3. **客户端主动取消场景**：
   - 保持 Redis 不可达，发送一个设置极短客户端超时（如 `curl --max-time 0.05`）的请求。
4. **恢复 Redis**（`docker-compose unpause redis`），再发 2 个请求确认恢复正常槽位计数。

**通过标准**：
- Redis 挂起时，所有正常请求均返回 `200`，单次请求额外延迟在 `~200ms` 级别（无 30s 长挂起），响应正常返回上游内容。
- 30 秒内 Fail-Open 告警日志仅打印 1 条（不刷屏）。
- 50ms 客户端主动取消的请求不会记录为成功放行，后端正确感知 `context.Canceled` / `DeadlineExceeded`。
- 恢复 Redis 后，账号槽位正常加减无残留泄漏。

---

### 用例 A-#2（OPS-04 / P1-4）：软粘滞走引擎 + 高级调度器自动接管 + 跨 Region 粘滞清理

**目标**：验证即使数据库/配置中 `openai_advanced_scheduler_enabled="false"`，只要 GateX 路由引擎已安装，OpenAI 请求依然强制走引擎；软粘滞（`session_hash`）不再绕过引擎短路，且跨 Region 粘滞会被清理；强粘滞（`previous_response_id`）仍保持短路粘滞。

**步骤**：
1. **验证自动启用高级调度器**：
   - 确认系统设置中 `openai_advanced_scheduler_enabled` 为 `"false"`（或未开启）。
   - 发送带策略路由的模型请求（如多账号 `mock-flash`），观察路由日志/响应头确认请求经过 GateX `Engine.RankCandidates`。
2. **验证软粘滞受引擎约束 & 跨 Region 清理**：
   - 准备同一模型下 2 个账号：账号 A（Region=`cn-shanghai`，设为当前用户同 Region 或更优）与账号 B（Region=`us-west`）。
   - 先用固定 `X-Session-Id: sess-ops04-soft` 让会话粘滞到账号 B（例如先临时禁用账号 A，发 1 次请求建立粘滞，再启用账号 A）。
   - 开启同 Region 优先/跨 Region 约束后，继续携带相同 `X-Session-Id: sess-ops04-soft` 发送 3 次请求。
   - **对照实验**：使用独立会话（修改 `X-Session-Id: sess-ops04-new-1/2/3`，**不要只改 JSON `"user"`**）确认无粘滞污染。
3. **验证强粘滞保留**：
   - 使用 Responses API 携带 `previous_response_id` 发起多轮请求，确认仍绑定到原账号不被软切换打断。

**通过标准**：
- `openai_advanced_scheduler_enabled="false"` 时，路由引擎依然生效（不静默退回旧随机/轮询调度器）。
- 软粘滞请求进入引擎评估后，按同 Region / 健康度策略切回账号 A，且 Redis 中的旧跨 Region 粘滞键被删除（后续同 `X-Session-Id` 稳定命中账号 A）。
- 强粘滞（`previous_response_id`）请求依然稳定命中原绑定账号。

---

### 用例 A-#3（SEC-02 / P2-3）：模型名严格区分大小写，不匹配直返 404

**目标**：验证大小写不匹配的模型名被立即拒绝返回协议原生 `404`，不进入 QoS 排队、不触发路由、不触发跨模型降级，且无计费/歧义日志。

**步骤**：
1. 确认当前 API Key 已授权 `deepseek-v4.1-flash`（小写），且可开启跨模型降级（如 `fallback_models: ["mock-flash"]`）以验证**不会**误触发降级。
2. 分别向以下端点发送请求：
   - **正向**：`model: "deepseek-v4.1-flash"` → 预期 `200`。
   - **大小写错误（OpenAI）**：`POST /v1/chat/completions`，`model: "DeepSeek-V4.1-Flash"` → 预期 `404`。
   - **大小写错误（Anthropic）**：`POST /v1/messages`，`model: "DEEPSEEK-V4.1-FLASH"` → 预期 `404`（Anthropic 错误格式）。
   - **大小写错误（Gemini，如适用）**：路径中模型名改为大写 → 预期 `404`。
3. 检查网关日志、使用量/计费记录与 QoS 指标。

**通过标准**：
- 精确匹配返回 `200`；任意大小写不匹配均直接返回 `404`（协议原生错误体）。
- 大小写不匹配请求**不**会降级到 `mock-flash`，**不**产生上游调用、QoS 槽位占用或计费记录。

---

### 用例 A-#4（FLOW-03）：健康遥测与计费解耦 + 消除无样本节点垄断 + 单飞冷探测

**目标**：验证（1）简洁模式 / 零费率 / 计费跳过场景下仍正常上报路由健康成功；（2）有活跃请求但无 TTFT/TPOT 样本的节点（例如一直跑非流式请求）不会在延迟排序中霸占所有流量；（3）真正冷启动或陈旧节点同时涌入并发请求时，仅放行单飞探测，避免探测雪崩。

**步骤**：
1. **构造维度正交的 Mock 拓扑**：
   - 同一模型（如 `mock-flash`）下配置 2 个同成本、同 Region 账号：
     - `acc-measured`：配置固定流式延迟（如 TTFT=150ms），先发 5 次 `"stream": true` 请求使其具备新鲜 TTFT 样本。
     - `acc-nonstream`：先发 5 次 `"stream": false` 请求，使其 `HasErrorRate=true` 且 `UpdatedAtMs` 新鲜，但无 TTFT/TPOT 样本。
   - 若环境支持 `RunModeSimple`，开启后再发请求，验证健康上报依然生效。
2. **验证无样本活跃节点不垄断**：
   - 在 TTFT 优先策略下，使用不同 `X-Session-Id` 连续发送 10 次流式请求，统计落点分布。
3. **验证冷/陈旧节点单飞探测**：
   - 新增或静置超过新鲜度窗口的节点 `acc-cold`（无任何近期指标）。
   - 并发同时发出 10 个不同 `X-Session-Id` 的请求，观察有多少请求被分派去探测 `acc-cold`。

**通过标准**：
- `RunModeSimple` / 非计费路径下，成功请求后节点健康统计（`HasErrorRate` / 成功数）正常更新；被安全策略拦截（`CyberBlocked`）的请求**不**计入路由成功。
- 场景 2 中，流量优先路由到已有实测 TTFT 的 `acc-measured`，`acc-nonstream` 不会作为“冷探测节点”无限抢占流量。
- 场景 3 中，10 个并发请求仅有 **1** 个（单飞租约）打到 `acc-cold` 进行探测，其余 9 个路由至已测健康节点。

---

### 用例 B-#5（REAL-04 / FLOW-07）：稳健动态 TTFT P99 + 2 分钟半开恢复

**目标**：验证（1）基线样本不足 10 个时不触发动态降权；（2）低延迟小幅抖动（`< 500ms` 缓冲）或偶发 1–2 次毛刺不误判；（3）连续 3 次超过 `max(1.5 * PrevP99, PrevP99 + 500ms)` 后触发降权；（4）静默 2 分钟后进入半开恢复状态。

**步骤**：
1. 为 `mock-flash` 准备 2 个同成本账号：`acc-primary`（初始 TTFT=100ms）与 `acc-backup`（固定 TTFT=200ms）。
2. **阶段 1 — 基线不足不误触发**：
   - 向 `acc-primary` 发送 5 次流式请求（100ms），再注入 3 次高延迟（1000ms）。验证因基线不足 10 个，动态阈值**不**触发降权。
3. **阶段 2 — 建基线 + 小幅抖动 + 偶发 2 次毛刺**：
   - 恢复 `acc-primary` 为 100ms，发满 12 次流式请求（建立 `PrevP99 ≈ 100ms`，动态阈值 `max(150ms, 600ms) = 600ms`）。
   - 将 `acc-primary` 调至 300ms（虽然是 3x，但低于 `+500ms` 缓冲即 600ms），发 5 次流式请求 → 应**不**降权。
   - 将 `acc-primary` 调至 900ms，仅发 **2** 次请求，随后改回 100ms 发 1 次 → 应**不**降权（未满连续 3 次）。
4. **阶段 3 — 连续 3 次超限触发降权**：
   - 将 `acc-primary` 调至 900ms，连续发 **3** 次流式请求。
   - 第 4 次起发送新会话流式请求，观察流量是否切换至 `acc-backup`。
5. **阶段 4 — 2 分钟半开探测恢复**：
   - 将 `acc-primary` 延迟恢复为 100ms。
   - 等待超过 **120 秒**（2 分钟），再发新会话流式请求。

**通过标准**：
- 阶段 1 & 2 全程不触发动态降权，流量保持在 `acc-primary`。
- 阶段 3 连续 3 次超限后，后续请求切至 `acc-backup`。
- 阶段 4 满 2 分钟后，`acc-primary` 进入半开状态接受单飞探测，恢复低延迟样本后重新成为首选节点。

---

### 用例 B-#6（§9.4 / 6A）：`hard_reserve` 吞满 100% `C_m` 时自动软化，正常容量保持硬预留

**目标**：验证当 `C_m = 1` 且 `realtime-cs`（`hard_reserve=true`）因取整占满全部 `C_m` 时，普通队列（如 `default` / `rd-agent`）在空闲期可借用该槽位而不再永久 429；同时验证 `C_m >= 2`（如 `C_m = 10` 或 `20`）时，`hard_reserve=true` 依然严格保护预留槽位。

**步骤**：
1. **场景 A — `C_m = 1` 极限容量软化**：
   - 将某测试模型（如 `mock-pro`）的可用总并发调至 `C_m = 1`（例如仅保留 1 个 `concurrency=1` 的账号），确保队列配置中 `realtime-cs` 为 `hard_reserve=true`（如 40% 取整占 1 槽），且存在 `default` 队列。
   - 在 `realtime-cs` 空闲时，用 `default` 队列身份发 1 个慢请求（如延迟 2s）。
   - 在该 `default` 请求执行完毕后，用 `realtime-cs` 发请求验证可正常接入；若并发排队，`realtime-cs` 优先获得释放出的槽位。
2. **场景 B — 正常容量（`C_m = 10`）严格硬预留**：
   - 将该模型总并发恢复为 `C_m = 10`（`realtime-cs` 40% 硬预留 = 4 槽，其余队列共享 6 槽）。
   - 用 `default` / `batch-qa` 队列并发打满 7–8 个长耗时请求（超过非硬预留的 6 槽）。
   - 同时用 `realtime-cs` 队列发送请求。

**通过标准**：
- **场景 A（`C_m = 1`）**：`default` 队列在空闲时不再被永久 `429`，可以成功借用槽位返回 `200`；`realtime-cs` 队列依然优先抢占排队位。
- **场景 B（`C_m = 10`）**：普通队列最多只能拿到 6 个并发（第 7 个起排队或 429），**绝不会**侵占 `realtime-cs` 的 4 个硬预留槽位；`realtime-cs` 请求可立即拿到槽位返回 `200`。

---

### 用例 B-#7（OBS-1 / 7A）：`C_m = 0` 触发已配置的跨模型降级

**目标**：验证主模型可用容量归零（`C_m = 0`，如全部上游账号禁用/熔断）时：（1）若开启 `ModelFallbackEnabled` 且配置了 `fallback_models`，请求直接进入跨模型降级而非被 QoS 直接 503 拦截；（2）目标降级模型满载时由 `SwitchModelSlot` 保持 `NonBlocking` 保护，避免雪崩；（3）未配置 `fallback_models` 时仍返回 `503`。

**步骤**：
1. **场景 A — `C_m = 0` + 已配置 `fallback_models`**：
   - 为测试模型 `mock-pro` 配置 `ModelFallbackEnabled = true`、`fallback_models = ["mock-flash"]`（确保 `mock-flash` 正常可用）。
   - 将 `mock-pro` 下的所有上游账号全部禁用（或设为并发 0），使 `mock-pro` 的 `C_m = 0`。
   - 请求 `model: "mock-pro"`（确认当前 API Key 对 `mock-pro` 有权限）。
2. **场景 B — 目标降级模型满载保护**：
   - 保持 `mock-pro` 的 `C_m = 0`，将 `mock-flash` 的总并发设为 `1` 并用 1 个长请求占满。
   - 再向 `mock-pro` 发起 1 个并发请求，观察是否立刻按目标模型满载拒绝（而非无限阻塞排队）。
3. **场景 C — `C_m = 0` + 未配置降级模型**：
   - 清空 `mock-pro` 的 `fallback_models`（或关闭 `ModelFallbackEnabled`）。
   - 请求 `model: "mock-pro"`。

**通过标准**：
- **场景 A**：请求返回 `200`，响应头/日志显示实际由 `mock-flash` 承接，且未在 `mock-pro` 阶段被 `zero_capacity` 拦截报 `503`。
- **场景 B**：`SwitchModelSlot` 对目标模型执行非阻塞准入，不会因等待降级模型槽位而堆积阻塞连接，快速返回 429/503 过载响应。
- **场景 C**：直接返回 `503`（`zero_capacity`），与既有行为一致。

---

## 4. 测试后环境恢复检查清单

执行完第 3 节全部用例后，请逐项恢复预览环境配置，避免污染后续测试：

- [ ] Redis 已恢复正常运行（`docker-compose ps` 确认 `redis` 为 `Up`）。
- [ ] `openai_advanced_scheduler_enabled` 恢复至默认测试值。
- [ ] 所有测试账号（`mock-flash`、`mock-pro`、`deepseek-v4.1-flash`、`minimax-m3.1-flash`）的启用状态、Region、并发上限（`C_m`）及 Mock 延迟已恢复为基线值。
- [ ] `mock-pro` 的 `fallback_models` 与 `ModelFallbackEnabled` 恢复为基线配置。
- [ ] 如测试期间创建了临时 API Key 或修改了队列权重，已还原为基线配置（`realtime-cs` 40/80 `hard_reserve=true`、`rd-agent` 30/60、`batch-qa` 10/30、`default` 20/100）。
- [ ] 再次确认 `git diff --stat -- frontend/ backend/migrations/` 输出为空，且未执行 `git commit`。
