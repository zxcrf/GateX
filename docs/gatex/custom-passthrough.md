# 私有协议小模型固定入口

客户「小模型汇总」表（飞书表格 小模型汇总，2026-12-05 读取，16 个模型）加上 2026-12-08 补充的 ocr-base64，共 17 个模型，全部经此入口接入。调用方按上游原路径调用，请求不用做任何修改，只是把地址指向 GateX。

## 语义

- 入口：下表 17 条路径已内置在代码里（如 `POST /gc_tele/asr`），接受任意方法，每条路径对应一个模型编码。全局开关 `gatex.fixed_passthrough.enabled` 默认关闭，关闭时这些路径不注册，访问返回 404。
- 谁调的：
  - 带了有效的 GateX Key（`Authorization: Bearer`、`x-api-key` 或 `x-goog-api-key`），这条调用就算这个 Key 的。GateX Key 照常校验：已禁用或已过期就拒绝，不会被替换成系统 Key 放行。
  - 没带 Key，或者带的不是 GateX Key（Higress 的旧 Key、上游自己的 Key），就放行，记在系统账号「小模型固定入口」名下，同时记下客户端 IP。
- 系统账号：GateX 在第一次遇到这类调用时自动创建，现场不用建任何东西。
  - 它是一个上游用户（`_gatex-fixed-passthrough@system.invalid`），不能登录，不属于任何团队，只持有公共分组，用户并发不限（每个上游账号仍有自己的并发）。它在公共分组上有一个 Key，名字是「小模型固定入口」。
  - 这个 Key 被删除、禁用或换了分组，或者账号的公共分组被移除，下一次调用会自动补回来。
  - 还没有任何模型发布时公共分组不存在，这类调用返回 503，不会不留记录就放行。
  - 想停掉不带 Key 的调用，在上游管理后台禁用这个用户即可，GateX 不会把它重新启用。
- 校验：
  - 带 GateX Key 的调用照常校验 Key 的状态、过期时间、额度、IP 规则、分组和成员模型授权（模型编码取自内置列表）。
  - 放行的调用不看成员模型授权（没有成员），只要求该编码已发布；未发布的返回 404。
  - 两类调用都**不看余额**，因为不计费。
- 转发：请求方法、请求体（逐字节不变）、query、请求头原样发往该编码账号的 Base URL（完整服务地址）。去掉的只有调用方的凭据（`Authorization`、`x-api-key` 等）、`Host`、`Content-Length`、`Accept-Encoding` 和逐跳头。账号填了上游 Key 时，以 `Authorization: Bearer <账号 Key>` 发往上游。`Cookie` 等其他头原样带上。
- 回写：上游返回的状态码、`Content-Type` 和响应体原样回给调用方，错误也一样。只有连不上上游（传输失败）时才换账号重试。
- 记录：每次转发写一条用量记录，费用恒为 0，模型目录里填了价格也不生效。入站端点和上游端点都记原路径。请求日志（ES）只记元数据，不存请求体和响应体。
- 不做：计费、内容安全审计、协议转换、流式和 WebSocket 透传（响应读完整再回写）、异步回调回流。
- 只勾了「透传」能力的账号不会被 `/v1/chat/completions`、`/v1/embeddings` 等标准入口选中。

## 配置

现场只需打开开关，改完重启生效：

```yaml
gatex:
  fixed_passthrough:
    enabled: true
```

或者设环境变量 `GATEX_FIXED_PASSTHROUGH_ENABLED=true`（环境变量优先）。实例按顺序找第一个存在的配置文件：`CONFIG_FILE` 指定的文件；没设时依次找 `$DATA_DIR/config.yaml`、`/app/data/config.yaml`、`./config.yaml`、`./config/config.yaml`、`/etc/sub2api/config.yaml`。

