# GateX 升级文档：ebf2cd293 → cf11267dc

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-cf11267dc` 里的 `gatex-k8s-cf11267dc-amd64.tar.gz`（arm64 集群用 `gatex-k8s-cf11267dc-arm64.tar.gz`）。

还在跑更早版本的现场，先看中间每一份升级文档里的「现场要做的事」和「回退」，尤其是 [`UPGRADE-d55dd9c70-to-74b3f0bad.md`](UPGRADE-d55dd9c70-to-74b3f0bad.md)（那一版要停机、回退要用备份恢复），然后可以直接升到 `cf11267dc`。从 `e0b277c0d` 升级的现场直接看 [`UPGRADE-e0b277c0d-to-cf11267dc.md`](UPGRADE-e0b277c0d-to-cf11267dc.md)。

这一版加了一个**可选组件 `gatex-logsink`**：从请求体日志（ES）按小时导出访问日志文件 `AGENT_INFER_yyyyMMddHH.jsonl` 到指定节点的指定目录，格式和现场原有文件一致。**默认不部署**，不需要的现场什么都不用做。网关本身只在请求体日志里多记四个字段。没有数据库迁移，滚动升级，不停机。

现场要做的事：

1. 上传镜像（第 1 节）。
2. 只升级，`upgrade.env` 除镜像外不用改。用新发布包里的模板重新生成 `upgrade.env`，执行 `./upgrade.sh`（第 2 节）。上次自己加的行（比如 `ES_URL`、`GATEX_TASK_TAG_SAMPLE_RATE=0`）抄到新文件里。
3. 要导出访问日志文件的现场，升级后按发布包 `README.md` 第 3.1 节部署 `gatex-logsink.yaml`（第 3 节第 2 条）。

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-cf11267dc-linux-amd64.tar.gz
docker tag gatex:cf11267dc harbor.cloud.com/token-next/gatex:cf11267dc
docker push harbor.cloud.com/token-next/gatex:cf11267dc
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
  image                                        harbor.cloud.com/token-next/gatex:ebf2cd293 -> harbor.cloud.com/token-next/gatex:cf11267dc
  settings                                     (no change)
  request log after this run                   off
  rolling update                               旧 Pod 会等进行中的流式请求结束，最长 11 分钟
```

已经开了请求体日志的现场，`request log` 一行显示 `on -> <ES 地址>`；`upgrade.env` 里加过 `GATEX_TASK_TAG_SAMPLE_RATE=0` 等设置的，`settings` 下列出这些项。

**升级耗时**：照 `rolling update` 一行，旧 Pod 等进行中的请求（包括流式）结束才退出，每个 Pod 最长多等 11 分钟（见发布包 README「滚动升级时的停机」）。

检查阶段应该显示：

```
migrations applied by this upgrade: none
```

已经部署了 `gatex-logsink` 的现场（以后的升级），脚本会多一步 `Update the access-log export (gatex-logsink) to …`，把它换成同一个镜像。

升级后确认：用平时的 Key 调一次 `/v1`。

## 3. 行为变化

1. **请求体日志多四个字段**（只对开了请求体日志的现场）：`host`（调用方访问的 Host）、`scheme`（http/https，取 `X-Forwarded-Proto` 或 TLS）、`client_ip`（按信任代理配置得到的调用方地址）、`client_first_write_ms`（从收到请求到向调用方写出第一个字节的毫秒数，流式就是首字延迟）。索引模板已经加了这几个字段的映射，**下个月新建的索引**才能按它们搜索；本月的索引里这几个字段只存在原文中，不能搜索，不影响写入和已有查询。
2. **`gatex-logsink`（可选，默认不部署）**：
   - 同一个镜像，入口 `/app/gatex-logsink`，单副本，固定在输出文件所在的节点；数据库和 ES 连接沿用 `gatex-config` / `gatex-secrets`，不用另配。
   - 文件名按北京时间，`HH` 是这一小时的**结束点**：08:00–08:59 完成的请求写在 `…09.jsonl`。写入中的文件带 `.tmp`，这一小时结束 2 分钟后改成正式名，下游只会看到完整文件。
   - 401、404 不导出；API Key 和 `authorization` 写明文（和现场原有文件一致，可在 ConfigMap 里改为打码）。
   - 节点停机期间数据留在 ES，恢复后从断点（输出目录里的 `.gatex-logsink-state.json`）续导，补数据限速 200 条/秒；停机不能超过请求体日志的保留天数。
   - 部署前要定：节点名、该节点上的输出目录、目录属主的 uid/gid（填 `runAsUser` / `runAsGroup`）。输出目录的磁盘按流量规划，旧文件由现场清理。
   - 前提是请求体日志已经打开（`upgrade.env` 里的 `ES_URL`）。
3. `upgrade.sh`：换镜像时，如果集群里有 `gatex-logsink`，一起换成新镜像。

`/v1` 接口、返回码、计费方式都没有变化，前置代理和调用方不用改。

## 4. 数据库迁移

无。`ebf2cd293` 可以直接跑在升级后的库上。

## 5. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

回退之后请求体日志不再写那四个字段，已写的保留。部署过 `gatex-logsink` 的，`upgrade.sh` 不会帮它回退：`ebf2cd293` 的镜像里没有它，先删掉它（`kubectl -n gatex delete -f gatex-logsink.yaml`；输出目录里的文件和断点文件保留，重新部署后从断点续导），或者保持在 `cf11267dc` 镜像单独运行（它只读 ES 和库，不受网关版本影响）。不需要用备份恢复。

## 6. 本次新增功能

- **访问日志文件导出**：按现场原有格式，每小时一个 `AGENT_INFER_*.jsonl`，写到指定节点的目录；节点宕机期间不丢数据，恢复后自动补齐。网关不参与导出，不影响网关性能。
- 请求体日志记录调用方访问的域名、协议、来源地址和首字延迟。

## 7. 没验证过的地方

- `gatex-logsink` 在单元测试、本地真实 ES + PostgreSQL 的端到端测试、以及本地 k3d 三节点集群（单 Pod 固定节点、hostPath 目录、uid 1000）上跑过：小时文件按时定稿、404 被跳过、分组名和 Key 正确。**没有在真实流量和大文件（现场单小时可达 20 GB）下跑过**，导出速度和内存占用上线后看 `/healthz` 里的 `lag_seconds`。
- 节点长时间停机后的补数据只在测试里模拟过。
- **多节点下的 NodePort 摘除**：CI 的 kind 是单节点集群，滚动期间节点上的 Pod 在停、新 Pod 未就绪时该节点 30080 丢新连接没有覆盖，靠前置代理的健康检查或重试处理（见 `UPGRADE-c40376d76-to-3b5cae2e9.md` 第 3 节）。
