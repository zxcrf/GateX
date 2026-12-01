# backend/internal/pkg/httputil/

## Responsibility

HTTP 传输层的 **Cross-Cutting Infrastructure**：请求体读取与解压、内存预算准入控制、读写超时中间件、上游连接排空（drain）、以及请求体读取失败的结构化诊断。

不含业务语义，被 handler 与 repository 共同复用，是网关「大 body / 慢客户端 / 上游断连」三类故障的统一防线。

## Design

**请求体读取管线**（`body.go`）：

```
req.Body → readRequestBodyChunksWithBudget（分块读 + 预算记账）
        → decompressRequestBodyWithBudget（zstd / gzip / deflate）
        → requestBodyBuffer{data, charged}
```

- `PrereadBody`：把已读完的 body 包装成可重复消费的 `io.ReadCloser`，同时暴露 `Bytes()` 让 `ReadRequestBodyWithPrealloc` 走**零拷贝快速路径**（multipart 流式解析场景）。
- 容量提示：`requestBodyReadInitCap = 512`、`requestBodyReadMaxInitCap = 1MB`，按 `ContentLength` 夹取，避免信任不可信长度而预分配。
- 解压炸弹防护：`maxDecompressedBodySize = 64MB`、`maxRequestZstdWindowSize = 8MB`。
- 解压后自动 `Del("Content-Encoding")` / `Del("Content-Length")` 并修正 `req.ContentLength`。
- `ReadLenientJSONRequestBodyWithPrealloc`：容忍 UTF-8 BOM（`jsonUTF8BOMLen = 3`）与尾随空白。

**内存预算（Admission Control）**（`body_budget.go`）：`BodyMemoryBudget{limit, used}` + `bodyMemoryReservation`（引用计数式 reservation，`release()` 幂等）。通过 context 传递：`WithRequestBodyMemoryBudget(ctx, budget)` 在 handler 入口建立 reservation 并保留到 handler 返回；`WithRequestBodyMemoryScope` 建立子作用域；`DetachRequestBodyMemory(ctx, n)` 把已记账字节转出作用域（流式转发时移交所有权）。耗尽时返回 `ErrRequestBodyMemoryBudget`——**瞬时过载而非请求非法**，且不创建 goroutine 或等待队列（快速失败）。

**超时中间件**（Middleware 模式，`http.Handler` 装饰器）：

- `WithBodyReadTimeout(next, timeout)`：限制**每次 socket read**，不是整请求 deadline，也不限制 SSE 响应时长。用 `http.NewResponseController` 设置读 deadline；HTTP/1.1 下额外包装 `bodyDrainTimeoutWriter`，在 `ServeHTTP` 返回后 `startDrain()` 排空残余 body（net/http 会绕过自定义 `Read`/`Close`）。
- `WithWriteTimeout(next, timeout)`：`writeTimeoutWriter` 实现 `Unwrap`/`Flush`/`Hijack`/`Push`/`CloseNotify` 全套接口，保证 SSE 与 WebSocket 升级不被破坏。

**上游排空**（`upstream_drain.go`）：`DetachUpstreamContext(ctx, timeout...)` 把上游请求 context 从客户端取消中解耦（`DefaultUpstreamDrainTimeout = 180s`），使客户端断开后仍能读完上游响应以正确计费；`NewUpstreamAttemptContext(parent, defaultTimeout)` 为单次尝试建立独立超时。

**错误分类**（`body_read_error.go`）：`RequestBodyReadError{Err, Elapsed}` 包装底层错误；`DescribeRequestBodyReadFailure(req, err)` 产出 `RequestBodyReadFailure`，含 `ClientMessage()`、`LogFields() []zap.Field`、`classifyRequestBodyReadError`（超时 / 客户端断开 / 过大 / 编码错误）。`StatusClientClosedRequest = 499` 用于客户端主动断开。`RequestContentEncodingCategory` 归一化编码名。

## Flow

**入站**：`WithBodyReadTimeout` 包装 handler → handler 调 `ReadRequestBodyWithPrealloc(req)` → 预算检查 → 分块读 → 解压 → 返回 `[]byte`；失败则 `DescribeRequestBodyReadFailure` → 499/413/400 + 结构化日志。

**出站**：`WithWriteTimeout` 包装 ResponseWriter → 每次 `Write` 前 `start()` 刷新 deadline → 超时 `fail(err)` 使后续写返回错误。

**上游转发**：`DetachUpstreamContext` 派生独立 context → 请求上游 → 客户端断开不影响读取 → 读完计费后释放。

## Integration

- **被消费**：`internal/handler` 几乎全部入口（`openai_images.go`、`openai_alpha_search.go`、`grok_audio.go`、`grok_media.go`、`gemini_cached_contents_handler.go`、`request_body_read_log.go`、`image_task_handler.go`）；`internal/server/http.go` 装配中间件；`internal/repository` 使用 drain helper。
- **依赖**：`github.com/klauspost/compress/zstd`、`go.uber.org/zap`（`LogFields`）、标准库 `net/http`/`compress/gzip`/`compress/zlib`。
- **关键 API**：`ReadRequestBodyWithPrealloc`、`ReadLenientJSONRequestBodyWithPrealloc`、`NewPrereadBody`、`NewBodyMemoryBudget`/`WithRequestBodyMemoryBudget`/`DetachRequestBodyMemory`、`WithBodyReadTimeout`、`WithWriteTimeout`、`DetachUpstreamContext`、`DescribeRequestBodyReadFailure`、`ErrRequestBodyMemoryBudget`。
- **契约**：`ErrRequestBodyMemoryBudget` 应映射为 503/重试语义，不可当作 4xx 客户端错误。