- 要增删路径时才写 `routes`，它整体替换内置列表：`routes: [{ path: /gc_tele/asr, model: whisper-asr }, ...]`。路径必须是不带通配符、query、`..` 的静态绝对路径，不能重复。与网关已有路由冲突时进程启动失败，日志会指出是哪一条。内置的 17 条已有测试确认和全部网关路由不冲突。
- 旧 Higress Key 想按原调用方区分时，可以把旧 Key 以原值（`custom_key`）建成 GateX Key，挂在对应成员名下，调用方不用改，调用会记到各自名下（这时按成员校验模型授权）。

## 管理员接入一个模型

1. 模型供应商 → 新增 → 私有化部署。协议选「私有协议透传」，Base URL 填完整服务地址，即 `http://<IP:端口>` 加下表的路径（每个模型的 IP 和端口见客户的《小模型汇总》表，不写进公开仓库），模型编码和上游模型都填下表的编码。只有上游需要 Key 时才填 API Key。这类账号不做连接测试，因为测试会发聊天请求，私有协议上游答不了。
2. 模型目录 → 该编码 → 来源选刚建的账号，计费方式选「按次」，单价 0，发布。发布后要等几秒才能调通：调度器的账号快照会滞后，实测刚发布 6 秒时调用返回过 503。
3. 可用范围设为 `all` 时所有成员可用；设为 `granted` 时带 GateX Key 的调用按成员授权，不带 Key 的调用不受影响。

| 路径 | 模型编码 | 类型 | 上游 Key |
|---|---|---|---|
| /v1/asr | funasr-audio | audio | — |
| /tuling/asr/v21/ist/async/process | asr-async-process | audio | — |
| /tuling/asrc/v3/process | asr-process | audio | — |
| /gc_tele/asr | whisper-asr | audio | — |
| /gc_telegpt/imageOCR | pic-imageocr | image | — |
| /gc_telegpt/sn_mac | sn-mac | image | — |
| /gc_telecv/fiberDetailDet | pic-fiberdetaildet | image | — |
| /gc_telecv/port_status_detect | pic-portstatusdetect | image | — |
| /gc_telecv/opticalBoxDet | pic-opticalboxdet | image | — |
| /gc_telecv/fttrImgQuality | pic-fttrimgquality | image | — |
| /gc_telecv/fiberFullDet | pic-fiberfulldet | image | — |
| /gc_telecv/fiberBoxDet | pic-fiberboxdet | image | — |
| /apiaccess/textembedding/embeddings | pangu-s-text-embedding | embedding | — |
| /image_feature | pg-image-feature | embedding | — |
| /qwen3/v1/embeddings | qwen3-embedding-0.6b | embedding | 需要 |
| /qwen3/v1/rerank | qwen3-reranker-0.6b | rerank | 需要 |
| /ocr/ocr_base64 | ocr-base64 | image | — |

向量和重排也走这条路：请求体里的 `model`（如 `qwen3-embedding-0.6B`）原样发给上游，不需要和编码一致。

## 调用方

什么都不用改，只把地址从旧网关换成 GateX：

```
旧：POST http://<旧网关地址>/gc_tele/asr   (Host: <旧网关上的 Host>, Authorization: Bearer <旧网关 Key>)
新：POST http://<GateX 地址>/gc_tele/asr          (原来的头可以照样带，也可以不带)
```

如果 GateX 直接接管旧网关的地址，调用方连地址都不用改。

## 表里需要和客户确认的

- **sn-mac**：直连样例的请求体字段是 `imageBase64`，走网关的样例是 `image`。透传不改字段，以上游实际接受的为准。
- **asr-async-process**：上游按请求里的 `callback` 地址直接回调调用方，回调不经过网关，也不会被记录。
- **讯飞两个模型**：样例带 `Cookie: JSESSIONID=…`，现在原样带上调用方的 Cookie。如果这个 Cookie 应该由平台统一持有，需要另加账号级的 Cookie 注入（目前请求头覆写禁止设置 Cookie）。
- **pic-imageocr**：两条样例都指向旧网关，没有直连地址，按表中「服务地址」一栏配置。表里没写类型，按图像识别处理。

## 部署注意

