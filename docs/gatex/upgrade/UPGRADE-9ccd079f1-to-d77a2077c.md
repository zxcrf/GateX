# GateX 升级文档：9ccd079f1 → d77a2077c

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-d77a2077c` 里的 `gatex-k8s-d77a2077c-amd64.tar.gz`。

这是一个小版本：只新增了一个供应商开关，默认关闭；没有数据库迁移，发布包里的脚本和配置模板也和 9ccd079f1 一样。现场要做的事：

1. 上传镜像（第 1 节）
2. **用新发布包里的模板重新生成 `upgrade.env`**，再执行 `./upgrade.sh`（第 2 节）
3. 升级后确认小模型固定入口还开着（第 2 节最后）
4. 可选：Dify 调 Qwen3.5 及以后的模型时报 `No user query found in messages`，就在对应的供应商上打开新开关（第 3 节）

还停在 bcb813c0d 的现场，先看 `UPGRADE-bcb813c0d-to-9ccd079f1.md` 里的现场操作（小模型固定入口、管理页面地址变成 `/gatex/`），然后可以直接升到 d77a2077c，不用先装 9ccd079f1。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-d77a2077c-linux-amd64.tar.gz
docker tag gatex:d77a2077c harbor.cloud.com/token-next/gatex:d77a2077c
docker push harbor.cloud.com/token-next/gatex:d77a2077c
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用。** 上次的文件里写着 `IMAGE=harbor.cloud.com/token-next/gatex:9ccd079f1`，拿来用的话脚本会认为镜像没变，提示 `Nothing to do.` 就退出了。上次的文件里如果有自己加的行（比如 ES 地址），抄到新的 `upgrade.env` 里就行。

上次加的 `GATEX_FIXED_PASSTHROUGH_ENABLED=true` **不用再写**：它已经存在 ConfigMap `gatex-config` 里了，`upgrade.sh` 只改 `upgrade.env` 里写到的键，新文件里没有这一行也不会把它关掉。

`DRY_RUN` 列出的变化应该只有镜像这一项：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:9ccd079f1 -> harbor.cloud.com/token-next/gatex:d77a2077c
  settings                                     (no change)
  request log after this run                   off
```

已经开了请求体日志的现场，最后一行显示 `on -> <ES 地址>`。

脚本流程和上一版完全一样（对比 → 问 `[y/N]` → 备份数据库 → 逐个替换 Pod → 检查）。这一版没有新增数据库迁移，检查阶段显示 `migrations applied by this upgrade: none` 是正常的。

**升级后确认小模型固定入口还开着**（上次打开过的现场）。脚本不检查这一项：

```sh
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep fixed_passthrough
```

每个 Pod 应该有一行 `gatex.fixed_passthrough: enabled`，`routes` 是 16。再用一条小模型请求试一下，比如上次调通的那条 `curl`。

## 3. 新开关：只有 system 时补空 user 消息

**用到它的场景**：Qwen3.5 及以后的模型要求对话里至少有一条 user 消息。Dify 的 LLM 节点只写了系统提示词时，发出的请求里只有 system 消息，上游（vLLM、SiliconFlow 等）就会返回：

```
400 {"error":{"message":"\"messages\" in request are illegal: No user query found in messages...","type":"invalid_request_error"}}
```

这个错误是上游报的，GateX 只是把它原样转回去。

**怎么打开**：模型供应商 → 编辑这个模型所在的账号（新建时也可以）→ 打开「只有 system 时补空 user 消息」→ 保存。保存后对新请求立即生效，不用重启。

**打开后的效果**：
- 发往这个账号的 `/v1/chat/completions` 请求，如果 `messages` 里一条 user 消息都没有，GateX 会在开头的 system 消息后面补一条 `{"role":"user","content":""}` 再发给上游。已经有 user 消息的请求原样发出。
- 账号走 Chat Completions 还是 Responses 协议都生效。
- 调用明细、请求日志和内容审计里看到的仍是调用方的原始请求。补进去的空消息只多几个 prompt token。
- 只对 OpenAI 协议的账号提供。私有协议透传（小模型）账号上不显示这个开关，小模型不受影响。
- `/v1/responses`、`/v1/messages` 入口进来的请求不处理。

**为什么默认关闭**：上游本身接受只有 system 的对话时不需要补；有些厂商会拒收内容为空的 user 消息，一律补反而可能把现在能调通的请求改坏。所以只在出现上面那个 400 的账号上打开。

## 4. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

这个版本没有数据库迁移，9ccd079f1 可以直接运行。回退之后：

- 打开过新开关的账号，旧版本不认这个开关，只有 system 的请求会重新报 400。开关的设置会保留，再升级回来就又生效。
- 小模型固定入口和其他功能不受影响。

只有数据本身出了问题时才用备份恢复，这样会丢掉备份之后的数据：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:9ccd079f1
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 5. 本次数据库迁移

无。

## 6. 本次新增功能

- 模型供应商（私有化部署、接供应商）新增开关「只有 system 时补空 user 消息」，默认关闭，见第 3 节。

其余改动是发版工具和测试的修复，不影响现场。

## 7. 验证情况

- **升级路径**：发布流水线在 kind 上先用 9ccd079f1 的发布包装好，再用这一版的 `upgrade.sh` 升级。升级成功，请求体日志打开正常。再执行一次提示 `Nothing to do.`；换成拉不到的镜像会自动回退；`ES_URL=off` 能关掉日志。这次测试没有打开小模型固定入口，所以升级后要按第 2 节手动确认。
- **新开关**：在全新实例上接 SiliconFlow 的 `Qwen/Qwen3.8-27B` 测过。开关关闭时，只有 system 的请求返回同样的 400；打开后返回 200，流式和非流式都正常；带 user 的请求不受影响。**没有在现场私有化部署的 vLLM 上验证过**，打开后要用 Dify 实际调一次确认。
