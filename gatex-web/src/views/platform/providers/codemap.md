# gatex-web/src/views/platform/providers/

## Responsibility

供应商接入（`/platform/providers`）的 View 层组件与表单模型层：两条 onboarding 流程（私有化部署 = 一个模型一个端点；接供应商 = 一份凭据多个模型）、连接测试、上游模型发现，以及账号运行时状态的派生。

列表页本身是 `../ProvidersView.vue`，本目录只提供它挂载的抽屉、对话框与纯函数。

## Design

- **表单模型与视图分离**：`onboardForm.ts` 是纯函数层。
  - 造空表单：`blankSelfHosted`/`blankVendor`/`blankModel`。
  - 反填：`selfHostedFrom`/`vendorFrom`（从 `ProviderItem` 还原，含已发布模型的 `locked` 标记）。
  - 校验：`validateSelfHosted`/`validateVendor`/`validateVendorStep` 返回 `FormErrors`（`Record<string, string>`）。
  - 请求体：`selfHostedCreate`/`selfHostedUpdate`/`vendorCreate`/`vendorUpdate`。
  - 辅助：`stepOf(field)` 把字段名映射到向导步骤（`models*` → 第 2 步）、`changesCredentials` 判断是否需要重新测试、`groupCount`/`vendorTarget`/`sentIndexToRow`/`vendorField` 处理映射与索引。
- **静态预设表**：`presets.ts` 的 `VENDOR_PRESETS`（`VendorPreset`：`id`/`platform`/`base_url`/`account_mode`/`models[]`）给出各厂商的 Base URL 与常用模型；`presetOf`/`presetProtocol`/`codeOf`（upstream id → 公开 code）是查表函数。预设只是便利，管理员可手填任意模型（上游的模型列表不可靠）。
- **运行时状态派生**：`providerStatus.ts` 的 `runtimeOf(account, now)` 把多个字段压成**单一** `RuntimeKind`，优先级 error > rate_limited > overloaded > temp_unschedulable > inactive > quota_exceeded > paused > active；`badgeOf` 给 `GxStatusBadge` 颜色；`modelLimits` 取仍在生效的按模型限流；`needsRecovery`/`hasClearable`/`isDisabled` 决定「恢复调度」是否可用（暂停不算需要恢复）。
- **标签层**：`labels.ts` 的 `PLATFORMS`（13 个上游平台，顺序即筛选顺序）、`STATUS_FILTERS`（存储态 + 运行时态）、`platformName`/`typeName`（i18n 缺失时回落 id）。
- **两个抽屉的分工**：
  - `SelfHostedDrawer`：一个模型一个端点，协议选择器把 platform 与 OpenAI 协议合成一个下拉（`chat_completions`/`responses`/`anthropic`/`gemini`）。
  - `VendorDrawer`：一份凭据多个模型，每个模型一行 `model_mapping`，可选为每个模型建一条目录草稿（`create_drafts`）。
- **流式测试**：`ConnectionTest.vue` 与 `ProviderTestDialog.vue` 都消费 `streamAccountTest` 的 SSE 事件（`AccountTestEvent`）。HTTP 200 不代表通过——判定看 `test_complete.success` 或 `error` 事件；`ConnectionTest` 每次测试后重读账号，`needsRecovery` 时提供「恢复调度」。
- **`ProviderTestDialog.vue`**：列表页的独立测试入口，先 `listAccountModels` 拉该账号的模型再选一个发真实请求，`modelsSeq` 保证只有最新一次模型读取能写状态。

## Flow

1. **进入**：`ProvidersView` 行菜单 → `VendorDrawer`（`show` + `editing: ProviderItem | null`）或 `SelfHostedDrawer`。
   - 新建走两步向导：第 1 步连接与调度，第 2 步模型 + 保存并测试。
   - 编辑一屏展示全部；已保存账号的平台不可改，OpenAI 账号仍可在 `chat_completions`/`responses` 间切换。
2. **校验**：表单输入 → `validateVendorStep`/`validateSelfHosted` → `FormErrors` 就地显示；`stepOf` 决定错误落在哪一步。
3. **提交**：`vendorCreate`/`selfHostedCreate` → `@/api/providers.createProvider`；编辑走 `updateProvider`。上游只测已保存账号，所以新建先保存再立刻 `ConnectionTest(accountId, autorun)`；新账号默认不加入任何分组，因此保存后立即测试不影响线上流量。
4. **模型发现**：`DiscoverModels.vue` 用 `discoverModels(body)` 拉上游实时模型列表（不落库），`existing` 里的 id 显示为「已添加」且不可选，`emit('pick', ids)` 回填表单；失败在对话框内显示并可重试，表单内容不受影响。
5. **离开**：`emit('saved', item)` → 列表 `reload()`；`emit('changed', item)` 让父层同步账号状态；`GxConfirmDialog` 处理「丢弃未保存修改」与「影响线上流量」两类确认。

## Integration

- **依赖**：`@/api/providers`（`createProvider`/`updateProvider`/`getProvider`/`recoverProvider`/`discoverModels`/`MODEL_TYPES`/`OPENAI_PROTOCOLS`/`PROVIDER_KINDS`/`PROVIDER_PLATFORMS`）、`@/api/accounts`（`streamAccountTest`/`listAccountModels`/`setAccountSchedulable`/`deleteAccount`）、`@/api/errors`（`errorKey`/`errorMessage`）、`@/components/base|house|icons`、`@/i18n`。
- **被消费**：`../ProvidersView.vue` 是唯一消费者（`labels`/`providerStatus`/`ProviderTestDialog`/`SelfHostedDrawer`/`VendorDrawer`）；`labels.ts` 的 `PLATFORMS`/`platformName` 也被 `../CatalogAdminView.vue` 复用。
- **关键契约**：`gatex_providers.vendor` 只允许小写字母、数字与 `-`；已发布到模型目录的模型在编辑时被锁定（code 与 upstream model 不可改、不可删）；`account_mode`（payg/coding）只对原生国内平台有意义；测试失败可能让账号长期处于 error，因此测试后必须重读并给出恢复入口。