- 上游都是内网 `http://` 地址。默认配置（`security.url_allowlist.enabled=false`、`allow_insecure_http=true`）可以直接用；如果开启了 URL 白名单，需要把这些主机加进 `upstream_hosts`，并打开 `allow_private_hosts`。
- 请求体大小上限沿用 `gateway.max_body_size`，base64 编码的图片和音频都受它限制。

## 实现与上游改动

GateX 自有文件：
- `server/routes/gatex_custom_passthrough.go`：读配置、校验、注册路由链、合成路由解析；
- `server/middleware/gatex_custom_passthrough.go`：路径登记、调用方判定、系统 Key 的查找和创建；
- `gatex/fixedpass`、`gatex/module_fixedpass.go`：系统账号的创建（模块启动时登记，第一次需要时才建）；
- `handler/gatex_custom_passthrough.go`：设置模型参数和入站端点、选号、失败切换、零费用记录；
- `service/gatex_custom_passthrough.go`：透传能力、转发；
- `gatex/providers`：协议 `passthrough`，写入 `openai_capabilities: ["passthrough"]`，上游 Key 可选；
- `gatex/reqlog/redact.go`：登记过的路径只记元数据；
- 控制台「私有化部署」抽屉。

对上游的改动（都带 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`）：

- `service/account.go`：`SupportsOpenAIEndpointCapability` 遇到 `passthrough` 时调 `IsCustomPassthroughAccount`。
- `service/openai_gateway_usage.go`：新增 `OpenAIRecordUsageInput.RecordOnly`，为真时费用置 0。
- `server/routes/gateway.go`：调用 `registerGatexCustomPassthrough`。这条路由链不挂 `rejectConflictingFields`：它会剥掉 BOM、拒绝重复键，破坏原样转发，而这里本来就不从请求体读模型。`gateway_request_field_conflict_test.go` 的计数相应减一。
- `server/middleware/api_key_auth.go`：登记过的固定路径跳过余额检查。

## 验证（2026-12-05）

- 单测：
  - 配置：默认关闭、内置 16 条、环境变量打开、`routes` 整体替换、校验、内置路径与网关路由不冲突、开关关闭时不注册、路径冲突时启动失败；
  - 鉴权：调用方 Key 的判定（GateX Key 保留，未知 Key 和没带 Key 都换成系统 Key）、系统 Key 首次创建、被禁用或删除后补建、还没有公共分组时 503、余额豁免；
  - 系统账号：首次创建、重复调用不重复建、公共分组被移除后补回、管理员禁用后保持禁用、多实例同时创建时用已有的；
  - 转发：模型取自配置并受成员授权约束、入站端点记原路径、请求体原样转发、上游错误原样返回、传输失败切换、RecordOnly 对有价格的模型仍记 0、请求日志不存请求体；
  - providers 协议的读写。
- 真实实例端到端（全新库，假上游回显请求，4 条路径，模型单价都设为 0.5）：
  - 带 GateX Key 的调用记在该 Key 名下；
  - 不带 Key、带 Higress 旧 Key、带上游自己的 Key 的调用都放行，记在系统账号名下；
  - 上游收到的是账号的 Key，Cookie 原样带上，请求体逐字节一致，上游 422 原样返回；
  - `/x/...` 已不存在，聊天入口选不到透传账号，控制台接口不受影响；
  - 8 条记录费用全为 0，入站和上游端点都是原路径；
  - 用环境变量把开关关掉后，这些路径返回 404。
- 只开开关的端到端（全新库，配置文件只有 `enabled: true`）：
  - 内置 16 条路径全部注册；
  - 还没发布模型时，不带 Key 的调用返回 503；
  - 发布后第一次不带 Key 的调用自动建出系统账号和它唯一的 Key，之后的调用复用；
  - 不带 Key 的调用可以调可用范围为 `granted` 且没授权给任何人的模型，不带授权的成员 Key 调同一个模型返回 404；
  - 未发布编码的路径（`/gc_telegpt/sn_mac`）不带 Key 也返回 404；
  - 记录：系统账号 5 条、成员 1 条，费用全为 0；平台用量记录页正常显示，Key 名为「小模型固定入口」。
- 没验证：真实的客户上游。
