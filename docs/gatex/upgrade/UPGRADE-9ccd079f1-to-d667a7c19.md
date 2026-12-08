# GateX 升级文档：9ccd079f1 → d667a7c19（跨版本）

适用于**还在跑 9ccd079f1** 的现场：集群已部署 GateX，镜像来自 `harbor.cloud.com/token-next`，命名空间 `gatex`。
发布包：GitHub Release `gatex-d667a7c19` 里的 `gatex-k8s-d667a7c19-amd64.tar.gz`。

这份文档把中间两个版本 d77a2077c、2d9381fd0 合在一起写，一次直接升到 d667a7c19，不用先装中间版本。`upgrade.sh` 会把中间漏掉的迁移按顺序补上。逐版的说明见同目录下的 `UPGRADE-9ccd079f1-to-d77a2077c.md`、`UPGRADE-d77a2077c-to-2d9381fd0.md`、`UPGRADE-2d9381fd0-to-d667a7c19.md`。

跨过的三个版本：

| 版本 | 主要内容 | 数据库迁移 |
|---|---|---|
| d77a2077c | 供应商新开关「只有 system 时补空 user 消息」，默认关闭 | 无 |
| 2d9381fd0 | 用量排行（可导出 CSV）、用户体验区块、删除已下架模型、建 Key 时手动填写 Key 值 | `gatex_0025`（只改触发器） |
| d667a7c19 | 小模型固定入口内置第 17 条路径 `ocr-base64`；新菜单「系统 → Higress 迁移」 | `gatex_0026`（只新增一张表） |

发布包里的脚本和配置模板和 9ccd079f1 一样，没有要在 `upgrade.env` 里打开的新开关。现场要做的事：

1. 上传镜像（第 1 节）
2. **用新发布包里的模板重新生成 `upgrade.env`**，再执行 `./upgrade.sh`（第 2 节）
3. 升级后确认小模型固定入口还开着，路径是 17 条（第 2 节最后）
4. 要调通 `ocr-base64`，在控制台接入这个模型（第 3 节）
5. 有脚本调过 `/gatex/admin/dashboard/users-ranking` 的，改用新的排行接口（第 5 节）
6. 可选：Dify 调 Qwen3.5 及以后的模型报 `No user query found in messages` 时，在对应供应商上打开新开关（第 4 节）
7. 可选：要做 Higress 迁移时，先准备 MySQL 只读账号和网络（第 6 节）

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-d667a7c19-linux-amd64.tar.gz
docker tag gatex:d667a7c19 harbor.cloud.com/token-next/gatex:d667a7c19
docker push harbor.cloud.com/token-next/gatex:d667a7c19
```

## 2. 升级

在能执行 `kubectl` 的机器上，进入**新发布包**的目录：

```sh
cp upgrade.env.example upgrade.env
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

**不要直接拿上次的 `upgrade.env` 来用**：上次的文件里写着 `IMAGE=harbor.cloud.com/token-next/gatex:9ccd079f1`，脚本会认为镜像没变，提示 `Nothing to do.` 就退出。上次自己加的行（比如 ES 地址）抄到新的 `upgrade.env` 里就行。`GATEX_FIXED_PASSTHROUGH_ENABLED=true` 已经存在 ConfigMap `gatex-config` 里，不用再写；新文件里没有这一行也不会把它关掉。

`DRY_RUN` 列出的变化应该只有镜像这一项：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:9ccd079f1 -> harbor.cloud.com/token-next/gatex:d667a7c19
  settings                                     (no change)
  request log after this run                   off
```

已经开了请求体日志的现场，最后一行显示 `on -> <ES 地址>`。

脚本流程和上次一样（对比 → 问 `[y/N]` → 备份数据库 → 逐个替换 Pod → 检查）。检查阶段应该显示两个迁移都执行了：

```
migrations applied by this upgrade: gatex_0025_delete_delisted_models.sql gatex_0026_higress_import.sql
migrations added in this release present: 1 of 1
```

第二行只核对本版新增的迁移（`gatex_0026`），所以是 `1 of 1`。

Pod 是逐个替换的，升级期间服务不中断；但所有 `/v1` 请求只走 GateX、前面没有回落的现场，建议挑流量低的时候做。

**升级后确认小模型固定入口还开着**。脚本不检查这一项：

```sh
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep fixed_passthrough
```

每个 Pod 应该有一行 `gatex.fixed_passthrough: enabled`，`routes` 是 17（9ccd079f1 是 16）。

- 只打开了开关、没写 `routes` 的现场，升级后自动多出 `/ocr/ocr_base64`。
- 自己在配置文件里写了 `routes` 的现场，`routes` 会整体替换内置列表，数字是自己写的条数；列表里已经有 `/ocr/ocr_base64` 的话也是 17。这种现场可以保持不动，也可以删掉 `routes` 改用内置列表（内容一致时效果相同）。

再用一条小模型请求试一下，比如上次调通的那条 `curl`。

## 3. 接入 `ocr-base64`

路径内置了，但模型要在控制台接入后才能调通，没接入时 `/ocr/ocr_base64` 返回 404。做法和其他 16 个小模型一样（详见 `docs/gatex/custom-passthrough.md`「管理员接入一个模型」）：

1. 模型供应商 → 新增 → 私有化部署，协议选「私有协议透传」，Base URL 填 `http://<IP:端口>/ocr/ocr_base64`（地址见客户的小模型汇总表），模型编码和上游模型都填 `ocr-base64`。
2. 模型目录 → `ocr-base64` → 来源选刚建的账号，计费方式「按次」，单价 0，发布。发布后等几秒再调。

