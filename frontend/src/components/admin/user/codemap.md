# frontend/src/components/admin/user/

## Responsibility

管理端用户管理的 **CRUD Modal Set**：用户创建/编辑、批量编辑限额、分组替换、可用分组授权、API Key 管理、余额调整与余额历史、平台配额设置。

## Design

- **统一 Modal 契约**：全部组件遵循 `props: { show: boolean, user: AdminUser | null }` + `emits: ['close', 'success']`（`UserBalanceHistoryModal` 额外 `hideActions?` 与 `deposit`/`withdraw`；`BulkEditUserModal` 用 `selectedIds: number[]` 替代 `user`）。父级 `UsersView` 只需维护「当前操作 + 当前用户」两个 ref。
- **`defineEmits` 两种风格并存**：新代码用类型化 `defineEmits<{ close: []; success: [affected: number] }>()`（`BulkEditUserModal`），旧代码用数组形式 `defineEmits(['close','success'])`（`UserEditModal`/`UserCreateModal` 等），后者常与 `const { t } = useI18n()` 写在同一行以压缩行数。
- **Step-up 二次验证**：`UserCreateModal` / `UserEditModal` 通过 `useStepUp()` + `isStepUpBlocked` / `isStepUpCancelled` / `stepUpBlockReason` 包装敏感提交，需要时弹 `@/components/auth/TotpStepUpDialog.vue`。
- **`UserEditModal` 是聚合表单**：内嵌 `@/components/user/UserAttributeForm.vue`（`v-model` 收集 `UserAttributeValuesMap`），并用 `useClipboard().copyToClipboard` 支持密码复制。
- **`UserApiKeysModal` 的浮层定位**：`groupSelectorKeyId` + `dropdownPosition: { top, left }` 手动计算下拉位置（表格内 `overflow` 裁剪规避），`updatingKeyIds: Set<number>` 做逐行 loading。
- **`UserPlatformQuotaModal` 的配额矩阵**：`QuotaRow` 结构 `{ platform, daily/weekly/monthly_limit_usd, daily/weekly/monthly_usage_usd }`，平台清单来自 `platformQuotaPlatforms`，窗口类型 `PlatformQuotaWindow`。
- **`GroupReplaceModal` 的候选集**：`availableGroups` computed 排除 `oldGroup`，只保留专属标准分组。
- **批量上限**：`BulkEditUserModal` 的 `MAX_BATCH_USER_IDS = 500` 前端硬约束。

## 文件清单

| 文件 | 行数 | 关键 props → emits |
|---|---|---|
| `UserCreateModal.vue` | 173 | `show` → `close`/`success`（含 step-up） |
| `UserEditModal.vue` | 173 | `show`/`user` → `close`/`success`（内嵌 `UserAttributeForm`） |
| `BulkEditUserModal.vue` | 213 | `show`/`selectedIds` → `close`/`success(affected)` |
| `UserAllowedGroupsModal.vue` | 377 | `show`/`user` → `close`/`success` |
| `GroupReplaceModal.vue` | — | `show`/`user`/`oldGroup`/`allGroups` → `close`/`success` |
| `UserApiKeysModal.vue` | 265 | `show`/`user` → `close` |
| `UserBalanceModal.vue` | — | `show`/`user`/`operation: 'add'\|'subtract'` → `close`/`success` |
| `UserBalanceHistoryModal.vue` | 335 | `show`/`user`/`hideActions` → `close`/`deposit`/`withdraw` |
| `UserPlatformQuotaModal.vue` | 295 | `show`/`user` → `close`/`success` |

## Flow

1. **列表 → 弹窗**：`views/admin/UsersView.vue` 行内操作设置 `editingUser` / `showXxx` → 打开对应 Modal。
2. **创建/编辑**：`UserCreateModal` 提交 `{ email, password, username, notes, role, balance, concurrency, rpm_limit }` → `adminAPI` → `emit('success')` → 父级重载列表；`UserEditModal` 同构但带 `user.id`。
3. **批量编辑**：`BulkEditUserModal` 收 `selectedIds` → 三个可选开关（`enableConcurrency`/`enableRPMLimit`）决定提交哪些字段 → `BatchUpdateUserLimitsRequest` → `emit('success', affected)`。
4. **余额**：`UserBalanceModal`（`operation: 'add' | 'subtract'`）调余额接口；`UserBalanceHistoryModal` 分页拉历史（`pageSize = 15`、`typeFilter`、`requestVersion` 竞态防护），`emit('deposit')`/`emit('withdraw')` 让父级串联到 `UserBalanceModal`。
5. **分组**：`UserAllowedGroupsModal` 勾选可用分组 → 保存；`GroupReplaceModal` 把 `oldGroup` 批量替换为 `selectedGroupId`。
6. **API Key**：`UserApiKeysModal` 拉 `ApiKey[]` + `AdminGroup[]`，行内可改分组（`GroupOptionItem` 下拉）与启停。

## Integration

- **被消费**：`views/admin/UsersView.vue`（主要）、`views/admin/UsageView.vue`。
- **依赖**：`@/api/admin`（`adminAPI`、`BatchUpdateUserLimitsRequest`、`platformQuotaPlatforms`）、`@/stores/app`（`useAppStore` toast）、`@/composables/useStepUp`、`@/composables/useClipboard`、`@/components/common`（`BaseDialog`/`Select`/`Toggle`/`GroupBadge`/`GroupOptionItem`）、`@/components/auth/TotpStepUpDialog.vue`、`@/components/user/UserAttributeForm.vue`、`@/utils`（`format`、`apiError`）、`@/types`（`AdminUser`/`AdminGroup`/`ApiKey`/`PlatformQuotaItem`）。
- **测试**：`__tests__/` 覆盖批量编辑与分组相关分支。
