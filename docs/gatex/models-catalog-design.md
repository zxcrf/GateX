# 模型目录、公共分组、模型供应商接入设计（草案，2026-11-26）

来源：Fable 只读调查（`fable-design`），待负责人确认 §6 后才实现。GateX 路径相对 `backend/internal/`，AIStack 路径相对 `aistack-tcl/`。标「待 S0 验证」的是读了代码但没跑过的判断。

## 1. 核心冲突：团队×模型授权表 + 一处钩子（方案 A′）

新表 `gatex_team_models` 记录团队可用模型；在网关链上加一处 `GATEX-HOOK`，把「本团队已授权的模型集合」作为本次请求的分组白名单，交给上游已有的白名单机制执行。全平台只有一个公共分组。

调查发现：

- **AIStack 并不是只有一个分组**。公共分组承载全员可用的模型；「某用户可用某模型」是给每个用户建一个隐藏分组 + 渠道，再把该用户的 Key 改绑过去（`backend/internal/modules/modelcatalog/user_access_model.go:25-38`，`user_access_sync.go:48-101`）。
- **上游已有分组级模型白名单**：`server/middleware/group_model_allowlist.go:31-89`，挂在所有网关链上（`server/routes/gateway.go:61,206,364,392,409,522,539`）；WebSocket 逐帧校验 `handler/openai_gateway_handler.go:4114-4124`；`/v1/models` 过滤 `handler/gateway_handler.go:1180-1216,1300-1312`、`handler/gemini_v1beta_handler.go:53-125`。
- **上游已有 composite 平台分组**，一个分组跨供应商、按模型解析平台（`service/composite_route_resolver.go:97-131`）。简易模式下不能建（`service/admin_group.go:396`）。

| 选项 | 执行点 | 热路径 | 上游改动 | 结论 |
|---|---|---|---|---|
| A′ 授权表 + 白名单投影钩子 | `routes/gateway.go:61` 包一层 `GroupModelAllowlist()` | 进程内 map 查找 + 浅拷贝 | 1 文件 1 行 | 推荐 |
| A 授权表 + 调度层钩子 | `gateway_forward.go:984`、`openai_gateway_service.go:647` | 同上 | 2 处，需传身份 | 不推荐：拒绝变成「无可用账号」，`/v1/models` 不过滤 |
| B 每团队渠道 | — | — | — | 不成立：一个分组一个渠道（`channel_service.go:344-345`） |
| C 每团队隐藏分组（AIStack 做法） | 沿用 `allowed_groups` 投影 | 0 | 0 | 不推荐：每次发布对账「团队数 + 1」套分组和渠道，存量 Key 必须改绑，路由、调度、用量按分组裂开 |

A′ 做法：
- `routes/gateway.go:61` 改为 `middleware.GatexModelGrants(middleware.GroupModelAllowlist())`，在 `apiKeyAuth` 之后运行。
- Key 的分组是公共分组时：把 context 里的 `APIKey`、`Group` 换成浅拷贝，`ModelAllowlist = {Enabled: true, Models: 本团队已授权且已发布的编码}`。准入、WS 逐帧、模型列表都随之按团队生效。
- 非公共分组原样放行，存量 Key 不受影响。
- 快照 `map[native_user_id] → 白名单`，`atomic.Value` 持有；变更经「Redis 计数 + 2 秒轮询（计数和变更日志指纹）」重载，30 秒无条件兜底（不是 pub/sub）；未就绪时拒绝。
- 未授权报错沿用上游 404 `Model "x" is not available for this group`。
- 待 S0 验证：`setGroupContext` 在分组 ID 相同时跳过（`api_key_auth.go:395`）；所有读取点是否拿到拷贝；WS 会话撤销后何时生效。
- 授权粒度：团队级（成员行一人一团队一个上游用户，`gatex/store/members.go:254`）。

## 2. 目录数据模型与发布

