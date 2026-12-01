# backend/internal/pkg/apicompat/

## Responsibility

纯函数式 **Protocol Translation Layer**（协议适配层 / Anti-Corruption Layer）。在三种 API 方言之间做双向、流式与非流式的语义等价转换：

- Anthropic Messages（`/v1/messages`）
- OpenAI Responses（`/v1/responses`）
- OpenAI Chat Completions（`/v1/chat/completions`）

不持有状态、不发网络请求、不依赖 service/repository，只做 `struct ↔ struct` 与 `SSE event ↔ SSE event` 的映射，因此可被任意上游/下游组合复用。

## Design

**核心抽象**：三套 wire type 全量定义在 `types.go`（`AnthropicRequest/Response/StreamEvent`、`ResponsesRequest/Response/StreamEvent`、`ChatCompletionsRequest/Response/Chunk`），转换器只在这三组类型间搬运。

**命名约定**（严格遵循，读文件名即可定位）：

| 前缀 | 方向 |
|---|---|
| `anthropic_to_responses*.go` | Anthropic → Responses（请求 + 响应 + 流） |
| `responses_to_anthropic*.go` | Responses → Anthropic |
| `chatcompletions_to_responses.go` | Chat → Responses |
| `responses_to_chatcompletions.go` | Responses → Chat |
| `chatcompletions_anthropic_bridge.go` | Anthropic ↔ Chat（双向同文件） |
| `chatcompletions_responses_bridge.go` | Responses ↔ Chat 请求侧（含工具/媒体/命名空间） |
| `responses_*.go` | Responses 侧横切能力（命名空间、客户端工具、服务端搜索、媒体、wire 序列化） |

**Stateful stream converter 模式**：每个流式方向都有一个 `XxxState` 结构 + `NewXxxState()` 构造 + `XxxEvents(evt, state)` 增量函数 + `FinalizeXxx(state)` 收尾函数。例如 `AnthropicEventToResponsesState`、`ResponsesEventToAnthropicState`、`ResponsesEventToChatState`、`ChatCompletionsToAnthropicStreamState`。状态机负责：当前 block/item 索引、已开/已关块、tool_call 累积、usage 合并、终止原因推导。

**Options 结构体扩展点**：`AnthropicToResponsesOptions`、`ResponsesToChatOptions` 承载非默认行为（min output tokens、媒体提升、工具重写），避免函数签名爆炸；`WithMinOutputTokens` / `WithOptions` 变体与基础函数并存。

**关键不变量**（大量 `_test.go` 守护）：

- `DefaultMinMaxOutputTokens = 128`：`max_tokens` 下限钳制，防止上游拒收。
- cache token 语义差异：Anthropic `input_tokens` 不含 cache，OpenAI `input_tokens` 含 cache，转换时双向加减并 clamp。
- thinking/reasoning 往返：`anthropic-thinking-v1:` 前缀封装 signature，保证多轮可回传。
- tool_use/tool_result 配对：`normalizeAnthropicToolPairing` 修复孤立块。
- 工具名/ID 前缀重写：`fc_`/`ctc_`/`tsc_` 与 `toResponsesCallID`/`fromResponsesCallID` 保证跨协议 ID 可逆。

**横切模块**：

- `responses_namespace.go`：把 Responses 的 namespace 工具组扁平化为 `ns__tool` 名，响应侧再还原。
- `responses_client_tools.go`：`AdaptResponsesClientTools` 把客户端自定义工具（custom/freeform）降级为 function 工具，`RestoreResponsesClientToolPayload` 反向还原。
- `responses_tool_search_discoveries.go`：把 tool_search 发现的工具提升为正式声明。
- `responses_tool_output_media.go`：`LiftResponsesToolOutputMedia` 把工具输出里的图片/文件提升为独立 user message。
- `responses_stream_event_wire.go`：`ResponsesStreamEvent.MarshalJSON` 手写 wire 格式（`type` + 嵌套 `item`/`part`），保证字节级兼容。
- `stream_string_buffer.go`：增量字符串拼接的零拷贝优化（`strings.Builder` / 字节缓冲），控制流式内存增长。

## Flow

**非流式请求**：客户端 body → `service` 解析为源协议 struct → `XxxToYyy(req)` 返回目标协议 struct → 序列化发上游。

**非流式响应**：上游 body → 目标协议 struct → `YyyToXxx(resp, model)` → 回写客户端。

**流式**：上游 SSE line → 解析为目标协议 `StreamEvent`/`Chunk` → `XxxEvents(evt, state)` 返回 `[]Event`（0..n 个，可能拆分/合并）→ `XxxEventToSSE(evt)` 编码为 `data: {...}\n\n` → 写客户端；流结束或异常时 `FinalizeXxx(state)` 补齐 `message_stop`/`response.completed`/`[DONE]` 并落 usage。

**典型链路**（Claude 客户端 → GPT 上游）：`AnthropicRequest` → `AnthropicToResponsesWithOptions` → 上游 Responses SSE → `ResponsesEventToAnthropicEvents` → `ResponsesAnthropicEventToSSE`。

## Integration

- **被消费**：`internal/service` 是唯一重度消费者——`gateway_forward_as_responses.go`、`gateway_forward_as_chat_completions.go`、`openai_gateway_messages_chat_fallback.go`、`openai_gateway_grok_chat_bridge.go`、`openai_responses_namespace.go`、`openai_messages_continuation.go`、`apicompat_config.go`（注入 `Gateway.MinOutputTokens`）。
- **依赖**：仅标准库（`encoding/json`、`strings`、`bytes`），零内部依赖，可独立测试。
- **关键 API**：`AnthropicToResponses*`、`ResponsesToAnthropic*`、`ChatCompletionsToResponses*`、`ResponsesToChatCompletions*`、`AnthropicToChatCompletions*`、`ResponsesToChatCompletionsRequest*`、`AdaptResponsesClientTools*`、`FlattenResponsesNamespaces*`、`LiftResponsesToolOutputMedia`、`IncludeWebSearchSources`、`IsServerSideSearchCall`。
- **测试密度**：79 个文件中约 55 个是 `_test.go`，按「转换保真度 / 流生命周期 / 缓存计费 / 工具协议」四类组织，是本包的事实规格说明。
