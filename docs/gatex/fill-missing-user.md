# 只有 system 时补空 user 消息

Qwen3.5 及以后的 chat template 要求对话里至少有一条 user 消息，没有就报错。Dify 的 LLM 节点只写了系统提示词时，发出的就是只有 system 的请求，经 GateX 调 Qwen3.6、Qwen3.8 都会失败：

```
400 {"error":{"message":"\"messages\" in request are illegal: No user query found in messages...","type":"invalid_request_error"}}
```

这条报错来自上游（vLLM、SiliconFlow 渲染模板时抛出），GateX 只是按 Chat Completions 的格式把它转给调用方。私有协议透传也解决不了：透传把同一个请求体发给同一个上游，上游照样报错。

## 语义

- 供应商（私有化部署、接供应商）上的开关「只有 system 时补空 user 消息」，默认关。只对 OpenAI 协议的账号提供；私有协议透传账号没有 Chat Completions 路径，开关不显示也不保存。
- 打开后，经 `/v1/chat/completions` 发往这个账号的请求，如果 `messages` 里一条 `role: user` 都没有，GateX 会补一条 `{"role":"user","content":""}`，补在开头的 system / developer 消息之后：
  - `[system]` → `[system, user""]`
  - `[system, assistant]`（预填）→ `[system, user"", assistant]`，预填仍在最后；
  - `[system, assistant(tool_calls), tool]` → `[system, user"", assistant, tool]`。
- 已经有 user 消息、`messages` 为空或不是数组的请求原样发出。请求体的其他字段原样保留，只替换 `messages`。
- 补在协议分流之前，所以账号走 Chat Completions 或 Responses 时都生效（Responses 转换后的 `input` 里也有这条 user）。
- 不改调用方原始请求体：内容审计、请求日志、会话哈希看到的还是调用方发来的内容。用量照常记录，补进去的空消息只多几个 prompt token。
- 不覆盖的入口：`/v1/responses` 和 `/v1/messages` 入站的请求不处理（Dify 的 OpenAI 兼容插件用的是 Chat Completions）。

为什么做成开关、默认关：上游本身接受只有 system 的对话时不需要这一步；有些厂商还会拒收空的 user 内容，一律补可能把现在能调通的请求改坏。

## 管理员操作

模型供应商 → 编辑该账号（或新建时）→ 打开「只有 system 时补空 user 消息」→ 保存。保存后立即对新请求生效。

接口：`POST/PUT /api/v1/gatex/admin/providers[/:id]` 的 `fill_missing_user`（布尔值）。编辑时不带这个字段表示保持原值。返回值的 `provider.fill_missing_user` 是当前状态。开关存放在账号 `extra.gatex_fill_missing_user`。

## 实现

- `service/gatex_fill_user.go`：开关键名、判断和插入位置；
- `service/openai_gateway_chat_completions.go`：`forwardAsChatCompletions` 开头一行 `GATEX-HOOK`，已登记在 `gatex_tripwire_test.go`；
- `gatex/providers`：`CreateInput.FillMissingUser`、`UpdateInput.FillMissingUser`（nil 保持原值），写入、清除和回读 `extra`；非 openai 平台设成 true 时返回 400 `fill_missing_user`；
- `gatex/httpapi/handlers_providers.go`：请求和响应字段；
- 控制台：私有化部署和接供应商两个抽屉各有一个开关（`sh-fill-user`、`vd-fill-user`），模拟后端同步。

## 验证（2026-12-07）

- 单测：插入位置（只有 system、system 加 developer、预填、工具轮次、没有 system、保留空白、已有 user、空数组、没有 messages、messages 不是数组），不在原切片上修改；只有账号开关为 `true` 时生效；raw Chat Completions 和 Responses 两条转发路径上游收到的请求体；供应商输入校验和 extra 读写；控制台两个抽屉的新建、编辑和隐藏条件。
- 集成：供应商接口新建时打开、调度编辑保持、完整编辑不带字段时保持、设为 false 时清除、切换到 Responses 保持、切换到透传时清除，anthropic 平台设成 true 返回 400。
- 真实实例端到端（全新库，SiliconFlow `Qwen/Qwen3.8-27B`，私有化部署、Chat Completions 协议，经公共分组发布）：
  - 开关关闭：只有 system 的请求返回 400 `No user query found in messages`，与现场报错一致；
  - 开关打开：同一请求返回 200，非流式和流式都正常输出；带 user 的请求结果不变；
  - 用量记录正常写入。
- 没验证：现场私有化部署的 vLLM 上游。
