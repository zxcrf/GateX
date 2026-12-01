# gatex-web/src/views/team/

## Responsibility

团队管理（`/team/teams`、`/team/members`、`/team/member-limits`、`/team/model-grants`、`/team/dashboard`、`/team/limits`）的 View Layer，以及成员维度的可复用对话框/抽屉（余额调拨、限额、密钥、角色、调拨流水）。

角色由路由 `meta.roles` 强制（`TEAM_ROLES` = team_admin + platform_admin，`PLATFORM_ROLES` = platform_admin），页面内再按 `session` 收窄可见操作。

## Design

- **列表页统一骨架**：`useListPage({ fields, fetch })` + `listFields` codec（`idField`/`boolField`/`enumField`/`textField`/`dateRangeField`）→ 同一份定义驱动筛选表单、URL query 与请求参数；`GxDataTable` + `GxPagination` + `TableEmpty` 渲染；`RowActions`/`RowActionsProvider` 承载行菜单（`RowMenuItem` 支持 `confirm`、`disabled` + `title` 说明原因、`divider`）。
- **scope 解析**：`useTeamScope()`（`GET /gatex/team/teams`，按 depth 排序）给出可选团队；`ownTeamId = session.member.team.id`、`scopeRoot = session.member.scope_root`。团队选择器 `TeamPicker` 与 `subtree`（含下级）是两个独立 filter，「重置」保留团队。
- **对话框契约**：`props: { show, target|memberId|team, … }` + `emit('close')` / `emit('saved'|'done'|'added'|'moved')`；父层收到后 `list.reload()`。`show` 的 `watch` 负责重置表单，`submitting` 期间禁止关闭。
- **幂等与并发**：
  - `BalanceDialog` 每次提交带 `Idempotency-Key`，结果未知时保留 key 供重试；`mode` 区分 transfer（团队管理员在自己与成员间调拨）/ mint（平台管理员发放）/ deduct（扣减，钱离开系统）。
  - `LimitsDialog` 用 `limits_version` 做乐观并发：409 `GATEX_LIMITS_CHANGED` 时展示服务端值并阻止保存，绝不自动合并；保存总是发送对话框持有的全部平台配额（服务端是整体替换）。
- **纯函数模块**：`transferNotes.ts`（`gatex:removed_member`/`gatex:settle` 系统 note → i18n key；`TRANSFER_KINDS` = transfer/reclaim/mint/deduct；`transferKindLabel` 未知 kind 原样显示）。
- **`TeamTabs.vue`**：静态三 tab（团队 / 成员 / 成员限额），用 `RouterLink` 的 `custom` + `isActive` 做下划线态；`/team/model-grants`、`/team/dashboard`、`/team/limits` 不在 tab 条里，从菜单进入。
- **`MemberFilter.vue`**：服务端搜索的成员选择器（`?q=`，含已移除成员），选中项在搜索结果变化后仍保留并显示名字。
- **`TeamFormDialog.vue` / `TeamMoveDialog.vue` / `TeamGroupsDialog.vue`**：团队的新建/改名（`CODE` 校验 `^[a-z][a-z0-9_-]{1,63}$`、`MAX_DEPTH = 8`）、移动（禁止移入自己子树、校验子树最深深度）、可用分组（团队管理员对自己所在团队只读，`GATEX_ESCALATION`）。
- **`MemberKeysDrawer.vue` / `TransfersDrawer.vue`**：只读抽屉，各自分页读 `memberKeys` / `memberTransfers`+`teamTransfers`；`TransfersDrawer` 的 tab 可以是 `member`、`team` 或 `m:<member id>`（按人查看时每个 membership 一个 tab）。
- **`TeamDashboardView.vue`**：三读同源（`teamUsage`/`teamUsageTrend`/`teamUsageModels`）保证求和一致；`list.extra` 保留整份 `teamUsage` 响应（成员表 + 团队表 + 汇总）；区间在页面内二次校验（倒置、>93 天）。
- **`ModelGrantsView.vue`**：`?model=` 命名模型，`listGrantableModels` 只返回当前 actor 有权授予的模型（团队管理员只能转授自己持有的），`removable()` 排除自己的授权行（`GATEX_SELF_TARGET`）。
- **`MemberLimitsView.vue`**：并发 / RPM / 生效的限流策略 / 各平台日周月配额；`windowsOf()` 只列设了上限的窗口，`blocked()` 说明为何该行不可编辑（自己的限额、已移除成员）。

