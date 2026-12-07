# GateX 调度策略与分层 QoS 全景测试计划与回归用例库

> **适用范围**：GateX `feature/routing-policy-qos`（Stage 1 调度策略与源角色 + Stage 2 分层并发队列 QoS + 并发运行全景）
> **服务对象**：外部测试模型（AI Test Agent）、QA 工程师、CI/CD 自动化回归 Pipeline
> **对应设计基线**：[routing-qos-tech-design.md](../design/routing-qos-tech-design.md)
> **优先级门禁**：
> - **P0（阻断级）**：核心前台可操作、页面指标真实齐备、正常流可跑通、零超卖/零泄漏/零越权，任一失败即阻断发布。
> - **P1（核心回归级）**：多队列借用回补、TTFT P99 溢出与半开恢复、热变更防抖、高并发 TTFT 分解与 DB/Redis 瓶颈审计。
> - **P2（混沌与极限级）**：进程 `kill -9` 孤儿自愈、多副本指标漂移评估、长时间浸泡（Soak）与大规模前端缩放极限。

---

## 零、执行总则（给测试模型 / Pipeline 的核心指令）

1. **首要原则——先验「人眼看到的东西」与「交互闭环」**：先保证页面增删改查顺畅、所有卡片/表格/抽屉/全景图数据都能真实拿到且口径一致、提示引导合理、无缺失 i18n Key 或自相矛盾文案，再跑复杂压测与混沌。
2. **使用真实 LLM 时的安全护栏**：
   - 功能与流转测试直接走真实 LLM，但务必限制 `max_tokens: 16~64`、使用短 Prompt，并给测试模型设置小额 `capped_cm`（如 `4~6`）即可自然触发排队、溢出与跨模型回退，**严禁对付费外部商业 API 直接打 300~1000 路无保护洪峰**。
   - 需要精确注入“固定 5000ms 首字延迟”、“第 3 个 token 断流”、“HTTP 500/429 连续故障”或“500 并发持续压测”的用例，在文档中已标注 `[真实 LLM + 故障代理/Mock]`，可通过轻量延迟/故障代理转发真实 LLM，或挂载本地可控 Mock LLM 完成。
3. **白盒防欺骗规则**：不能仅凭 HTTP 200 就判定通过，所有队列/调度/压测用例在结束后必须执行**第 6 节的 Redis 零残留 + PG `usage_logs` 对账 + 日志审计**。
4. **已知设计口径边界（严禁误报为 Bug）**：
   - **实时指标**（`inflight`、`waiting`、上游节点 `current_concurrency`）读自 Redis，集群多实例共享且毫秒级实时。
   - **累计指标**（`enqueued_total`、`overflow_total`、`timeout_total`、`queue_full_total`、`rejected_total`、`wait_p95_ms`）以及**平滑权重信用**（`WeightCreditTracker`）、**半开探针租约**（`ProbeLeaseManager`）存在网关进程内存中，进程重启清零、多副本之间不汇总。
   - **拒绝数统计去重口径**：后端发生排队超时或满队拒载时会同时累加 `timeout`/`queue_full` 与 `rejected`，因此前端「异常拒载」直接展示 `rejected_total`（不再与 `timeout` 相加）。
   - **关闭排队行为**：`global_mode=off`（或单模型 `qos_mode=off`）时，请求直接走上游旧的用户并发逻辑，QoS 面板中该模型 `inflight=0` 属预期行为。
   - **配额 100% 平账**：所有启用非默认队列的 `min_pct` 之和必须 `<= 100`，余量由内置 `default` 队列自动吸收（`∑min_pct == 100%`）。
   - **内网隔离绝对优先级**：`sensitive_hard_filter_enabled=true` 时，常规调度、慢响应溢出、排队超时切备源、跨模型回退全部只允许命中 `region='internal'` 节点，且强制取消跨区粘性。

---

## 一、测试前置输入清单（支持真实 LLM）

开始测试前，需由环境提供方准备好以下输入（建议固化为 `test-env.json`）：

### 1.1 被测环境与白盒观测入口

| 配置项 | 示例 / 说明 | 用途 |
| --- | --- | --- |
| `BASE_URL` | `http://10.1.251.235:8021` | 控制台 UI 与网关统一入口 |
| `ADMIN_USER` / `ADMIN_PASS` | 平台管理员账号（如 `admin@token.local`） | 操作 `/admin/*` 管理接口与全平台控制台 |
| `TEAM_ADMIN_USER` / `MEMBER_USER` | 1 个团队管理员 + 1 个普通成员账号（独立测试团队） | 测 RBAC 越权（`403`）、限额联动、普通成员视角 |
| **GateX 两步登录规范** | 1. `POST /api/v1/gatex/auth/login` → 获取 `session_token` + `memberships`<br>2. `POST /api/v1/gatex/auth/select-team`（Bearer `session_token`, `{"member_id": ...}`）→ 获取 `access_token` | 所有管理端 API 测试脚本必须按此两步鉴权 |
| `REDIS_DSN`（只读/审计） | 测试环境 Redis 连接串 | 核查 `qos:{m}:*`、`concurrency:api_key:*`、`gatex:routing:health:*` 与零泄漏 |
| `PG_DSN`（只读/审计） | 测试环境 PostgreSQL 连接串 | 核查 `usage_logs` 落库、`pg_locks` 锁等待与慢查询 |
| `GATEWAY_LOGS` / `PPROF_URL` | 容器日志查看命令 / 可选 pprof 地址 | 检查 Fail-Open 告警、Goroutine 数量与慢接口 |

### 1.2 真实 LLM 上游提供清单与连通性基线（已实测验证）

已接入并实测验证的 OpenAI 兼容真实上游网关如下（**安全规范：文档内严禁写入明文 Key，执行前通过环境变量 `${ERP_GW_API_KEY}` 注入**）：

- **网关地址（Base URL）**：`https://tokenerpgw.asiainfo.com/erp/v1`
- **认证凭证**：环境变量 `ERP_GW_API_KEY`（Bearer Token）
- **协议兼容**：OpenAI `/models` 与 `/chat/completions`（支持非流式与 `stream: true` + `stream_options.include_usage: true`，Clean `[DONE]` 结束）

#### 实测选定 4 款模型连通性与协议特征基线（实测日期：2026-12-03）

| 上游模型 ID | 测试角色 | 非流式 (`stream=false`) | 流式 (`stream=true`, `include_usage`) | 实测观测特征与测试脚本注意事项（必读） |
| --- | --- | --- | --- | --- |
| `volc/deepseek-v4-1-flash` | **主力模型 A**（平价 Flash，日常高频/队列借用主力） | HTTP `200` · 总耗时 `1266.2ms`<br>返回模型 `deepseek-v4-1-flash-261017` · `46 tokens` | HTTP `200` · 首包 `1685.3ms` / 首增量 `1729.4ms` · 总耗时 `2114.4ms`<br>`6 chunks` · `[DONE]` 正常 · `46 tokens` | 默认带 `reasoning_content`（`9 reasoning_tokens`）；请求设 `max_tokens: 32~64` 即可稳定输出 `content`。 |
| `zhipu/glm-5.3-flash` | **共享池模型 B / 跨模型第 1 跳**（平价 Flash，与模型 A 共享物理节点） | HTTP `200` · 总耗时 `1441.8ms`<br>返回模型 `glm-5.3-flash` · `33 tokens` | HTTP `200` · 首包/首增量 `937.8ms` · 总耗时 `1286.2ms`<br>`17 chunks` · `[DONE]` 正常 · `33 tokens` | **重要协议差异**：默认先输出思考过程 `reasoning_content`；若只给 `max_tokens: 16` 会把额度全耗在 `reasoning_content` 上导致 `content=""`（`finish_reason="length"`）。测试脚本须设 `max_tokens: 64~128`，或校验 `content \|\| reasoning_content` 非空。 |
| `volc/deepseek-v4-flash-0731` | **链式兜底模型 C / 跨模型第 2 跳**（平价 Flash） | HTTP `200` · 总耗时 `1643.2ms`<br>返回模型 `deepseek-v4-flash-ga-260731` · `148 tokens` | HTTP `200` · 首包/首增量 `1048.5ms` · 总耗时 `1544.5ms`<br>`19 chunks` · `[DONE]` 正常 · `106 tokens` | **重要协议差异**：即使传入 `max_tokens: 16`，非流式仍可能返回 `58 reasoning_tokens + 2`（共 `60 completion_tokens`）；单次调用控制频次。 |
| `zhipu/glm-5.3` | **标准/重型对比模型 D**（仅低频对比或长输出流式续租测试） | HTTP `200` · 总耗时 `1239.9ms`<br>返回模型 `glm-5.3` · `19 tokens` | HTTP `200` · 首包/首增量 `1139.2ms` · 总耗时 `1590.7ms`<br>`8 chunks` · `[DONE]` 正常 · `33 tokens` | 流式也会附带少量 `reasoning_content`（`14 reasoning_tokens`）；不建议用于高频压测。 |

> **基于实测基线的阈值设定提示**：
> - 上述 4 个模型真实首字耗时（TTFT）天然分布在 **`938ms ~ 1729ms`** 之间，因此常规节点 `ttft_p99_threshold_ms` 建议设为 **`3000ms ~ 5000ms`**，避免正常请求被误判慢响应；
> - **无代理技巧**：若想直接用真实 LLM 触发 `FLOW-07` 慢响应溢出，可把主用测试节点的 `ttft_p99_threshold_ms` 临时调低至 `500ms`（低于其 `938~1729ms` 自然 TTFT），即可不搭代理直接触发 P99 超限溢流。
> - **可选扩展**：如需补测 Anthropic `/v1/messages` 或 Gemini `/v1beta` 跨协议端到端（`FLOW-01` / `REAL-07`），可额外补充 1 条 Anthropic/Gemini 真实通道；对于 300~1000 路极限压测（`PERF-*`）、2 小时浸泡（`SOAK-*`）与精确半路断流（`FB-01/02`），仍建议使用本地可控 Mock LLM，避免对 `tokenerpgw` 产生高额消耗或触发上游限流。

### 1.3 建议预置的测试拓扑基线（基于以上 4 个实测模型）

- **3 个逻辑供应商节点（全部指向 `https://tokenerpgw.asiainfo.com/erp/v1`，使用 `${ERP_GW_API_KEY}`，总物理并发控制 ≤ `10`）**：
  - **`ERP-主力高速`**（对应下文 `LLM-1`）：`region=internal`, `performance_tier=fast`, `concurrency=4`, `ttft_p99_threshold_ms=4000`，映射上述 4 个上游模型；
  - **`ERP-常规同区`**（对应 `LLM-1-backup`）：`region=internal`, `performance_tier=normal`, `concurrency=2`, `ttft_p99_threshold_ms=4000`，映射 `volc/deepseek-v4-1-flash`、`zhipu/glm-5.3-flash`（用于测同区内普通 vs 高速、单节点宕机 `0s` 降容与 `30s` 恢复防抖）；
  - **`ERP-外网兜底`**（对应下文 `LLM-2`）：`region=external`, `performance_tier=normal`, `concurrency=4`, `ttft_p99_threshold_ms=5000`，映射上述 4 个上游模型（用于测排队超时切备源、慢响应溢出及内网隔离 `100%` 拦外网）。
- **4 条启用队列（`∑min_pct == 100%`）**：
  - `Q1 (realtime-test)`：`priority=1`, `min_pct=40`, `max_pct=80`, `hard_reserve=true`, `max_wait_seconds=5`, `overflow_mode=fallback`, `per_key_max=0`
  - `Q2 (agent-test)`：`priority=2`, `min_pct=30`, `max_pct=70`, `hard_reserve=false`, `max_wait_seconds=10`, `overflow_mode=fallback`, `per_key_max=2`
  - `Q3 (batch-test)`：`priority=4`, `min_pct=10`, `max_pct=90`, `hard_reserve=false`, `max_wait_seconds=8`, `overflow_mode=fail_fast`, `per_key_max=0`
  - `default`：`priority=3`, 自动吸收余量 `min_pct=20`, `max_pct=100`, `overflow_mode=retry_pool`
- **6 把测试 API Key（所属团队均配足测试额度）**：
  - `Key-Q1`（绑 Q1）、`Key-Q2-A`（绑 Q2）、`Key-Q2-B`（绑 Q2，测同队隔离）、`Key-Q3`（绑 Q3）、`Key-Default`（不绑队列）、`Key-VIP`（绑 Q2 + `is_vip=true`）、`Key-Restricted`（仅授权 `deepseek-v4-1-flash`，无 `glm-5.3-flash` 权限）。
- **4 个已发布目录模型（与预算护栏：`max_tokens=32~64`）**：
  - **`deepseek-v4-1-flash`（对应 `Model-A`）**：主用 `ERP-主力高速`（`C=4`）+ 可选 `ERP-常规同区`（`C=2`），兜底备源 `ERP-外网兜底`（`C=4`, `priority=1`），跨模型回退链 `glm-5.3-flash → deepseek-v4-flash-0731`；
  - **`glm-5.3-flash`（对应 `Model-B`）**：主用 `ERP-主力高速` + `ERP-外网兜底`（刻意与 `Model-A` **共享** `ERP-主力高速`，直测全景共享节点与跨模型挤兑）；
  - **`deepseek-v4-flash-0731`（对应 `Model-C`）**：主用 `ERP-外网兜底`（或 `ERP-主力高速`），专用于链式三级回退终点测试；
  - **`glm-5.3`（对应 `Model-D`）**：低频对比模型，仅用于长输出/不同模型对比抽检。

---

## 二、【首要门禁】前台功能操作、页面数据完备性与交互合理性验收清单

> 本节是第一优先级的验收门禁。测试模型（建议使用 Playwright MCP / 自动化脚本 + 截图人工复核）必须逐页、逐列、逐抽屉点通以下内容，并核对 API 原始返回值与前端展示是否一致。

### 2.1 逐页面操作与数据完备性核对表

#### 页面 1：模型供应商 (`/platform/providers`)
- **操作闭环**：
  - 「新增供应商」下拉选择「自建推理服务（`SelfHostedDrawer`）」与「模型厂商（`VendorDrawer`）」，完成表单提交、编辑保存、连通性测试（`ProviderTestDialog`）、启停调度开关、错误后点击「恢复调度」（`POST /admin/providers/:id/recover`）、删除校验。
  - 验证调度专属字段读写完整：`region`（内网/外网）、`performance_tier`（高速/常规）、`ttft_p99_threshold_ms`（慢响应首字阈值）、`max_data_level`（最高数据密级）、`concurrency`（并发上限，含 `0` 不限并发）。
- **数据完备性**：
  - 表格「路由属性」列准确显示 `内网`/`外网` 标签及 `高速` 标签；
  - 表格「并发」列必须实时显示 `current_concurrency / concurrency`（有请求在途时刷新页面能看到分子实时变化，不能永远显示 `0 / N`）；
  - 筛选（关键字/平台/状态/分组/来源类型）与服务端排序均能正常刷新。

#### 页面 2：模型目录 (`/platform/models`)
- **操作闭环**：
  - `CatalogModelDrawer`：新建模型 → 添加多条来源 → 将角色分别设为 `主用` 与 `兜底备源` → 填写 `备源顺序（fallback_priority）` → 在「跨模型回退顺序」添加多个已发布模型并测试上移/下移/移除 → 保存草稿 → 点「发布」/「发布更新」/「下架」。
  - `CatalogQoSDrawer`（行操作「并发配比」）：修改 `capped_cm`（模型并发上限，含 `0` 自动汇总与正整数封顶）、修改单模型 `qos_mode`（跟随全局/不启用排队/启用排队）、开启「单独设置此模型的队列配比」修改非默认队列 `min_pct`/`max_pct`，观察下方整数分配预览表 `preview_min_slots ~ preview_max_slots` 是否实时同步重算并保存生效。
  - 访问授权闭环：切换 `所有人` / `仅授权成员`，为指定成员授权模型。
- **数据完备性 & 约束拦截**：
  - 没有启用的 `主用` 来源时，页面明确提示警告且阻止发布；
  - 跨模型回退只可选其他已发布模型（选自身或未发布模型服务端报 `400 GATEX_CATALOG_FALLBACK_TARGET_INVALID`）；
  - 目录列表「来源」列显示 `可用/总数` + `含 N 备源 · M 个跨模型回退`；「并发容量 / 队列模式」列显示 `最大并发 N` 或 `不限并发` + 队列模式标签；
  - 在 `CatalogQoSDrawer` 中，健康且 `concurrency=0` 的主用源必须显示为 `counted=true`（绿色标签）且页面出现直通横幅，不应出现矛盾的灰标；
  - 并发修改冲突测试：两窗口同时编辑同一模型，后提交者触发 `409 GATEX_MODEL_CHANGED` 冲突提示框并支持「改用最新内容」。

