# GateX 升级文档：74b3f0bad → ebf2cd293

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-ebf2cd293` 里的 `gatex-k8s-ebf2cd293-amd64.tar.gz`（arm64 集群用 `gatex-k8s-ebf2cd293-arm64.tar.gz`）。

还在跑更早版本的现场，先看中间每一份升级文档里的「现场要做的事」和「回退」，尤其是 [`UPGRADE-d55dd9c70-to-74b3f0bad.md`](UPGRADE-d55dd9c70-to-74b3f0bad.md)（那一版要停机、回退要用备份恢复），然后可以直接升到 `ebf2cd293`，`upgrade.sh` 会把中间的迁移按顺序补上。

这一版加了**对话重排**：网关可以把 `/v1/chat/completions` 请求里 `tools` 和历史 `tool_calls` 参数的 JSON 键序统一，让同一会话多轮请求的前缀字节一致，提高上游 Prompt Cache 的命中率。**默认关闭**，由平台管理员在「系统设置 → 对话重排」里打开。没有数据库迁移，滚动升级，不停机。

现场要做的事：

1. 上传镜像（第 1 节）。
2. 只升级，`upgrade.env` 除镜像外不用改。用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_TASK_TAG_SAMPLE_RATE=0`）抄到新文件里。
3. 想用对话重排的，升级后在「系统设置 → 对话重排」里先选「指定 API Key」，挑几个调用量大的 Key 试用，确认没有问题再改「全部开启」（第 3 节）。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-ebf2cd293-linux-amd64.tar.gz
docker tag gatex:ebf2cd293 harbor.cloud.com/token-next/gatex:ebf2cd293
docker push harbor.cloud.com/token-next/gatex:ebf2cd293
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
# 上次 upgrade.env 里自己加的行抄过来
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：里面写着旧镜像，脚本会提示 `Nothing to do.` 就退出。

`DRY_RUN` 应该列出：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:74b3f0bad -> harbor.cloud.com/token-next/gatex:ebf2cd293
  settings                                     (no change)
  request log after this run                   off
  rolling update                               旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`；`upgrade.env` 里加过 `GATEX_TASK_TAG_SAMPLE_RATE=0` 等设置的，`settings` 下列出这些项。这一版没有 `STOP FIRST` 一行：`74b3f0bad` 的停机迁移已经跑过，本版是普通的滚动升级。

**升级耗时**：照 `rolling update` 一行，旧 Pod 等进行中的请求（包括流式）结束才退出，每个 Pod 最长多等 11 分钟（见发布包 README「滚动升级时的停机」）。

检查阶段应该显示：

```
migrations applied by this upgrade: none
```

（本版没有新增迁移，所以不会出现 `migrations added in this release present` 一行。）

升级后确认：用平时的 Key 调一次 `/v1`；平台管理员打开「系统设置」，页面上有「对话重排」卡片，模式是「关闭」。

## 3. 行为变化

1. **对话重排（默认关）**：开关有三档，存在数据库的设置表里，不在 `upgrade.env` 里：
   - 「关闭」：默认，请求原样转发，和上一版完全一样。
   - 「指定 API Key」：只对列出的 Key 生效。可以按 Key 名称搜索添加，也可以直接填数字 ID。
   - 「全部开启」：对所有 Key 生效。

   开启后只改**转发给上游**的请求体：`tools[*]` 的参数定义和历史消息里 `tool_calls[*].function.arguments` 按固定键序重排，值不变。调用明细、请求体日志、审计里记的仍是调用方发来的原文。请求体不是合法 JSON、有重复键、超过 32 MiB 或嵌套超过 64 层时不重排、原样转发。保存后本实例立即生效，其他实例约 15 秒内生效；修改会记入审计（「修改对话重排配置」）。只作用于 Chat Completions（`/v1/chat/completions`），其他接口不变。
2. 新增管理接口 `GET/PUT /api/v1/gatex/admin/canonicalize-tool-args`（平台管理员），就是上面卡片用的接口。

`/v1` 接口、返回码、计费方式都没有变化，前置代理（`/v1`、`/gatex`、`/portal`）和调用方不用改。

## 4. 数据库迁移

无。对话重排的两个设置（`canonicalize_tool_call_arguments_mode`、`canonicalize_tool_call_arguments_api_key_ids`）在第一次保存时写进设置表，没有保存过就按「关闭」处理。

`74b3f0bad` 可以直接跑在升级后的库上。

## 5. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后「对话重排」卡片消失，请求一律原样转发；保存过的两个设置留在设置表里，旧版本不读，重新升级后照原样生效。不需要用备份恢复。

## 6. 本次新增功能

- **对话重排**：统一 Chat Completions 工具参数的 JSON 键序，提高多轮工具调用对话在上游的 Prompt Cache 命中率，降低这类调用的输入费用和首字延迟。可以只对部分 Key 打开。
- **合库脚本修复**（只和 AIStack 合库部署有关，单独部署 GateX 的现场不用看）：`deploy/shared-db/merge.sh` 在 GateX 库里装有其他扩展（如 DBA 加的 `pg_stat_statements`）时，会在第 4 步报 `permission denied to create extension` 中途停下；现在由管理员账号先建好扩展再导入。

## 7. 没验证过的地方

- 对话重排只在单元测试和构造的请求样例上验证过，没有在真实上游上统计过 Prompt Cache 命中率的变化。建议先用「指定 API Key」对几个 Key 打开，对比打开前后调用明细里缓存读 token 的比例，再决定是否「全部开启」。
- 有的上游或客户端可能依赖工具参数的原始键序（比如按顺序展示参数），开启后表现可能不同；出现问题把模式改回「关闭」即可，约 15 秒内全部实例生效，不用回退版本。
- **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，滚动期间节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接没有覆盖，靠前置代理的健康检查或重试处理（见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节）。
