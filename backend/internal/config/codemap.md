# backend/internal/config/

## Responsibility

Configuration Layer（12-Factor Config）。11 个 `.go` 文件（3 生产 + 8 测试，约 7400 行，其中 `config.go` 单文件 4063 行）。职责：从 YAML 文件 + 环境变量加载配置、填充默认值、归一化、严格校验，产出唯一的 `*Config` 结构树供全进程消费。

## Design

**单一根结构体**：`Config` 聚合约 40 个子结构体，每个字段带 `mapstructure` tag，嵌套命名空间与 YAML 路径一一对应：

```go
type Config struct {
    Server, Log, CORS, MCP, Security, Billing, Turnstile   // 基础设施
    Database, Redis, Ops, JWT, Totp, WebAuthn              // 存储与鉴权
    LinuxDo, WeChat, OIDC, DingTalk, GitHubOAuth, GoogleOAuth  // 第三方登录
    Gateway, Pricing, RateLimit, Concurrency, TokenRefresh // 网关与计费
    APIKeyAuth, APIKeyCreate, SubscriptionCache, Dashboard // 缓存 TTL
    UsageCleanup, Idempotency, BatchImage, ImageStorage, Plugins
    SimpleMode, RunMode, Timezone, Update, Gemini
}
```

**分层优先级（Viper）**：`setDefaults()` + `setEnvReachableDefaults()`（默认值）< 配置文件 < 环境变量（`AutomaticEnv` + `SetEnvKeyReplacer(".", "_")`，即 `gateway.min_output_tokens` ← `GATEWAY_MIN_OUTPUT_TOKENS`）。

**配置源解析**（`configureConfigSource`）：`CONFIG_FILE` 环境变量优先；否则按优先级搜索 `$DATA_DIR` → `/app/data` → `.` → `./config` → `/etc/sub2api`。文件缺失不报错，仅用默认值。

**双入口**：`Load()` 要求 `jwt.secret` 已显式提供；`LoadForBootstrap()` 允许留空（启动阶段先占位 `strings.Repeat("0", 32)` 通过校验，返回前再清空，由数据库初始化流程补齐后二次完整校验）。二者共用 `load(allowMissingJWTSecret bool)`。

**归一化与校验分离**：`load()` 负责 trim / lowercase / 旧版 env 兼容 / 自动推导；`Config.Validate()` 负责严格范围与枚举检查（321 处 `return fmt.Errorf`）。子配置自带 `Validate()`（`MCPConfig.Validate` 强制 HTTPS + 精确路径 `/api/v1/mcp` + 拒绝 userinfo/query/fragment）。

**能力谓词方法**（而非散落的布尔判断）：`MCPConfig.Enabled()`、`ImageStorageConfig.IsConfigured()/Active()/MissingCredentialKeys()`、`UserMessageQueueConfig.GetEffectiveMode()/WaitTimeout()`、`GatewayOpenAIWSSchedulerScoreWeights.IsValid()`。

**连接串构造器**：`DatabaseConfig.DSN()` / `DSNWithTimezone(tz)`、`RedisConfig.Address()`、`ServerConfig.Address()`。

**密钥自举**：`Totp.EncryptionKey` 缺失时用 `generateJWTSecret(32)`（crypto/rand）自动生成并置 `EncryptionKeyConfigured=false` 告警；`isWeakJWTSecret` 对弱 JWT 密钥仅告警不阻断。

**旧版兼容垫片**：`applyLegacyWeChatConnectEnvCompatibility` / `normalizeWeChatConnectConfig` / `shouldApplyLegacyWeChatEnv` / `hasExplicitConfigOrEnv` —— 仅在**未显式配置**时应用旧 env，避免覆盖新配置。

**安全校验工具**：`ValidateAbsoluteHTTPURL`（必须绝对 http/https、有 host、无 fragment）、`ValidateFrontendRedirectURL`（额外允许相对路径，拒绝 `//` 开头与 CRLF）、`NormalizeForwardedClientIPHeaders`、`normalizeProxyProbeURLs`、`warnIfInsecureURL`（http 明文告警）。

**常量与策略**：`DefaultCSPPolicy` 含 `__CSP_NONCE__` 占位符，由 SecurityHeaders middleware 在请求时替换；`RunModeStandard/Simple`、`UsageRecordOverflowPolicy{Drop,Sample,Sync}`、`UMQMode{Serialize,Throttle}`、`ConnectionPoolIsolation{Proxy,Account,AccountProxy}`、`DefaultUpstreamResponseReadMaxBytes`（128 MB）、`DefaultModelsListReadMaxBytes`（8 MB）。

**文件划分**：`config.go` 主实现；`validate_dingtalk.go` 独立承载钉钉 `internal_only` 安全模型（要求 `app_type=internal` 且 `dingtalk_app_kind=internal_app`，不再要求 `InternalCorpID` 二次比对）；`wire.go` 仅 `ProviderSet = wire.NewSet(ProvideConfig)`，`ProvideConfig()` 返回 `LoadForBootstrap()`。

## Flow

```
进程启动
  → config.LoadForBootstrap()            // cmd/server/main.go:137
      → viper.SetConfigName("config") + configureConfigSource()
      → viper.AutomaticEnv() + SetEnvKeyReplacer(".", "_")
      → setDefaults() / setEnvReachableDefaults()
      → viper.ReadInConfig()             // 缺失则忽略
      → viper.Unmarshal(&cfg)
      → 归一化（trim/lowercase/legacy env/自动推导）
      → cfg.Validate()                   // 失败即返回 error，进程退出
  → *Config
  → Wire 注入 repository / service / handler / middleware 各 Provider
```

旁路：`GetServerAddress()` 用**独立 viper 实例**只读 `server.host`/`server.port`，供监听器在完整配置加载前使用。

## Integration

**被谁消费**（按文件数）：`internal/service`（99）、`internal/repository`（14）、`internal/handler`（11）、`internal/server/middleware`（5）、`internal/handler/admin`（4）、`cmd/server`（3）、`internal/server`、`internal/gatex`、`internal/setup`、`internal/payment`、`internal/securityaudit`、`internal/pkg/logger`、`internal/util/responseheaders`、`cmd/jwtgen`、`cmd/cleanup-ingress-reject-logs`。

**依赖**：`spf13/viper`（加载与合并）、`golang.org/x/net/http/httpguts`（Host 头合法性）、`internal/pkg/sysutil`（`MemoryLimitBytes`，用于按容器内存自动推导 `gateway.request_body_memory_budget_bytes`）。

**关键导出**：`Config` 及全部子结构体、`Load` / `LoadForBootstrap` / `GetServerAddress`、`ProviderSet` / `ProvideConfig`、`ValidateDingTalkConfig`、`ValidateAbsoluteHTTPURL` / `ValidateFrontendRedirectURL`、`NormalizeRunMode`、`NormalizeForwardedClientIPHeaders`、`DefaultCSPPolicy`。

**注意**：`load()` 使用**进程级全局 viper**，`internal/web/gatex_frontend.go` 与 `internal/gatex/wire.go` 依赖这一副作用读取同一份配置；新增配置项必须同时登记到 `setDefaults()` 或 `setEnvReachableDefaults()`，否则 `AllKeys()` 看不到、env 不可达（`env_reachability_test.go` 守护此约束）。