#### 页面 3：调度策略 (`/platform/routing-policies`)
- **操作闭环**：
  - 打开 `RoutingPolicyDrawer`，按 5 张功能卡片区顺序核验：
    1. **基本信息**：名称、编码（内置不可改）、说明、「创建后立即设为全局默认」；
    2. **内网隔离（敏感保护）**：开关展开/收起说明卡片正常；
    3. **供应商筛选**：开启「VIP 高速节点筛选」后动态出现「优先匹配 / 严格排除」切换器与生效说明；
    4. **调度方式**：4 张选型卡片（`Default` / `TTFT` / `TPOT` / `Weight`）切换高亮；展开「算法微调参数」修改 `tie_epsilon_ratio`（`0<x<1`）、`stale_probe_sec`（`1..3600`）、`weight_affinity_tolerance`（`0..1000`）校验边界；
    5. **异常回退与溢出**：切换「故障自动兜底」与「慢响应自动溢出」，验证下方「去模型目录配置同模型兜底备源 →」跳转链接可用；当开启内网隔离时，展示内网隔离强制约束提示。
  - 列表操作：设为默认、启用/停用切换、编辑、删除。
- **数据完备性 & 约束拦截**：
  - 列表中「保护与增强」标签与实际配置 100% 匹配（如 `VIP 高速严格` vs `VIP 高速优先`、`内网隔离`、`慢响应溢出`、`故障兜底`）；
  - 「引用队列 / 模板」列完整列出所有引用该策略的队列与模板；
  - 停用/删除默认策略被阻止（`409 GATEX_ROUTING_DEFAULT_CANNOT_DISABLE`）；删除仍被引用的策略被阻止（`409 GATEX_ROUTING_POLICY_IN_USE`）并列出引用对象。

#### 页面 4：并发队列主页面 (`/platform/qos-queues`)
- **操作闭环**：
  - 顶部右上角 `并发排队` 开关（`enforce` ↔ `off`）：切换时弹出确认弹窗，确认后状态标签即时变化，且页面不再存在冗余的 3 态切换或新开「试运行观察」选项。
  - 页签 1「场景队列」：
    - 顶部 4 张 KPI 卡片数值与样式正常；有高负载/排队模型时自动出现黄色热点横幅并可一键跳到全景聚焦该模型；
    - 100% 配额平衡条分段宽度、百分比、颜色图例与「去模型目录调整模型并发与覆盖」链接正常；
    - `QoSQueueDrawer`：点击预设模板卡片能自动填充默认值；修改 `min_pct` 时抽屉内 100% 平衡条实时重算；选 `overflow_mode=fallback` 时下方出现指引与「去模型目录配置备源 →」链接；批量搜索/筛选团队并勾选绑定 API Key；展开「高级与参考设置」编辑单 Key 上限与 ISL/OSL/缓存命中率（命中率 ≥50% 时弹出缓存亲和提示）。
    - 编辑 `default` 队列：`code` 与 `min_pct` 禁用，列表停用/删除被阻止。
  - 页签 2「VIP 优先名单」：添加/取消自然人 VIP 用户（展示跨团队标签）、添加/取消单 API Key VIP（展示所属团队与队列）。
  - 页签 3「预设模板」：新建/编辑/删除自定义模板，验证内置模板不可改 `code`/删除，检查下方 3 张调度规则说明卡片。

#### 页面 5：并发运行全景 (`/platform/qos-queues/panorama`)
- **操作闭环**：
  - 从「并发队列」点「并发运行全景」进入，左上「← 并发队列」可正确返回，且侧边栏高亮停留在「并发队列」；
  - 视图切换器仅保留「链路拓扑图」与「队列 × 模型矩阵」（无任何原型演示按钮）；
  - 拓扑图：鼠标悬停/点击任一「业务队列」、「对外模型」或「上游节点」卡片，其余无关节点淡出、关联整条 `队列 → 模型 → 节点` 连线高亮、底部吸顶详情面板实时更新；点「只看关联链路」裁剪无关行；点「清除聚焦」或「收起」恢复；
  - 详情面板交互：点击模型详情中的队列名可切焦到队列、点击主/备上游节点可切焦到节点、点击「跨模型回退」模型可切换查看目标模型、点击跳转链接直达 `/platform/models`、`/platform/qos-queues`、`/platform/providers`；
  - 矩阵视图：搜索、勾选「仅看高负载 / 排队」、点击任意队列表头或交叉单元格可切回拓扑图并锁定聚焦；
  - 大规模自适应验证（模型 >12 个时）：页面默认自动切入「队列 × 模型矩阵」；切回拓扑图默认收拢 Top 8 热点模型（带「展开全部 N 个模型」按钮），右列仅渲染当前可见模型引用的上游节点（>10 台健康空闲节点折叠）。

#### 页面 6 & 7：关联页面闭环验证
- `/platform/users`：VIP 用户行展示皇冠 `VIP` 标签；操作菜单支持授予/取消 VIP，且与「并发队列 → VIP 优先名单」实时一致。
- `/team/member-limits`（`LimitsDialog`）：打开成员限额弹窗，检查并发上限输入框下方是否清晰显示“开启并发排队后由队列内单 Key 上限接管”的引导提示。
- `/usage` & `/platform/dashboard`：真实请求完成后，用量记录、延迟/Token 趋势与供应商统计真实可见。

---

### 2.2 页面指标真实性与一致性核对表（查漏、查假、查算错）

测试模型必须抓取接口原始 JSON，并与页面展示值逐一核对公式：

| 页面位置 | 页面指标 | 后端接口与真实字段来源 | 必验一致性断言（防“拿不到 / 算错 / 虚胖”） |
| --- | --- | --- | --- |
| 并发队列 & 全景 KPI #1 | **上游物理并发**（`cur / cap` + 健康台数） | `GET /admin/providers`（Redis 实时 `current_concurrency` + `concurrency`），按被已发布模型引用的 `account_id` 去重聚合 | 1. **禁止按模型逻辑 `effective_cm` 累加**：若 2 个模型共享 1 台 `concurrency=6` 的节点，物理上限必须显示 `6`（非 `12`）；<br>2. 含健康且 `concurrency=0` 的节点时显示 `cur / cap+` 并注明含 N 台不限并发。 |
| 并发队列 & 全景 KPI #2 | **当前排队中 / 队列实时 `在途 / 排队`** | `GET /admin/qos/metrics` → `models[].waiting_total` 与 `models[].queues[j].{inflight, waiting}` | 必须与 Redis `ZCOUNT qos:{m}:inflight` / `ZCARD qos:{m}:q:{id}:wait` 一致。 |
| 并发队列 & 全景 KPI #3 | **累计排队 / 溢出** | `GET /admin/qos/metrics` → `enqueued_total`、`overflow_total` | 仅统计本节点累计；超时切换备源后 `overflow_total` 必增 1。 |
| 并发队列 & 全景 KPI #4 | **异常拒载（本节点）** | `GET /admin/qos/metrics` → `rejected_total`（副标题含 `timeout_total`、`queue_full_total`） | **主数值必须严格等于 `∑rejected_total`，不得出现 `rejected + timeout` 重复双倍计数。** |
| 全景 · 业务队列卡 & 详情 | 队列优先级、保底/上限%、硬预留、等待秒数、溢出动作、关联策略、绑定 Key 数、单 Key 上限 | `GET /admin/qos/queues` + `GET /admin/qos/metrics` 聚合 | 队列在各模型上的折算槽位 `min_slots ~ max_slots` 之和严格满足 `∑min_slots == effective_cm`。 |
| 全景 · 对外模型卡 & 详情 | 模型 `effective_cm`、`capped_cm`、是否自定义配比、主/备源、跨模型回退、`wait_p95_ms` | `GET /admin/qos/metrics` + `GET /admin/catalog/models?status=published` | 确认 `wait_p95_ms` 在发生过真实排队放行后能正确变成非 `0` 正整数。 |
| 全景 · 上游节点卡 & 详情 | 物理 `cur / cap`、健康态、内/外网、高速/常规、慢响应阈值、`共享 N 模型`、承载模型列表 | `GET /admin/providers` + `GET /admin/catalog/models?status=published` 按 `account_id` 聚合 | 若节点挂载在 2 个已发布模型上，`共享 2 模型` 与详情清单必须准确列出主/备角色及各自 `upstream_model`。 |
| 全景 · 异常降级场景 | 上游节点接口失败时 | 人为模拟 `/admin/providers` 返回 500 | 顶部出现降级提示条（`panorama-providers-warning`），节点列表降级取目录内源信息展示，**整页不白屏、不卡死**。 |

---

### 2.3 交互体验与功能设计合理性评审标准（UX / Copy / Design Audit）

执行功能测试的同时，必须按以下 5 条设计合理性标尺进行主观 + 客观评审并记录问题：

1. **术语可读性**：界面全量禁止出现「北向 / 南向」等内部架构黑话；排队超时溢出（并发排队页）与慢响应溢出（调度策略页）的区分说明是否能让管理员一眼看懂不混淆。
2. **闭环引导是否完整**：凡是跨页依赖的配置（如队列选「排队超时切备源」→ 去「模型目录」配兜底备源；`default` 自动平账 → 去「模型目录」调单模型上限），是否有直达链接、是否能顺畅跳过去并完成配置。
3. **表单防错与未保存保护（代码审计已先发现 2 处具体待核查瑕疵）**：
   - 检查所有抽屉（`QoSQueueDrawer`、`QoSTemplateDrawer`、`CatalogQoSDrawer`、`RoutingPolicyDrawer`）修改字段后点关闭时，确认弹窗标题/正文是否为完整中文、无原始 i18n Key 泄漏（**审计预警**：当前 `QoSQueueDrawer.vue`、`QoSTemplateDrawer.vue`、`CatalogQoSDrawer.vue` 引用了 `common.discardChanges` 键，需确认运行时是否渲染出未翻译 Key 字符串！）。
   - 检查规则文案是否与后端真实行为 100% 一致（**审计预警**：当前 `qos-zh-CN.ts` 规则卡片 3 写的是“上游节点偶发抖动时延迟 30 秒再缩容”，而实际后端 `capacity.go` 是**故障/降容 0 秒立即缩容、恢复时延迟 30 秒再扩容**，须记录为高优先文案一致性缺陷）。
4. **错误可恢复性**：表单提交被服务端 `400/409` 拦截时，错误提示是否映射为通俗中文（而非英文报错或 `Request failed with status code 409`），且用户无需重填整张表单。
5. **多分辨率与长文本自适应**：在 `1280×720`、`1440×900`、`1920×1080` 下，拓扑图三列卡片、SVG 连线、底部吸顶详情、矩阵固定首列与长模型名（≥50 字符）均无文字重叠、按钮换行错位或连线漂移。

---

### 2.4 前台功能与交互用例列表

| 用例 ID | 优先级 | 场景 | 核心操作与断言 |
| --- | :---: | --- | --- |
| **UI-01** | **P0** | 权限与导航门禁 | 平台管理员 / 团队管理员 / 普通成员登录校验侧边栏可见性、直接路由访问拦截、全景页高亮「并发队列」、废弃 `/platform/routing` 不出现在菜单。 |
| **UI-02** | **P0** | 供应商全字段增改查与真实负载回显 | 创建厂商/自建节点并配置 `region`、`performance_tier`、`ttft_p99_threshold_ms`、`max_data_level`、`concurrency`；真实发起 1 路长流式请求期间刷新列表，核实 `current_concurrency` 真实变成 `1 / N`。 |
| **UI-03** | **P0** | 模型目录主/备源、三级兜底与草稿隔离 | 编辑模型主用/兜底备源/顺序/跨模型回退、发布与草稿隔离、`CatalogQoSDrawer` `capped_cm` 与单模型覆写、`409 GATEX_MODEL_CHANGED` 并发冲突提示。 |
| **UI-04** | **P0** | 调度策略 5 段抽屉、设默认与引用拦截 | 4 种选型模板、VIP 高速 `prefer_only`/`hard_filter`、内网隔离、算法参数校验、引用关系展示、`409` 拦截停用默认/删停被引用策略。 |
| **UI-05** | **P0** | 并发队列平账、开关切换与批量绑 Key | 新建队列/预设填充/100% 平衡条实时计算/批量绑 Key/停用开启；切换全局 `并发排队` 开关确认后弹窗与横幅变化；`default` 锁死校验；备源 `concurrency=0` 拦截 `409`。 |
| **UI-06** | **P0** | VIP 双维度名单与模板闭环 | 「VIP 优先名单」与 `/platform/users` 双向授权/撤销同步；模板 CRUD 与内置模板保护；`LimitsDialog` 并发接管提示校验。 |
| **UI-07** | **P0** | **并发运行全景指标真实性与零错算审计** | 在空闲与有真实流量的瞬间抓包比对 4 个后端接口与全景页面 KPI、三列卡片、矩阵单元格与底部详情，确认物理并发去重、拒载未重复叠加、无 `NaN`/空白字段。 |
| **UI-08** | **P0** | **i18n 缺失与规则文案准确性巡检** | 遍历所有抽屉的未保存弹窗、表单错误提示、状态标签与规则说明卡片，专门核查无英文 Key 原样露出的现象，验证“缩容立即 / 恢复 30s 防抖”等文案与实际行为一致。 |
| **UI-09** | **P1** | 全景大图多模型自适应（>12 模型）与局部聚焦 | 临时建满 15 个发布模型验证自动默认进矩阵、拓扑 Top 8 折叠与展开、上游 >10 折叠、「只看关联链路」、搜索及 URL `?model=` 参数直达聚焦。 |
| **UI-10** | **P1** | 跨页配置引导闭环走查 | 从队列「去模型目录配置备源 →」、平衡条「去模型目录调整模型并发与覆盖」、策略「去模型目录配置同模型兜底备源」、全景详情跳转链一路走通无死路。 |
| **UX-01** | **P1** | 弱网与快切竞态（Stale Response） | Slow 3G 限速下快速连点不同全景节点/快速连点两次「保存」，确认无旧响应覆写、无重复创建记录。 |
| **UX-02** | **P1** | 局部依赖接口故障降级 | 拦截 `/admin/providers` 返回 500，验证全景页降级横幅提示、主拓扑不崩溃；拦截 `/admin/qos/metrics` 显示重试按钮。 |
| **UX-03** | **P1** | 多分辨率 + 极值字符排版审计 | `1280px`/`1440px`/`1920px` 缩放触发 `ResizeObserver` 重绘 SVG 连线不偏位；50 字符模型名、长中文队列名无撑破溢出。 |
| **UX-04** | **P2** | 控制台长时挂机稳定性 | 全景页与队列页挂机 1 小时，核查无内存泄漏且切出页面后停止轮询。 |

---

## 三、正常业务流、真实 AI 形态与策略生效用例

> 标注说明：`[真实 LLM 直接可测]` 表示使用第 1.2 节真实模型通道直接运行；`[真实 LLM + 代理或 Mock]` 表示需要可控延迟/断流/故障注入。

### 3.1 核心流程与策略路由（`FLOW-*`）

| 用例 ID | 优先级 | 方式 | 测试场景 | 核心操作与预期断言 |
| --- | :---: | --- | --- | --- |
| **FLOW-01** | **P0** | `[真实 LLM 直接可测]` | 全协议真实模型调用与遥测落库 | 用绑队列 Key 调 OpenAI `/v1/chat/completions`（stream & non-stream）、Anthropic `/v1/messages`（stream & non-stream）、Gemini `/v1beta`（如有）；验证 HTTP 200、`usage_logs` 记录正确、调用中全景实时 `inflight=1`、结束后归 `0`。 |
| **FLOW-02** | **P0** | `[真实 LLM 直接可测]` | 上下文优先级链（Key / Queue / VIP / Policy） | 验证：未绑 Key → `default` + 全局默认策略；绑 Q1 Key → Q1 + P1；Key 单独覆写策略 → Q1 + P2；自然人 VIP 与 Key 级 VIP 任一为真即享 VIP。 |
| **FLOW-03** | **P0** | `[真实 LLM + 代理或 Mock]` | 4 种调度模板（`default`/`ttft`/`tpot`/`weight`）生效 | 节点 1（低 TTFT/慢 TPOT）、节点 2（高 TTFT/快 TPOT）、权重 `70:30`：分别绑定 4 策略各打 100 次，验证命中分布与分带容差 `0.15` 符合算法预期。 |
| **FLOW-04** | **P0** | `[真实 LLM 直接可测]` | VIP 高速通道（`false` / `prefer_only` / `hard_filter`） | `fast` 节点并发设小（如 `C=2`），`normal` 节点 `C=4`。`prefer_only` 下 VIP 先打满 `fast` 后自动降级到 `normal`；`hard_filter` 下 `fast` 满载/禁用时 VIP **绝不**落入 `normal`。 |
| **FLOW-05** | **P0** | `[真实 LLM 直接可测]` | 内网隔离 `SensitiveHardFilter` 绝对优先 | 策略开启内网隔离，模型配 `internal` 主用 + `external` 主用 + `external` 备源（也可临时把 `internal` 主用暂停调度或触发排队超时）：**正常调度、粘性绑定、慢响应溢出、排队超时溢出 4 种路径均 100% 拦截外网节点**，历史外网粘性强制断开。 |
| **FLOW-06** | **P0** | `[真实 LLM 直接可测]` | 排队超时溢出切备源（第 1 阶段） | 将 `Model-A` 主用封顶 `capped_cm=1`、`Q1 max_wait=2s`、`overflow_mode=fallback`，同时并发发 2 路真实请求（`max_tokens=64` 耗时 >3s）：第 1 路走 `LLM-1`，第 2 路等 2s 后自动溢出走 `LLM-2` 返回 200，`overflow_total=1, rejected_total=0`。 |
| **FLOW-07** | **P1** | `[真实 LLM / 代理或 Mock]` | 慢响应自动溢出 + 5m 半开单探针 + 救援 | 开启 `ttft_p99_fallback_enabled`：将主用阈值设为 `500ms`（利用真实模型 `938~1729ms` 自然 TTFT）或经延迟代理注入高首字，先避让单台慢主用；全主用慢后自动切同模型备源且不破坏粘性；备源也挂时启用慢主用救援；5 分钟窗口后放行单探测请求恢复。 |
| **FLOW-08** | **P1** | `[真实 LLM 直接可测]` | 跨模型回退 + 先释后取 + 白名单校验 | 将 `Model-A` 全部来源暂时设不可调度，配跨模型回退 `Model-B`：有 `Model-B` 权限 Key 立即释放 A 槽并切换 B 返回 200（A 槽位归 0）；无权限 `Key-Restricted` 被拦截且零槽位泄漏。 |
| **FLOW-09** | **P1** | `[真实 LLM 直接可测]` | 一键关闭排队（`off`）与先扣费限流顺序 | `global_mode` 切 `off` 2s 内生效（跳过 QoS 排队）；余额不足或触发 RPM 限流的请求在排队前直接拒载，不占 QoS 名额。 |

