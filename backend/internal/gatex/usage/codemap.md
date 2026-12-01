# backend/internal/gatex/usage/

## Responsibility

GateX 的 **Read-Model / Query Service（CQRS 读侧）**：把上游用量聚合到团队或团队子树视角，并提供平台级 dashboard 聚合、用量明细行、请求体读取与「北向模型 → 南向供应商」分布。

全部只读，不写任何表；SQL 全部参数化，成本口径沿用上游。

## Design

- **两路数据源**：
  - 成本走上游 `DashboardService.GetBatchUserUsageStats`（`BatchStatsSource`，按 `ChunkSize = 500` 分块，Go 侧求和）。
  - 请求数/token 数走本包 `metrics.go` 的只读 SQL 聚合（`MetricsSource`/`sqlMetrics`，命中 `idx_usage_logs_user_created`）。
  - 两者语义差异在包注释里显式声明：成本有 `actual_cost > 0` 过滤，请求数没有。
- **范围语义**：`[start, end)`，`MaxRange = 93 天`；`TodayCost` 不受范围限制（服务器时区的今日起点起，`pkg/timezone.Today`）。
- **行集合一致**：`TeamUsage` 的行集 = 团队（或子树）全部 member 行，含 disabled/removed/软删；非平台调用者剔除上游 `role=admin` 行。
  - `UnlistedCost`/`UnlistedUsage` 单独承载软删行与软删团队的部分，保证 `TotalCost` 与 `ByMember` 之和的差额可解释。
- **请求体访问是独立策略**（`body.go`）：`BodyAccess{Fetcher, TeamAdminRead}` 由 module 注入。
  - 允许者：请求所有者、scope 覆盖的 team admin（仅当运营开关允许）、平台管理员。
  - 其余一律 `domain.ErrNotFound`；`BodyNotFoundCause` 的原因只进服务端日志，客户端无法区分。
- **文件按查询切分**：
  - 主入口与 DTO：`usage.go`（`TeamUsage`）。
  - 趋势与明细：`trend.go`（`Trend`/`Models`）、`records.go`（`Records`/`Record`）。
  - 平台 dashboard：`dashboard.go`（`LatencySummary`/`LatencyTrend`/`UserRanking`）、`dashboard_models.go`、`model_providers.go`（南北向分布 + `OpsPolicy`）、`error_days.go`、`active_members.go`。
  - 辅助：`platform_records.go`、`own_extras.go`、`metrics.go`、`body.go`。
- **可测时钟**：`Service.now` 可替换，日历日统计在测试里可控。

## Flow

1. handler 传入 `teamID`、`actorScopePath`、`platform` 标志与时间范围。
2. 校验范围（`ErrInvalidRange`/`ErrRangeTooLarge`）与 scope（团队不在 scope 内 → `domain.ErrNotFound`）。
3. `store.ListNativeUserIDsByScope*` 取 id 集合 → 分块调 `BatchStatsSource` 取成本 + `MetricsSource.UserMetrics` 取计数。
4. 在 Go 侧按 member/team/platform 聚合，填充 `TeamUsageResult`（`ByMember`/`ByTeam`/`ByPlatform`/`Unlisted*`/`MemberCount`）。
5. dashboard 路径直接对 `usage_logs`/`ops_error_logs` 做聚合 SQL（`DashboardQueryTimeout = 15s`），由 httpapi 的 `dashboardCache` 缓存 30s。

## Integration

- **依赖**：`gatex/store`、`gatex/domain`、`gatex/reqlog`（`BodyFetcher` 由 `reqlog.Service` 实现）、上游 `internal/service`（`DashboardService`、`usagestats`、ops 相关类型）。
- **被消费**：`gatex/httpapi` 的 `handlers_usage.go`/`handlers_dashboard.go`/`handlers_model_providers.go`/`handlers_reqlog.go`；`gatex.Module` 通过 `SetBodyAccess`/`SetOpsPolicy` 注入策略。
- **关键开关**：`OpsPolicy{HardEnabled, CleanupEnabled, RetentionDays}` 决定 `ops_error_logs` 是否可信（ops 关闭或超出保留期时 `ErrorsInfo.Available = false`，所有比率字段随之失效）。
- **口径说明**：`model_providers.go` 的尝试成功率 = `served / (served + failed attempts)`，是近似值。
  - 事件队列有界（`DroppedAttempts` 记录丢弃数）。
  - 同账号重试计为多次尝试；选账号前的失败不归属任何账号。
