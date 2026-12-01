# gatex-web/src/views/billing/

## Responsibility

账单 & 充值（`/billing`、`/billing/team`、`/billing/all`）的 View Layer：三个 scope 的余额总览、调拨流水、订阅管理与余留清理。

与 `../usage/` 同构——scope 由路由 `props.scope` 决定，角色由 `meta.roles` 强制，成员只有「我的」且没有自己的充值入口（余额来自团队）。

## Design

- **Scope 路由 + Tab 组合**：`BillingView.vue` 是唯一容器，按 `props.scope` 渲染 `MyBillingPanel` / `BalanceOverview` + `PlatformTransfersPanel` / `SubscriptionsPanel` + `LeftoversPanel`。
  - `ScopeTabs` 按 `session.roles` 生成（我的 / 团队 / 全平台）。
  - `?tab=balances|transfers|subscriptions|leftovers` 只在 `scope === 'all'` 时出现（`TABS` 常量 + `PageTab`）；tab 切换即换 key，前一个 tab 的 filters 与页码不残留。
- **两种读取原语**：列表用 `useListPage({ fields, fetch })`（`idField`/`boolField`/`enumField`/`dateRangeField`，同一份定义驱动 URL 与请求）；单资源用 `useAsyncResource`（`ownAccount`/`subscriptionSummary`/`getUsageStats`）。
- **`subscriptionHelpers.ts` 纯函数层**：
  - `shownStatus`：`active` 但已过期读作 `expired`；`revoked_at` 优先。
  - `isLapsed` / `adjustedExpiry`：过期订阅从 now 起算，运行中从 `expires_at` 起算。
  - `assignOutcome`：比较调用前后的 `id`/`updated_at` 得出 created/renewed/unchanged，不依赖时钟。
  - `groupLimitsParts`/`limitText`：`日 $20.00 · 周 $100.00 · 月 不限`。
  - `newKey()`：`crypto.randomUUID`，无则时间戳 + 随机串兜底。
- **`PartyCell.vue`**：账本一端的 upstream user id → 人 + 团队（`ResolvedNativeUser`），未知时显示「账号 #id」。
- **`MemberSelect.vue`**：平台级成员行搜索（root team + subtree），值是 `native_user_id`（订阅挂在这个 id 上）；不可用的成员行灰显并标注状态，`onlyUsable` 时直接过滤掉；选中项在搜索结果变化后仍保留。
- **幂等**：`SubscriptionExtendDialog` 每个打开的对话框一个 `Idempotency-Key`，同一组天数重试复用、换天数换新 key；`SubscriptionTeamAssignDialog` 按成员幂等（已存在保留、过期续期），可断点重跑，服务端每次最多 100 人。

## Flow

1. **进入**：路由 `props.scope` → `BillingView` → `scopes`/`tab` 计算 → 面板组件。
2. **读取**：
   - `@/api/billing`：`ownAccount`/`ownTransfers`/`subscriptionSummary`/`teamBalances`/`adminTransfers`/`listLeftovers`。
   - `@/api/subscriptions`：`listSubscriptions`/`listSubscriptionGroups`/`assignSubscription`/`extendSubscription`/`resetSubscriptionQuota`/`revokeSubscription`/`restoreSubscription`/`bulkAssignSubscriptions`。
   - `@/api/usageRecords`：`getUsageStats`（与调用明细同口径，不另起一套统计）。
   - `@/api/team`：`listMembers`/`getTeamGroups`。
3. **写操作**：`SubscriptionAssignDialog`（分配）/`SubscriptionExtendDialog`（延期/缩短）/`SubscriptionResetDialog`（重置用量，至少选一个周期）/`SubscriptionTeamAssignDialog`（按团队批量）→ `emit('done')` → 列表重读。
4. **脏标记**：`emit('close', dirty)` 的 `dirty` 表示「提交失败但服务端可能已生效」，父层据此也重读，避免界面与后端不一致。
5. **余留**：`LeftoversPanel` 列出已移除成员仍持有余额/冻结额或清理未完成的记录，`settleHeld()`（来自 `../platform/settle.ts`）清零，未完成的清理指向对应页面。

## Integration

- **依赖**：`@/api/billing|subscriptions|usageRecords|admin|team|types`、`@/composables/useListPage|listFields|useAsyncResource|useTeamScope|nativeUsers`、`@/components/base|house|icons`（`TeamPicker`/`QueryFilter`/`GxStatCard`/`GxStatusBadge`）、`@/stores/session`、`@/views/team/transferNotes.ts`（`TRANSFER_KINDS`/`transferKindLabel`/`transferNote`）、`@/views/team/TransfersDrawer.vue`、`@/views/platform/settle.ts`。
- **被消费**：`@/router/routes.ts` 三条路由共用 `BillingView.vue`；`@/views/platform/UsersView.vue` 复用 `BalanceDialog`（`topUp` 模式）与 `TransfersDrawer`（`memberships` 模式）。
- **关键契约**：订阅挂在 member row（一个人在一个团队）的 `native_user_id` 上；订阅分组不受团队分组授权限制，因此分配时会显式提示「该团队未持有此分组」但不阻止；`revoke`/`restore` 是软状态，`reset` 不可撤销；团队流水包含下级团队。
- **测试**：`__tests__/` 覆盖订阅面板、分配/延期/重置对话框、余额总览、余留与流水。
