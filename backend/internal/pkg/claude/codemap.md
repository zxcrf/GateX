# backend/internal/pkg/claude/

## Responsibility

Anthropic / Claude Code 的 **Domain Constants + Client Mimicry Layer**。三块职责：

1. **Beta header 与请求头常量**：维护与真实 Claude Code CLI 对齐的 `anthropic-beta` 集合与 `X-Stainless-*` 头族。
2. **CLI 版本号管理**：内置基线 + 环境变量覆盖 + 运行期 resolver 注入，保证「UA 头」与「billing attribution 里的 `cc_version`」始终一致。
3. **模型能力目录**：模型列表、别名规范化、按模型族的 `effort` 档位、以及「是否拒绝 temperature」判定。

不含 HTTP 调用与协议转换，是纯常量/判定层。

## Design

**Beta token 常量表**（`constants.go`）：每个 token 对应一个上游能力开关，注释记录取证来源与启用条件。关键分组：

- 基础伪装：`BetaClaudeCode`、`BetaOAuth`、`BetaInterleavedThinking`、`BetaFineGrainedToolStreaming`。
- 计费/缓存：`BetaPromptCachingScope`、`BetaExtendedCacheTTL`、`BetaContextManagement`。
- 推理控制：`BetaEffort`、`BetaThinkingBindingControls`、`BetaRedactThinking`。
- **禁止默认开启**：`BetaServerSideFallback` / `BetaFallbackCredit*` 仅用于 sanitize 的 strip-or-keep 判断——server-side fallback 会换模型、改计费，绝不能进 `FullClaudeCodeMimicryBetas` / `DefaultBetaHeader` / `APIKeyBetaHeader`。

**预设 header 组合**（按账号类型与场景选择，避免「一套 header 打天下」）：

| 常量 | 场景 |
|---|---|
| `DefaultBetaHeader` | 通用默认 |
| `MessageBetaHeaderNoTools` / `WithTools` | `/v1/messages` 分工具/无工具 |
| `CountTokensBetaHeader` | token 计数端点 |
| `HaikuBetaHeader` | Haiku 模型（不带 claude-code beta） |
| `APIKeyBetaHeader` / `APIKeyHaikuBetaHeader` | API-key 账号（**不带 oauth beta**） |

`FullClaudeCodeMimicryBetas()` 返回最像真实 CLI 的完整有序列表（顺序与抓包一致），仅用于 OAuth 账号伪装。

**版本号三层设计**（`cli_version.go` + `cli_version_runtime.go`）：

- `CLICurrentVersion = "2.1.321"`：内置基线，**只在表达基线时引用**。
- `resolvedCLIVersion`：包初始化时解析一次 `SUB2API_CLAUDE_CLI_VERSION`。**故意不做成每次读环境变量**——UA 头与 body 内 `cc_version` 由不同代码路径写入，若两次读到不同值，同一请求自相矛盾会被判非正版。
- `cliVersionResolver atomic.Pointer`：`SetCLIVersionResolver` 允许后台设置热更新；`EffectiveCLIVersion()` 优先 resolver，回落 `CLIVersion()`；`DefaultUserAgent()` 基于它构造。
- `IsSupportedCLIVersion`：要求严格三段纯数字（带 `-local`/`+build` 后缀会被 `identity_service` 的 fingerprint 正则拒绝，导致持久指纹被写成不存在的版本且无法重置）+ 不低于基线。

**模型能力目录**：

- `DefaultModels` + `DefaultModelIDs()`；`ModelIDOverrides` / `ModelIDReverseOverrides` + `NormalizeModelID` 处理别名双向映射。
- `effortFamilies`（`effort_catalog.go`）：`family → []levels` 表，`EffortLevelsForModel` 用「精确匹配或 `family-` 前缀」查表，返回 `low/medium/high/[xhigh]/max` 的有序副本。`IsOpus55`/`IsSonnet55`/`IsHaiku55`/`IsFable52`/`IsMythos52` 为固定 ID 判定。
- `RejectsTemperature`（`sampling.go`）：`claude-opus-4-7`/`4-8` 族 + Opus5.5/Fable5.2/Mythos5.2 拒绝 `temperature`，网关需在转发前剥离该字段。

**命名约定**：所有判定函数先 `normalizeEffortModelID(model)`（去 provider 前缀/本地后缀、小写），再做族匹配，保证 `anthropic/claude-opus-4-7` 与 `claude-opus-4-7-20260101` 等价。

## Flow

**请求构造**：service 取账号类型 → 选 beta 预设（OAuth 用 `FullClaudeCodeMimicryBetas`，API-key 用 `APIKeyBetaHeader`）→ `DefaultHeaders()` 取 UA（内部走 `DefaultUserAgent()` → `EffectiveCLIVersion()`）→ 同一请求内复用该 UA 字符串写入出站头与 billing attribution 的 `cc_version`。

**能力校验**：客户端传 `output_config.effort` → `EffortLevelsForModel(model)` 校验合法性 → 非法则拒绝或降级；传 `temperature` → `RejectsTemperature(model)` 为真则剥离。

**版本热更新**：后台设置变更 → `SetCLIVersionResolver(fn)` → 后续 `EffectiveCLIVersion()` 返回新值，无需重启。

## Integration

- **被消费**：`internal/handler/gateway_handler.go`、`admin/account_handler.go`；`internal/service/gateway_request.go`、`gateway_forward_as_chat_completions.go`、`identity_service`（UA 校验与指纹）、`gateway_billing_header.go`、`claude_opus5.go`、`gateway_mid_conversation_output_config.go`。
- **依赖**：`golang.org/x/mod/semver`、标准库 `strings`/`os`/`sync/atomic`/`log/slog`。
- **关键 API**：`FullClaudeCodeMimicryBetas`、`DefaultHeaders`、`CLIVersion`/`EffectiveCLIVersion`/`SetCLIVersionResolver`/`IsSupportedCLIVersion`、`DefaultUserAgent`、`EffortLevelsForModel`、`RejectsTemperature`、`NormalizeModelID`、`DefaultModelIDs`。
- **环境变量**：`SUB2API_CLAUDE_CLI_VERSION`。
- **强约束**：`CLICurrentVersion` 必须与 `DefaultHeaders()["User-Agent"]` 中的版本号一致，否则上游判第三方 app。
