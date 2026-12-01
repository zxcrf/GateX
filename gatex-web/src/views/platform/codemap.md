# gatex-web/src/views/platform/

## Responsibility

平台管理（platform_admin only）的 View Layer：用户、供应商账号、模型目录、路由、运维监控、系统、设置、公告、审计日志、合规声明。

除 `OpsView.vue`（仪表盘式页面，见 `ops/`）外，全部是「列表页 + 抽屉/对话框」形态。角色由 `router/routes.ts` 的 `meta.roles = PLATFORM_ROLES` 与 `router/guards.ts` 强制，页面内不再重复鉴权。

## Design

- **列表页模板**：`useListPage({ fields, sort, fetch })` + `listFields` codec（`textField`/`enumField`/`idField`/`dateRangeField`）→ `QueryFilter`/`QueryField` 筛选条 + `GxDataTable` + `GxPagination` + `TableEmpty`；行操作用 `RowActions`/`RowActionsProvider`（`RowMenuItem` 支持 `confirm`、`disabled` + `title` 说明原因）。
- **单资源读取**：`useAsyncResource(fetcher)` 提供 `data`/`loading`/`error`/`reload`，只允许最新请求写状态（`SystemView`、`SettingsView`、`FeatureFlagsCard`、`ComplianceView`、`ProvidersView` 的 groups 都用它）。
- **纯函数模块**：
  - `settle.ts`：`settleText`（`已回收 $1.2500，转入你的余额` / `已发放 $0.5000 补平欠额` / `余额已为零`）、`settleHeld`（把已移除成员的上游余额清零）、`heldLabels`（经 native resolver 把 member id 映射成 e-mail）。
  - `userStats.ts`：`pageBalanceStats`（当前页余额/有余额/欠费，按显示精度四舍五入判符号，`0.00003` 既不算有余额也不算欠费）。
  - `auditActions.ts`：`ACTIONS` 表把 `gatex.team.members.update` 这类派生 action 映射成中文（派生规则见 upstream `middleware/audit_log.go`），未列出的原样显示，绝不猜。
- **可复用卡片**：
  - `ReconcileResult.vue`：对账报告分区渲染（failed / tampered / admin_row_anomalies / 可疑 admin 行 / 各类变更与 id 集合），逐行 `contain` 隔离按钮。
  - `FeatureFlagsCard.vue`：只读展示 upstream 开关（模型广场 / 运维监控 / 支付 / 后端模式），按风险着色（后端模式开启 = danger）。
  - `RequestLogRetentionCard.vue`：日志清理表单，15s 轮询状态但**不覆盖未保存的草稿**，只有首次读取与保存才回填表单。
- **写操作语义**：`SettingsView` 每个开关单独 `PATCH`，只取回该 key（两次快速切换的乱序响应不能互相覆盖），`locked` 的开关不可翻转，写成功后 `features.refreshAdmin()`；`SystemView` 的 `drain` 在无待处理项时禁用并给出原因。
- **`CatalogAdminView.vue`**：模型目录的发布/下架/删除/访问级别（`setCatalogAccess`）与 `reconcileCatalog` 对账；`priceSummary()` 把定价压成一行；`/platform/models` 而非 `/models`（网关自己响应 `GET /models`）。
- **`RoutingView.vue`**：分组路由列表 + `GroupRoutingDrawer`（规则）/`GroupAccountsDrawer`（账号），`supportsRouting`/`COMPOSITE_PLATFORM` 决定哪些平台可配。

## Flow

1. **进入**：路由 → View。列表页从 URL 还原 filters（`useListPage` 内建）；`AuditLogView`/`TeamDashboardView` 式页面用本地 `effective()` 补默认区间（审计默认近 7 天，`bounds()` 把日期转成 RFC 3339 半开区间）。
2. **读取**：
   - `@/api/admin`：`listUsers`/`createUser`/`deleteUser`/`resetUserPassword`/`setUserStatus`/`forceLogoutPerson`/`listPersonMemberships`/`reconcile`/`preflight`/`pendingStats`/`drainPending`/`containMember`/`settleMember`/`getComplianceStatus`/`acceptCompliance`/`getRequestLogRetention`。
   - `@/api/providers`、`@/api/accounts`、`@/api/catalog`、`@/api/routing`、`@/api/announcements`、`@/api/audit`、`@/api/settings`、`@/api/team`。
3. **写操作**：行菜单/对话框 → api → `list.reload()` 或 `resource.reload()`；`UsersView` 的余额操作复用 `BalanceDialog`（`topUp` 模式）与 `TransfersDrawer`（`memberships` 模式），`PersonMembershipsDrawer` 的 `emit('changed')` 让用户列表重算余额合计。
4. **离开**：`emit('close')`/`emit('saved')`/`emit('changed')`；`provideOutcome` + `OutcomeDialog` 呈现部分成功；一次性密码走 `OneTimeSecretDialog`；`ComplianceView` 的 `goToRedirect` 只接受同源 `redirect`。

## Integration

- **依赖**：`@/api/*`（见上）、`@/composables/useListPage|listFields|useAsyncResource|nativeUsers`、`@/components/base|house|icons`、`@/stores/session|features`、`@/views/team/BalanceDialog.vue` + `TransfersDrawer.vue`、`@/views/dashboard/PanelError.vue`、`@/views/usage/payload.ts`（审计 `extra` 的 JSON 重排）、`@/session/enter.ts`（合规页 `goToRedirect`）、`docs/legal/admin-compliance.zh.md?raw`。
- **被消费**：`@/router/routes.ts` 挂载 11 条路由（`/platform/compliance` 只由 `http.ts` 的 423 处理器跳转，不在菜单）；`@/views/billing/LeftoversPanel.vue` 复用 `settle.ts`；`@/views/usage/PlatformErrorsPanel.vue` 复用 `ops/` 的抽屉与 `people`。
- **子目录**：`ops/`（运维监控，31 文件）、`providers/`（供应商接入，10 文件）、`catalog/`（模型目录表单与抽屉）、`routing/`（分组路由规则与账号抽屉）——各自单独成图。
- **关键契约**：`/platform/models` 而非 `/models`（网关自己响应 `GET /models`）；`/platform/compliance` 只能由 423 处理器进入；`SettingsView` 的开关是 GateX 需要的少数 upstream 开关，其余仍在 console。
- **测试**：`__tests__/` 覆盖用户列表、供应商列表、目录管理、路由、系统页、设置、公告、审计、合规与 `settle`/`userStats`/`auditActions`。