| 表 | 主要列 |
|---|---|
| `gatex_models` | `code`（小写唯一）、`platform`、`status` draft/published/delisted、`access` all_teams/granted、`draft_version_id`、`published_version_id`、`last_publish_error`、`row_version`、`deleted_at` |
| `gatex_model_versions` | 不可变快照：`version_no`、显示名、供应商、模型类型、上下文窗口、描述、`billing_mode`、`prices` jsonb（单位同 `service/channel.go:90-113`） |
| `gatex_model_sources` | `version_id`、`account_id`、`upstream_model`、`enabled`；唯一 `(version_id, account_id)` |
| `gatex_team_models` | `team_id`、`model_id`、`granted_by_member_id` |
| `gatex_public_gateway` | 单行：`group_id`、`channel_id`、`applied_summary` jsonb、`desired_rev`、`applied_rev`、`last_error` |
| `gatex_providers` | `account_id` 主键、`kind` self_hosted/vendor/external、`vendor`、`model_type`、`context_window`、`metrics_url` |

发布 = 由全部已发布版本算出目标态，整体覆盖写：
1. 账号：来源账号 `credentials.model_mapping` 增补 `{code → upstream_model}`，并加入公共分组（只增减这一项）。写法按 `providers-routing-notes.md:9-11`。
2. 渠道：`restrict_models=true`，`billing_model_source=requested`，每个模型一条 `model_pricing`；渠道级 `model_mapping` 留空。
3. composite 路由：每个模型一条精确路由指向目标平台（`composite_route_resolver.go:115-129,141-148`）。
4. 分组：`model_allowlist` = 已发布编码（钩子失效时兜底），`rate_multiplier = 1`。

- 顺序：上架 1→4，最后放开白名单；下架反序。
- 幂等：全量计算，PG advisory lock 串行。
- 部分失败：不回滚，不切 `published_version_id`，记 `last_error`，重试收敛。
- 漂移：`applied_summary` 与上游实际态比对，目录页显示差异并提供「重新对账」；后台 5 分钟巡检只告警。
- 旧分组定价：Key 迁完之前原样保留；公共分组倍率 1，目录价即售价。差异化价格以后可用用户×分组倍率覆盖（`service/user_group_rate.go`）。
- `ModelCatalogView.vue` 改读 GateX 目录接口。

## 2a. 映射（旧名称，2026-12-04，分支 `wip/catalog-alias`）

用户原话：「我们定义的模型名称都是标准的……之前老 AI 网关暴露给用户的模型名千奇百怪……需要增加一个『映射』的类型（不是映射的需要与之区分），并且运维监控中并发/排队只看不是映射的模型」。

**定义**：映射是一个旧名称（保留大小写，如 `GLM-5.3`），指向一个标准模型。调用映射就是调用它的标准模型：同样的来源、价格、可用范围。映射没有自己的来源、价格和版本；只能指向标准模型，不能链式指向。

**数据**（迁移 `gatex_0024_model_aliases.sql`）
- 表 `gatex_model_aliases(id, alias, model_id → gatex_models ON DELETE CASCADE, row_version, created_by_member_id, updated_by_member_id, created_at, updated_at)`。
- 名称格式和编码相同，但保留大小写。不能含 `:`，Gemini 平台的模型不能有含 `/` 的映射。一次最多加 50 个，一个模型最多 100 个。
- 名称按「定价键」比较，键由 `gatex_name_key()` 算出，就是上游渠道定价的键：去掉首尾空白、转小写，`claude-*` 再把 `.` 当作 `-`（Go 侧是 `service.GatexPricingNameKey`，有测试把它钉在上游的 `normalizeChannelPricingModelName` 上）。
  - 键相同的两个名字在上游是同一条价格，渠道同时列两条会被拒绝，导致整次对账失败。
  - 因此映射与其他映射、与其他模型的编码键都不能相同（唯一索引 `gatex_model_aliases_name_key`）；编码与编码、编码与映射之间也一样。
  - 唯一的例外是自己编码的另一种写法（如 `GLM-5.3` 之于 `glm-5.3`）。它可以登记，不单独定价，用编码的价格。
- 变体冲突：分组白名单会接受候选写法（`-thinking`、推理强度后缀、`models/` 前缀、大小写）。所以两个在服务中的模型，只要它们的名字（编码或映射）互为候选写法，就不能共存，除非两边都是 access=all。
  - 写入时检查：`servedNameConflict`。
  - 对账时再检查一次：`dropConflicts`，剔除授权一方；两边都是授权模型就都剔除。