## 4. 可选：只有 system 时补空 user 消息（d77a2077c 起）

**用到它的场景**：Qwen3.5 及以后的模型要求对话里至少有一条 user 消息。Dify 的 LLM 节点只写了系统提示词时，请求里只有 system 消息，上游会返回：

```
400 {"error":{"message":"\"messages\" in request are illegal: No user query found in messages...","type":"invalid_request_error"}}
```

**怎么打开**：模型供应商 → 编辑这个模型所在的账号 → 打开「只有 system 时补空 user 消息」→ 保存。立即生效，不用重启。

打开后，发往这个账号的 `/v1/chat/completions` 请求里没有 user 消息时，GateX 会在 system 消息后面补一条空的 user 消息再发给上游；已经有 user 消息的请求原样发出。默认关闭，因为有些厂商会拒收空的 user 消息，只在出现上面那个 400 的账号上打开。私有协议透传（小模型）账号上没有这个开关。

## 5. 行为变化

- **旧排行接口删除**（2d9381fd0 起）：`GET /gatex/admin/dashboard/users-ranking` 返回 404，管理后台早已改用 `GET /gatex/admin/dashboard/ranking`。只有自己写脚本调过旧接口的才受影响。sub2api 原有的 `/api/v1/admin/dashboard/users-ranking` 不变。
- **TPM 计入缓存**（2d9381fd0 起）：仪表盘的 TPM 输入含缓存命中与缓存写入，数值会比 9ccd079f1 大。限流用的 TPM 口径没变。
- **图表配色**（2d9381fd0 起）：每个指标固定一种颜色，P90 等变体用虚线。只是显示变化。
- **Key 长度上限**（2d9381fd0 起）：手动填写的 Key 超过 128 个字符返回 400 `API_KEY_TOO_LONG`。
- **小模型固定入口**多一条路径 `/ocr/ocr_base64`（d667a7c19 起，开关打开时）。
- **新菜单**「系统 → Higress 迁移」（d667a7c19 起），只对平台管理员可见。

反向代理和调用方都不用改。

## 6. 可选：Higress 迁移

菜单在「系统 → Higress 迁移」。用法、归并规则、每种标记的处理办法见 `docs/gatex/higress-import.md`。开始之前要准备：

- **网络**：GateX 的 Pod 要能连到 Higress 的 MySQL。页面上「测试连接」连不上时会报出原始错误。
- **账号**：给迁移单独建一个 MySQL 账号，对 `higress` 和 `maas` 两个库都要有 `SELECT` 权限（默认取数 SQL 跨这两个库）。GateX 只用只读事务取数，不写对方的库。
- **模型**：Higress 上的模型名和 GateX 的模型编码对不上时，在页面的「模型名对照」里写对应关系。要授权的模型需要已发布，并且可用范围是「指定成员」。
- **临时密码**：同步新建的成员有临时密码，只在同步结束时显示一次，要当场下载 CSV。合成的 `<手机号>@139.com` 邮箱收不到邮件，密码只能线下发给本人。

数据量参考：本机 5,418 行、5,216 个 Key、4,407 个人，抽取约 3 秒，同步约 130 秒。页面会一轮一轮自动同步，中途可以停下再接着同步。

不迁的内容：IP 白名单（Higress 上没有；迁移后由用户在自己的 Key 上配置）、限流和配额、调用记录。

## 7. 数据库迁移

按顺序执行两个：

- `gatex_0025_delete_delisted_models.sql`（2d9381fd0）：
  - 改写触发器函数 `gatex_model_version_frozen`：已冻结的模型版本只能随它的模型一起删除。
  - 新增触发器 `gatex_models_delete_guard`：已发布、或者发布/下架还没执行完的模型不能删除。
- `gatex_0026_higress_import.sql`（d667a7c19）：新增暂存表 `gatex_higress_import_keys` 和它的索引。

