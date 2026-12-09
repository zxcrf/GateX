# 客户权限三件事：实施计划

- 日期：2026-12-10
- 基线：`origin/main` @ `ca12a5b67`
- 交付期限：客户网关切换后 1 周内上线（与新模型接入同批）
- 执行：云端 Claude Code，按本文的任务包执行

客户提了三个要求：

1. API-Key 调用 IP 白名单，由平台管理员配置。
2. 一个 API-Key 只能访问指定的模型。同一个成员有多个 Key 时，各个 Key 可以限定不同的模型。
3. 平台托管模式：一键开关。开启后，用户只有使用权，没有管理权。新建 Key、改 IP 白名单等操作只有平台管理员能做。

---

## 0. 任务包

| 字段 | 内容 |
|---|---|
| 目标 | 按第 2 节的设计实现三个切片 S1、S2、S3，每个切片一个 PR。 |
| 范围 | 可改：`backend/internal/gatex/**`、`backend/internal/server/middleware/gatex_*.go`、上游文件里带 `// GATEX-HOOK` 标记的单行挂钩（只新增这类挂钩行，不改上游其他逻辑）、`backend/migrations/gatex_0031_*.sql` 起的新迁移、`gatex-web/src/**`、`docs/gatex/**`。 |
| 不做 | 不碰任何部署环境（DMZ、预览实例、客户现场）；不改 `deploy/k8s` 以外的部署脚本；不合并 PR；不改其他分支。 |
| 执行上下文 | 仓库 `zxcrf/GateX`。对应的 issue：S1 #57、S2 #58、S3 #59，PR 描述里写 `Closes #N`。每个切片从最新的 `origin/main` 拉分支：`feat/admin-key-manage`（S1）、`feat/key-model-scope`（S2）、`feat/managed-mode`（S3）。S2 在 S1 合并后开始，S3 在 S2 合并后开始；前一个还没合并时，可以基于前一个分支开发，PR 的 base 仍然是 `main`。 |
| 模式与模型 | 单会话顺序执行，Opus。不开子代理（递归委派：关闭）；不调用转发整段对话的审查工具（关闭）。 |
| 输出 | 每个切片结束时在会话里回报：PR 链接、改了哪些文件、新增的迁移、测试命令和结果（原样贴失败输出）、没做完的和待决事项。 |
| 验收 | 第 4 节逐条通过，并且 PR 的 CI 绿（`shell` 检查是已知的环境问题，失败可以不管）。 |
| 验证 | 执行者负责单元测试、集成测试、前端测试和第 4 节的接口级验收；用户负责评审 PR、合并，以及在客户环境做最终验收。 |

### 项目工具规则（必须遵守）

- 改文件一律用编辑和写入工具，不用 Bash 改文件。
- Bash 只用于单一用途的短命令：一条 `git`、一条 `go test`、一条 `pnpm`、一条 `docker`。
- 不写 heredoc、内联多行脚本或很长的串联命令。确实需要脚本时，先用写入工具存成文件，再用一条 Bash 命令执行。
- 临时目录里不做删除。需要干净目录时用新的子目录。
- 停容器和进程时按确切的名字或 PID 逐个停，不用通配，不用强杀。
- `gh` 命令一律带 `-R zxcrf/GateX`。
- 提交信息结尾带：`Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`；PR 描述结尾带：`🤖 Generated with [Claude Code](https://claude.com/claude-code)`。
- 本机 sub2api 库陷阱：集成测试的 DSN 必须写明库名，并核对连的是测试库。

---

## 1. 现状（调查结论）