**生效**
- 标准模型在服务中时映射才生效：已发布，或发布进行中且新版本失败、回落到已发布版本。生效的映射有一条精确 composite 路由，把请求体的 model 改写成编码。
- 标准模型下架或未发布时，映射和不存在的模型一样返回 404。删除从未发布过的草稿时，它的映射一并删除（用户决定），确认框会写明数量。
- 已下架的模型也可以删除（2026-12-07，用户要求「下架的模型要支持删除」；迁移 `gatex_0025_delete_delisted_models.sql`）：全部版本（含已冻结的）、来源、映射和保留的成员授权一并删除，编码和映射名随后可以重新使用；确认框写明映射和授权的数量。在服务中的模型、发布或下架还没对账完成（下架未完成、待发布）的模型不能删除，数据库触发器 `gatex_models_delete_guard` 也拦着；已冻结的版本仍不能单独删除，只能随模型一起删。删除不触发对账：下架对账完成后上游已经没有它。
- 对账把映射写进 `applied_summary.aliases`（映射 → 编码）；这一项变化时由触发器记入变更日志。
- 成员快照只在已应用的路由指向映射当前的目标时才把映射发给对应的人。所以映射改指向后、路由重写之前，谁也调不了它，避免借旧路由按新模型的可用范围调到旧模型。
- 公共分组的请求必须解析到一条精确路由，且路由的编码在调用者自己的投影里（`GatexRefuseRoute`，WS 首帧和之后每一轮都检查）。没登记的变体写法（`-thinking`、推理后缀、大小写不同）没有精确路由，一律 404。用户决定这类请求保持现状、不加 hook；修复后它们从原来的 503/400 变成 404，负责人已接受这一变化。

**大小写**
- 映射保留大小写；路由按原样精确比较。
- 白名单和定价不区分大小写（定价另外把 claude 的 `.`/`-` 视为同一个），所以自己编码的大小写写法不单独进白名单、不单独定价。
- `/v1/models` 不列这类写法；广场把它们列在标准模型下的兼容名称里。

**计费**
- 公共渠道按请求名计费（`billing_model_source=requested`），每个映射有一条与标准模型相同的价格（自己编码的另一种写法除外）。
- usage_logs 中，`model` 记编码，`requested_model` 记映射名。用映射名调用时，响应里的 `model` 返回标准编码（用户决定，保持现状）。
- 改指向时，映射这条价格先后计两个模型的调用：路由重写前计旧模型，重写后计新模型。
  - 对账先写两者中较高的价格（逐项取大），再写路由，最后写新价格。
  - 两个模型计费方式不同时，没有一条价格能同时高于两者：先删映射的路由（这期间拒绝调用），写新价格，再建路由。
  - 中途失败时，映射不会按低于正在服务它的模型的价格计费。

**可见范围**
- access=all 模型的映射：进分组白名单和所有人的投影。
- 授权模型的映射：只给持有该授权的成员，不进白名单，不在别人的广场和 `/team/me/model-aliases` 里出现。
- 模型广场：分两层显示，标准模型下直接列兼容名称，并可按「标准 / 兼容」筛选（用户原话）。匿名访客只看到 access=all 的模型及其映射；快照未加载时，公共分组整个不列。
- 调用明细的模型筛选（负责人决定）：按标准编码筛选，也包含在公共分组上用映射名的调用；按映射名筛选，只匹配 `requested_model`。我的、团队、全平台三种范围都一样。看板不在范围内（用户原话：「用户要的是调用明细按标准模型筛选，看板不在范围内」）：三种看板的卡片、趋势和按模型 / 分组的拆分都按请求时写的模型名，互相对得上；「我的」只有调用明细列表（`GET /usage`）用这个筛选，`GET /usage/stats` 给的是看板卡片，仍按请求名。
- 运维「实时在途」按标准模型计数，没有映射行：取请求的路由结果，否则仅公共分组 Key 按已应用的映射归并。

## 3. 模型供应商接入

| | 私有化部署（一个模型） | 接供应商（多个模型） |
|---|---|---|
| 步骤 | 一屏：填写 → 测试 → 保存 | ① 供应商预设 + API Key ② 勾选/添加模型 ③ 调度参数 |
| 字段 | 模型名称、上游模型 ID、对外编码、协议、Base URL、API Key、模型类型、上下文窗口、并发、Metrics 地址（选填） | 名称、供应商、Base URL（预设带出）、API Key；每模型一行：上游模型名、对外编码、类型、上下文窗口；优先级、并发、负载系数 |
| 上游账号 | 1 个账号，`model_mapping` 一条 | 1 个账号，`model_mapping` 多条 |