都不改已有表的结构，不动数据，执行很快。9ccd079f1 可以直接跑在迁移后的库上（旧版本只按自己知道的迁移文件核对，多出来的不影响启动）。

## 8. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回到 9ccd079f1 之后：

- 中间三个版本的新功能都会消失：用量排行和 CSV 导出、用户体验区块、模型目录里的删除按钮、建 Key 时的「手动填写」、「Higress 迁移」菜单、「只有 system 时补空 user 消息」开关（打开过的账号，只有 system 的请求会重新报 400；设置保留，再升级回来就又生效）。
- 内置的小模型路径回到 16 条：只开了开关的现场 `/ocr/ocr_base64` 返回 404；自己写了 `routes` 的现场不受影响。
- 两个新迁移留在库里，旧版本照常运行；旧版本仍然只能删除从未发布过的草稿模型。升级期间删掉的模型不会恢复。
- 已经通过 Higress 迁移同步进来的成员、Key 和模型授权是正式数据，回退后照常可用；手动填写建的 Key 也一样。

只有数据本身出了问题时才用备份恢复，这样会丢掉备份之后的数据（包括备份之后同步进来的成员和 Key）：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:9ccd079f1
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 9. 新增功能

**d77a2077c**

- 模型供应商（私有化部署、接供应商）新增开关「只有 system 时补空 user 消息」，默认关闭，见第 4 节。

**2d9381fd0**

- **用量排行**（平台「仪表盘」和团队「仪表盘」）：按用户或按 API Key 列出时间窗内的请求数、Token、费用、缓存命中率、首 Token、TPOT 和最近使用时间，可以排序、搜索、筛选；「延迟分位」可在 P50–P99 之间切换；「导出 CSV」一次最多 5,000 行。
- **用户体验**（平台仪表盘点进某个用户）：这个用户请求的 TTFT、TPOT、输出速率、请求耗时，输入输出长度分布，以及按「模型 / 上游账号」拆开的表现和成功率。
- **删除已下架的模型**（模型目录）：下架完成的模型可以彻底删除，连同版本、来源、映射和成员授权；模型编码和映射名可以重新使用。
- **手动填写 Key 值**（API 密钥 → 新建）：16–128 位的英文字母、数字、`_`、`-`，用于把调用方已经在用的 Key 迁进 GateX。
- **修复**：两个管理员同时关闭、打开同一个 Key 时，Key 可能处在关闭状态却没有锁。
- **依赖安全升级**：`gorilla/websocket`、`dompurify`、`vue-i18n`。

**d667a7c19**

- **Higress 迁移**（系统 → Higress 迁移）：配置 Higress 的 MySQL 连接后「抽取」进暂存表，按「一个手机号一个成员、Key 按原值迁入」归并（邮箱 `<手机号>@139.com`，显示名取用户名，模型授权取该成员所有 Key 的并集）。有问题的 Key 标记出来等管理员决定，同一种标记可以批量处理；「同步」建成员、导入 Key、授权模型，每个 Key 记下成功或失败原因，失败项可重试。重复执行不会建出第二份。
- **小模型固定入口**：内置路径加上 `/ocr/ocr_base64` → `ocr-base64`，共 17 条，只开开关就能用。

## 10. 验证情况

- **升级路径**：发布流水线在 kind 上验证过 9ccd079f1 → d77a2077c、d77a2077c → 2d9381fd0、2d9381fd0 → d667a7c19 三段，每段都升级成功，新迁移执行成功。**没有在 kind 上测 9ccd079f1 直接升到 d667a7c19**：第 2 节里检查阶段的两个迁移名是按 `upgrade.sh` 的逻辑推出来的，现场以实际输出为准，`present` 那一行必须是 `1 of 1`。
- **小模型入口**：流水线的升级测试没有打开小模型固定入口，所以升级后要按第 2 节手动确认；`ocr-base64` 没有对客户真实的 OCR 服务调用过。
- **补空 user 消息开关**：在 SiliconFlow 的 Qwen 模型上测过；没有在现场私有化部署的 vLLM 上验证过，打开后要用 Dify 实际调一次。
- **用量排行和用户体验**：没有在现场数据量下测过导出 5,000 行和「用户体验」区块的响应时间，数据多的现场第一次打开时留意速度。
- **Higress 迁移**：CI 里跑过单测和集成测试（真实 PostgreSQL、一次性 MySQL 8.0、真实的成员 / Key / 授权服务）；在本机 MySQL 上按现场两个库的表结构造了 5,418 行数据，跑通抽取、处理、同步，并在浏览器里点过一遍。**没有连过客户真实的 Higress 库**，真实数据的标记分布、模型名对照、MySQL 权限和网络要在现场第一次「测试连接」和「抽取」时确认。多个实例同时同步没有测过，现场不要两个人同时点同步。