## Flow

1. **进入**：路由 → View（`MembersView`/`TeamsView`/`MemberLimitsView`/`ModelGrantsView`/`RatePoliciesView`/`TeamDashboardView`）→ `useListPage` 从 URL 还原 filters 并 `fetch`。
2. **读取**：`@/api/team`（`listMembers`/`listTeams`/`listTeamLimits`/`teamUsage`/`teamUsageTrend`/`teamUsageModels`/`memberKeys`/`memberTransfers`/`teamTransfers`）、`@/api/limits`、`@/api/modelGrants`、`@/api/ratePolicies`、`@/api/groups`。`TeamsView` 用 `buildTeamTree` 把扁平列表变树，`TreeTable` 渲染，`descendantIds` 阻止把团队移到自己子树下。
3. **写操作**：行菜单 → 对话框 → `createMember`/`setMemberRole`/`setMemberStatus`/`removeMember`/`forceLogoutMember`/`transferBalance`/`mintBalance`/`deductBalance`/`patchMemberLimits`/`resetMemberQuota`/`grantModelMembers`/`revokeModelMember`/`createTeam`/`renameTeam`/`moveTeam`/`putTeamGroups`/`deleteTeam` → `emit` → `list.reload()`。
4. **一次性凭据**：新建成员返回的 `temp_password` 经 `OneTimeSecretDialog` 只展示一次；`emit('added', result, pending)` 的 `pending` 表示 202（异步建号）。
5. **离开**：`emit('close')`；`OutcomeDialog`/`provideOutcome` 统一呈现「部分成功」（`failedRows`/`useOutcome`）；`ModelGrantAddDialog` 的 `emit('stale')` 表示授权列表已过期需重读。

## Integration

- **依赖**：`@/api/team|limits|modelGrants|ratePolicies|groups|types`、`@/composables/useListPage|listFields|useTeamScope|useAsyncResource|nativeUsers`、`@/components/base|house|icons`（`TeamPicker`/`TreeTable`/`RowActions`/`OutcomeDialog`/`OneTimeSecretDialog`/`Segmented`）、`@/stores/session`、`@/views/dashboard/DashboardTabs.vue`、`@/views/platform/settle.ts`（`settleHeld`/`heldLabels`）。
- **被消费**：`@/router/routes.ts` 挂载 6 条路由；`@/views/platform/UsersView.vue` 与 `PersonMembershipsDrawer.vue` 复用 `BalanceDialog`/`TransfersDrawer`/`settle`；`@/views/billing/*` 复用 `transferNotes`/`TransfersDrawer`；`@/views/platform/ProvidersView.vue` 复用 `listAllGroups`。
- **子目录**：`rate/`（限流策略的 `PolicyDrawer`/`PolicyFormDialog`/`RuleEditor`/`RuleList`/`BindDialog`/`KeySelect`/`rules.ts`/`target.ts`）由 `RatePoliciesView.vue` 组装，单独成图。
- **关键契约**：团队管理员不能修改自己所在团队的授权（`GATEX_ESCALATION`）、不能改自己的限额（`GATEX_SELF_TARGET`）、不能把团队移到自己的子树下；已移除成员的余额必须先结清才能删除团队。
- **测试**：`__tests__/` 覆盖成员列表、限额、模型授权、团队树、tab、余额与移除时的余额处理、账本类型（`ledgerKinds.spec.ts`）。
