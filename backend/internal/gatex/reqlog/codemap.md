# backend/internal/gatex/reqlog/

## Responsibility

**Cross-cutting Capture Pipeline**：在网关链路上旁路捕获请求/响应体，异步写入 Elasticsearch（按月索引），并把响应 id 与状态码写回 PostgreSQL（`gatex_response_ids`）。

默认关闭；任何过载或 ES 故障都只产生计数丢弃，绝不阻塞或失败网关请求。

## Design

- **非阻塞队列 + 字节预算**：`queue.go` 的 `Service` 持有 `q chan *document` 与四个预算计数器。
  - `inflight`：对 `InflightBudgetBytes` 计费；`encoded`：writer 批次编码预算。
  - `readHeld`：读预算；`answerHeld`：应答预算。
  - `Stats` 暴露 `Enqueued/DroppedFull/DroppedCircuit/DroppedBudget/Written/Rejected/FailedBatches/InflightBytes/Queued/CircuitOpen`。
- **熔断与重试**：`tuning`（queue.go:16）固定时序——`httpTimeout 10s`、`maxRetries 3`、`retryBackoff 500ms` 翻倍、`circuitOpen 30s`（失败批次后入队直接丢弃）、`templateRetry` 5s→1m、`finalFlush 3s`、`warnEvery 10s`。
- **文档模型**：一个已认证 HTTP 请求一个文档，id = 裸 client request id（`usage_logs.request_id` 去掉 `client:` 前缀，`ops_error_logs.client_request_id`）；WebSocket 升级不捕获。
  - `jsonbody.go` 直接把捕获字节写进 bulk NDJSON，不复制字符串、不建 encoder buffer，编码后大小在写之前精确可知（`docPlan`）。
- **脱敏**：`redact.go` 用 header allowlist，只写白名单头，凭据一律丢弃；二进制/multipart 与 `bodyDeniedRoutes` 只留大小与 `body_omitted_reason`。
- **响应 id**：`response_id.go` 从网关**实际写给客户端的字节**里解析（`chatcmpl-`/`msg_`/`resp_`/Gemini `responseId`），经 `response_store.go` 批量落库。
- **保留策略**：`retention.go` 每天北京时间 02:00 由持有 Postgres advisory lock 的实例执行一次 `_delete_by_query`（带 `X-Opaque-Id` 以便找回丢失应答的 task），状态存 `retention_store.go`；错过窗口不补跑，重启不重复跑。
- **配置**：`config.go` 的 `LoadConfig(viper)` 读 `gatex.request_log.*`（`enabled`、`es.*`、`index_pattern`、`queue_size`、`max_*_bytes`、`flush_interval`、`bulk_max_bytes`、`capture_errors`、`team_admin_read`）；配置非法则保持关闭，不影响启动。
- **文件构成**：`writer.go`（966 行，bulk 编码与 ES 交互）、`capture.go`（600 行，tap 与 body 捕获）、`reader.go`（327 行，`Fetch` 读回）、`queue.go`（294 行），其余为 `retention.go`、`response_id.go`、`response_store.go`、`retention_store.go`、`redact.go`、`jsonbody.go`、`config.go`。

## Flow

1. `Module.startRequestLog` 构造 `reqlog.New(cfg, log)` → `svc.Start()` → `servermiddleware.SetGatexGatewayTap(svc.Tap)`。
2. 网关请求进入 `Tap`（`capture.go`）：
   - `DocumentID(ctx)` 取 id → 读/解码 body（去 BOM、解 Content-Encoding）。
   - 按上限截断（`tailBytes = 16KiB` 滚动窗口）→ 组 `document`。
   - 入队；满/熔断/超预算则计数丢弃。
3. writer 按 `flush_interval`/`bulk_max_bytes` 组 `_bulk` 请求，带重试与 `Retry-After` 上限；逐条解析 item 状态，4xx 计 `Rejected`。
4. 响应 id 与状态经 `ResponseSink` 交给 `ResponseStore` 批量写 PostgreSQL。
5. `Stop(ctx)` 先摘 tap，再 `retention.Stop` → `svc.Stop`（有界 flush 约 3s）→ `responses.Stop`。

## Integration

- **依赖**：`internal/pkg/ctxkey`（`ClientRequestID`）、`internal/pkg/httputil`、`internal/server/middleware`（tap 钩子）、`internal/service`（共享 gin context 键 `ops_model`/`ops_account_id`）、`spf13/viper`。
- **被消费**：`gatex.Module`（生命周期 + `RequestLogStats`）、`gatex/usage`（`BodyFetcher`：`Fetch` 读回文档）、`gatex/httpapi`（`/admin/request-log/{stats,retention}` 与 body 读取路由）。
- **错误契约**：`ErrNotRecorded` / `ErrUnavailable` / `ErrBusy` 由 usage 层翻译成 `GATEX_REQUEST_LOG_*` reason。
- **索引约定**：默认 `sub2api-gateway-body-log-{yyyy.mm}`（按 `@timestamp` 的 UTC 月份）；`es.manage_template=false` 时 GateX 不 PUT 模板，运维必须提供不索引 body 的 mapping。