| 要求 | 已有 | 缺口 | 依据 |
|---|---|---|---|
| IP 白名单 | 网关已支持按 Key 的 IP 白名单和黑名单（单个 IP 或 CIDR），在鉴权时拦截，返回 403 `ACCESS_DENIED`。Key 的主人可以在「API 密钥」页编辑。 | 平台管理员不能给别人的 Key 设白名单。管理员现有的 Key 接口只有两个：团队管理员改状态（`PATCH /keys/:id`，只能 active/inactive），平台管理员导入指定值的 Key（`POST /admin/members/:id/keys`，只有名称、值、分组、额度，没有前端页面）。 | `server/middleware/api_key_auth.go:141`；`gatex/httpapi/handlers_keys.go`（`patchKeyReq`、`importKeyReq`）；`gatex-web/src/views/keys/keyPayload.ts` |
| 客户端 IP 的可信度 | `deploy/k8s/gatex-k8s.yaml` 默认设 `SECURITY_TRUST_FORWARDED_IP_FOR_API_KEY_ACL=false`，按 `SERVER_TRUSTED_PROXIES` 的可信代理链取客户端 IP。 | 程序默认值是 `true`（`config.go:2223`）。没走模板的部署会直接信任请求头里的 `X-Forwarded-For`、`X-Real-IP`、`CF-Connecting-IP`，调用方可以伪造来源 IP 绕过白名单。 | `pkg/ip/ip.go` `GetSecurityClientIP`；`deploy/EDGE_SECURITY.md` |
| Key 级模型限定 | 模型权限只到成员一级：模型的访问方式为「仅授权成员」时，只有拿到授权的成员能调。网关在请求时把成员的可用模型投影到 Key 的分组上。 | 同一成员的所有 Key 共用成员的模型集合，没有 Key 级限定。Higress 迁移因此把一个手机号下各 Key 的模型取并集；模型范围不同的 Key 会标成 `scope_differs`，只能拆成不同成员。 | `server/middleware/gatex_model_grants.go`（`gatexProjectGroup`、`GatexProjectGroup`）；`gatex/grants/snapshot.go`；`docs/gatex/higress-import.md` 第 21、45 行；迁移暂存记录里每个 Key 自己的模型已经保存了（`higressimport/service.go` 的 `models`） |
| 托管模式 | 上游的 backend mode 会挡住非管理员的全部用户接口（包括看 Key、看用量），而且 GateX 要求它关闭（`teamsvc/doc.go`）。已有的「管理员停用锁」只管状态：被管理员停用的 Key，主人不能再启用或删除（`teamsvc/keys.go` 的 `NewKeyStatusGuard`、`NewKeyDeleteGuard`）。 | 没有「只留使用权」的开关。用户能自建、改、删 Key（`/api/v1/keys` POST/PUT/DELETE），能改显示名（GateX `PATCH /me`、上游 `PUT /api/v1/user`），还有绑定邮箱、兑换码、MCP 授权等上游自助接口。管理 MCP 也能建、改 Key（`managementmcp/catalog.go` 第 34、46 行）。 | `server/routes/user.go`；`service/api_key_service.go:862`、`:967`（现有挂钩）；`service/gatex_hook.go` |

---

## 2. 设计

### 2.1 S1：平台管理员管理成员的 Key（含 IP 白名单）

**接口**（GateX admin 组，仅平台管理员；全部写审计）：

- `POST /admin/members/:id/keys`：在现有导入接口上扩展，保持兼容。
  - 新增可选字段：`expires_at`、`ip_whitelist`、`ip_blacklist`、`rate_limit_5h`、`rate_limit_1d`、`rate_limit_7d`，以及 S2 的 `models`。
  - `key` 改为可选：不填时由服务端生成，生成的值只在这一次响应里返回给管理员。
  - 填了 `key` 时保持现有语义：201 表示新建，200 表示该成员已有这个值。
- `PATCH /admin/keys/:id`：改名称、分组、额度、有效期、IP 白名单和黑名单、三档限额，以及 S2 的 `models`。
  - 校验与上游 `APIKeyService.Update` 一致（`ip.ValidateIPPatterns`，条数和长度上限照上游）。
  - 写库后必须失效该 Key 的鉴权缓存（`InvalidateAuthCacheByKey`），因为白名单存在鉴权快照里。
  - 不经过 S3 的托管模式挂钩：操作人是平台管理员。
- `DELETE /admin/keys/:id`：删除成员的 Key。
- 现有的 `PATCH /keys/:id`（停用、启用和管理员锁）保持不变。

**审计**：`gatex.key.create`、`gatex.key.update`、`gatex.key.delete`，记录改了哪些字段以及 IP 列表的前后值。任何时候都不记 Key 的值。

**前端**：

- 平台管理员在「团队管理 → 成员 → Key」抽屉（`MemberKeysDrawer.vue`）和「API 密钥 → 团队 Key」（`TeamKeysView.vue`）里能新建、编辑、删除。
- 表单复用 `KeyFormDrawer.vue` 的字段。
- 新建后弹窗显示生成的 Key，可以复制，关闭后不再显示。

**部署安全项**：

- 在 `docs/gatex/` 的部署说明里写明：使用 IP 白名单时，`SECURITY_TRUST_FORWARDED_IP_FOR_API_KEY_ACL` 必须是 `false`，`SERVER_TRUSTED_PROXIES` 填前置 nginx 的地址。
- 在 `teamsvc.Preflight` 加一条警告：信任转发头为 `true`，同时库里有设了 IP 白名单的 Key。

### 2.2 S2：Key 级模型限定

**数据**：迁移 `gatex_0031_key_model_scopes.sql`

