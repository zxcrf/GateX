# frontend/src/components/account/

## Responsibility

上游账号（Account）领域组件库：管理端账号表格的 **Cell Components**、账号 CRUD **Modal Dialogs**、OAuth 授权 **Flow Component**，以及账号凭据/配额/计费的 **pure helper modules**。该目录是 `AccountsView` 的视图层实现主体，不含路由与页面级状态。

## Design

按职责分四层，命名约定高度一致：

| 层 | 命名后缀 | 示例 | 特征 |
|---|---|---|---|
| 表格单元格 | `*Cell.vue` | `AccountUsageCell`、`CNProviderQuotaCell`、`UpstreamBillingRateCell` | 只接 `account: Account`，自取数据，emit `account-updated` |
| 弹窗 | `*Modal.vue` | `CreateAccountModal`、`EditAccountModal`、`BulkEditAccountModal` | `show` + `close`/`created`/`updated` 事件契约 |
| 表单片段 | `*Editor`/`*Field`/`*Presets`/`*Selector` | `HeaderOverrideEditor`、`OpenAIImageSizeTiersField`、`CnBaseUrlPresets`、`ModelWhitelistSelector` | 受控 `v-model` / `update:*` 事件 |
| 纯函数模块 | `*.ts` | `credentialsBuilder.ts`、`accountExpiry.ts`、`longContextBilling.ts`、`openaiImageSizeTiers.ts` | 无 Vue 依赖，可单测 |

关键抽象：

- **平台能力矩阵**：`@/constants/platformCatalog` 的 `BUILTIN_PLATFORM_CATALOG` / `getProviderProfile` / `getProviderMode` 是唯一真源，`credentialsBuilder.ts` 据此决定哪些字段可见、哪些 credential key 写入。
- **可见性谓词**：`cnBalanceCellVisible` / `cnQuotaCellVisible` / `isHeaderOverrideCapable` 等函数把「该平台该类型是否显示此 Cell」从模板里抽出来，与后端判定保持一致（注释显式标注「与后端 IsHeaderOverrideEligible 保持一致」）。
- **多 OAuth composable 并行**：`useAccountOAuth` / `useOpenAIOAuth` / `useGeminiOAuth` / `useAntigravityOAuth` / `useGrokOAuth` 各自持有 `authUrl`/`sessionId`/`loading`/`error`，由 `CreateAccountModal` 用 `computed` 按 `form.platform` 做 **strategy dispatch**。
- **`defineExpose` 契约**：`OAuthAuthorizationFlow` 暴露 `authCode`/`oauthState`/`projectId`/`sessionKey`/`refreshToken`/`sessionToken`/`codexSession`/`codexPAT`/`ssoCookie`/`inputMethod`/`reset()`，父组件通过 `OAuthFlowExposed` interface 类型化访问（`defineExpose` 自动解包 ref）。
- **模块级缓存**：`AccountUsageCell` 用 `_usageCache: Map<number, {data, ts, refreshKey}>` + `USAGE_CACHE_TTL = 5min` 跨实例共享用量，避免长列表重复请求。

## 文件清单

| 分组 | 文件 | 关键 props → emits |
|---|---|---|
| CRUD 弹窗 | `CreateAccountModal.vue`(7533) `EditAccountModal.vue`(6466) `BulkEditAccountModal.vue`(2538) | `show`+`proxies`+`groups` → `close`/`created`；`account` → `updated(account)`；`accountIds`+`target` → `updated` |
| OAuth | `OAuthAuthorizationFlow.vue`(1244) `ReAuthAccountModal.vue`(542) | 20+ `show*Option` 开关 → 12 个语义事件 + `defineExpose` |
| 用量/配额 Cell | `AccountUsageCell.vue`(1908) `AccountTodayStatsCell.vue` `AccountQuotaInfo.vue` `UsageProgressBar.vue` `QuotaBadge.vue` `CapacityBadge.vue` | `account` / `stats` / `label`+`utilization`+`color` |
| 平台探测 Cell | `CNProviderBalanceCell.vue` `CNProviderQuotaCell.vue` `GrokQuotaProbeCell.vue` `OpenAIQuotaResetCell.vue` `ClaudeResetCreditsCell.vue` `OllamaCloudUsageCell.vue` `OpenCodeGoUsageCell.vue` `UpstreamBillingRateCell.vue` | `account` → `account-updated` / `probed` / `updated` |
| 状态/分组 Cell | `AccountStatusIndicator.vue`(365) `AccountGroupsCell.vue` `AccountCapacityCell.vue` `AccountPriorityCell.vue` | `account` → `show-temp-unsched` / `updated` / `error` |
| 配额编辑 | `QuotaLimitCard.vue` `QuotaDimensionRow.vue` `QuotaNotifyToggle.vue` | 三级 `update:*` 事件冒泡 |
| 表单片段 | `ModelWhitelistSelector.vue`(397) `HeaderOverrideEditor.vue` `HeaderOverrideJsonTools.vue` `CnBaseUrlPresets.vue` `GrokBaseUrlPresets.vue` `OpenAIImageSizeTiersField.vue` `UpstreamRequestIdHeaderField.vue` `OpenCodeGoProtocolRulesEditor.vue` `GrokModelDiagnosticsPanel.vue`(463) | `v-model` / `update:*` / `select` |
| 其他弹窗 | `AccountStatsModal.vue`(749) `AccountTestModal.vue`(573) `TempUnschedStatusModal.vue` `SyncFromCrsModal.vue` | `show`+`account` → `close` / `reset` / `synced` |
| 纯函数 | `credentialsBuilder.ts`(684) `accountExpiry.ts` `longContextBilling.ts` `openaiImageSizeTiers.ts` | 无 Vue 依赖 |