### 3.2 真实 AI 业务形态（`REAL-*`）与复杂流式边界（`FB-*`）

| 用例 ID | 优先级 | 方式 | 测试场景 | 怎么测 & 核心断言 |
| --- | :---: | --- | --- | --- |
| **REAL-01** | **P0** | `[真实 LLM 直接可测]` | Agent 多轮工具调用（Tool Calls + Prompt Cache 粘性） | 同一会话 ID 连续发 10 轮带 `tools` 的请求（可在第 4~5 轮临时让主节点 1 不可用/变慢）：正常轮次持续命中同一节点保留 KV Cache，异常切走时不销毁粘性绑定（若走恢复后的同区节点能回到原节点）。 |
| **REAL-02** | **P0** | `[真实 LLM 直接可测]` | 强粘性（`previous_response_id`）vs 软粘性满载漂移 | 主节点 `C=1` 被占满时：普通多轮会话第 2 路立即**软漂移**至同组空闲节点不二次死等；带 `previous_response_id` 请求严禁漂移至无状态节点。 |
| **REAL-03** | **P0** | `[真实 LLM + 长流或代理]` | 超长流式推理（> 70s~3min，跨越 `LeaseTTL=60s`） | 发起持续 >75s 的长流式生成，同时每隔 10s 检查 Redis `ZCARD qos:{m}:inflight` 与尝试占位：确认 `leaseHeartbeat` 每 20s 续租成功，第 61s 不误退槽超卖，结束后准确归零。 |
| **REAL-04** | **P1** | `[真实 LLM 直接可测]` | 带思考输出模型（Reasoning）与动态 P99 阈值冷启动误判 | 用 `zhipu/glm-5.3-flash` / `volc/deepseek-v4-1-flash` 验证：① 固定阈值配 `4000ms`（正常不溢出）vs 过小阈值误溢；② 节点阈值配 `0`（动态 `1.1×P99`）时冷启动前 10 次请求（`938~1729ms` 自然波动）是否误切备源（记录评估建议）。 |
| **REAL-05** | **P1** | `[真实 LLM 直接可测]` | 生图/媒体接口与 Chat 混合并发双锁顺序 | 若开启图像渠道，并发调 `/v1/images/generations` 与普通 Chat 共用同一 Key/模型，确认 `acquireImageGenerationSlot` 始终在 QoS 槽之后获取，无死锁、异常时反序全释放。 |
| **REAL-06** | **P1** | `[真实 LLM / WS]` | WebSocket / Realtime 多轮会话（`BeforeTurn`） | 建立 WS 连接连续 5 轮交互 + 中途空等 15s：确认每轮独立走 `TryAcquireUserSlotForAPIKey`，空闲等待期不长期霸占并发槽。 |
| **REAL-07** | **P1** | `[真实 LLM 直接可测]` | OpenAI + Anthropic 混跑共享池与遥测一致性 | 同一模型或同一物理节点被 OpenAI 与 Anthropic 端点共同调用时，`HealthStore` 统一采集双方 TTFT/TPOT/错误率且物理并发之和精确反映在全景面板。 |
| **FB-01** | **P0** | `[真实 LLM + 代理或 Mock]` | 流式「仅发过 `: ping` 心跳」后上游失败 → 跨模型回退 | 排队 >12s 触发 `: ping` 后上游返回 502：网关识别尚未写业务帧，成功释放原模型槽并切至回退模型完成整段 SSE 输出。 |
| **FB-02** | **P0** | `[真实 LLM + 代理或 Mock]` | 流式「已吐出首字」后上游半路断流 → 严禁跨模型拼接 | Model-A 吐出前 5 个 token 后中断 TCP：绝不切到 Model-B 拼接回答，正常终止错误并 100% 归还所有槽位。 |
| **FB-03** | **P0** | `[真实 LLM 直接可测]` | 三级链式回退中途满载/失败（A 挂 → B 满/不可用 → C 成功） | A 全部源不可用、回退链 `B → C` 且 B 已满载（`C=1` 被占）或停用：A 释槽 → 非阻塞试 B 失败（**不泄漏 B 与 Key 槽**）→ 切 C 成功 200，`usage_logs` 记为 C。 |
| **FB-04** | **P1** | `[真实 LLM 直接可测]` | 排队超时切备源时备源也挂掉的逃生 | `overflow_mode=fallback` 超时切入备源，但备源不可用且策略开 `model_fallback_enabled`：应平滑进入跨模型回退或返回清晰 503，不死循环、不负扣减。 |
| **FB-05** | **P1** | `[真实 LLM 直接可测]` | 客户端排队中主动取消（`AbortController`）与补偿唤醒 | `C_m=1` 占满，Req-2、Req-3 排队；500ms 后客户端主动取消 Req-2，同时 Req-1 释放：确认 `cancelWaitScript` 清理 Req-2 并触发唤醒广播，Req-3 毫秒级放行。 |

---

## 四、大并发性能、端到端 TTFT 分解与系统瓶颈审计

### 4.1 端到端 TTFT 分解测量口径

每次性能测试必须同步运行 **`global_mode=off`（基线）** 与 **`global_mode=enforce`（开启 QoS + 调度）** 对照实验，并尽量拆解 5 段耗时（P50 / P95 / P99）：

$$\text{TTFT}_{\text{端到端}} = T_{\text{第1站鉴权与限流}} + T_{\text{第2站QoS准入Lua}} + T_{\text{排队等待}} + T_{\text{第3站调度选机/健康读}} + T_{\text{上游首字}}$$

- **如何用真实 LLM 安全做并发验证**：
  - 使用**小池高频模式**（如 `C_m = 4~8`、`concurrency_clients = 20~40`、`max_tokens = 16`、持续 `60s`），总 Token 消耗可控，足以真实验证排队、借用、回补、TTFT 增量与零超卖；
  - 对于 **300~1000 并发极限压测与 2 小时浸泡**，切换到 Mock LLM 上游以避免触发外部商业限流或高额账单。

### 4.2 性能与算法压测用例（`PERF-*`）

| 用例 ID | 优先级 | 压测目标与审计重点 | 负载场景 | 量化通过红线 |
| --- | :---: | --- | --- | --- |
| **PERF-01** | **P0** | **无拥堵高并发 TTFT 额外开销基准** | `C_m=500`，300 并发持续 3 分钟（Mock 上游 TTFT=50ms）；真实 LLM 小池版：`C_m=10`，6 并发持续 60s（`off` vs `enforce` 4 套策略各跑 1 轮） | 无排队时，`enforce` 相比 `off` 网关额外 TTFT 增量：**P50 ≤ 3ms、P99 ≤ 15ms**；错误率 `0%`；压测结束 5s 后 Redis 所有槽位归零。 |
| **PERF-02** | **P0** | **防超卖 & 三步整数平账（并发竞态）** | `C_m=4`（真实 LLM）与 `C_m=20`（Mock），分别以 `5x ~ 20x` 超额并发瞬间齐射 | 任意时刻 Redis `ZCARD qos:{m}:inflight ≤ C_m`；上游侧实测最大并行请求数 `≤ C_m`；各队列 `∑min_slots == C_m`。 |
| **PERF-03** | **P0** | **波谷借用与突发归还（防“借了不还”）** | `C_m=6`（真实 LLM 可测）或 `C_m=20`（Mock）：Q3(P4, `min=10%, max=90%`) 先灌满借用；T=15s 时 Q1(P1, `min=40%, hard_reserve=false`) 突发涌入；T=45s 时 Q1 停止 | 1. 波谷期 Q3 成功借用到 `max_slots`；<br>2. Q1 突发后，Q3 每释放 1 路必由 Tier 1 立即让给 Q1，**Q1 在 `1 × 平均请求耗时（偏差 ≤ 20%）` 内拿满保底槽**；<br>3. Q1 撤退后 Q3 重新借回空槽；全程零死锁。 |
| **PERF-04** | **P0** | **硬预留 `hard_reserve=true` 零排队保护** | 同上，将 Q1 改为 `hard_reserve=true`：Q3 持续满压期间，Q1 突然发起 ≤ `min_slots` 的并发请求 | Q3 借用上限被实时死锁在 `C_m - Q1.min_slots`；Q1 请求 **`0ms` 排队直接放行**（`wait_p95_ms == 0`）。 |
| **PERF-05** | **P1** | **单热模型 100ms 轮询风暴（查 Redis 单 Shard 热点）** | 针对 `admitter.go` 每 100ms `pollTicker`：单模型 `C_m=20`，4 队列共维持 300~500 并发持续排队 2 分钟（`max_wait=30s`） | 监测 Redis CPU、`SLOWLOG` 中 `admitOrEnqueueScript` 耗时与网关 `redis unavailable, failing open` 告警：**Redis 单核 CPU < 75%，零 `AdmitTimeout(200ms)` 误触发 Fail-Open**（若超标则锁定为优化项）。 |
| **PERF-06** | **P1** | **高并发长流式 Goroutine / 内存泄漏审计** | 并发保持 500~1000 路 45s 长流式请求（触发多次 `leaseHeartbeat` 续租），停流静置 30s | 网关 Goroutine 数与堆内存回落至基线 `±5%`；`pprof/goroutine` 无卡死在 `wakeCh` 或 `leaseHeartbeat.run` 的残留协程。 |
| **PERF-07** | **P1** | **数据库瓶颈 & PG 写锁竞争审计** | 200 QPS 业务请求（持续写 `usage_logs` + 余额扣减）的同时，管理端 20 并发线程修改队列（争抢 PG Advisory Lock `0x4741544558000010` + 触发 `Reload`） | 热路径 TTFT P99 增幅 `< 10ms`（确认热路径不读 DB 配置）；20 并发修改队列零死锁/500，`∑min_pct` 恒 `100%`；`usage_logs` 零丢单、PG 连接池 `< 80%`。 |
| **PERF-08** | **P1** | **路由健康度异步上报队列饱和检测** | 500+ QPS 短请求持续 2 分钟，检查 `HealthStore`（`healthAsyncQueueSize=4096`）是否发生样本丢弃或 Redis 读取超 `100ms` 阻塞 | 无显著采样丢失导致 TTFT/TPOT 失真；Redis `gatex:routing:health:*` 正常更新。 |

---

## 五、异常混沌、热变更、多副本一致性与安全对抗

### 5.0 代码审计提前锁定的 6 大高危靶点（测试模型必打）

| 靶点编号 | 对应源码位置 | 高危隐患描述 | 对应验证用例 |
| :---: | --- | --- | --- |
| **RISK-1** | `qos/capacity.go:135-157` + `qos/service.go:240-250` | 30s 扩容防抖状态在单机内存；双副本步调不一致时，副本 A 满 30s 写入新 `cm` 后，未满 30s 的副本 B 是否会把它覆盖回旧 `cm`？ | **DIST-02** |
| **RISK-2** | `routing/ttft_p99.go:82-98` | 当供应商 `ttft_p99_threshold_ms=0` 时采用动态 `1.1 × TTFTPrevP99Ms`；冷启动初期正常延迟波动是否会误触发集体慢响应切备源？ | **REAL-04** |
| **RISK-3** | `qos/admitter.go:607-716` | 大规模等待者均以 `WakeupPollInterval=100ms` 轮询全队列 Lua，高排队深度下是否打爆 Redis 单 Shard？ | **PERF-05** |
| **RISK-4** | `qos/redis_lua.go:287-299` | 单次 Lua 最多清理 `64` 个过期排队孤儿；崩溃遗留 `>64` 孤儿时，新请求头几次是否误以为队列仍在排队或拒载？ | **ABN-11** |
| **RISK-5** | `qos/metrics.go` + `routing/weight_credit.go` + `ttft_p99.go` | 累计计数/P95、平滑权重、半开探测租约均在进程内存；多副本 LB 下刷新看板是否数值跳变、半开是否放出 `N` 倍探测流量？ | **DIST-04** |
| **RISK-6** | `gatex-web/src/i18n/qos-zh-CN.ts:386` + `QoSQueueDrawer.vue` | 文案称“延迟 30s 缩容”与后端“立即缩容、延迟 30s 恢复”不符；部分抽屉引用了缺失的 `common.discardChanges` 键。 | **UI-08** |

### 5.1 异常混沌——防「单队列被打死 / 级联雪崩」（`ABN-*`）

| 用例 ID | 优先级 | 异常场景 | 注入方式与验收红线 |
| --- | :---: | --- | --- |
| **ABN-01** | **P0** | **单失控 API Key 洪峰（防打死同队列用户）** | Q2 配 `per_key_max=2, overflow=fallback`；`Key-Q2-A` 发起 30 并发，同时 `Key-Q2-B` 正常发起 2 并发：`Key-Q2-A` 超过 2 路即返回 `429 qos_queue_timeout` + `Retry-After`（**绝不溢出到付费兜底备源**）；`Key-Q2-B` 100% 正常成功。 |
| **ABN-02** | **P0** | **单队列排队打爆至 `waitDepth`（防打死其他队列）** | `C_m=4`，Q3（`max=2`, `waitDepth=max(32, 2*max)=32`）瞬间注入 80 并发，同时 Q1 正常请求：Q3 满 32 排队后快速拒载 `429 qos_queue_full`；Q1 始终不受阻塞，保底槽正常放行。 |
| **ABN-03** | **P0** | **低优队列防饿死 + 普通用户防被 VIP 饿死** | A：Q1 持续满压，Q3(`min=10%`) 持续请求不被饿死；<br>B：同一队列内 `Key-VIP` 每秒插队，`Key-Normal`（`max_wait=10s`, 老化延迟 `AgeDelayMs=5s`）在等待满 5s 老化后晋升紧急态，100% 在超时前拿到槽放行。 |
| **ABN-04** | **P0** | **慢长流借用 + 突发高优逃生** | Q3 借用空闲槽发起长流式占用，Q1(`hard_reserve=false, max_wait=2s`) 突发请求：选 `fallback` 时 2s 后顺利切备源；选 `fail_fast` 时准确返 `429`；验证开启 `hard_reserve=true` 可彻底杜绝被长流占坑。 |
| **ABN-05** | **P0** | **流式中途客户端断连（防提前退槽超卖 & 防泄漏）** | `C_m=1`，客户端 A 发长流式请求并在吐出首字后强断 TCP，同时客户端 B 排队：上游流结束前，A 的槽位**不被 `wrapReleaseOnDone` 提前释放**（B 耐心等待不超卖）；上游结束触发 handler `defer` 释放后，B 立即放行，最终归零。 |
| **ABN-06** | **P1** | **共享物理节点跨模型挤兑** | `Model-B` 打满共享节点 `LLM-1 (4/4)`，此时用 `Model-A` 发起请求：触发粘性软漂移/快速切入 `LLM-2` 备源或返回明确错误，不出现长期挂死；全景页正确把 `LLM-1` 标红满载。 |
| **ABN-07** | **P1** | **流式长排队 12s SSE 心跳与超时帧** | 设 `max_wait=18s, C_m=1`：第 1 路占 25s，第 2 路 `stream=true` 排队；第 12s 收到 `: ping` 心跳保活，第 18s 超时收到标准 SSE `error` 帧（含 `qos_queue_timeout`）并干净关闭连接。 |
| **ABN-08** | **P1** | **节点宕机立即降容（0s）与恢复防抖（30s）** | `Model-A` 配 2 主用（`4+4=8`）：停用其一或注入持续 5xx，观察 `effective_cm` **0 秒内立刻降为 4**；重新恢复该节点，观察前 30s `debounce_pending=true` 保持 `4`，**满 30s 后恢复为 8**；全挂（`C_m=0`）时非备源队列直接返 `503 qos_no_capacity`。 |
| **ABN-09** | **P1** | **运行中热停用/迁移队列（`draining` 平滑排空）** | Q2 有请求在途与排队时停用 Q2（或改绑 Key 至 Q1）：原染色请求在 `draining` 下完整走完并精确释放；新请求即时切到新队列/默认队列；排空后 Redis 无幽灵 Key。 |
| **ABN-10** | **P1** | **Redis 故障 / 300ms 抖动 Fail-Open** | 注入 Redis 300ms 延迟或停 Redis 15s：每次请求准入最多等 `AdmitTimeout=200ms` 即 Fail-Open 放行，告警日志每 30s 限频输出；Redis 恢复后无需重启自动重建 `meta` 并恢复排队。 |
| **ABN-11** | **P2** | **网关 `kill -9` 后 `>64` 孤儿排队与在途自愈（专打靶点 RISK-4）** | 制造在途 6 路 + 排队 **100 路** 后 `kill -9` 杀掉网关，重启新进程并等待 `max_wait + 2s` 后连续发起 5 次新请求：核查超过单次 64 清理上限的孤儿是否导致头 1~2 次请求误拒，以及在途孤儿在 60s `LeaseTTL` 后是否 100% 释放。 |