- 接供应商用「一个账号 + 映射」，不照搬 AIStack 的一行一账号一模型：并发、429、错误状态都是凭据级的。
- 新建走 GateX 后端接口，`CreateAccount` 带 `SkipDefaultGroupBind`（`service/admin_account.go:501`）；新账号不进任何分组，模型发布时才进公共分组。
- 测试沿用 SSE；失败会置不可调度且不自动恢复，需提示并提供恢复。
- 模型清单以预设自带常用模型为主，加手动添加（`GET /:id/models` 不可靠）。
- 列表加「接入方式」列和分段筛选（私有化部署 / 供应商 / 外部账号）。
- 预设：前端静态表，起点为 AIStack 清单（`page.tsx:177-196`，19 项）；Kimi、智谱、DeepSeek、MiniMax 指向上游原生平台（`service/composite_platform.go:151-158`）。
- 上游没有的字段放 `gatex_providers`，不放 `account.extra`。
- 账号 `model_mapping` 的键即目录来源候选；接入时可勾「同时生成目录草稿」。
- 已有账号（含 OAuth）算「外部账号」：可见、调度字段可改、凭据只读、可作来源；API Key 类可「认领」为供应商。

## 4. 迁移（存量 Key 不停机）

| 阶段 | 动作 | 影响 |
|---|---|---|
| M0 | 建公共分组和渠道；投影时并入每个有效成员的 `allowed_groups` | 无 |
| M1 | 目录回填：按现有渠道定价和账号映射生成草稿，管理员确认后发布 | 无 |
| M2 | 授权换算：团队分组授权 → `gatex_team_models`，出对照报告 | 无 |
| M3 | 新 Key 默认公共分组；团队授权页改为「模型」 | 无 |
| M4 | 按团队分批改绑存量 Key（`service/admin_group.go:1362`），可逐条改回 | 改绑瞬间切换，Key 不变 |
| M5 | 撤销旧分组授权，旧分组停用不删除 | 无 |

M4 预检：近 30 天用过的模型都在「授权 ∩ 已发布」内；新旧价格差异已确认；协议端点在 composite 分组下可用。

## 5. 切片

| 切片 | 内容 | 依赖 | 规模 |
|---|---|---|---|
| S0 | 验证 composite 公共分组跑通 messages、chat、responses、gemini、WS、count_tokens、models；运行模式；包裹层替换 context 可行 | — | 小 |
| S1 | 目录表、草稿/版本 CRUD、目录管理页 | — | 中 |
| S2 | 发布对账、公共网关、漂移检测 | S0、S1 | 大 |
| S3 | 团队模型授权表、快照、钩子、授权页 | S0、S1 | 中 |
| S4 | 供应商两种接入、`gatex_providers`、列表区分 | S1 | 中 |
| S5 | 成员侧目录改读目录；新 Key 默认公共分组 | S2、S3 | 中 |
| S6 | 迁移工具：回填、换算报告、分批改绑与回退 | S2、S3、S5 | 中 |

上游 `GATEX-HOOK`：只有 `server/routes/gateway.go:61` 一处；新增 GateX 文件 `server/middleware/gatex_model_grants.go`；`service/gatex_tripwire_test.go:452-464` 计数加一；`routes/gateway_model_allowlist_test.go:72-97` 只改变量定义行。

## 5a. S0 验证结论（2026-11-26，`s0-verify`，原型提交 `3d7c7ce7f` 在 `wip/s0-spike`，仅作证据）

- 运行模式是 standard（`config.go:2132`），composite 分组可建。§6a#7 的退路不需要。
- composite 公共分组在 messages（流式/非流式）、count_tokens、chat、responses、v1beta、`/v1/models`、WS 上都跑通，计费行正常；别名编码经账号 `model_mapping` 生效。
- 发布和接入必须处理的条件：
  - 分组要 `allow_messages_dispatch=true`，否则用 Anthropic 协议调 OpenAI 模型 403。
  - OpenAI API Key 账号要 extra `openai_apikey_responses_websockets_v2_enabled=true`，否则 WS 1013（`openai_ws_protocol_resolver.go:102`）。
  - composite 下 WS 只支持 OpenAI 兼容模型；会话中途换模型需重连。
  - Gemini 原生 v1beta 只服务 gemini 模型。
  - 每个目录编码必须有精确路由，否则 400。
