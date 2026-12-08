# GateX 升级文档：2d9381fd0 → d667a7c19

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-d667a7c19` 里的 `gatex-k8s-d667a7c19-amd64.tar.gz`。

这一版有两项改动：小模型固定入口内置了第 17 条路径 `ocr-base64`；控制台新增「系统 → Higress 迁移」，用来把 Higress 网关的用户、API Key 和模型权限迁进 GateX。有一个数据库迁移（只新增一张暂存表）。发布包里的脚本和配置模板和 2d9381fd0 一样，没有新开关。现场要做的事：

1. 上传镜像（第 1 节）
2. **用新发布包里的模板重新生成 `upgrade.env`**，再执行 `./upgrade.sh`（第 2 节）
3. 升级后确认小模型固定入口还开着，路径是 17 条（第 2 节最后）
4. 要调通 `ocr-base64`，在控制台接入这个模型（第 3 节）
5. 要做 Higress 迁移时，先准备 MySQL 只读账号和网络（第 4 节）

还停在更早版本的现场，先看中间每一份升级文档里的「现场要做的事」，然后可以直接升到 d667a7c19，`upgrade.sh` 会把中间的迁移补上。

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

**不要直接拿上次的 `upgrade.env` 来用**：上次的文件里写着旧镜像，脚本会认为镜像没变，提示 `Nothing to do.` 就退出。上次自己加的行（比如 ES 地址）抄到新的 `upgrade.env` 里就行。

`DRY_RUN` 列出的变化应该只有镜像这一项：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:2d9381fd0 -> harbor.cloud.com/token-next/gatex:d667a7c19
  settings                                     (no change)
  request log after this run                   off
```

已经开了请求体日志的现场，最后一行显示 `on -> <ES 地址>`。

脚本流程和上一版一样（对比 → 问 `[y/N]` → 备份数据库 → 逐个替换 Pod → 检查）。检查阶段应该显示：

```
migrations applied by this upgrade: gatex_0026_higress_import.sql
migrations added in this release present: 1 of 1
```

Pod 是逐个替换的，升级期间服务不中断；但所有 `/v1` 请求只走 GateX、前面没有回落的现场，建议挑流量低的时候做。

**升级后确认小模型固定入口还开着**（打开过的现场）。脚本不检查这一项：

```sh
kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep fixed_passthrough
```

每个 Pod 应该有一行 `gatex.fixed_passthrough: enabled`，`routes` 是 17（上一版是 16）。

- 只打开了开关、没写 `routes` 的现场，升级后自动多出 `/ocr/ocr_base64`。
- 自己在配置文件里写了 `routes` 的现场，`routes` 会整体替换内置列表，数字是自己写的条数；列表里已经有 `/ocr/ocr_base64` 的话也是 17。这种现场可以保持不动，也可以删掉 `routes` 改用内置列表（两者内容一致时效果相同）。

## 3. 接入 `ocr-base64`

路径内置了，但模型要在控制台接入后才能调通，没接入时 `/ocr/ocr_base64` 返回 404。做法和其他 16 个小模型一样（详见 `docs/gatex/custom-passthrough.md`「管理员接入一个模型」）：

1. 模型供应商 → 新增 → 私有化部署，协议选「私有协议透传」，Base URL 填 `http://<IP:端口>/ocr/ocr_base64`（地址见客户的小模型汇总表），模型编码和上游模型都填 `ocr-base64`。
2. 模型目录 → `ocr-base64` → 来源选刚建的账号，计费方式「按次」，单价 0，发布。发布后等几秒再调。

## 4. Higress 迁移（要做迁移的现场）

菜单在「系统 → Higress 迁移」，只有平台管理员能看到。用法、归并规则、每种标记的处理办法见 `docs/gatex/higress-import.md`。开始之前要准备：

- **网络**：GateX 的 Pod 要能连到 Higress 的 MySQL。页面上「测试连接」连不上时会报出原始错误。
- **账号**：给迁移单独建一个 MySQL 账号，对 `higress` 和 `maas` 两个库都要有 `SELECT` 权限（默认取数 SQL 跨这两个库）。GateX 只用只读事务取数，不会写对方的库。
- **模型**：Higress 上的模型名和 GateX 的模型编码对不上时（旧模型换成新模型），在页面的「模型名对照」里写对应关系。要授权的模型需要已发布，并且可用范围是「指定成员」。
- **临时密码**：同步新建的成员有临时密码，只在同步结束时显示一次，要当场下载 CSV。合成的 `<手机号>@139.com` 邮箱收不到邮件，密码只能线下发给本人。