### 5.2 在线热变更（`OPS-*`）、多副本（`DIST-*`）与安全对抗（`SEC-*`）

| 用例 ID | 优先级 | 场景 | 核心操作与断言 |
| --- | :---: | --- | --- |
| **OPS-01** | **P0** | **`passthrough` ↔ 有限并发热切换** | 主用 `concurrency=0`（5 路运行中）改为 `4`：立即降容生效，新并发排入等待；改回 `0`：等待 30s 防抖后恢复直通。 |
| **OPS-02** | **P0** | **模型草稿编辑隔离与乐观锁** | 已发布模型在流量运行期修改来源只保存草稿不发布，线上流量与全景零波动；双人并发保存触发 `409 GATEX_MODEL_CHANGED`。 |
| **OPS-03** | **P1** | **满载下改配比 / 迁移 Key / 单模型覆写联动** | 满压下改 `min_pct`、把 Key 从 Q2 挪至 Q1，验证无 `need_sync` 死循环；给 Model-A 开单模型覆写后，在全局新增 Q5 / 删除 Q4，核查 Model-A 覆写配额自动重平账且不出现孤儿队列 ID。 |
| **OPS-04** | **P1** | **权重热修改后信用瞬时清零** | `smooth-weight` 从 `90:10` 跑稳后热改为 `10:90`：后续流量立即按 `10:90` 分配，不被历史信用积分拖累。 |
| **OPS-05** | **P1** | **紧急开启内网隔离剔除历史外网粘性** | 粘性会话原绑在外网节点上，开启 `sensitive_hard_filter_enabled=true` 生效后，下一轮请求立即强制切回内网节点。 |
| **DIST-01** | **P0** | **双副本防超卖 & 跨实例唤醒** | 2 个网关实例共享 PG + Redis：Pod-A 占满槽、Pod-B 排队，Pod-A 释放后毫秒级跨实例唤醒 Pod-B，双实例总并发严格 `<= C_m`。 |
| **DIST-02** | **P1** | **双副本 30s 扩容防抖收敛性（专打靶点 RISK-1）** | Pod-A / Pod-B 错峰启动 2.5s；节点恢复后连续 60s 每秒抓 `HGET qos:{m}:meta cm`，核查是否出现“Pod-A 升为 8、Pod-B 又写回 4”的乒乓震荡。 |
| **DIST-03** | **P1** | **双副本配置热同步时延** | 在 Pod-A 修改队列/策略/模型发布，在 Pod-B 连续探测请求验证 Pub/Sub（≤500ms）与断开 Pub/Sub 后的 2s 轮询同步。 |
| **DIST-04** | **P2** | **双副本半开探针 & 单机指标观测评估（专打靶点 RISK-5）** | 记录 2 副本下 LB 刷新全景页的累计计数差异与半开探测并发放大情况，沉淀进发版风险评估报告。 |
| **SEC-01** | **P0** | **恶意 `400` 错误轰炸隔离** | 恶意请求持续触发上游 `HTTP 400` 100 次：节点 `err_ewma` 保持 `0`、不被摘除，正常用户零受影响。 |
| **SEC-02** | **P0** | **模型名大小写 / 空格 / Redis Hash Tag 注入** | 混合发 `deepseek-v4-pro`、`DeepSeek-V4-Pro`、` deepseek-v4-pro `，确认全部归入同一并发池；注入 `{x}:meta` 等畸形模型名安全拒载、不污染 Redis。 |
| **SEC-03** | **P0** | **越权访问、跨模型白名单逃逸与并发余额透支** | 团队管理员访问 `/admin/qos/*` 返 `403`；未授权 Model-B 的 Key 在 A→B 回退时被拦；仅够 1 次余额并发 20 次请求不产生并发透支雪崩。 |
| **SEC-04** | **P1** | **RPM/TPM 限流保险丝与 QoS 隔离** | `RPM=5` 并发发 30 次：超限 25 次在第 1 站即被 `429 GATEX_RATE_LIMITED` 拦下，不进入 QoS 排队、不累加 QoS `rejected_total`、不拉高上游错误率。 |
| **SEC-05** | **P1** | **管理 API 边界 Fuzz 校验** | 批量提交 `min_pct > max_pct`、`max_wait=0/46`、非法 `vip_fast_tier_action`、循环跨模型回退 `A→B→A`、超长字符串，全部返回 `400 / 409` 及规范 `GATEX_*`，零 `500`。 |

---

## 六、真实工作日混合流量浸泡剧本（Soak Test）与强制收尾审计

发版前建议用 Mock 或混合靶场执行 **2 小时全阶段混合剧本**：

```text
00:00 ~ 00:15 【夜间波谷】 仅 P4 批处理跑满借用 90%，P1/P2 低频心跳
00:15 ~ 00:45 【早高峰突刺】 P1 突发 5x 流量 + VIP 涌入 → 验硬预留 0 排队、非硬预留回补 <= 20%
00:45 ~ 01:15 【上游劣化】 主节点注入 TTFT 5500ms + 5% 错误 → 验慢响应溢出、粘性保留、半开探测
01:15 ~ 01:30 【共享节点挤兑】 Model-B 打满共享物理节点 → 验 Model-A 跨模型隔离与全景满载预警
01:30 ~ 01:45 【恶意冲击】 单 Key 100 并发轰炸 + 10% 流式断连 + 100 并发恶意 400
01:45 ~ 02:00 【热变更与恢复】 在线调配比、停用/恢复队列、重启 1 个副本
02:00 ~ 02:05 【静默收尾审计】 全部停流 65 秒，运行零泄漏审计脚本
```

### 每次功能 / 压测结束后的「必跑收尾审计红线」

1. **Redis 零残留审计**：
   - 全部 `qos:{m}:inflight`、`qos:{m}:q:*:inflight`、`qos:{m}:q:*:wait` 的 `ZCARD == 0`；
   - 全部 `qos:{m}:wait_exp` 的 `HLEN == 0`；
   - 测试 Key 对应的 `concurrency:api_key:{id}` 的 `ZCARD == 0`。
2. **PostgreSQL 对账与锁健康审计**：
   - `usage_logs` 成功入账条数 == 网关真实返回 200 完成的请求数（误差 `0`）；
   - `pg_stat_activity` 无残留 `idle in transaction` 长事务，无未释放 Advisory Lock `0x4741544558000010`。
3. **进程与前端资源审计**：
   - 网关 Goroutine 数与堆内存回归基线 `±5%`，日志中无未预期的 `panic` 或持续 Fail-Open；
   - 所有控制台页面在 Chrome DevTools Console 下零 `Error` / `Unhandled Promise Rejection`。

---

## 七、CI/CD 回归 Pipeline 编排与测试模型交付模板

### 7.1 四级自动化 Pipeline 编排

| 阶段 | 触发时机 | 覆盖范围 | 工具链与退出门禁 |
| --- | --- | --- | --- |
| **L0 · 代码静态与单测门禁** | 每次 Push / PR（≤ 3 min） | Go `L1~L2`（`-tags unit -race`）+ Tripwire 钩子校验；`gatex-web` `typecheck` + `lint:check` + `vitest`（含 `styleGate`）+ `build`；`git diff -- frontend/` 为空 | 任一项非 0 直接阻断合入 |
| **L1 · 功能、页面与真实 LLM 烟囱** | 合入主干 / 每次部署预览（~15 min） | `UI-01~10` + `UX-01~03` + `FLOW-01~09` + `REAL-01~07` + `FB-01~05` + `SEC-01~05` | Playwright E2E + API 套件 + 真实 LLM 最小 Token（P0 阻断，P1 告警） |
| **L2 · 压测、多副本与混沌门禁** | Nightly / 发版前（~25 min） | `PERF-01~08` + `ABN-01~11` + `OPS-01~05` + `DIST-01~04` | 双副本 Compose + k6（带 TTFT 5 段分解）+ 故障注入 + 零泄漏审计 |
| **L3 · 长时浸泡回归** | 发版候选（2 h） | 第 6 节混合剧本 + `UX-04` | 全量审计报告人工签核放行 |

### 7.2 交给其他测试模型（Agent）的标准输出报告格式

要求执行测试的模型最终必须按以下结构输出报告，避免只给“测试通过”的笼统结论：

```markdown
1. 【前台功能、页面数据与交互合理性清单】
   - 逐页（7 个页面/抽屉）操作结果 + 截图/DOM 证据
   - 页面指标与后端 API 原始 JSON 逐项比对表（标注是否出现 NaN / 错算 / 数据缺失）
   - 交互体验与文案合理性发现（含术语、引导闭环、错误提示、响应式对齐）
2. 【正常流 & 真实 AI 场景覆盖结果】
   - 用例 ID / 使用渠道（真实 LLM / 代理 / Mock）/ 实测结果 / usage_logs 落库核对
3. 【大并发性能 & TTFT 分解报告】
   - off vs enforce 5 段 TTFT 耗时对比表（P50 / P95 / P99）
   - 借用回补收敛时间实测 vs 理论偏差（%）
   - Redis 耗时 / PG 锁等待 / Goroutine & 内存曲线
4. 【异常混沌 & 6 大高危靶点验证结论】
   - 逐条列出 ABN-* / OPS-* / DIST-* / SEC-* 与 RISK-1~6 验证实锤结果
5. 【收尾零泄漏审计证据】
   - Redis Key 基数扫描输出 + PG usage_logs 对账差值 + 缺陷分级清单（P0/P1/P2）
```

---

## 八、实测执行记录（预览环境 `10.1.251.235:8021` · 持续更新）

> 以下为真实环境执行结果，随测试推进持续追加；凭证一律使用环境变量占位，不含明文密钥。

### 8.1 环境与基线

- 预览环境健康：`GET /health` → `HTTP 200`；已部署资源 `index-BB3ypLoQ.js` / `QoSPanoramaView-CXoXuUPJ.js`。
- 后端基线：`global_mode=enforce`；发布模型 9 个（原 5 个 + 新接入 ERP 4 个）；启用队列 4 条（`∑min_pct=100%`）；可用供应商 7 个（原 5 + `ERP-主力高速`(account 9, internal/fast/C=4) + `ERP-外网兜底`(account 10, external/normal/C=4)）；调度策略 6 条（默认 `default-affinity`）。

### 8.2 已执行用例结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **FLOW-01** | ✅ 通过 | 真实 Key 经 GateX 调 `deepseek-v4.1-flash`：非流式 `200 / 1016ms`，流式 `200 / TTFT 787ms / 20 chunks / [DONE]`；`usage_logs` 落库；调用期间模型 `inflight` 峰值 1、结束后归 0。 |
| **FLOW-01（ERP 上游）** | ✅ 通过 | 新发布模型 `deepseek-v4-1-flash` 流式 `200 / 1163ms / 6 chunks`；期间 `ERP-主力高速` 节点 `current_concurrency` 实时 `1/4` 后归 0。 |
| **FLOW-06** | ✅ 通过 | `deepseek-v4-pro` 临时 `capped_cm=1` + `overflow_mode=fallback` 队列：2 路并发均排队 3s 超时后**成功切备源返回 200**；计数 `timeout=2, overflow=2, rejected=0`（验证超时溢出不计入拒载的去重口径）。 |
| **ABN-01** | ✅ 通过 | Key 绑定 `per_key_max=1`：6 路并发 → `3×200 + 3×429 qos_queue_timeout`（含 `Retry-After:1`）；计数 `rejected` 正确累加。 |
| **ABN-02** | ✅ 通过 | 单队列 `max_slots=1`（waitDepth 32, max_wait 2s, fail_fast）16 路洪峰 → `5×200 + 11×429 qos_queue_timeout`；队列计数 `timeout=11 / rejected=11 / queue_full=0`，其余队列不受影响，结束后 Redis 槽位归零。 |
| **UI-07 数据口径（API 级）** | ✅ 通过 | 全景聚合核验：9 模型引用 7 个去重物理节点；物理并发 `cur=0/cap=32`（逻辑 `C_m` 合计 56 不参与求和）；`rejected_total` 未与 `timeout/queue_full` 重复叠加。 |

### 8.3 测试期环境变更（已还原/留存）

- 已创建测试 API Key `qos-test-runner`（id=6，已绑定分组 `gatex-public`，已清空 `per_key_max` 覆盖与队列绑定）。
- 已为管理成员充值测试余额（mint 记录）。
- 已接入并发布 `deepseek-v4-1-flash` / `glm-5.3-flash` / `deepseek-v4-flash-0731` / `glm-5.3` 四个 ERP 真实模型与 2 个供应商节点（**留存供后续用例使用**）。
- FLOW-06/ABN-01/ABN-02 所用临时队列均已删除，`deepseek-v4-pro` 容量已还原（`capped_cm=0`）。

### 8.4 已确认/待复核缺陷与风险

- **[已确认·P1] `per_key_max` 需要在绑定生效并等快照刷新（≥6s）后才生效**：两次 6 路并发测试中，绑定后立即压测出现全部 200（准入瞬间未重叠）；等待刷新后同参数量现 429 拦截。属测试时序问题，非产品缺陷；但提示**热变更生效有 ≤10s 快照刷新窗口**，建议在运营文档中说明。
- **[已确认·P1] 新创建 Key 默认无分组且余额为 0**：直接调用被 `403 API Key is not assigned to any group` 与 `403 INSUFFICIENT_BALANCE` 拦截；符合设计，但新手引导/测试初始化脚本需先完成「分组绑定 + 充值」。
- **[待复核·P2] 前端文案与 i18n 缺陷（UI-08）**：`qos-zh-CN.ts` 规则卡片「延迟 30 秒再缩容」与后端「降容立即 / 恢复 30s 防抖」不符；`QoSQueueDrawer/QoSTemplateDrawer/CatalogQoSDrawer` 引用缺失的 `common.discardChanges` 键。需浏览器走查复核运行时是否原样露出 Key。

### 8.5 第二轮实测（Round 2）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **FLOW-05 内网隔离** | ✅ 通过 | 建 `iso-test` 策略（`sensitive_hard_filter=true`）并覆写到测试 Key；`deepseek-v4-1-flash`（主用内网 account 9、备源外网 account 10）调用 200 仅走内网；**停用内网主用后 `effective_cm` 0s 降为 0，请求 268ms 返回 `503 qos_no_capacity`，外网备源节点并发全程为 0（绝不外发）**。 |
| **ABN-08 容量防抖** | ✅ 通过 | 内网主用停用 → `cm 4→0` 立即生效；恢复后 `cm` 保持 0 约 30s+（`debounce_pending` 窗口），T+43s 回升至 4。 |
| **FLOW-08 跨模型回退** | ⚠️ 部分验证 | 配置侧 ✅（`fallback_models` 已落库并可在目录详情读取）；**触发路径结论**：当模型 `cm=0`（全部主用不可用）时，QoS 直接 `503 qos_no_capacity` 快速失败，**不会**级联切到跨模型回退模型（设计为防级联雪崩，非缺陷）；路由层失败（上游报错）触发回退需要可控故障代理/Mock 上游（真实上游无法注入确定性故障），已列入 Mock 待办。 |
| **FLOW-09 一键降级** | ✅ 通过 | `global_mode=off` 后 4s 内生效，真实调用 200（走旧用户并发链路）；恢复 `enforce` 后即时生效、调用正常。 |
| **SEC-02 模型名规范化** | ⚠️ 部分发现 | 小写规范名/垃圾名：垃圾名 `no-such-model-xyz` → `404 model_not_found` ✅；**发现 P2 行为**：大小写变体 `DeepSeek-V4.1-Flash` 未被规范化命中真实模型，而是经跨模型回退返回 `minimax-m3.1-flash`（200）——大小写敏感匹配 + 意外回退，建议产品确认（QoS 并发池按小写归一、无限额绕过）。 |
| **ABN-09 热停用队列** | ✅ 通过 | 队列在流式请求进行中停用：在途流式正常跑完（200/122 chunks）、新请求即时改走 default 队列；无残留计数。 |

### 8.6 环境状态（Round 2 结束）

- 基线完整还原：4 队列（∑min=100%）、6 策略、9 个发布模型（原 5 + ERP 4）、`global_mode=enforce`、全部模型 `inflight=0 / waiting=0`。
- 测试 Key（id 6）：已清空队列绑定 / `per_key_max` 覆盖 / 策略覆盖，仅保留分组绑定与充值余额，供后续轮次复用。
- 已删除临时策略 `iso-test` 与全部临时队列；`deepseek-v4-flash-0731` 跨模型回退配置已移除、上游映射已还原。

