# backend/internal/domain/

## Responsibility

Shared Domain Kernel / 领域常量与值对象层。12 个 `.go` 文件（9 生产 + 3 测试，约 1166 行），无外部依赖（仅 `strings`/`time`/`strconv` + `internal/pkg/errors`）。职责是提供**跨层共享的领域词汇**：平台清单、状态/角色/账号类型枚举、模型映射表、分组 i18n、公告定向规则、配额快照类型。

存在的根本原因是**打破循环依赖**：`ent/schema` 需要引用这些类型做 `field.JSON` 序列化，而 `service` 不能被 `ent` import。因此凡是「ent schema 与 service 都要用」的类型必须下沉到本包（见 `channel_monitor_quota.go` 顶部注释）。

## Design

**单一数据源（Single Source of Truth）**：`platforms.go` 用 `platformList []PlatformSpec` 作为平台注册表，所有「所有平台」类列表（分组平台、用户额度、组合路由目标、调度快照、定价匹配）都从它派生，新增平台只需登记一条，无需逐处修改或新增 DB 约束迁移。

```go
type PlatformSpec struct {
    ID, DisplayName string
    Gateway         PlatformGateway  // anthropic | openai | gemini | antigravity
    CNProvider      bool             // Kimi/Zhipu/DeepSeek/MiniMax 共享余额与 Coding Plan 能力
    LiteLLMProvider string           // 定价目录 provider 名，空表示不支持同步
}
```

派生查询函数：`Platforms()`（返回副本，防外部改写）、`LookupPlatform`、`IsConcretePlatform`、`IsGroupPlatform`（含 `composite`）、`ConcretePlatformIDs`、`PlatformIDsWhere(predicate)`、`UsesOpenAIGateway`、`IsCNProviderPlatform`。`platformIndex` 用 `func() map[string]int` 立即执行闭包在包初始化时构建。

**固定优先级序列**：`CompositePrecedencePlatformIDs()` 保留历史顺序 `anthropic → gemini → openai`（`compositePrecedenceHead`），其余按展示顺序追加。组合分组在请求目标解析前逐平台查找定价/模型映射，先命中者生效。

**常量族（`constants.go`）**：`Status*`、`Role*`、`Platform*`、`AccountMode*`（payg/coding/zen/go）、`APIProtocol*`（chat_completions/anthropic/responses/adaptive，与 account_mode 正交）、`AccountType*`（oauth/setup-token/apikey/upstream/bedrock/service_account）、`RedeemType*`、`PromoCodeStatus*`、`AdjustmentType*`、`SubscriptionType*`、`SubscriptionStatus*`。

**模型映射表**：`DefaultAntigravityModelMapping`、`DefaultBedrockModelMapping` 为 `map[string]string`，把对外模型名映射到上游 ID；含大量「旧模型 → 新模型」迁移别名（如 `claude-opus-4-5-thinking → claude-opus-4-6-thinking`）。Bedrock 的 `us.` 前缀仅为默认值，由 `ResolveBedrockModelID` 按 `aws_region` 调整。

**值对象（JSON 序列化友好，全部带 `json` tag）**：
- `GroupModelAllowlist{Enabled, Models}` — 分组级模型白名单，同时过滤列表接口与网关准入。
- `GroupCodexModelsManifestConfig{Enabled, AccountIDs, FallbackToScheduler}` — Codex `/models` 固定账号拉取，`AccountIDs` 顺序决定重复 slug 的合并优先级。
- `OpenAIMessagesDispatchModelConfig` — Anthropic `/v1/messages` 到 OpenAI/Codex 模型的映射（opus/sonnet/haiku + exact mappings）。
- `ReasoningEffortMapping{From, To, MatchType, Model}` — `MatchType` ∈ `exact|prefix|suffix`，`To == "deny"` 表示拒绝请求。
- `MonitorQuotaTier` / `MonitorQuotaSnapshot` — 把各平台形态各异的用量归一成统一窗口快照（`5h`/`7d`/`weekly`/`monthly`/`daily`/`30d`/`total`），`Label` 区分同窗口多档（Gemini 多档日配额、Antigravity per-model、Grok requests/tokens）。

**行为型值对象**：
- `AnnouncementTargeting` — 两层布尔表达式：`AnyOf []ConditionGroup`（OR）→ `AllOf []Condition`（AND）。`Matches(balance, activeSubscriptionGroupIDs)` 求值；`NormalizeAndValidate()` 归一化并校验操作符（subscription 只允许 `in`，balance 允许 `gt/gte/lt/lte/eq`）。`Announcement.IsActiveAt(now)` 判定时间窗。
- `GroupI18n map[string]GroupLocaleText` — 以 BCP 47 语言码为键的展示文案译文。`Localize(acceptLanguage, name, description)` **只采用首选语言**（原字段语言未知，退到次选译文不一定更合适）；`CanonicalLocale` 按 BCP 47 惯用大小写规范化（`zh-hant-tw → zh-Hant-TW`），只调大小写不校验合法性。

**错误定义**：`ErrAnnouncementNotFound`、`ErrAnnouncementInvalidTarget` 用 `infraerrors.NotFound/BadRequest` 构造，带稳定错误码。

## Flow

本包**无运行时数据流**，是纯声明 + 纯函数层：

```
ent/schema ──┐
             ├──> internal/domain（常量、值对象、纯函数）
internal/service ──┘         │
                             ↓
              handler / repository / gatex 读取常量与调用纯函数
```

典型调用：`service` 在解析请求平台时调 `domain.LookupPlatform(id)` 取 `Gateway` 决定路由到哪个网关；`ent/schema` 在 `field.JSON` 中声明 `domain.MonitorQuotaSnapshot` 做序列化；`handler` 在渲染分组时调 `GroupI18n.Localize(acceptLanguage, ...)`。

## Integration

**被谁消费**（按文件数）：`internal/service`（24）、`ent/schema`（11）、`ent`（10）、`internal/handler/admin`（4）、`internal/handler`（4）、`internal/repository`（2：`channel_monitor_repo.go`、`user_platform_quota_repo.go`）、`internal/server/routes`、`internal/model`、`internal/handler/dto`、`internal/gatex/{providers,catalog}`。

**依赖**：仅 `internal/pkg/errors`（构造 `ApplicationError`）+ 标准库。**刻意不依赖** `service`、`ent`、`config`，保持零环风险。

**约束**：新增平台必须同时更新 `platformList` 与 `constants.go` 的 `Platform*` 常量；`DefaultAntigravityModelMapping` 需与前端 `useModelWhitelist.ts` 的 `antigravityDefaultMappings` 保持一致。