- 新表 `gatex_key_model_scopes`：`key_id BIGINT PRIMARY KEY`、`models TEXT[] NOT NULL`、`updated_at`、`updated_by`。
- 没有记录表示不限定，Key 沿用成员的全部可用模型。
- Key 删除时一并删除这行（外键级联，或者在删除路径里删）。

**语义**：

- Key 实际可用的模型 = 成员可用模型 ∩（Key 限定的模型 ∪ 这些模型的别名）。
- 限定按目录的模型代码保存，不存别名。旧模型名（别名）跟着它指向的模型代码走。
- 保存时，每个代码必须是已发布的模型，并且在该成员当前的可用范围内，否则 400。
- 之后成员的授权被收回时，因为取交集，Key 自动用不了那个模型；限定记录本身不改。
- 只对公共分组上的 Key 生效。其他分组的 Key 本来就不做投影，在文档里写明。

**网关**：

- 授权快照（`grants/snapshot.go`）加载 `keyID → 代码集合`。
- 限定变化时 bump `gatex:grants:version`，并把这张表加进指纹。
- `GatexModelGrantSource` 增加按 Key 取可用模型的方法，`gatexProjectGroup` 增加 `keyID` 参数。
- 所有调用点都传 `apiKey.ID`：`GatexModelGrants`，`GatexProjectGroup` 在 `handler/openai_gateway_handler.go:3199`（WebSocket 每轮重投影）的调用，以及 `gatex_model_grants.go:418`。
- `/v1/models` 只列 Key 实际可用的模型（列表读的就是投影，只要投影对了它就对）。

**Higress 迁移**：

- 迁移一个 Key 时，把暂存的该 Key 自己的模型写入限定。成员授权仍然取并集，Key 的限定保持原样。
- `scope_differs` 不再需要拆成员：改为提示性信息，不阻塞迁移。
- 同步更新 `docs/gatex/higress-import.md` 和相关测试。

**接口与前端**：

- S1 的新建和编辑接口支持 `models`，列表和详情返回 `models`（`null` 表示不限定）。
- Key 表单加「可用模型」多选，选项是该成员当前的可用模型，留空表示全部已授权模型。
- 用户在「API 密钥」页只读地看到自己 Key 的可用模型。

### 2.3 S3：平台托管模式（一键开关）

**开关**：

- 「系统设置」页加 `gatex_managed_mode`，默认关闭。只有平台管理员能改，写审计（沿用 `AuditActionSettingsUpdate`）。
- 存储：沿用 syssettings 的白名单机制，存在上游 settings 键值表。读值不走上游 `SystemSettings` 结构体时，给 syssettings 加一个按原始键读的 Switch。
- 挂钩读取时允许最多 5 秒的进程内缓存。读取失败时按「开启」处理：拒绝写操作，失败即关闭。
- `GET /context` 返回 `managed_mode`，供前端隐藏按钮。

**开启后**，对除平台管理员以外的所有账号（包括团队管理员本人的 Key）：

| 操作 | 开启后 | 实现位置 |
|---|---|---|
| 新建、修改、删除自己的 Key（含 IP 白名单和黑名单、名称、分组、额度、有效期、限额、启用和停用） | 拒绝，403 `GATEX_MANAGED_MODE` | 在 `APIKeyService.Create`、`Update`、`Delete` 各加一行 `// GATEX-HOOK`（写保护挂钩，放在服务层，管理 MCP 也走这里，需核实），挂钩由 GateX 模块安装 |
| 改显示名 | 拒绝 | GateX `PATCH /me`；上游 `PUT /api/v1/user` |
| 绑定和解绑邮箱、通知邮箱、兑换码、邀请额度转出、MCP 授权和撤销 | 拒绝 | GateX 中间件挂在上游用户路由上，按路径名单拒绝（`routes/user.go`、redeem 路由各一行挂钩） |
| 登录、退出、修改密码（首次登录必须改临时密码）、两步验证、通行密钥 | 允许 | 安全相关，不拦 |
| 查看和复制自己的 Key、调用模型、看用量和账单、看模型目录、公告标为已读 | 允许 | 「使用权」 |

- 团队管理员的团队管理操作（成员、限额、模型授权、停用成员 Key）不受影响。见待决事项 D1。
- 已有的 Key 照常可用。关闭开关后，立刻恢复自助管理。

**前端**：

- 托管模式下，「API 密钥」页隐藏新建、编辑、删除、启停，并显示提示条：「密钥由平台管理员统一分配和管理，如需调整请联系管理员」。
- 个人资料的显示名改为只读。
- 新增错误码 `GATEX_MANAGED_MODE` 的中文提示。

---

## 3. 切片与任务

### S1 `feat/admin-key-manage`