### 8.7 待办与阻塞

- **UI 浏览器走查（UI-01~UI-10）阻塞**：本机 Chrome 未连接 dsh-chrome-use 扩展，需用户配对后执行页面级验证（含复核 `common.discardChanges` 缺失键与「延迟 30 秒再缩容」文案是否运行时暴露）。
- **PERF-03/04/05、SOAK-*、DIST-*、OPS-* 系列**：需要可控 Mock LLM 上游或双副本环境（真实上游无法做确定性时长/故障注入与 300~1000 并发压测）。

### 8.8 第三轮实测（Round 3）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **SEC-03 权限越权（RBAC）** | ✅ 通过 | 新建普通 `team_member` 账号（`qos-rbac-tester`）登录后访问 `/gatex/admin/qos/metrics`、`/routing-policies`、`/providers`、`/catalog/models` **全部被拒（401/403）**，无法读取任何管理数据；测试账号已删除清理。 |
| **FLOW-04 VIP 高速通道** | ✅ 通过 | 建 `vip-test` 策略 + Key 置 `is_vip`：`glm-5.3-flash`（主用含 fast 9 + normal 10）VIP 调用 `prefer_only` 时**命中 fast 节点（9 并发峰值 1、10 保持 0）**；切 `hard_filter` 并停用 fast 节点后调用 274ms 失败（503），**normal 节点并发全程 0、绝不降级兜底**。策略/Key/节点均已还原。 |

### 8.9 状态小结（Round 3 结束）

- 已完成用例：环境基线、FLOW-01/05/06/09、FLOW-04、ABN-01/02/08/09、SEC-02/03、数据口径核验（UI-07 API 级）。
- 已发现待处理问题：
  - **P2（前端文案/i18n）**：`qos-zh-CN.ts`「延迟 30 秒再缩容」与后端行为不符；3 个抽屉引用缺失的 `common.discardChanges` 键。
  - **P2（路由行为）**：模型名大小写变体（如 `DeepSeek-V4.1-Flash`）未被规范命中，反而触发跨模型回退返回其他模型（`minimax-m3.1-flash`），建议产品确认匹配口径。
  - **P1（测试方法论）**：`per_key_max` / 队列绑定等热变更存在 ≤10s 快照刷新窗口，测试脚本需等待后断言。
- 环境基线确认：4 队列（∑100%）、6 策略、9 个发布模型（原 5 + ERP 4）、`global_mode=enforce`、全部实时计数归零。

### 8.10 补充用例（Round 3 内追加）

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **OPS-02 乐观锁并发写冲突** | ✅ 通过 | 两个并发线程对 `deepseek-v4-1-flash` 用同一 `row_version` 提交草稿：1 个 `200` 成功、1 个 `409 GATEX_MODEL_CHANGED`；已还原草稿描述，无残留。 |

### 8.11 第四轮实测（Round 4）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **OPS-01 passthrough↔有限并发热切换** | ⚠️ 触发路径受限（发现） | GateX 供应商接口 `concurrency` 校验范围为 `1~10000`，**无法在供应商侧配置 0（不限并发）**；上游账号接口可设 `0` 但**不会触发 QoS 快照刷新**（容量仅在 GateX 侧写入/发布时重算），故 `passthrough` 需依赖目录/上游配置与一次 GateX 写入后生效——已记录为「运营配置约束 + 快照刷新依赖」，建议产品确认是否在供应商抽屉支持显式「不限并发」并即时刷新容量。 |
| **SEC-04 RPM/TPM 保险丝隔离** | ✅ 通过 | 成员 `rpm_limit=2`：6 路并发 → `2×200 + 4×429`（限流拒绝），**QoS `rejected_total` / 排队计数零增长**（限流在第 1 站拦截，不污染 QoS 与上游错误率）；已恢复 `rpm_limit=0`。 |
| **ABN-05 客户端流式中途断连** | ✅ 通过（零泄漏版） | 长流式首帧后客户端立即断连：模型 `inflight` 保持 1 约 1s（未即时释放）后归 0；随后请求正常 200；无残留槽位。（「上游仍活跃时禁止提前退槽」的严格语义需 Mock 上游断连注入复核。） |

### 8.12 第五轮实测（Round 5）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **SEC-05 管理 API 边界 Fuzz** | ✅ 通过 | 10 组非法输入（`min_pct>max_pct`、`max_wait=0/46`、非法溢出模式、非法 `vip_fast_tier_action`、`tie_epsilon=1.5`、自引用跨模型回退、过期 `row_version`、非法模板编码、超 100% 平账）全部返回规范 `400/409 + GATEX_*`，**零 500**。 |
| **ABN-02 队列打爆至 waitDepth（queue_full）** | ✅ 通过 | `max_slots=1` 队列 40 路齐射 → `5×200 + 35×429`；计数 **`timeout=28 + queue_full=7 = rejected=35`**（精确验证后端「满队与超时均计入 rejected，前端仅展示 rejected」的去重口径），收尾 `inflight/waiting=0`。 |
| **OPS-03 单模型覆写 + 全局队列增删联动** | ✅ 通过 | 模型 13 开启自定义配比（50/30/10）→ default 自动吸收至 10、∑=100%；新增全局队列后新队列在该模型覆写中按 `min=0`（非默认且无覆写条目）参与，default 不变、∑ 仍 100%；删除队列并关闭覆写后恢复全局配比（40/30/10/20）。 |

### 8.13 第六轮实测（Round 6）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **ABN-03 VIP 插队下普通请求防饿死（老化）** | ✅ 通过 | `max_slots=1` 队列中 VIP Key 连续 12 路占用（全 200）期间，普通 Key 请求入队等待后 **983ms 内放行 200**（`enqueued=1, timeout=0, rejected=0`），未被 VIP 插队饿死；同时验证 Key→队列绑定解析正确（12 VIP + 1 普通全部计入该队列 `admitted=13`）。已清理测试队列/Key。 |

### 8.14 第七轮实测（Round 7）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **FLOW-02 上下文优先级链（Key 绑定队列）** | ✅ 通过 | 未绑定 Key 的调用计入 default 队列（admitted 30→31）；绑定 `realtime-cs`（队列 2）后调用仅计入队列 2（0→1），default 不变；Key→队列绑定解析优先级正确。已还原绑定。 |
| **ABN-07 长排队 12s SSE 心跳** | ⚠️ 不可复现（需 Mock） | 真实 LLM 生成过快：占用请求 4.7s 结束，排队流式仅等 4.2s（<12s 心跳阈值），未观测到 `: ping` 帧；但排队→准入路径验证通过（`enqueued=1 → admitted=2, timeout=0`）。**12s 心跳帧需可控 Mock 慢上游（单槽占用 >12s）后复核**，已在计划中标注。 |

### 8.15 第八轮实测（Round 8）结果

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **ABN-06 共享物理节点跨模型挤兑** | ✅ 通过 | 4 路 `glm-5.3-flash` 长流式打满共享节点 `ERP-主力高速`（4/4，实时并发采样确认）期间，`deepseek-v4-1-flash`（主用同为该节点）请求 **1.24s 成功响应并逃逸至同模型备源节点 `ERP-外网兜底`（峰值 1）**，无长时间挂死；流量结束后两节点并发归零、全模型 `inflight/waiting=0`。全景「多模型共享物理节点」语义得到真实验证。 |

### 8.16 UI 浏览器走查（Round 10 · Chrome 已配对）

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| UI-01 导航/权限门禁 | ✅ | 侧边栏 7 大分组齐全，**无「路由策略（废弃）」项**；仪表盘/供应商/模型目录/并发队列/调度策略/全景 6 页可达；数据均为真实（仪表盘 75 请求/6.9K Token/TTFT 1.0s、模型分布含 ERP 模型）。 |
| UI-02 供应商页 | ✅ | 7 节点完整：名称/厂商/模型/平台/状态/可调度开关/分组/区域档位（内网+高速）/优先级/实时并发列 `0/N`；ERP 两节点正确展示。 |
| UI-03 模型目录 | ✅ | 9 模型：价格/来源 `可用`/含 N 备源·M 跨模型回退/`最大并发 N + 队列模式`/状态/更新时间齐全；ERP 模型 `最大并发 4/8` 与 API 一致。 |
| UI-04 调度策略 | ✅ | 6 策略：名称/编码/选机模板/保护徽章（VIP 高速优先·慢响应溢出·故障兜底）/引用队列·模板/状态/时间齐全，与 API 一致。 |
| UI-05 并发队列 | ✅ | 4 KPI（物理 0/32、排队 0、溢出 0/0、拒载 3）与 API 一致；100% 平衡条 40/30/10/20；4 队列表格含实时列与 default 删除禁用。 |
| UI-07 全景页 | ✅ | 4 KPI 与 API 一致；三列（队列4/模型 Top8 折叠/节点7 去重含共享数）；点击模型卡 → 聚焦锁定 + 「只看关联链路」+ 队列卡上下文槽位（1~3 等折算正确）+ 详情面板三级兜底链 + 「跨模型回退目标」标签；底部试看按钮可用。 |
| UI-08 文案/i18n 巡检 | ⚠️ 2 处已运行时确认 | **P2-1 确认**：预设模板页规则卡 3 显示「延迟 30 秒再缩容」（与后端降容立即/恢复 30s 防抖相反）；**P2-2 确认**：新建队列抽屉改字段后关闭，弹窗标题原样显示 `common.discardChanges`（正文正常）。 |
| UI-09 缩放折叠 | ✅（9 模型场景） | Top 8 折叠 + 「展开全部 9 个模型」控件生效；>12 模型场景待构造后复核。 |
| UI-10 跨页引导 | ✅ | 「去模型目录调整模型并发与覆盖」「去模型目录配置备源→」等链接均可达对应页面。 |
| 控制台健康 | ✅ | 走查全程 `chrome_logs` 无 Error/未捕获异常，全部 XHR 200。 |

### 8.17 UI 补充（Round 10 续 · Chrome 走查）

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| UI-07 矩阵视图 | ✅ | 全景页切换「队列 × 模型矩阵」：9 模型 × 4 队列热力矩阵正确（在途/上限槽、保底槽、占比、右侧上游供给摘要，槽位折算与后端一致）；点击视图切换即时生效。 |
| UX-02 局部接口故障降级 | ✅ | chrome_mock 拦截 `/gatex/admin/providers` 返回 500 后刷新：顶部出现降级横幅「上游节点实时并发加载失败，当前节点信息降级展示自模型目录配置」，页面不白屏、其余数据正常；清除拦截后恢复。 |
| UI-05 全局开关确认弹窗 | ✅ | 点击「并发排队」开关弹出「关闭全平台并发排队」确认弹窗（含后果说明文案），取消后保持 enforce。 |

### 8.18 测试基础设施：Mock LLM 桩（已部署并打通）

- **桩服务**：`scripts/gatex/mock_llm.py`（OpenAI `/v1` 兼容、纯标准库、ThreadingHTTPServer）。
- **部署**：`10.1.251.235` systemd 服务 `gatex-mock-llm`，监听 `0.0.0.0:18090`（宿主 + 外部 `10.1.251.235:18090` 均可访问）；经 compose 网桥网关 `192.168.128.1:18090` 被 gatex-app 容器访问。
- **GateX 接入**：供应商 `Mock-LLM-桩`（account 11，`internal/fast/C=50`，base_url `http://192.168.128.1:18090/v1`）；已发布模型 `mock-flash`（id 17）。
- **确定性控制**：`POST /ctrl`（`ttft_ms / duration_ms / status / fail_after_chunks / reset`）可全局设置桩行为（测试脚本经 `10.1.251.235:18090/ctrl` 控制）。
- **实测打通（经 GateX 链路）**：
  - 基线流式首包 `~400ms`；设 `ttft_ms=800` → 首包 `1104ms`；重置 → `391ms`。
  - 设 `status=503` → 经网关调用返回 `502 upstream_error`（故障注入生效）。
  - 常规调用 `200`，内容为确定性文本。
- **注意**：网关不转发客户端 `X-Mock-*` 头，逐请求注入需先经 `/ctrl` 设全局行为。
- **解锁用例**：PERF-01/03/04（确定性时长上游）、FLOW-07（慢响应/半开，TTFT 拉至 > 阈值）、FB-01/02（`fail_after_chunks` 断流）、ABN-04（慢长流借用）、ABN-07（`duration_ms` 拉长占槽 >12s 心跳）、SOAK（零成本长跑）。

### 8.19 Mock 桩驱动实测（Round 11）

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **PERF-01 网关额外 TTFT 开销** | ✅ 通过 | 确定性桩（TTFT≈120ms）20 次流式：`enforce` P50 412ms/P95 488ms vs `off` P50 410ms/P95 555ms —— **QoS 准入额外开销 ≈2ms（P50，噪声内）**，符合 P50≤3ms/P99≤15ms 红线；无排队场景零额外延迟。 |
| **FLOW-08 同模型备源故障兜底** | ✅ 通过 | 拓扑：`mock-flash` 主用=慢桩（18091，5s）+ 备源=快桩（18090，120ms）；慢主用持续 `503` 后，调用从 5.9s 骤降至 **0.4~0.7s**（自动切同模型备源成功）；恢复主用后机制正常。 |
| **FLOW-07 慢响应溢出（ttft_p99）** | ⚠️ 观察项 | 慢主用（5s 首字，阈值 2000ms）连续 4 次调用均 5.9s，**未触发** P99 溢流；故障兜底路径正常 → 怀疑**流式 TTFT 健康样本未写入 HealthStore**（`gateway_usage_billing` 上报路径在预览部署下未采集到首字样本）。算法层已有 Go 单测覆盖；实链样本采集路径需进一步核查（列为待办）。 |

### 8.20 Mock 桩驱动实测（Round 12）

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **ABN-07 长排队 12s SSE 心跳 + 超时错误帧** | ✅ 通过（Mock 解锁） | 1 槽队列（max_wait 20s）+ `mock-pro` 占槽 15s：排队流式 **12.26s 收到心跳帧（`:` 行）**，20s 超时收到 **`event: error`** 帧后结束——此前真实 LLM 无法复现（生成过快），Mock 桩确定性时长解锁。 |
| **FB-02 已吐首字后断流禁拼接** | ✅ 通过 | 快桩 `fail_after_chunks=3`：经网关流式返回前 3 chunk 内容后**连接中断（无 `[DONE]`、无 error 帧、无任何模型拼接）**；客户端以读超时感知截断。核心断言（不拼接）成立；「断流时网关未转发 SSE error 帧、客户端靠超时感知」列为观察项。 |

### 8.21 PERF-04 硬预留（首跑失败记录）

- **结果**：⏳ 待复测（脚本/时序问题，非产品断言失败）。
- **现象**：`perf-hard` 队列创建返回异常（qid=None，未输出状态码）；`mock-pro` capped_cm=10 PATCH 后 7s 采样 `inflight=0`（请求未计入队列）。
- **待排查**：① hard 队列创建的具体 4xx 原因（下一轮先打印状态码与响应体）；② capped_cm PATCH → 快照刷新时序（可能需 >7s 或需触发 Reload）；③ 请求是否因队列绑定未就绪走了 default 队列。
- **结论**：产品断言（硬预留零排队）尚未验证，列为下一轮优先复测项。

### 8.22 第十三轮：修复部署 + 三项复验（2026-12-03）

**部署**：本地交叉编译 `linux/amd64` 后端（md5 `38434c917c5d560bfc99e6c94d63e436`），服务器重建镜像 `gatex-preview:local`=`150fbf5f9bc7` 并 `--force-recreate gatex-app`；新版 `mock_llm.py`（`Connection: close` + `close_connection=True`）替换后重启 `gatex-mock-llm`/`gatex-mock-llm-slow`。旧产物均已备份到 `*.bak-20261203-172050`。

| 用例/验证项 | 结果 | 实测摘要 |
| --- | --- | --- |
| **桩层：正常流式 EOF** | ✅ | 直压 18090：0.065s 干净结束并含 `data: [DONE]`（旧桩会悬挂不返回） |
| **桩层：注入断流** | ✅ | `fail_after_chunks=3`：0.035s 结束，3 chunk，无 `[DONE]`/无 stop |
| **原 §7 QoS 槽位泄漏复验** | ✅ **无泄漏（撤销 P1）** | 慢主用 `status=503` 连续 5 次：全部 200，`mock-flash.inflight_total` 恒 0；另用 `mock-pro` 拉长 6s 进行中采样得 `0→1→…→0`，请求结束即归还 |
| **FLOW-07 慢响应溢出** | ✅ 通过 | 慢主用 `ttft_ms=5000`（阈值 2000ms）：首调 9.91s（样本入库），随后 4 次自动溢出快备源降至 **1.19~1.21s** |
| **FB-02 断流禁拼接 + error 帧** | ✅ 通过 | `mock-pro`（单源无备源）`fail_after_chunks=3`：3 chunk 后收到 `event: error` + `{"code":"upstream_stream_truncated","type":"upstream_error"}`，0.58s 结束；无 `[DONE]`、无 `finish_reason:stop`、无拼接 |