- A′ 包裹层可行：准入、WS 首帧和逐轮、模型列表、计费都读 gin 键里的 APIKey，看到的是拷贝；调度、定价读请求 context 里的原分组，不涉及白名单。必须总是建拷贝，不能原地改（认证缓存对象共享）；公共分组 ID 要独立于快照得知，快照未就绪时失败关闭。
- 用户×分组倍率在公共分组下生效（`gateway_usage_billing.go:915`），按整单生效；改动最长 30 秒后生效（`gateway_service.go:63` 缓存）；团队价 = 给每个成员写倍率，新成员加入时补写。
- WS 撤销只在重连时生效：逐轮校验用的是建连时的 `apiKey.Group`（`openai_gateway_handler.go:3103`），且会话没有最长时长。决定：在 `:3103` 加第二处一行钩子，每轮按当前快照重建白名单（与上游每轮重取计费分组同一模式）。

## 6. 负责人决定（2026-11-26）

1. 接受 A′：真正一个公共分组 + 授权表 + 一处钩子。
2. 模型发布后默认所有人可用。
3. 授权粒度是成员级（成员行 = 上游 user_id，快照按 user_id 正好对上）。理解为：模型默认全员可用，可以对单个模型改为「仅授权成员可用」，授权到成员；表从 `gatex_team_models` 改为成员级（负责人已确认这一理解）。团队管理员可把模型授权给本团队及下级团队的成员。
4. 保留团队差异化价格。上游有「用户 × 分组」倍率覆盖（`service/user_group_rate.go`），在单公共分组下按成员行设置即可；它是整体倍率，不是逐模型价格。
5. 团队管理员可以向下级转授。
6. GateX 没有 OAuth 场景：外部账号只考虑 API Key 类。
7. S0 = 动手前的验证切片（见 §5）。
8. 存量 Key 暂不迁移：M4 改绑和 S6 的改绑部分搁置，旧分组和旧 Key 原样运行。

9. （2026-11-26 13:54）GateX 按全新项目（greenfield）处理：没有外部账号和旧分组，所有上游账号都经 GateX「模型供应商」创建（有 `gatex_providers` 行）。因此：
   - 目录来源只能是 GateX 接入的账号；目录从不写账号的 `model_mapping`，映射只归供应商记录管，来源要求映射里已有「编码 → 上游模型」，否则只有该模型失败。
   - 发布只把账号加入公共分组、设置 WS 扩展开关，不写凭据。
   - 去掉「纳管」和外部账号编辑；供应商列表只显示 GateX 接入的账号。
   - 供应商编辑删除或改动已发布编码时拒绝（409），与对账共用一把 advisory lock。
   - §4 迁移（M0–M5）只保留 M0（公共分组并入成员可用分组）；「旧分组借外部账号映射调到目录模型」的问题不存在。

## 6a. 原待定问题（已由上节回答）

| # | 问题 | 推荐默认 |
|---|---|---|
| 1 | AIStack 实际是「公共分组 + 每用户隐藏分组」；GateX 采用真正一个分组 + 模型授权表（A′） | 接受 |
| 2 | 模型发布后默认全团队可用，还是逐团队授权 | 每模型一个开关，默认「需授权」 |
| 3 | 成员级授权 | 首版只做团队级 |
| 4 | 团队差异化价格 | 首版统一价，迁移报告列出受影响团队 |
| 5 | 团队管理员向下级转授模型 | 沿用现规则，只能授本团队持有的（`gatex/teamsvc/groups.go:74-88`） |
| 6 | OAuth 账号新建入口 | 现有只读可作来源；新建不在本批 |
| 7 | S0 发现 composite 分组有端点不可用 | 退路：每协议一个系统分组，界面仍呈现为一个 |
| 8 | 存量 Key 迁移节奏 | 按团队逐个确认后改绑 |
