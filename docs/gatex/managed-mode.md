# 平台托管模式

> 日期：2026-12-09。状态：已实现（#59），未在生产运行过。

一键开关。开启后，除平台管理员以外的账号对自己的 Key 和账号资料只有使用权，没有管理权：新建 Key、改 IP 白名单等操作只有平台管理员能做（平台管理员的入口见 [key-ip-whitelist.md](key-ip-whitelist.md) 和 [key-model-scope.md](key-model-scope.md)）。已有的 Key 照常可用；关闭后立刻恢复自助管理。

## 开关

- 「系统设置 → 功能开关」里的「平台托管模式」，键名 `gatex_managed_mode`，默认关闭。
- 只有平台管理员能读和改（`GET`、`PATCH /api/v1/gatex/admin/settings`），写审计，动作名沿用 `gatex.settings.update`。
- 存在上游的 `settings` 键值表里，值是 `true` 或 `false`。没有这一行表示关闭。上游的 `SystemSettings` 结构体里没有这个键，syssettings 按原始键读（`RawReader`）。
- 读取：每个实例缓存 5 秒。读取失败（数据库出错）时按「开启」处理，拒绝写操作，并且不缓存，下一次读取成功就恢复。存的值无法解析时也按开启处理。
- `GET /api/v1/gatex/team/context` 返回 `managed_mode`（读取失败时为 `true`），前端据此隐藏按钮。

## 开启后

下表适用于除平台管理员以外的所有账号，团队管理员本人的 Key 和资料也一样（D1）。被拒时返回 403，`reason` 为 `GATEX_MANAGED_MODE`。

| 操作 | 开启后 | 拦截位置 |
|---|---|---|
| 新建、修改、删除自己的 Key（含只改 IP 白名单或黑名单、名称、分组、额度、有效期、限额、启用和停用） | 拒绝 | 上游 `APIKeyService.Create`、`Update`、`Delete` 各一行 `GATEX-HOOK`（`service/api_key_service.go`）。`Update`、`Delete` 在属主检查之后，所以别人的 Key 仍然是原来的 403 或 404 |
| 管理 MCP 的 `user_create_api_key`、`user_update_api_key`、`user_delete_api_key` | 拒绝（工具结果里 `http_status` 为 403） | 同上：MCP 经内部路由进入同一个 Key 服务 |
| 团队管理员在「团队密钥」里停用、启用自己的 Key | 拒绝 | `teamsvc.SetKeyStatus` |
| 改显示名 | 拒绝 | GateX `PATCH /api/v1/gatex/auth/me`（`authsvc.UpdateMe`）；上游 `PUT /api/v1/user`（整条拒绝，头像和余额提醒等其他资料字段一起） |
| 绑定和解绑邮箱及其他账号绑定、通知邮箱、邀请额度转出、MCP 授权和撤销、兑换码 | 拒绝 | 上游用户路由上的中间件，按路径名单拒绝（`routes/user.go` 一行 `GATEX-HOOK`，名单见 `server/middleware/gatex_managed_mode.go` 的 `GatexManagedRoutes`） |
| 登录、退出、修改密码（含首次登录改临时密码）、两步验证、通行密钥 | 允许 | 安全相关，不拦 |
| 查看和复制自己的 Key、调用模型、看用量和账单、看模型目录、公告标为已读 | 允许 | 使用权 |
| 团队管理（成员、限额、模型授权、停用和启用成员的 Key） | 允许 | D1：团队管理员的管理权保留 |
| 平台管理员的一切操作，包括自己的 Key 和显示名 | 允许 | 平台管理员按 `IsPlatformAdminRow` 认定；查询失败时按非平台管理员处理，即拒绝 |

中间件拒绝的路径（相对 `/api/v1`）：

```
PUT    /user
POST   /user/account-bindings/email/send-code
POST   /user/account-bindings/email
DELETE /user/account-bindings/:provider
POST   /user/auth-identities/bind/start
POST   /user/notify-email/send-code
POST   /user/notify-email/verify
PUT    /user/notify-email/toggle
DELETE /user/notify-email
POST   /user/aff/transfer
POST   /user/mcp/authorize
DELETE /user/mcp/grants/:id
POST   /redeem
```

中间件挂在上游审计中间件之后，被拒的请求照常经过审计中间件。

## 前端