**根因结论**：原「槽位泄漏 / FLOW-07 不触发 / FB-02 无 error 帧」三者同源——旧 `mock_llm.py` SSE 响应 `HTTP/1.1 + keep-alive` 且永不关闭连接，缺 EOF 使网关 `for scanner.Scan()` 悬挂、`defer userReleaseFunc()` 迟发、TTFT 样本不落库、上游截断不被识别。**后端逻辑无缺陷，无需改动。**

**环境还原**：测试 Key 6 临时绑 `realtime-cs`（policy 5，ttft_fb=true）验证后已解绑回 `default`；全部模型 `inflight/waiting=0`；`global_mode=enforce`；`mock-flash`/`mock-pro` `cm=50` 未改动。

**遗留**：FLOW-07 半开恢复需跨 5min 新鲜度窗口，列为补充项；P1-1/P1-2/P2-3 仍待产品决策。

### 8.23 第十四轮：QoS 算法核心与回退链路（2026-12-03，Mock 驱动）

**基线**：`mock-pro` 临时 `capped_cm` 调节，`realtime-cs` 临改 `per_key_max/hard_reserve` 后均已还原；新增第三桩 `gatex-mock-llm-3`（18092）作为**独立健康回退目标**，新增 account 16 挂到 `mock-pro`。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **PERF-02 防超卖/整数平账** | ✅ 通过 | `cm=20`，200 并发（10×）齐射：容器内 50ms 高频采样 500 点，`max_inflight=12` **无一次超 C_m**；12 = `20 - realtime-cs.min_slots(8)`，正是硬预留语义。整数平账 `∑min_slots = 8+6+2+4 = 20 = C_m` 精确相符 |
| **PERF-03 波谷借用与归还** | ✅ 通过 | `hard_reserve=false` 时 default 波谷借用峰值 **20 = max_slots**（对照 hard=true 仅 12）；Q1(realtime-cs) 突发 8 路全部 200，等待 2.56s < 6s 容差；全程总 in-flight 峰值 **恰好 20**，零超卖、零死锁 |
| **PERF-04 硬预留零排队** | ✅ 通过 | `hard_reserve=true`：default 借用被死锁在 **12 = 20-8**；default 满压期间 realtime-cs 突发 8 路（=min_slots）全部 200，`wait_p50=wait_p95=0`，延迟 5017~5028ms ≈ 纯执行时长，**零附加排队** |
| **FB-05 排队中取消+补偿唤醒** | ✅ 通过 | `cm=8`：先占满 default 借用上限 5 槽（`inflight=5`），再灌 3 个排队（`waiting=3`）；取消其中 1 个后 `waiting 3→2`（`cancelWaitScript` 清理生效）；首批释放瞬间两个排队者**同时**放行（完成时刻一致 9.25s），结束 `waiting=inflight=0` |
| **FLOW-08 跨模型回退（路由层触发）** | ✅ 通过（补全） | `mock-flash` 双源（18090+18091）全部 503，`fallback_models=[mock-pro]` 且 mock-pro 有健康源（18092）：返回 **HTTP 200、`returned_model='mock-pro'`、含 `[DONE]` 完整 SSE**，907ms |
| **FB-04 备源也挂时逃生** | ✅ 通过 | 回退目标 mock-pro 也全挂（18092 一并 503）：**20ms 返回干净 `502 upstream_error`**，不死循环、无负扣减；全恢复后 200 对照正常 |

**本轮新发现（待评估，未定级）**：
- **小 C_m 时保底补足导致超额分配**：`capped_cm=1` 时 4 个队列各按「不足 1 槽补足 1 槽」规则得 `∑min_slots=4 > C_m=1`，导致**任何队列都拿不到槽**，请求全部排队超时（10s → 429）。建议产品/研发确认：C_m < 启用队列数时，是否应改为「仅 default 保底补足 + 其他队列 min 归 0」或直接告警。

### 8.24 第十四轮补充：FB-03 三级链式回退（2026-12-03）

**拓扑修正**：`gatex_model_fallback_models` 是**顺序表**（同模型多回退目标按 priority 尝试），故 FB-03 的「三级链」应配置为 `mock-flash → [mock-pro, deepseek-v4-1-flash]`，而非让 mock-pro 自己再配回退。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **FB-03 三级链式回退中途失败** | ✅ 通过 | `mock-flash.fallback_models = [mock-pro(prio0), deepseek-v4-1-flash(prio1)]`；三桩（18090/18091/18092）全部 503 使 A、B 均不可用：请求 **1002ms 返回 200 + 完整 SSE（含 `[DONE]`）**，即 A 释槽 → 试 B 失败 → 切 C 成功。全程 `mock-flash`/`mock-pro` 槽位 `(0,0)`，**B 与 Key 槽零泄漏** |

**顺带验证**：中途一度误配为「mock-pro 自己配回退」，实测返回 502 —— 佐证实现是「按 A 的候选表顺序尝试」，与设计文档 `(model_id, priority, fallback_model_id)` 顺序表语义一致，非缺陷。

### 8.25 第十四轮补充：FB-01 心跳后跨模型回退（2026-12-03）

**构造**：临时队列 `fb01-hb`（`max_wait=20s`、`min=0/max=100`、`overflow_mode=fail_fast`）绑定测试 Key；`mock-flash capped_cm=6` 使 default 侧仅余 4 槽。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **FB-01 仅心跳后切换回退** | ✅ 通过 | 4 路占用（`duration_ms=22000`；桩按 `duration/16×chunks` 摊分，实际 16.64s）→ 第 5 路排队；采样确认 `waiting=1` 持续 **14s（>12s）**，响应首行即 **`:` ping 帧**；t=12s 将 mock-flash 双源（18090/18091）设为 503；t=15s 占用释放 → 排队请求准入 → 上游 503 → **跨模型回退成功**：`200`、`"model":"mock-pro"`、完整 `[DONE]`，日志链 `account 13 / 503` → `account 16 / 200 / mock-pro`，总 15.52s |

**桩行为备注（供后续用例参考）**：`mock_llm.py` 的 `duration_ms` 非精确定时，实际时长 ≈ `ttft + (duration/16) × 12 个 chunk`；要构造 >12s 排队需将 `duration_ms` 设为 ≥22000。

### 8.26 第十四轮补充：ABN-04 慢长流借用 + 高优逃生（2026-12-03）

**构造**：`mock-flash capped_cm=6`；`realtime-cs`(Q1) 临时 `max_wait=3s`、`per_key_max=16`；Q3(default, Key6) 6 路长流（`duration_ms=22000`，实际 16.6s）占满借用槽；Q1 用 Key9 突发 1 路。

| 子场景 | 结果 | 实测 |
| --- | --- | --- |
| **A. `overflow_mode=fallback`，`hard_reserve=false`** | ✅ | Q3 借满 6 槽；Q1 突发 **3.89s → 200 + `[DONE]`**（3s 超时后顺利切同模型备源） |
| **B. `overflow_mode=fail_fast`，`hard_reserve=false`** | ✅ | Q1 突发 **3.01s → 429 `qos_queue_timeout`**，精确按 `max_wait` 超时，**不切备源** |
| **C. `hard_reserve=true`** | ✅ | Q1 突发 **直接 200**（16.63s = 纯执行时长，零排队）；Q3 借用被压到 4 槽，另 2 路 429（10.01s）；`realtime-cs wait_p50=p95=0ms`、该轮无 `enqueued` 增量 |

**结论**：`hard_reserve=true` 确实彻底杜绝长流占坑；`fallback` 与 `fail_fast` 两分支行为均符合契约。

### 8.27 第十四轮补充：SEC-01 恶意 400 轰炸隔离（2026-12-03）

**构造**：18090/18092 强制 `status=400`（18091 保持正常），对 mock-pro 发 100 次请求。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **SEC-01 恶意 400 隔离** | ✅ 通过 | 100 次请求全部 `400`；节点 `err_ewma` **完全未变**：acct15 `0.590→0.590`、acct16 `0.370→0.370`（历史值，零上升）；节点未被摘除、无 transient 摘除连锁；同期正常用户 `mock-flash`(18091) **200 零受影响** |

### 8.28 第十四轮补充：REAL-03 超长流式续租（2026-12-03）

**构造**：`mock_llm` `duration_ms=120000`（桩实际 90.2s），单路流式请求，每 5s 同时采样 metrics `inflight` 与 Redis `ZCARD qos:{mock-pro}:inflight`。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **REAL-03 超长流式续租不误杀** | ✅ 通过 | 5s~85s 共 17 个采样点 `inflight=1` 且 Redis `ZCARD=1` **持续恒定**，**远超 `LeaseTTL=60s`**（若续租失效则 60s 后应被回收归 0）；90s 请求正常完成 `200 + [DONE]`，随后 `inflight=0 / ZCARD=0`。证明 `leaseHeartbeat` 续租链路正确 |

### 8.29 第十四轮收尾：环境还原与文档归档（2026-12-03 18:15）

**还原动作（逐项复核通过）**

| 项目 | 还原结果 |
| --- | --- |
| 临时队列 `fb01-hb`（id 21） | 已删除；Key6 解绑回 `default` |
| 临时供应商 `Mock-独立回退桩`（account 16） | 已从 `mock-pro` 源移除并 `DELETE /admin/accounts/16` 删除 |
| 第三桩 `gatex-mock-llm-3`（18092） | `systemctl disable --now`，现 `inactive` |
| 测试 Key `perf04-hardreserve-key`（id 9） | 已删除（Key 总数 8→7） |
| `mock-flash.fallback_models` | `[mock-pro, deepseek-v4-1-flash]` → `[]` |
| `mock-pro.fallback_models` | `[]`（本轮曾误配，已清） |
| `mock-flash` / `mock-pro` `capped_cm` | 均还原 `0`，`effective_cm` 回到 `50 / 50` |
| `realtime-cs` 队列 | `hard_reserve=true`、`per_key_max=4`、`overflow_mode=fallback`、`max_wait=3`（原样） |
| 桩行为覆盖 | 18090/18091 均 `reset` |

**最终基线**：供应商 12、4 队列 `∑min_pct=100`、`global_mode=enforce`、全部模型 `inflight/waiting=0`、`debounce_pending=false`、容器 `healthy`、镜像 `f44200fefb6b`。

**遗留资产（有意保留，供后续轮次复用）**：`gatex-mock-llm`(18090) / `gatex-mock-llm-slow`(18091) 两个桩服务、供应商 11/12/13/14/15、模型 `mock-flash`(17)/`mock-pro`(18)、测试 Key `qos-test-runner`(6)。

**文档归档**：
- 本文件：用例规格 + 8.1~8.29 逐轮过程日志（含每轮构造、采样、判定依据）。
- `routing-qos-test-report.md`：执行摘要、缺陷分级、全量状态表、§八 部署与三项复验、§九 第十四轮完整数据。

### 8.30 第十四轮补充：FLOW-03 四模板分布（**未完成，服务器中断**）

**测试设计**：`glm-5.3-flash`（account 9 = ERP-主力高速 fast / account 10 = ERP-外网兜底 normal）；通过把 Key6 依次绑定到 4 个不同策略队列来切换模板：`realtime-cs`(policy5 TTFT)、`rd-agent`(policy1 Default)、`batch-qa`(policy3 TPOT)、`default`(policy6 Weight)；每轮串行 8~10 次请求，从网关访问日志统计 `account_id` 分布。

**已观测现象（两轮）**

| 轮次 | 构造 | 结果 |
| --- | --- | --- |
| 第 1 轮 | account9 `priority=1`、account10 `priority=2`（**不同层**） | 4 种模板 **全部 8/8 命中 account 9**，无任何分布差异 |
| 第 2 轮 | 临时把 account10 `priority` 改为 `1`（**同层**） | 4 种模板 **仍全部 8/8 命中 account 9**，无差异 |

**分析（重要，非缺陷线索）**

1. 第 1 轮无差异**符合设计**：`Priority ASC` 是严格分层第一排序键，9 比 10 优先且 9 健康未满载，流量自然全给 9；4 模板差异只在**同一 priority 层内**才生效。
2. 第 2 轮同层后仍固定命中 9，指向**粘性亲和（sticky/last-used 偏好）**：串行请求复用同一会话身份，选号持续落在最近的优选节点，掩盖了模板排序差异。
3. 因此后续复测**必须**为每次请求注入独立会话标识（`user`/`session` 字段），或先清除粘性绑定，才能观测到 `Default / TTFT / TPOT / Weight` 的真实选号差异。

**中断原因**：第 3 轮（带独立 session）脚本执行中 **SSH 连接被远端关闭**，随后 `10.1.251.235` 完全不可达（ping 100% 丢包，22/8021/18090/18091 全部超时；本机外网正常）。测试无法继续。

**待服务器恢复后必做的还原项**

| 项 | 当前状态 | 需还原为 |
| --- | --- | --- |
| `account 10`（ERP-外网兜底）`priority` | 被临时改为 **1**（同层实验） | **2**（原值） |
| Key6 队列绑定 | 脚本中断点未知，可能在 `default` 或其他队列 | **`default`（id 1）** |
| 队列/桩配置 | 其余均已还原 | 无需动作 |

### 8.31 第十四轮补充：REAL-02 粘性软漂移（2026-12-03）

**构造**：`glm-5.3-flash` 双主用 account 9(fast) / account 10(normal)；临时把 **account 9 `concurrency` 降为 1**（模型 `cm` 变 5）以制造「主节点单槽被占满」；第 1 路请求先打入占住该槽，间隔 1.2s 后发第 2 路。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **REAL-02 软粘性满载漂移** | ✅ 通过（软漂移部分） | 第 1 路 `200 / 6.11s` 命中 **account 9**；第 2 路 `200 / 4.04s` **漂移至 account 10**，未排队等 9（耗时反而更短）；日志分布 `{9:1, 10:1}`。符合「主节点满载时第 2 路立即软漂移、不二次死等」 |
| 强粘性（`previous_response_id`） | ⏳ 未验证 | 需 `/v1/responses` 的 `previous_response_id` 链式场景，本轮未覆盖 |

**还原**：account 9 `concurrency` 已还原为 4（`glm-5.3-flash cm` 回到 8）。

### 8.32 第十四轮补充：ABN-11 kill -9 孤儿自愈（2026-12-03）

**方法学提醒**：`docker kill <container>` 属**显式管理操作**，Docker 的 `unless-stopped` 重启策略对其**不生效**（实测 `Exited(137)` 且不自动重启，需人工 `docker start`）。模拟「进程崩溃」必须用**容器内杀 PID 1**：`docker exec -u 0 <c> kill -9 1`。

| 用例 | 结果 | 实测摘要 |
| --- | --- | --- |
| **ABN-11 崩溃后孤儿槽自愈** | ✅ 通过 | 3 路长流占槽（活槽 `ZCOUNT=3`）→ 容器内 `kill -9 1` → 容器 **8s 自动恢复 healthy**；重启瞬时 Redis 仍余 3 个孤儿成员，**T+10s 活槽即归 0**，此后 60s 观察持续为 0，无永久泄漏 |

**注**：用 `ZCARD` 会误判（它包含已过期成员），必须用 `ZCOUNT key (now +inf)` 读活槽位。

### 8.33 第十四轮补充：OPS-05 通过 / OPS-04 失败（发现缺陷）（2026-12-03）

#### OPS-05 紧急开启内网隔离剔除历史外网粘性 —— ✅ 通过

| 阶段 | 动作 | 结果 |
| --- | --- | --- |
| 1 | `account10`(外网) priority 临时设为 **0**（优于内网 9 的 1）；固定会话连发 3 次 | 3/3 命中 **account 10**（外网粘性建立） |
| 2 | 将 `policy 6` 的 `sensitive_hard_filter_enabled` 置 **true** | 生效 |
| 3 | **同一会话**再连发 3 次 | 3/3 强制切回 **account 9（内网）** —— 历史外网粘性被剔除 |
| 4 | 还原 `sensitive_hard_filter=false`、`account10.priority=2` | 完成 |

#### OPS-04 权重热改信用清零 —— ❌ **FAIL（疑似产品缺陷）**

**构造**：`glm-5.3-flash` 两节点拉至**同 priority=1**；`policy 6 = smooth-weight`；每轮 20 次独立会话请求，用容器内 `docker logs --since <绝对时间戳>` 精确统计 `account_id` 分布。

| 阶段 | load_factor (9 : 10) | 期望分布 | 实测分布 |
| --- | --- | --- | --- |
| A | `1 : 9`（10 权重为 9 的 9 倍） | ~90% 落 **10** | **9: 20 / 10: 0（100% 落 9）** |
| B | 热改 `9 : 1`（9 权重为 10 的 9 倍） | ~90% 落 **9** | 9: 20 / 10: 0 |
| C | 再改回 `1 : 9` | ~90% 落 **10** | 9: 20 / 10: 0 |

**结论：`smooth-weight` 模板在实际链路中未按 `load_factor` 权重分配，无论权重比是 1:9 还是 9:1，流量 100% 落在 `account_id` 较小的 account 9。**

**交叉证据**：`FLOW-03`（§10.4）中 `Weight` 模板同样 10/10 全落 account 9，与本项互为独立印证。