数据量参考：本机 5,418 行、5,216 个 Key、4,407 个人，抽取约 3 秒，同步约 130 秒（时间主要花在建成员上）。页面会一轮一轮自动同步，中途可以停下再接着同步。

不迁的内容：IP 白名单（Higress 上没有；迁移后由用户在自己的 Key 上配置）、限流和配额、调用记录。

## 5. 行为变化

- 新菜单「系统 → Higress 迁移」，只对平台管理员可见。
- 小模型固定入口多了一条路径 `/ocr/ocr_base64`（开关打开时）。

其他接口、菜单、默认值都没变。反向代理和调用方都不用改。

## 6. 数据库迁移

- `gatex_0026_higress_import.sql`：新增暂存表 `gatex_higress_import_keys` 和它的索引。

只新增一张表，不改已有的表，不动数据，执行很快。2d9381fd0 可以直接跑在迁移后的库上（旧版本只按自己知道的迁移文件核对，多出来的这一条不影响启动）。

迁移的连接配置存在已有的 `settings` 表里（键 `gatex_higress_import`），不需要迁移。

## 7. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后：

- 「Higress 迁移」菜单消失，不能再抽取和同步；暂存表和连接配置留在库里，再升级回来可以接着用。
- 已经同步进来的成员、Key 和模型授权是正式数据，回退后照常可用。要撤掉只能在控制台逐个处理。
- 内置列表回到 16 条：只开了开关的现场 `/ocr/ocr_base64` 返回 404；自己写了 `routes` 的现场不受影响。

只有数据本身出了问题时才用备份恢复，这样会丢掉备份之后的数据（包括备份之后同步进来的成员和 Key）：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:2d9381fd0
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 8. 本次新增功能

- **Higress 迁移**（系统 → Higress 迁移）：
  - 配置 Higress 的 MySQL 连接、迁入团队和 Key 分组，「测试连接」只跑一行，不保存。
  - 「抽取」把数据读进暂存表，按「一个手机号一个成员、一个 Key 原值迁入」归并，邮箱 `<手机号>@139.com`，显示名取用户名，成员的模型授权取他所有 Key 的并集。
  - 有问题的 Key 标记出来等管理员决定：模型范围不一致、关联不到用户、缺手机号、手机号无效、一个 Key 关联多人、同一手机号多个用户名、Key 格式不符。每种标记在页面上有说明和处理办法，同一种标记可以批量「全部迁移 / 全部不迁移」。
  - 「同步」建成员、按原值导入 Key、授权模型，每个 Key 记下成功或失败原因；失败项处理后可以重试。重复抽取、重复同步不会建出第二份。
  - 所有写操作进审计日志；接口和页面不返回 MySQL 密码，Key 只显示前 4 位和后 4 位。
- **小模型固定入口**：内置路径加上 `/ocr/ocr_base64` → `ocr-base64`，共 17 条，只开开关就能用，不用再在配置文件里列全部路径。

其余改动是测试、CI 和文档，不影响现场。

## 9. 验证情况

- **升级路径**：发布流水线在 kind 上先装 2d9381fd0 的发布包，再用这一版的 `upgrade.sh` 升级，迁移 `gatex_0026` 执行成功。没有在 kind 上测更早的版本直接升到这一版。
- **Higress 迁移**：
  - 单测和集成测试（真实 PostgreSQL、一次性 MySQL 8.0 容器、真实的成员 / Key / 授权服务）都在 CI 里跑过。
  - 在本机 MySQL 上按现场的 `higress`、`maas` 两个库和表结构造了数据（按客户截图里的字段，5,418 行），用默认取数 SQL 原样跑通抽取、处理、同步，并在浏览器里把整个页面点了一遍。
  - **没有连过客户真实的 Higress 库**：真实数据里的标记分布、模型名对照、真实 MySQL 的权限和网络，都要在现场第一次「测试连接」和「抽取」时确认。
  - 多个 GateX 实例上同时点同步没有测过，现场不要两个人同时同步。
- **`ocr-base64`**：路由注册和不与网关已有路由冲突有单测；没有对客户真实的 OCR 服务调用过。
