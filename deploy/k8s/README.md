# GateX __GATEX_TAG__ · Kubernetes 发布包

镜像 `__GATEX_IMAGE__`，命名空间 `gatex`。本次改动和新增的数据库迁移见 `RELEASE-NOTES.md`。

**从上一版升级到这一版的具体步骤**（这一版要现场额外做的事、行为变化、回退注意）见同一个 GitHub Release 上的 `UPGRADE.md`，升级前先看它。本文是每一版都一样的通用说明。

| 文件 | 用途 |
|---|---|
| `upgrade.sh`、`upgrade.env.example` | **已安装的集群**：升级、打开/关闭请求体日志 |
| `deploy.sh`、`gatex-k8s.yaml`、`CAPACITY.md` | **首次安装**（集群里还没有 GateX 时） |
| `images/`、`SHA256SUMS` | 给上传镜像的人用 |

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-__GATEX_TAG__-linux-__ARCH__.tar.gz
docker tag gatex:__GATEX_TAG__ __GATEX_IMAGE__
docker push __GATEX_IMAGE__
```

首次安装时还要上传 `postgres:18-alpine` 和 `redis:8-alpine` 到同一个仓库，升级不用。

## 2. 升级（已安装的集群）

在能执行 `kubectl` 的机器上：

```sh
cp upgrade.env.example upgrade.env
vi upgrade.env          # 只升级的话不用改；要开 ES 日志见第 3 节
./upgrade.sh
```

脚本会先列出要改的内容，问 `[y/N]`，回答 y 之后才动手：

1. 读取 `upgrade.env`。同名环境变量优先，例如 `IMAGE=... ./upgrade.sh`
2. 和集群当前状态对比，只列出真正有变化的项。Secret 里的值显示为 `****`
3. 开了请求体日志时，从 GateX 的 Pod 里访问 ES：确认连得上、账号对，并按 ES 的节点数定副本数
4. 要换镜像时，先用 `pg_dump` 备份数据库到 `backups/`：
   - 先在 PostgreSQL 的 Pod 里导出到数据卷（PGDATA 之外），在 Pod 里把整份文件读一遍。
   - 再复制出来，按大小和 sha256 核对。复制不完整会自动重试，最多 3 次。
   - 数据卷空间不够时（要求按库大小算还剩 2 GiB），改为直接流式导出，导完把整份文件送回 Pod 读一遍。
   - 任何一步没通过，脚本都会停下、不换镜像，不完整的文件改名为 `.dump.incomplete`。
5. 只修改 `upgrade.env` 里写到的那几个配置项（ConfigMap `gatex-config` / Secret `gatex-secrets`），其他配置不碰
6. 一次替换一个 Pod。旧 Pod 先摘掉流量，等进行中的请求（包括流式）结束再退出，**最长 11 分钟**，见下面「滚动升级时的停机」。只改配置时也会这样逐个重启，让新配置生效
7. 检查 3 个 Pod 的版本、`/health`、`/ready`、本次新增的数据库迁移，以及每个 Pod 的请求体日志状态

常用写法：

```sh
DRY_RUN=1 ./upgrade.sh                # 只看会改什么，不改
YES=1 ./upgrade.sh                    # 不询问
KUBE_CONTEXT=prod ./upgrade.sh        # 指定集群
```

重复执行是安全的，没有变化时会提示 `Nothing to do.` 后退出。每次执行的记录追加在 `upgrade-history.log`。

**会自动处理的情况：**
- 镜像还没上传、名字写错，或 Harbor 私有项目没有拉取凭据：脚本发现拉不到镜像就自动回退到原来的版本，并报错退出
- ES 连不上或账号不对：在任何改动之前就停下
- `upgrade.env` 里写了数据库、Redis、JWT、TOTP、管理员相关的键：拒绝执行，避免把正在运行的系统改坏

### 滚动升级时的停机

Pod 收到停止信号（升级、`rollout restart`、节点排空）后：

| 时间 | 发生什么 |
|---|---|
| 0 秒 | `/ready` 返回 503，Pod 不再接新流量；`/health` 仍是 200，不会被当成故障重启。还在的请求照常处理，响应带 `Connection: close` |
| 10 秒 | 不再接受新连接。进行中的请求（包括流式）继续跑完。Responses WebSocket（v2 透传）在当前一轮结束后以 1012（服务重启）关闭，客户端重连到别的 Pod |
| 最长 10 分钟 | 还没结束的流式请求收到各自协议里的错误事件（`gateway_shutting_down`）后正常结束，不是断连接；已记录到的用量照常入账。还开着的 WebSocket 以 1012 关闭 |
| 之后几秒 | 写完用量，进程退出 |

所以升级会比以前慢：每个 Pod 平时多等十几秒到一分钟（取决于当时最长的那个流式请求），最坏多等 11 分钟。新 Pod 全部就绪后，`upgrade.sh` 还会等旧 Pod 退出再做检查，并打印进度。

- **从不支持优雅停机的版本升到这一版的那一次**：被替换的是旧版本的 Pod，仍按旧方式停止（进行中的流式请求会断）。从下一次升级起才是上表的行为。`upgrade.sh` 在 `== Changes` 里会写明是哪一种。
- **时长**：`SERVER_DRAIN_DELAY_SECONDS`（默认 10）和 `SERVER_SHUTDOWN_TIMEOUT_SECONDS`（默认 600）。一般不用改；改了要同时改 Deployment 的 `terminationGracePeriodSeconds`（默认 660，要大于两者之和再加约 50 秒），否则 Pod 会在流式请求结束前被强制杀掉。
- **前面的反向代理**：Service 是 NodePort + `externalTrafficPolicy: Local`，一个节点上的 Pod 在停、替换它的新 Pod 还没就绪时，这个节点的 30080 会丢弃新连接。代理要能很快换到别的节点：对每个节点的 `http://<节点>:30080/ready` 做健康检查，或者把连接超时设短（例如 2 秒）并在连接失败时换下一个节点。