**排除项**：
- `load_factor` 确已落库生效（API 复核 `acct9=1 / acct10=9` 等值正确）。
- `sensitive_hard_filter=false`，account 10（external）未被安全滤网排除。
- 两节点 `priority` 相同，属同一 tier，应进入 `rankTiers` 的 weight 分支。
- 使用 20 次**独立会话**（每次新 `user`），排除粘性亲和干扰。

**代码定位（供研发）**：
- `internal/gatex/routing/engine.go` `rankTiers`：`case ModeWeight` 分支，`len(members) <= 1` 会**直接短路**返回；随后调用 `ws.tracker.Reserve(...)` 并返回 `res.Order`。
- `internal/gatex/routing/weight_credit.go`：
  - `Reserve` 中 `state.credits[first] -= total` 负责扣减信用；
  - `sort.SliceStable` 在 `credit` 相等时以 `a.AccountID < b.AccountID` 兜底 —— 若信用未跨请求累积，则恒选最小 ID。
  - `stateLocked` 在权重变更时会清零 credits（符合 OPS-04 期望），说明设计意图正确。
- `internal/service/gatex_routing.go:294` 有 `Commit(res.Account.ID)`，理论上会 `Settle` 扣减；需确认 `Settle` 是否真正保留跨请求扣减，以及 `WeightCreditKey{GroupID, ModelCode, Tier}` 的作用域是否每次请求都发生变化（若 key 每次不同，信用状态会被反复重建，等价于永远从 0 开始 → 恒选最小 ID）。

**影响评估**：
- `smooth-weight` 是 6 个内置策略之一（`multi-node-weighted` / `smooth-weight`），也是 default 队列当前绑定的策略（`default` → policy 6）。
- 若确认，则「多节点加权均衡」在多节点同优先级场景下**退化为单节点热点**，与设计目标（按 `load_factor` 平滑分流）不符，可能导致单节点过载、其余节点空闲。
- 建议定级 **P1**（功能失效，非可用性中断），优先在研发侧确认 `WeightCreditKey` 作用域与 `Settle` 语义。

### 8.34 第十四轮补充：REAL-04 动态 TTFT 阈值冷启动（发现误切风险）（2026-12-03）

**构造**：`mock-flash` 主用 account13(18091) 的 `ttft_p99_threshold_ms` 置 **0**（动态 `1.1×PrevP99`）；Key6 临时绑 `realtime-cs`(policy5 `ttft_p99_fallback=true`)；先 `DEL gatex:routing:health:13` 制造冷启动。

| 阶段 | 桩 TTFT | 请求数 | 结果 |
| --- | --- | --- | --- |
| 1 建样本 | **120ms** 稳定 | 4 | 4/4 走主用 account 13（`373/358/362/360ms`） |
| 2 注入抖动 | **150ms**（较基线 +25%） | 5 | 第 1 次仍 13（391ms），**第 2~5 次全部切到备源 account 14**（`888~894ms`） |

**判定：动态阈值存在显著误切风险。** 稳定基线 120ms 时动态阈值 = `1.1×120 = 132ms`，仅 +25% 的正常抖动（150ms）即被判为慢响应并触发同模型溢出，流量瞬间全部压向备源。

**对真实上游的影响推断**：真实 ERP 模型实测 TTFT 波动区间 `938~1729ms`（约 +84%），若节点阈值配 0 走动态，正常波动将**频繁触发溢出**，导致主用节点被空置、备源被压满，与「慢响应保护」的初衷相反。

**建议**：
1. 动态阈值系数 `1.1` 对 LLM 类波动偏敏感，建议可配置（如放宽到 `1.5~2.0`）或引入「连续 N 次超阈值」才触发；
2. 或为动态模式设最小样本数与最小绝对抖动容忍（如 `max(1.1×P99, P99+200ms)`）；
3. 运营侧默认建议显式配置固定阈值（如 4000ms），而非留 0 走动态。

**还原**：account13 `ttft_p99_threshold_ms` 回 **2000**；Key6 回 `default`；桩 `reset`。

### 8.35 第十四轮补充：OPS-06 热改策略生效时延（2026-12-03）

> `default` 队列受 `GATEX_QOS_DEFAULT_QUEUE_LOCKED` 保护不可改策略（409），故改用 `rd-agent` 队列（原 policy 1 `default-affinity`，`ttft_p99_fallback=false`）。

**构造**：Key6 临时绑 `rd-agent`；慢主用 18091 设 `ttft_ms=6000`；基线请求后，把队列策略热改为 policy 5（`ttft_p99_fallback=true`），每秒发一次请求直到观察到「溢出到快备源」行为。

| 观测 | 数据 |
| --- | --- |
| 切换前基线（`ttft_fb=false`） | **10524ms**（慢请求完整走完，未溢出） |
| 热改策略后首次生效 | **配置后 1.9s**，请求 **894ms**（已切至快备源 18090） |
| 判定 | ✅ 生效时延 **1.9s ≪ 10s** 设计窗口，与 P1-1 记录的「≤10s 快照刷新」一致 |

**还原**：`rd-agent` 策略回 policy 1；Key6 回 `default`；桩 `reset`。

### 8.36 第十四轮补充：Chrome 走查（UI-06 / UX-01 / UX-03）（2026-12-03）

#### UI-06 VIP 名单与模板闭环 —— ✅ 通过

| 检查点 | 结果 |
| --- | --- |
| VIP 用户列表 | 完整：李伟 / `li.wei@token.local` / 智能客服部 / 授权时间 `2026-12-02 12:06:40` / 「取消 VIP」操作可用 |
| VIP Key 空态 | 展示说明文案 + 「暂无 VIP API Key」 |
| **VIP Key 新增闭环** | 选 `qos-test-runner` → 「设为 VIP 密钥」→ 列表立即出现该 Key（含 `VIP` 标记、脱敏 key、`总部`、`default 默认队列`、授权时间 `2026-12-03 21:16:20`），API `/admin/qos/vips` 同步 `is_vip=true` ✅ |
| **VIP Key 移除闭环** | 真实点击「取消 VIP」→ API 复核 `VIP keys 数量 0`（已清空）✅ |
| **预设模板闭环** | 新建队列抽屉内 4 个模板按钮齐全（`qos-preset-realtime/agent/general/batch`）；点击「实时生产 P1 · 40%」后：`max_wait 10→3`、`max_pct 60→80`、模板按钮 `aria-pressed=true` 高亮；`min_pct` 因剩余额度受限由 40 自动收敛为 20（防 `∑min_pct>100`，符合设计） |

**方法学经验（重要）**：对 Vue 组件用 JS `element.click()` 派发合成事件**不触发**其处理逻辑（表现为 toast 出现但状态不变，易误判为产品缺陷）；必须使用 **真实鼠标点击**（`chrome_click`）。本轮曾因此一度误判「取消 VIP 失效」，经真实点击复验后确认功能正常。

#### UX-01 弱网/快切竞态 —— ⚠️ 工具受限，未执行

**阻塞原因**：`chrome_emulate` 在本机扩展 v0.21.0 下**任何调用都失败**：`EMULATION_FAILED: Failed to deserialize params.timezoneId - mandatory field missing`（视口、网络、时区等参数均无效，属扩展侧参数序列化缺陷）。`window.resizeTo()` 亦被浏览器策略阻止。

**替代建议**：① 修复扩展 `chrome_emulate` 后重测；② 或改用 Playwright/Puppeteer 的 `page.route` + `setViewportSize`；③ 或由 `chrome_mock` 增强「延迟响应」能力后模拟慢接口。

#### UX-03 多分辨率排版 —— ⚠️ 部分验证（当前视口）

| 项 | 结果 |
| --- | --- |
| 当前视口 | `1456 × 889` |
| 横向溢出 | **无**（`scrollWidth == clientWidth`，溢出 0px） |
| 响应式能力 | 页面实际使用 `sm:` / `md:` 断点、`grid-cols-*` 与 `flex-wrap`，具备响应式基础 |
| 1280 / 1440 / 1920 三档 | **未能切换**（同 UX-01 的 `chrome_emulate` 缺陷） |


### 8.37 第十四轮补充：REAL-01 Agent 多轮工具调用 + 粘性（2026-12-03）

**构造**：`glm-5.3-flash`（account9 fast / account10 normal）；固定会话 `user=real01-agent-session-01`，带 `tools=[get_weather]` 连续多轮。

| 阶段 | 动作 | 结果 |
| --- | --- | --- |
| 1 多轮粘性 | 同会话连续 5 轮 | 5/5 均 `finish_reason=tool_calls` 且**全部命中 account 9**（1284~2035ms）；粘性保持 ✅ |
| 2 工具结果回传 | 带 `role=tool` 结果回传 2 轮 | 均走 account 9（`finish_reason=length`，本轮 `max_tokens=64` 截断属正常） ✅ |
| 3 优先级压低 | account9 `priority` 临时改 99 | 仍全走 9 —— 说明**粘性优先于优先级**（粘性节点可用时不漂移） |
| 4 容量占满 | account9 `concurrency=1`，并发 3 路 | 节点分布 `[10, 10, 9]`：**2 路切走到 account 10**（软漂移生效）✅ |
| 5 恢复后回原节点 | account9 `concurrency` 恢复 4，再发 1 轮 | **仍落 account 10**，未回原节点 9 |

**结论**：核心行为「多轮 KV Cache 粘性 + 满载切走」验证通过。第 5 步未回原节点符合「粘性绑定跟随最近一次成功节点」的常见语义（切到 10 后绑定即更新为 10），非缺陷；若产品要求「异常恢复后回到原节点」，需额外保留原始绑定字段，属增强需求。

**还原**：account9 `concurrency` 回 4、`priority` 回 1；两节点 `load_factor` 均为 1。

### 8.38 第十四轮补充：ABN-10 Redis Fail-Open（**FAIL：发现 P1-5**）（2026-12-03）

**构造**：`docker stop -t 1 gatex-preview-gatex-redis-1` 停 Redis 约 10s，期间连发 3 个请求，随后恢复。

| 阶段 | 结果 |
| --- | --- |
| 基线（Redis 正常） | 2/2 `200`（1023 / 1052 ms） |
| **Redis 停止** | **3/3 `503`**（6326 / 2224 / 2086 ms） |
| Redis 恢复（6s healthy） | 2/2 `200`（1017 / 1060 ms） |

**根因（日志证据）**：

```
openai_chat_completions.account_select_failed ... error: "dial tcp: lookup gatex-redis on 127.0.0.11:53: server misbehaving", excluded_account_count: 0
[Scheduler] outbox watermark read failed: dial tcp: lookup gatex-redis ...
```

失败发生在 **选号阶段（`SelectAccountWithScheduler`）/ 调度快照**，而非 QoS 准入层。即 QoS 的 `warnFailOpen` 尚未执行，请求已在上游调度层因 Redis 不可用而失败。

**与设计不符**：设计文档「自审修正 10 项」中 **P1 #8** 明确约定「使用独立 `ContextTimeoutEnabled=true` 客户端（`AdmitTimeout=200ms` / `HealthReadTimeout=100ms`），**Redis 故障 Fail-Open**」。实测端到端为 **503 硬失败**，Fail-Open 未覆盖调度选号路径。

**影响**：Redis 成为**单点硬依赖** —— Redis 不可用（重启、网络抖动、故障切换）时整个网关不可用，与"高可用降级"目标不符。这也解释了为何 `DIST-*` 双副本用例需要专门验证 Redis 一致性。

**建议**：为调度选号/快照路径补齐 Fail-Open（如 Redis 不可用时降级为「按静态快照 + 跳过负载加权」或直接放行到默认账号池），并补充对应单测；或明确在部署文档中声明 Redis 为不可降级的单点，配套 Redis 高可用（Sentinel/Cluster）要求。

**环境**：Redis 已恢复 healthy，后续请求 200，无残留影响。

### 8.39 第十四轮补充：PERF-07 PG 写锁竞争（2026-12-03）

**构造**：20 个并发线程同时 `PUT /admin/qos/queues/3`（随机 `per_key_max` 0~3），全量请求体走 Advisory Lock `0x4741544558000010` 事务。

| 观测 | 数据 |
| --- | --- |
| 总耗时 | **0.3s** |
| 结果分布 | `{'ok': 20}` —— **20/20 全部成功**，零 5xx、零 409、零死锁 |
| `∑min_pct` | **100**（并发写后仍平账） |
| 各队列 | `realtime-cs 40/80 pkm4`、`rd-agent 30/60 pkm1`、`batch-qa 10/30 pkm2`、`default 20/100 pkm0` |
| PG 锁残留 | 无（`pg_locks` advisory 为空、无长事务） |

> **排障记录**：首次执行时 SSH 侧 heredoc 未闭合导致命令挂起（脚本未落盘、网关零请求），易误判为「并发写死锁」。已改为 `scp` 上传脚本再执行。**结论：Advisory Lock 串行化正确，无锁竞争问题。**

**还原**：`rd-agent per_key_max` 回 3。

### 8.40 第十四轮补充：REAL-07 多协议共享池（2026-12-03）

**构造**：同时发起 3 路 Anthropic 协议（`POST /v1/messages`，`minimax-m3-anthropic`，`cm=4`）与 3 路 OpenAI 协议（`POST /v1/chat/completions`，`minimax-m3`，`cm=10`）。

| 观测 | 数据 |
| --- | --- |
| 基线 | `minimax-m3` (0,0,cm10)、`minimax-m3-anthropic` (0,0,cm4) |
| 并发中 `inflight` 峰值 | `minimax-m3-anthropic = 3`、`minimax-m3 = 3` —— **两池独立且计数准确** |
| 请求结果 | 6/6 `200`（1.36~2.02s），无相互阻塞 |
| 结束后 | 两池均归 `(0,0)`，零残留 |

**结论**：跨协议（Anthropic `/v1/messages` + OpenAI `/v1/chat/completions`）的 QoS 准入、并发计数与释放均正确，无重复计数或跨协议串扰。

### 8.41 第十四轮补充：PERF-08 HealthStore 饱和（部分验证）（2026-12-03）

**构造**：`mock-pro`（桩 `ttft=60ms,duration=100ms`），100 线程**流式**请求持续 60s；每 5s 采样 `inflight/waiting`，压测前后读 `gatex:routing:health:15` 的 `ttft_samples`。

| 指标 | 数据 |
| --- | --- |
| 总请求 | **13003**，成功率 **100%**（全 `200`） |
| 延迟 | P50 **361ms** / P95 **1349ms** / P99 **1464ms** |
| 实际 QPS | ≈ **217**（受 `cm=50` 与桩延迟限制，未达 500 目标） |
| 峰值 `inflight / waiting` | **60 / 86**（队列排队正常，wakeup 生效） |
| `ttft_samples` | **0 → 500**，正好达到 `MaxTTFTWindowSamples=500` 后滚动 |

**结论**：
1. QoS 在持续高压下 **100% 成功、零错误**，`waiting` 峰值 86 说明排队与唤醒链路正常；
2. TTFT 样本正常写入并达到窗口上限 500 后按设计**滚动丢弃最旧样本**（非异常丢失）；
3. **未能压满 `healthAsyncQueueSize=4096` 异步队列**（217 QPS 远低于饱和阈值），故「队列饱和丢样本」场景**未验证**，标注部分验证。

**可观测性缺口（新发现，观察项）**：`HealthStore.DroppedSamples()` 已实现但**从未被任何 API/日志/指标调用**（全仓 grep 零调用点），运维无法观测异步队列丢样本情况。建议在 `/admin/qos/metrics` 或 Ops 面板暴露该计数。

**方法论纠错**：首轮压测误用**非流式**请求，导致 `FirstTokenMs=nil`、TTFT 样本恒为 0，一度疑似「样本不写入」缺陷；改用流式后样本正常增长 500。非流式无「首字」概念，不记 TTFT 属正确行为。

**还原**：`mock-pro capped_cm` 回 0、account15 `concurrency` 回 50（`cm` 回 50）；全局 `inflight/waiting` 归零。

### 8.42 第十四轮补充：PERF-05 通过 / PERF-06 部分（2026-12-03）

#### PERF-05 100ms 轮询风暴 —— ✅ 通过

**构造**：`mock-pro capped_cm=20`（`inflight` 借满 12 = 20 − realtime 硬预留 8），300 并发持续请求 120s；每 10s 采样 `inflight/waiting` 与 Redis CPU。

| 指标 | 数据 |
| --- | --- |
| `inflight` | 全程稳定 **12**（借满且不超卖） |
| `waiting` | 全程稳定 **40**（队列满后即时拒绝，未雪崩） |
| Redis CPU 峰值 | **47.1%**（红线 <75%）✅ |
| Fail-Open / AdmitTimeout 误触发 | **0 条**（`grep fail.open|failing open|AdmitTimeout|redis unavailable` 全零）✅ |
| 总请求 / 成功 | 268987 / 7038（2.6%），其余 261949 为 `429 queue_full` |
| Redis SLOWLOG | 唯一一条 **10.5ms**（`concurrency:account:15` 键，非 QoS 脚本），远低于 200ms `AdmitTimeout` |

**结论**：100ms 轮询在持续高压下 Redis 单核 CPU 仅 ~47%，零 Fail-Open 误触发，背压（queue_full 即时拒绝）稳定，无雪崩。2.6% 成功率是 300 并发 vs `cm=20` 的预期背压结果，非异常。