- 「API 密钥」页：隐藏新建、编辑、删除、启停，只保留复制；顶部提示条「密钥由平台管理员统一分配和管理，如需调整请联系管理员」。
- 「团队密钥」页：团队管理员自己的 Key 的启停按钮不可用，提示同上。成员的 Key 照常可以启停。
- 个人设置：姓名只读，提示「姓名由平台管理员统一管理，如需调整请联系管理员」，没有保存按钮。修改密码不受影响。
- 错误码 `GATEX_MANAGED_MODE` 的中文提示：「密钥和账号由平台管理员统一管理，如需调整请联系管理员」。开关在页面打开期间被打开时，操作被拒后页面会重新读取团队上下文，随即切换到托管状态；其他情况下团队上下文每 60 秒刷新一次。
- 平台管理员看到的页面不变。

## 生效时间

- 写开关的实例立即生效（写入后清掉本实例的缓存）。
- 其他实例最多 5 秒后生效（缓存时间）。

## 实现

- `backend/internal/gatex/managedmode/`：开关的读取和缓存（`Mode`）、`Guard`（开关关闭或调用者是平台管理员时放行）、`Refused()`。
- `backend/internal/gatex/syssettings/syssettings.go`：白名单加入 `gatex_managed_mode`（按原始键读的开关），写入后调用写钩子；`store/settings.go` 的 `SettingValue` 读原始值。
- `backend/internal/service/gatex_hook.go`：`GatexAPIKeyWriteGuard` 挂钩；`api_key_service.go` 的三行挂钩。平台管理员经 S1 接口写成员的 Key 时带着 `teamsvc` 的平台写标记，挂钩直接放行。
- `backend/internal/gatex/teamsvc/managed_mode.go`：安装挂钩、按上游用户认定平台管理员；`keys.go` 的 `SetKeyStatus` 拒绝团队管理员停用、启用自己的 Key。
- `backend/internal/gatex/authsvc/service.go`：`UpdateMe` 拒绝非平台管理员改名。
- `backend/internal/server/middleware/gatex_managed_mode.go`：上游用户路由上的拦截中间件；`routes/user.go` 一行挂钩。
- `backend/internal/gatex/module.go`：组装以上各项；`httpapi/handlers_team.go` 的 `/context` 返回 `managed_mode`。
- 前端：`stores/session.ts`（`selfServiceHeld`）、`views/keys/KeysView.vue`、`views/keys/TeamKeysView.vue`、`views/profile/ProfileView.vue`、`api/settings.ts`（系统设置的开关）、`i18n/zh-CN.ts`，mock 在 `api/mock/managedModeData.ts`。

## 验证（2026-12-09）

- 集成（真实 PostgreSQL，经上游真实的用户路由、Key 处理器和 Key 服务）：
  - `TestManagedModeOverHTTP`：开启后，成员和团队管理员经 `/api/v1/keys` 新建、只改 IP 白名单、改名、停用、删除自己的 Key 都是 403 `GATEX_MANAGED_MODE`，库里不变；团队管理员经「团队密钥」停用自己的 Key 被拒，停用和启用成员的 Key 正常；`PUT /user`、`POST /redeem` 等自助写操作和 GateX 改名被拒；平台管理员经 S1 接口新建、修改、删除成员的 Key，以及新建、删除自己的 Key、改名都正常；修改密码、新成员首次登录改临时密码正常；关闭后全部恢复。
  - `TestManagedModeSwitchIsAdminOnly`：团队管理员和成员读写开关被拒，什么都不写。
  - `TestManagedModeFailsClosed`：`settings` 表读不到时，成员的 Key 写操作和资料修改都被拒，`/context` 报告开启；平台管理员自己的 Key 写操作正常；表恢复后成员立即恢复。
  - `TestManagedModeHoldsTheManagementMCP`：经管理 MCP 的建、改、删 Key 工具开启时 403，关闭时建 Key 成功，读列表正常。
  - `TestSystemSettingsEndpoints`、`TestSystemSettingsPlatformAdminOnly`：开关的读写、存储值和权限。
- 单元：`managedmode` 的缓存、读取失败、`Guard`；`syssettings` 的 `TestParseRaw`、`TestManagedModeSwitch`；中间件的 `TestGatexManagedModeGuard`（拦截名单和放行路径）；`routes` 的 `TestGatexManagedModeGuardOnTheUserRoutes`（名单里每条路由都存在且经过中间件）；`service` 的 `TestGatexTripwire_ManagedModeKeyGuard`、`TestGatexTripwire_ManagedModeUserRoutes`（挂钩的数量和位置）。
- 前端：`ManagedMode.spec.ts`（mock 的拒绝规则、「API 密钥」页的提示条和按钮、页面打开期间开启后的拒绝和切换、「团队密钥」页、个人设置、系统设置的开关），以及更新后的 `SettingsView.spec.ts`、`mockSystemSettings.test.ts`。
- 没验证：多实例部署里 5 秒内的生效；上游控制台（GateX 不使用）里相应按钮的显示。
