# Key 级模型限定（可用模型）

> 日期：2026-12-09。状态：已实现（#58），未在生产运行过。

平台管理员可以把成员的某个 API Key 限定为只能调用部分模型。一个成员的两个 Key 可以一个只调 A、一个只调 B，不用拆成两个成员。

## 规则

- **实际能调的模型 = 成员能调的模型 ∩（Key 的可用模型 + 它们的别名）**。成员能调的模型是已发布的、可用范围为「全部」或已授权给该成员的模型。
- 没有设可用模型的 Key 不受限，能调该成员的全部模型。这是默认值，老 Key 不受影响。
- 可用模型只存模型编码，不存别名。别名（映射）跟着它指向的编码走：限定了 `gpt-5`，指向它的别名也能调。直接提交别名会被拒绝。
- 保存时逐个校验：每个编码都必须是该成员**此刻**能调用的模型，否则整单拒绝（400 `GATEX_KEY_MODELS_INVALID`，`data.models` 列出被拒的编码），什么都不写。编码不分大小写，按目录里的写法存。一个 Key 最多 500 个。
- 之后撤销成员的模型授权，Key 随即也调不了这个模型（交集）。存着的可用模型不改，重新授权后又能调。界面上这种编码标为「已撤销授权」；修改可用模型时必须先取消勾选它们，否则会被上面的校验拒绝。只改名称等其他字段不受影响。
- 只对公共分组（界面上的「余额计费」「订阅计费」）上的 Key 生效。网关只对这两个分组做模型投影，其他分组的 Key 设了也没有作用，表单里选了其他分组又勾了模型时会提示这一点。
- 调用被拒时和没有授权一样：`/v1/models` 不列出，请求返回模型不可用；WebSocket 会话的下一轮按新的范围检查。

## 谁能改

只有平台管理员，和 #57 的 Key 管理同一入口：「团队管理 → 成员 → 密钥」和「API 密钥 → 团队」里新建或编辑 Key 时，在「可用模型」里勾选。不勾选表示不限。选项是该成员当前能调用的模型。

团队管理员能在同样两处看到每个 Key 的可用模型（只读）。成员在自己的「API 密钥」页面也能看到：有 Key 被限定时才出现「可用模型」一列，读取失败时这一列不显示，Key 列表照常。成员自己编辑 Key 不会改动可用模型。