**管理页面的访问路径**：默认 `http://<地址>/gatex/`，旧地址（`/`、`/login` 等）会自动跳过去；大模型 API 仍是 `/v1/...`，客户端不用改。要换路径，在 `upgrade.env` 写一行再执行 `./upgrade.sh`：

```sh
GATEX_CONTEXT_PATH=/ai-gateway    # 换成别的路径；写 / 则回到根路径
```

前面有反向代理/Ingress 按路径转发时，转发 `/gatex/`（页面和页面用的接口都在这下面）和 `/v1/`（大模型 API）即可。

## 3. 打开 ES 日志

这里说的是请求体日志：把每次调用的请求和响应原文写进 ES，在「调用明细」里点开查看。可以和升级一起开，也可以以后单独开。

**最少只要一行**，写在 `upgrade.env` 里：

```sh
ES_URL=http://10.0.0.20:9200
```

ES 要账号时再加两行：

```sh
ES_USERNAME=elastic
ES_PASSWORD=<密码>
```

然后执行 `./upgrade.sh`。

| 情况 | 怎么填 |
|---|---|
| ES 只有一个节点 | 填这个节点的地址 |
| ES 有多个节点 | 只填一个地址：ES 的负载均衡 / k8s Service / VIP |
| 不要账号 | 不写 `ES_USERNAME` / `ES_PASSWORD` |
| 要账号 | 写 `ES_USERNAME` / `ES_PASSWORD`，或者只写 `ES_API_KEY`；会自动写进 Secret |
| 索引副本数 | **不用填**。脚本会问 ES 有几个数据节点：1 个设为 0，2 个及以上设为 1。要指定时写 `ES_REPLICAS=` |
| 索引主分片数 | 不填时用 ES 的默认值 1。日志量大（每月几百 GB 以上）时写 `ES_SHARDS=`，1 到 64，取数据节点数的整数倍 |
| https 自签证书 | 加 `ES_TLS_SKIP_VERIFY=true` |
| 关闭 | `ES_URL=off` |