#### PERF-06 Goroutine / 内存审计 —— ⚠️ 部分验证

**构造**：`mock-pro` 容量临时提到 200，200 路并发 `duration_ms=45000` 长流；期间每 4s 采样 `docker stats` 内存，停流后静置 30s 复查。

| 指标 | 数据 |
| --- | --- |
| 内存（基线 → 静置后） | **180.4 MiB → 180.5 MiB**（**+0.06%**，远优于 ±5% 目标）✅ |
| 长流结果 | 200 路中 120 成功、80 被 `429`（容量与队列限制） |
| Goroutine 数 | **无法获取** ❌ |

**阻塞原因（新发现，观察项）**：`/debug/pprof/goroutine?debug=1` 返回的是 **SPA 的 `index.html`**（`content_type: text/html`，3049 字节），说明 **pprof 端点未真正挂载，被前端 SPA fallback 拦截**。生产环境无法通过 pprof 做 Goroutine/堆诊断。

**建议**：① 显式挂载 `net/http/pprof`（或在生产关闭并在测试环境开放）；② 至少暴露 `runtime.NumGoroutine()` 与 `MemStats` 到 `/admin/qos/metrics` 或 Ops 面板；③ 修复后按 500~1000 路重测。

**还原**：account15 `concurrency` 回 50、`capped_cm` 回 0（`cm` 回 50）；全局 `inflight/waiting` 归零。

### 8.43 第十四轮补充：DIST-01~04 双副本（**已解锁，全部通过**）（2026-12-03）

**环境搭建**：`docker run` 起第二副本 `gatex-replica-2`（`gatex-preview:local`，端口 `8022:8080`，`--network gatex-preview_gatex-preview-net`），与副本 A（8021）**共享同一 PostgreSQL 与 Redis**，`healthy@30s`。

#### DIST-01 双副本防超卖 / 跨实例唤醒 —— ✅ 通过

| 子项 | 数据 |
| --- | --- |
| 防超卖 | A/B 各 20 并发（共 40，`cm=20`）：**40/40 全部 200**；Redis 活槽 `ZCOUNT` 峰值 **12**（= 20 − hard reserve 8），**无超卖** |
| 口径一致 | 采样中 **A 视角 `inflight` == B 视角 `inflight`**（同一时刻均为 12），共享 Redis 计数正确 |
| **跨实例唤醒** | A 占满 12 槽后，B 发起 1 个排队请求：**耗时 9.53s = 3.53s 等待 + 6s 执行**，即 A 在 t≈6s 释放时**立即唤醒** B 的排队者（未等到 `max_wait` 超时）✅ |
| 终态 | 两副本 `(cm,inflight,waiting)` 均回 `(20,0,0)` |

#### DIST-02 双副本 30s 防抖收敛 —— ✅ 通过（含 3s 收敛窗口）

| 阶段 | 观测 |
| --- | --- |
| 扩容 `20→40` | T+3~30s 两侧均 `(effective=20, raw=40, debounce=true)`；**T+33s B 先转 `(40,40,false)`、A 仍 `(20,40,true)`**；**T+36s 两侧均 `(40,40,false)` 收敛** |
| 降容 `40→10` | **T+2s 两侧均 `(10,10,false)`**，立即生效且一致 |

**结论**：扩容防抖最终收敛（约 33~36s），降容立即同步。存在 **~3s 的收敛窗口不一致**（两副本各自独立计时 +30s，触发时刻天然有几秒偏差），属分布式防抖的预期特性，非缺陷；若业务要求严格同时生效，需改为「由单一权威时间源统一触发」。

#### DIST-03 双副本配置热同步 —— ✅ 通过

从副本 A 发起配置变更，两侧 `raw_cm` 在 **≤3s** 内一致（T+3s 采样即同步），远优于 10s 设计窗口。

#### DIST-04 双副本探针/指标观测 —— ✅ 通过

两副本 `/admin/qos/metrics` 返回的 `effective_cm / inflight / waiting / debounce_pending` 在全部采样点**完全一致**（除上述 3s 收敛窗口），无重复计数。

### 8.44 第十四轮补充：SOAK / UX-04 长跑启动（2026-12-04 00:01）

| 用例 | 启动方式 | 初始状态 |
| --- | --- | --- |
| **SOAK** 2h 工作日剧本 | `systemd-run --unit=gatex-soak`（避免 SSH 断开被杀），脚本 `/tmp/soak.py`，日志 `/tmp/soak.log` | 首窗口 `n=16 ok=16 err=0`，内存 100.6MiB，全局无残留 inflight |
| **UX-04** 长时挂机 1h | Chrome 页 `http://10.1.251.235:8021/platform/qos-queues/panorama`（含实时刷新） | JS heap **7MB**，DOM ready，页面正常渲染「并发运行全景」 |

**SOAK 剧本设计**：每 5 分钟一个窗口，窗口内随机 10~25 并发、随机模型（`mock-pro`/`mock-flash`）、随机流式/非流式，逐窗口记录 `n/ok/err`、容器内存、全局非零 inflight 项，用于观察内存爬升与计数漂移。

**待回收结果**：2h 后检查 SOAK 汇总（成功率、内存趋势、是否有 inflight 漂移）；1h 后检查 UX-04（JS heap 增长、JS 错误数、数据是否仍刷新）。

### 8.45 P1-4 根因分析（纯代码+单测，未部署）（2026-12-04）

**目标**：定位 `smooth-weight` 未按 `load_factor` 分流的原因。采用「单测验证算法 → 排除法定位集成层」策略，全程未改动运行中的服务（SOAK 正在跑）。

#### 步骤 1：单测直接验证 `WeightCreditTracker`

临时测试（跑完即删）构造 `acct9 weight=1 / acct10 weight=9`，连续 `Reserve + Settle` 20 轮：

| 场景 | 结果 | 结论 |
| --- | --- | --- |
| 无粘性（`boundID=0`, `tolerance=1`） | `first` 分布 **`{10:18, 9:2}`** | 精确符合 9:1 权重 ✅ |
| 有粘性（`boundID=9`, `tolerance=1`） | 分布 **`{10:16, 9:4}`**，第 3 轮起即 `escaped=9` 切到 10 | 粘性只延后 2 轮，仍按权重 ✅ |

> **结论：`WeightCreditTracker` 算法本身完全正确**，问题不在 `weight_credit.go` 的核心逻辑。

#### 步骤 2：排除法排查集成层

| 假设 | 验证 | 结论 |
| --- | --- | --- |
| `EffectiveLoadFactor()` 动态变化导致信用被反复清零 | 源码为**静态**（返回 `LoadFactor` 或 `Concurrency`） | ❌ 排除 |
| `Settle` 回滚了信用 | 源码：`selectedID == chargedID` 时**不做任何事**，保持 Reserve 的扣减 | ❌ 排除 |
| `tier` 不稳定导致每次 key 变化 | `tier = c.Priority`，为静态配置值 | ❌ 排除 |
| 权重变更清零逻辑误触发 | 仅当 `state.weights[id] != m.Weight` 才清，静态权重不触发 | ❌ 排除 |
| **每层只有 1 个成员 → `len(members)<=1` 短路** | 当两节点 `priority` **不同**时，各自成层、每层 1 个成员，weight 分支被完全绕过；**实测第一次请求就选 9**，与「members 只有 1 个」的现象吻合 | ⚠️ **高度可疑** |
| **策略未解析到 weight（回退到 `default-affinity`）** | `ResolvePolicy` 回退链：`policyID` 无效 → `DefaultPolicyID` → `fallbackBuiltinPolicy`；而 `ModeDefault` 是**粘性优先**，天然「永远选同一个」 | ⚠️ **高度可疑** |

#### 步骤 3：结论与待验证项

**已确定**：算法无误；缺陷位于**集成层**（候选集合构建 或 策略解析）。

两个最可能的根因：
1. **候选池只含单个节点**（`priority` 分层后每层 1 个 → weight 逻辑被 `len(members)<=1` 短路）；
2. **生效策略发生回退**（`rc.PolicyID` 未正确传递 → 回退到 `default-affinity`，其「粘性优先」语义会表现为恒定选同一节点）。

**为何两次实测都像「总是选 account 9」**：两种根因的**可观测表现完全一致**，无法仅凭外部行为区分，**必须在代码中加临时日志**才能定论。

**建议研发验证步骤**：
1. 在 `engine.go:rankSingleTier` 入口打印 `tier / len(members) / policy.SelectionMode / ws!=nil`；
2. 在 `ResolvePolicy` 打印 `in.PolicyID` 与实际命中的 `policy.ID`；
3. 若 `len(members)<=1` → 属「同优先级分层」设计问题，需改为「同 priority 层内按权重」而非逐层短路；
4. 若 `policy.ID != 6` → 属 `rc.PolicyID` 传递链路问题，修复后 weight 即生效。

**注**：本分析未修改任何仓库文件（临时单测已删除），不影响正在运行的 SOAK。

### 8.46 P1-5 根因分析（纯代码，未部署）（2026-12-04）

**目标**：定位「Redis 故障时未按设计 Fail-Open」的具体失败点。

#### 已排除：负载读取路径本身是容错的

`internal/service/openai_account_scheduler.go:1496-1501`：

```go
loadMap := map[int64]*AccountLoadInfo{}
if s.service.concurrencyService != nil {
    if batchLoad, loadErr := s.service.concurrencyService.GetAccountsLoadBatch(ctx, loadReq); loadErr == nil {
        loadMap = batchLoad
    }
}
```

`loadErr` 非 nil 时**静默降级为空 map**，继续选号 —— 该路径**已符合 Fail-Open 设计**，不是 503 的来源。

#### 仍未定位的部分

ABN-10 日志显示 `openai_chat_completions.account_select_failed` 且 `error: "dial tcp: lookup gatex-redis ..."`、`excluded_account_count: 0`，说明**是 `SelectAccountWithScheduler` 整体返回了该 error**，而非负载读取。

可能的上游 Redis 调用点（待逐一排查）：
1. `concurrencyService` 的其他方法（如账号槽位预检、等待队列计数）；
2. `scheduler_snapshot_service`（日志同时出现 `[Scheduler] outbox watermark read failed`）；
3. `GetAccountsLoadBatch` 之外的批量并发读取。

**建议研发验证**：在 `SelectAccountWithScheduler` 的每个 error 返回点打印调用栈；重点检查是否存在「Redis error 直接 `return nil, err`」而非降级的分支。

**注**：本分析未修改任何文件。

### 8.47 第十四轮补充：UI-09 全景大图多模型自适应（13 模型，**通过**）（2026-12-04）

**构造**：临时发布 2 个桩模型 `mock-slow`(id19, src acct11) 与 `mock-fallback`(id20, src acct12)，使已发布模型数 **11 → 13**（>12）。

| 视图 | 观测 | 结论 |
| --- | --- | --- |
| 拓扑视图（13 模型） | 横幅「**已默认展示负载最高的 8 个模型（共 13 个）**以保持链路清晰」；按钮「**展开全部 13 个模型**」；KPI「承载 13 个」 | 折叠阈值 `TOPOLOGY_COLLAPSE_MODELS=8` 正确触发 ✅ |
| 点击展开 | 横幅消失；按钮变为「**仅看前 8 个热点模型**」 | 展开/收起闭环正常 ✅ |
| 矩阵视图（13 模型） | 表格 **13 行 × 4 队列**，表头「对外模型与总水位」「上游供给节点」齐全 | >12 模型矩阵渲染正常 ✅ |

**副产物**：验证了 `TOPOLOGY_COLLAPSE_MODELS = 8` 与 i18n 文案 `{shown}/{total}` 变量替换正确。

**还原**：已下架并删除 `mock-slow`(19)、`mock-fallback`(20)，模型数回到 11。

### 8.48 PERF-08 重跑（cm=300，仍未能压满异步队列）（2026-12-04）

**构造**：`mock-pro` 容量临时提到 **300**（account15 `concurrency=300` + `capped_cm=300`），桩 `ttft=20ms / duration=20ms`，300 并发流式 90s。

| 指标 | 结果 |
| --- | --- |
| 总请求 / 成功率 | **14087 / 100%**（全 200） |
| 实际 QPS | **≈157**（反而低于首跑 217） |
| 延迟 | P50 **2152ms** / P95 3774ms / P99 4709ms |
| `ttft_samples` | 20 → **500**（持续顶在窗口上限，滚动正常） |
| 容器内存 | 88 MiB → **221 MiB**（+133MiB，与 300 并发规模匹配；压测后未立即回落，Go GC 未归还 OS，属正常） |

**关键判断**：QPS 不升反降，且 P50 达 2.1s —— 说明 **300 并发下瓶颈是 Python 单进程 Mock 桩（GIL + 线程模型），不是网关**。因此仍**无法达到 500+ QPS**，「压满 `healthAsyncQueueSize=4096`」场景继续无法验证。

**结论**：PERF-08 维持「部分验证」。已确证的部分：高压下 100% 成功、样本窗口 500 滚动正常、内存与并发规模线性匹配无泄漏迹象。**未验证部分需更快的上游**（非 Python 桩）或多桩并行分流。

**还原**：account15 `concurrency` 回 50、`capped_cm` 回 0（`cm` 回 50）。

### 8.49 FLOW-03 维度互斥拓扑尝试（未能完成，发现新线索）（2026-12-04）

**构造**：把 `mock-flash` 改为**双 primary**（acct13 + acct14 均为 `primary`），并给两桩设置**维度互斥**行为：

| 节点 | 桩参数 | TTFT | 生成耗时 | TPOT |
| --- | --- | --- | --- | --- |
| acct13 (18091) | `ttft=2000ms, duration=2500ms` | 2000ms（**差**） | 500ms | ~21.7ms/tok（**优**） |
| acct14 (18090) | `ttft=100ms, duration=5000ms` | 100ms（**优**） | 4900ms | ~213ms/tok（**差**） |

**两轮结果**：4 种模板（TTFT/Default/TPOT/Weight）**全部选 acct14**，平均耗时 5.05s。

**第二轮做了预热**（把 14 的 priority 压到 99，让 13 先接 12 次流量建立样本），结果**仍全部选 14**。

**根因（Redis 实证）**：

```
acct13: ttft_ewma=1408.5  tpot_ewma=69.235  ttft_samples=16 条（含 2002~2004ms 新样本）
acct14: ttft_ewma=(空)    tpot_ewma=(空)     ttft_samples=(空)   ← 整个 health key 无数据
```

**关键发现（新观察项）**：`acct14` 被实际调用了 6~12 次且全部 `200`（日志确认 `account_id: 14`），但其 `gatex:routing:health:14` **完全没有任何样本**（TTFT/TPOT 均空）。而 acct13 数据完整。这导致：

1. TTFT/TPOT 模板排序时 acct14「无数据」被当作最优/未知，从而**恒定压过有数据的 acct13**；
2. 无法构造公平的「维度互斥」比较，FLOW-03 因而**无法完成**。

**待查**：为何部分账号（本例 acct14，作为 fallback 源存在已久、本次临时提升为 primary）的成功调用**未写入健康样本**。可能路径：`recordGatexRoutingSuccess` 仅在 `applyUsageBilling` 的 `result.Applied` 为真时触发；若该账号走的是「零成本/免计费」或备源特殊结算路径，则样本被跳过。

**还原**：`mock-flash` 源已回 `13 primary / 14 fallback`，桩已 `reset`，Key6 回 `default`。

### 8.50 第十四轮收尾：SOAK / UX-04 长跑结果（**均通过**）（2026-12-04）

#### SOAK 2h 工作日剧本 —— ✅ 通过

**脚本**：`systemd-run gatex-soak`，每窗口随机 10~25 并发、随机 `mock-pro`/`mock-flash`、随机流式/非流式，逐窗口记录 `n/ok/err`、容器内存、全局非零 inflight。

| 指标 | 数据 |
| --- | --- |
| 运行时长 | **约 118 分钟（接近满 2h 目标）** |
| 窗口数 | **27 个** |
| 累计请求 | **491** |
| 成功 / 失败 | **491 / 0** → **成功率 100.00%** |
| 内存 | 首 **100.6** → 末 **103.3 MiB**（**+2.7%**，远优于 ±5% 目标）；min 88.0（max 221.5 为 PERF-08 压测干扰，非 SOAK 自身） |
| 非零 inflight 窗口 | 仅 **1 次**（T+50，由我中途改 `mock-flash` 源导致，次窗口即归零，**非泄漏**） |

**结论**：2 小时混合负载下 **零错误、无内存泄漏、无计数漂移**，长跑稳定性达标。

#### UX-04 长时挂机 —— ✅ 通过（远超要求）

**页面**：`/platform/qos-queues/panorama`（含实时刷新的全景页），要求 1 小时，实际保持 **7.6 小时**。

| 指标 | 数据 |
| --- | --- |
| 存活时长 | **457 分钟（7 小时 37 分）** |
| JS Heap | 初始 **7MB** → 7.6h 后仍 **7MB**（**零增长**） |
| 数据刷新 | 正常（「上游物理并发」等指标持续显示） |
| JS 错误 | **0** |

**结论**：长时间挂机无内存泄漏、无数据停滞、无错误累积。
