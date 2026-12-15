# GateX 升级文档：862258e86 → 09bcddae4

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-09bcddae4` 里的 `gatex-k8s-09bcddae4-amd64.tar.gz`（arm64 集群用 `gatex-k8s-09bcddae4-arm64.tar.gz`）。

还在跑更早版本的现场，先看中间每一份升级文档（如 [`UPGRADE-e0b277c0d-to-862258e86.md`](UPGRADE-e0b277c0d-to-862258e86.md)）里的「现场要做的事」和「回退」，然后可以直接升到 `09bcddae4`，`upgrade.sh` 会把中间的迁移按顺序补上。

这一版只改控制台，没有数据库迁移，也没有新配置：

- **套餐订购**：平台管理员多一个菜单「用量与计费 → 套餐订购」，把「账单 & 充值 → 全平台 → 订阅」做成独立页面，分「订购关系」「套餐管理」两个 tab。原来的订阅 tab 不变。
- **全平台调用明细按缓存命中率筛选**：「调用明细 → 全平台 → 更多筛选」多一项「缓存命中率」（0–100%）。

现场要做的事：

1. 上传镜像（第 1 节）。
2. 只升级，`upgrade.env` 除镜像外不用改。用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_HIGRESS_IMPORT_ENABLED=true`）抄到新文件里。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-09bcddae4-linux-amd64.tar.gz
docker tag gatex:09bcddae4 harbor.cloud.com/token-next/gatex:09bcddae4
docker push harbor.cloud.com/token-next/gatex:09bcddae4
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
  image                                        harbor.cloud.com/token-next/gatex:862258e86 -> harbor.cloud.com/token-next/gatex:09bcddae4
  settings                                     (no change)
  request log after this run                   off
  rolling update                               旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`。

**升级耗时**：照 `rolling update` 一行，旧 Pod 等进行中的请求（包括流式）结束才退出，每个 Pod 最长多等 11 分钟。

这一版没有新迁移，检查阶段的迁移一行显示 `none`。

## 3. 行为变化

- **「用量与计费 → 套餐订购」**（只有平台管理员能看到）：
  - 「订购关系」tab：和原来「订阅」tab 的功能一样（筛选、分配订阅、按团队分配、延期、重置、撤销、恢复、预约降级）。面板上的「套餐」按钮在这里切到「套餐管理」tab，不再弹对话框。
  - 「套餐管理」tab：原来的「套餐」对话框做成了表格（档位、额度、持有人数、待降入、更新时间），可以新建、编辑、上移下移、停用启用、删除还没投入使用的套餐。点持有人数会跳到「订购关系」，按这个套餐和「生效中」筛选。
  - 当前 tab 记在地址里（`?tab=plans`），切换 tab 时清空上一个 tab 的筛选。
  - 原来「账单 & 充值 → 全平台 → 订阅」tab 和「套餐」对话框保留不变。
- **全平台调用明细的「缓存命中率」筛选**：
  - 命中率 = 缓存读取 ÷（未缓存输入 + 缓存读取 + 缓存写入），和表格 Token 列显示的一致。填整数百分比 0–100，可以只填下限或上限。
  - 没有输入 Token 的调用没有命中率，设了命中率范围时不出现。
  - 统计卡片和导出跟着同一份筛选。团队和「我的」调用明细没有这项。
  - 接口 `GET /gatex/admin/usage-records` 和 `.../summary` 新增可选参数 `cache_hit_rate_min` / `cache_hit_rate_max`；超出 0–100、下限大于上限返回 400。

`/v1` 接口、返回码、计费方式都没有变化，前置代理和调用方不用改。

## 4. 数据库迁移

无。`862258e86` 可以直接跑在这一版的库上。

## 5. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后「套餐订购」菜单和「缓存命中率」筛选消失，订阅和套餐仍在「账单 & 充值 → 全平台 → 订阅」里管理，数据不受影响。这一版没有迁移，不需要用备份恢复。

## 6. 本次新增功能

- 平台管理员可以在独立的「套餐订购」页面里管理订购关系和套餐。
- 全平台调用明细可以按缓存命中率范围筛选，统计和导出同步。

## 7. 没验证过的地方

- 「套餐订购」页面只在 mock 环境和单元测试里打开过，没有在接真实上游的部署上点过。
- 缓存命中率筛选在数据量大的 `usage_logs` 上的查询耗时没有单独测过；和其他范围筛选一样走同一条列表查询。
- **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，滚动期间节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接没有覆盖，靠前置代理的健康检查或重试处理（见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节）。