## Flow

1. **列表 → Cell**：`AccountsView` 遍历行，把 `row` 作为 `account` 传入各 Cell；`AccountUsageCell` 额外接收 `batchedUsage` / `requestBatchedUsage` 回调，实现批量拉取（父级统一调度，Cell 只声明需求）。
2. **Cell 自取数据**：`CNProviderBalanceCell` / `CNProviderQuotaCell` / `GrokQuotaProbeCell` / `OpenAIQuotaResetCell` / `OllamaCloudUsageCell` / `OpenCodeGoUsageCell` 直接调 `adminAPI.*` 探测，成功后 `emit('account-updated', account)` 或 `emit('probed', result)` 回传父级刷新行。
3. **Modal 提交**：`CreateAccountModal` 组装 `form` → `credentialsBuilder` 生成 `credentials`/`extra` → `adminAPI.accounts.create` → `emit('created')`；`EditAccountModal` 走 `update` → `emit('updated', account)`；`BulkEditAccountModal` 支持 `target.mode = 'selected' | 'filtered'` 两种作用域，按 `selectedPlatforms`/`selectedTypes` 做平台感知的字段裁剪。
4. **OAuth 授权**：`OAuthAuthorizationFlow` 只负责输入方式切换与字段收集，emit `generate-url` / `exchange-code` / `cookie-auth` / `validate-refresh-token` / `import-codex-session` / `import-sso` / `authorize-password` 等语义事件，网络调用留在 Modal 侧。
5. **配额编辑**：`QuotaLimitCard` → `QuotaDimensionRow` → `QuotaNotifyToggle` 三级 `update:*` 事件冒泡，最终由 Modal 汇总成 `extra` 字段。

## Integration

- **被消费**：`views/admin/AccountsView.vue`（主要）、`views/admin/RiskControlView.vue`（`ModelWhitelistSelector`）、`components/admin/account/ReAuthAccountModal.vue`（`OAuthAuthorizationFlow`）、`components/common/MonitorQuotaView.vue`（`UsageProgressBar`）。
- **依赖**：`@/api/admin`（accounts / cnProviders / grok）、`@/stores`（`useAppStore`）、`@/composables`（`useAccountOAuth` 系列、`useModelWhitelist`、`useClipboard`）、`@/constants/platformCatalog`、`@/utils`（`format`、`planType`、`platformColors`、`openaiWsMode`、`accountQuota`、`stableObjectKey`）。
- **对外契约**：`index.ts` barrel 只导出 13 个高频组件（3 个 CRUD Modal + `OAuthAuthorizationFlow` + `AccountStatusIndicator` + `AccountUsageCell` + `UsageProgressBar` + `AccountStatsModal` + `AccountTestModal` + `AccountTodayStatsCell` + `TempUnschedStatusModal` + `SyncFromCrsModal`）；其余 Cell 由 `AccountsView` 按路径深引用。
- **事件总线**：统一 `account-updated` / `updated` / `created` / `close` 四类事件，父级据此触发列表重载。
- **测试**：`__tests__/` 覆盖 `CreateAccountModal.grok` 等平台分支。