## 接口

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/gatex/admin/members/:id/keys` | 新建时可带 `models`（编码数组）；省略或空数组表示不限 |
| PATCH | `/api/v1/gatex/admin/keys/:id` | `models`：数组表示替换，`[]` 表示取消限定，不带表示不变。只改 `models` 时不调用上游的 Key 更新 |
| GET | `/api/v1/gatex/admin/members/:id/models` | 该成员当前能调用的模型编码（表单的选项），`{"models": [...]}`，只有平台管理员能调 |
| GET | `/api/v1/gatex/team/me/key-models` | 调用者自己的 Key 中有限定的那些，`{"keys": {"<key id>": [...]}}`，任何团队身份都能调 |

列表和详情（`/team/teams/:id/keys`、`/team/members/:id/keys`、上面的 admin 接口的返回）里的 Key 带 `models`：`null` 表示不限。

审计：新建写 `models`；修改了可用模型时写 `models_before`、`models_after`；删除写 `models_before`。动作名沿用 #57 的 Key 新建、修改、删除。

## 实现

- 迁移 `backend/migrations/gatex_0031_key_model_scopes.sql`：表 `gatex_key_model_scopes(key_id, models, updated_at, updated_by)`。没有指向 `api_keys` 的外键（与 `gatex_key_locks` 相同，GateX 不能挡上游的删除）；已删除 Key 的行不起作用（快照只读未删除的 Key），平台管理员删除 Key 时会一起删掉。表上的语句级触发器写 `gatex_grant_changes`，所以每次改动都会让所有实例重新加载授权快照。
- 存取：`backend/internal/gatex/store/key_model_scopes.go`（`SetKeyModelScope`：空列表即删除；`CallableModelCodes`：成员当前能调的编码）。
- 业务：`backend/internal/gatex/teamsvc/key_models.go`（校验、`OwnKeyModels`、`MemberCallableModels`、Higress 用的 `ScopeImportedKey`），`key_import.go`、`key_admin.go` 里的新建、修改、删除。新建时先校验再建 Key；建好后写可用模型失败会把刚建的 Key 删掉。改动后调用 `grants.Service.Changed`（Redis 版本号加一并立即重载）。
- 快照：`backend/internal/gatex/grants/snapshot.go` 加载可用模型，按 Key 预先算好它的白名单（成员白名单收窄到编码和别名），算入快照指纹。`grants.Service.KeyAllowlist(userID, keyID)` 给网关用。
- 网关：`backend/internal/server/middleware/gatex_model_grants.go` 的 `GatexModelGrantSource` 增加 `KeyAllowlist`，投影函数多一个 `keyID` 参数，所有调用点都传 `apiKey.ID`（包括 OpenAI WebSocket 的那一行 `GATEX-HOOK`：`handler/openai_gateway_handler.go`）。
- 前端：`gatex-web/src/views/keys/KeyFormDrawer.vue`（可用模型多选、已撤销授权的标记、服务端拒绝时的提示），`adminKeyEditor.ts`（打开表单前同时取分组和该成员的可用模型），`keyModels.ts`（列表里的显示），`KeysView.vue`、`TeamKeysView.vue`、`team/MemberKeysDrawer.vue`（只读列）。
- Higress 迁移：每个 Key 限定为它自己在 Higress 上的模型，「模型范围不一致」改为提示，见 [higress-import.md](higress-import.md)。

## 生效时间

本实例立即生效（写入后直接重载快照）。其他实例靠轮询 `gatex_grant_changes` 发现，轮询周期是 `grants` 的默认 2 秒，所以最坏约 2 秒加一次重载。本机实测（`TestKeyModelScopeReachesOtherInstances`）：另一个实例在 2.004 秒后看到新的限定，2.000 秒后看到取消。要严格做到「2 秒内」，需要把轮询周期调到 1 秒或更短（目前没有配置项，`ratelimit`、`routing`、`qos` 共用同样的默认值），这次没有改。

## 验证（2026-12-09）

- 集成（真实 PostgreSQL 和 Redis，经网关中间件和 HTTP 接口）：`TestKeyModelScopeAtTheGateway`：同一成员的两个 Key 分别限定 A 和 B，各自调用对方的模型被拒、`/v1/models` 各只列一个；不可调用、不存在的编码以及别名都被 400 拒绝且不写入；别名跟着编码走；撤销授权后 Key 调不了、重新授权后恢复；PATCH 修改和清除；删除 Key 后行被删；`/team/me/key-models` 只返回自己的。`TestKeyModelScopeReachesOtherInstances`：另一个实例按默认轮询看到设置和取消（见上）。
- 单元：`grants` 的 `TestSnapshotKeyAllowlist`；中间件的 `TestGatexGrantsKeyModelScope`；WebSocket 的 `TestGatexWSKeyModelScopeClosesTheNextTurn`（会话中途收窄后，下一轮被拒）；`teamsvc` 的权限矩阵覆盖新方法；Higress 的 `TestSyncScopesEachKeyToItsOwnModels`。
- 前端：`KeyModelScope.spec.ts`（新建和编辑时的选项和请求体、勾了又取消不发请求、已撤销授权的标记和拦截、服务端拒绝、选项加载失败、团队管理员和成员的只读显示），`mockKeyModels.test.ts`（mock 与后端规则一致），`keyPayload.spec.ts`，`HigressImportView.spec.ts`。
- 没验证：多实例在真实部署里的时延；可用模型很多（上百个）时表单的使用体验（列表超过 8 个时有筛选框）。