1. 后端：扩展 `importKeyReq`，新增 `PATCH /admin/keys/:id` 和 `DELETE /admin/keys/:id`，加审计 action 和缓存失效，在 `teamsvc` 里实现并做作用域检查（成员不在范围内返回 `domain.ErrNotFound`）。
2. 测试：
   - 集成测试：管理员给成员 Key 设白名单后，白名单外的 IP 调用返回 403，白名单内正常。
   - 集成测试：改白名单后无需等待鉴权缓存过期即生效。
   - 集成测试：非平台管理员调用这些接口返回 404 或 403。
3. Preflight 警告和部署说明。
4. 前端：成员 Key 抽屉和团队 Key 页里的新建、编辑、删除，以及生成值只显示一次；补 vitest。

### S2 `feat/key-model-scope`

1. 迁移 `gatex_0031`、快照加载、投影签名改造，所有调用点传 Key ID。
2. 管理接口支持 `models`，校验在成员可用范围内。
3. Higress 迁移写入 Key 限定，`scope_differs` 改为提示，并同步文档。
4. 测试：
   - 同一成员两个 Key，分别限定 A、B：Key1 调 B 被拒，Key2 调 A 被拒，`/v1/models` 分别只列一个。
   - 收回成员对 A 的授权后，Key1 也不能调 A。
   - 用旧模型名（别名）调用，跟随它指向的模型。
   - WebSocket 后续轮次同样受限。
   - 两个实例间在 2 秒内同步。
5. 前端：可用模型多选，用户侧只读展示。

### S3 `feat/managed-mode`

1. 开关存储、syssettings 白名单、`/context` 字段、审计。
2. 服务层三个写保护挂钩，加上用户路由中间件（拒绝名单按第 2.3 节）。
3. 测试：
   - 开启后，普通成员和团队管理员通过 `/api/v1/keys` 新建、修改（含只改 IP 白名单）、删除、启停都返回 403 `GATEX_MANAGED_MODE`。
   - 开启后，平台管理员通过 S1 接口正常操作。
   - 开启后，修改密码和首次登录改临时密码正常。
   - 关闭后全部恢复。
   - 读开关失败时拒绝写操作。
   - 管理 MCP 的建 Key 工具同样被拒。
4. 前端：隐藏按钮、提示条、显示名只读、错误码文案。

每个切片完成后：

- 跑 `go test ./internal/gatex/...` 和受影响的上游包测试，前端跑 `pnpm test` 和 `pnpm typecheck`（以 `gatex-web/package.json` 的脚本名为准）。
- 开 PR，描述里写清验收结果，不合并。

---

## 4. 端到端验收清单

在 kind 或本地完整环境中，用接口执行：

1. 平台管理员给成员 M 新建 Key K1：白名单 `10.1.2.0/24`，可用模型 `qwen-a`。
   - 来源 IP `10.1.2.5` 调 `qwen-a`：200。
   - 来源 IP `10.1.3.5`：403 `ACCESS_DENIED`。
   - 调 `qwen-b`：被拒（模型不可用）。
2. 同一成员 M 的 Key K2 限定 `qwen-b`：K2 调 `qwen-b` 是 200，调 `qwen-a` 被拒。
3. 伪造请求头 `X-Forwarded-For: 10.1.2.5`，从白名单外的地址调用：403（信任转发头为 `false`，可信代理配置正确时）。
4. 开启托管模式：
   - M 新建 Key、改 K1 白名单、删除 K1、停用 K1：全部 403 `GATEX_MANAGED_MODE`。
   - M 查看和复制 K1、用 K1 调模型、看用量：正常。
   - M 修改密码：正常。
5. 关闭托管模式：M 恢复自助管理。
6. 审计日志里能看到上述每次管理员改动，并且没有 Key 的值。

---

## 5. 待决事项（按默认值实现，可在 PR 评审时改）

- **D1** 托管模式下团队管理员的权限。默认：团队管理员本人的 Key 和普通用户一样只有使用权；团队管理操作（成员、限额、授权、停用成员 Key）保留。如果客户要求只有平台管理员一个人能管，再加一条「托管模式下团队管理员只读」。
- **D2** 给成员设 IP 白名单和 Key 可用模型。默认只有平台管理员能设，团队管理员不能。
- **D3** 托管模式下显示名是否可改。默认不可改。
- **D4** 管理员生成的 Key。默认生成时对管理员显示一次；成员在自己的「API 密钥」页可以查看和复制，与现在一致。

## 6. 不在本次范围

- 全局或团队级的统一 IP 白名单（本次只做按 Key 的白名单）。
- 管理后台登录的 IP 限制。
- 任何部署环境的变更。上线按发版流程：合并、打 tag、写 `docs/gatex/upgrade/UPGRADE-<prev>-to-<this>.md`。