改动之前，脚本会先从 GateX 的 Pod 里访问一次 ES 的 `/_cluster/health`。连不上、要账号却没给、账号密码不对，都会直接报错退出，什么都不改。

执行完，脚本会逐个 Pod 打印请求体日志的状态（on / off）。如果和预期不一致，脚本会报错，并给出看日志的命令。ES 出问题只会丢日志，不会影响网关请求。

日志保留天数在后台「系统设置 → 日志清理」里设，默认 7 天。

> 现场日志镜像（Higress/MSE 格式，`ai_model_log_YYYYMM`）是另一个功能，在后台「系统设置 → 现场日志镜像」里开和配置，不用这个脚本。

### 3.1 导出访问日志文件（可选）

现场要的 `AGENT_INFER_yyyyMMddHH.jsonl` 由 `gatex-logsink` 生成：它从上面的请求体日志（ES）读取，按小时写到**指定节点的指定目录**，每行格式与现场原有文件一致（`_index` / `_id` / `_score` / `_source`，Key 明文）。网关本身不参与，不影响网关性能。

1. 先按上面打开 ES 日志。
2. 编辑 `gatex-logsink.yaml` 的两处 `CHANGE-ME`：节点名（`kubectl get nodes`）和该节点上的输出目录。目录要**预先建好**：沿用现场已有目录时，把 `runAsUser` / `runAsGroup` 改成目录属主的 uid/gid（`id ocdc`）；新建目录则 `mkdir -p <目录> && chown 1000:1000 <目录>`。
3. `kubectl apply -f gatex-logsink.yaml`

| 行为 | 说明 |
|---|---|
| 文件名 | 北京时间，`HH` 是这一小时的结束点：08:00–08:59 完成的请求在 `…09.jsonl` |
| 写入中 | 文件名带 `.tmp`；这一小时结束 2 分钟（安全窗口）后改成正式名 |
| 不导出 | 401、404（`GATEX_LOGSINK_SKIP_STATUS`） |
| 节点停机 | 数据留在 ES；恢复后从断点（目录里的 `.gatex-logsink-state.json`）续导，补数据限速 200 条/秒。停机不能超过 ES 日志保留天数 |
| 升级 | `upgrade.sh` 换镜像时会一起更新它 |
| 进度 | `kubectl -n gatex exec deploy/gatex-logsink -- wget -qO- 127.0.0.1:8091/healthz` |

其余参数（时区、文件前缀、是否打码等）在 `gatex-logsink.yaml` 的 ConfigMap 里，每项都有注释。输出目录的磁盘要按现场流量规划（现场单个小时文件可达 20 GB），旧文件的清理由现场负责。

## 4. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

数据库迁移只能前进，不随镜像回退。旧版本能否直接跑在新库上，看 `RELEASE-NOTES.md` 里本次新增的迁移：只新增表和列时可以直接回退。

数据本身出了问题时才用备份恢复。恢复会丢掉备份之后的数据；旧镜像名在 `upgrade-history.log` 里：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=<旧镜像>
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 5. 首次安装

镜像（GateX、postgres、redis）上传好之后：

```sh
./deploy.sh
```

脚本会建命名空间，生成密钥文件 `gatex-secrets-<context>.env`（0600，**妥善保存**），部署 3 副本 + PostgreSQL + Redis，然后等所有 Pod 就绪。完成后访问 `http://<任一节点IP>:30080/gatex/`，用密钥文件里的 `ADMIN_EMAIL` / `ADMIN_PASSWORD` 登录。容量和节点规格见 `CAPACITY.md`。

集群里已经有 GateX 时 `deploy.sh` 会拒绝执行，请用 `upgrade.sh`。
