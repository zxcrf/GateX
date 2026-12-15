# 现场切换到 Portal（合库、`/v1` 不停）· 设计

状态：设计已定（第 4 节）；第一个现场已按手工步骤切换完成（2026-12，经验见第 8 节），脚本待实现。

## 1. 要解决的问题

现场已经在跑 K8s 版 GateX（发布包部署，命名空间 `gatex`）和 AIStack，各用各的库。切到 Portal 要做三件事：

1. GateX 升到带 #63 的版本：网关用户表改名，**旧版本跑不了新库，新版本跑不了旧库**，不能滚动升级。
2. 两个库合成一个（`deploy/shared-db/merge.sh`），GateX 改连 AIStack 的库，打开共用登录。
3. 前置代理加 Portal 的入口（`/portal`、`/remotes/aistack/`）。

约束：**`/v1` 不能停**；AIStack 页面可以停一段（合库时它必须停）。每个现场的 AIStack 部署方式、库的位置、前置代理都不一样，GateX 发布包管得到的只有自己命名空间里的东西。

## 2. 做法：新旧并行，在 Service 上切

```
            NodePort 30080（前置代理不用改 /v1）
                     │
              Service gatex ── selector 切换 ──┐
                     │                         │
   旧 Deployment（旧版本，旧库）      新 Deployment（新版本，合并后的库）
```

- 旧 GateX 一直接 `/v1`，直到新 GateX 冒烟通过；切换只改 Service `gatex` 的 selector，NodePort 不变，前置代理的 `/v1` 不用动。已建立的连接（包括流式）留在旧 Pod 上跑完。
- 新 GateX 用的是旧库在某一时刻的快照，再迁移、合库。**快照之后到切换之间旧 GateX 写的东西不会进新库**（见第 5 节）。
- 回退：selector 切回旧的。旧库从头到尾没被动过。

## 3. 步骤（脚本 `deploy/k8s/portal-cutover.sh`，分阶段执行，每阶段可重跑）

配置写在 `cutover.env`：AIStack 库所在 PG 的管理员连接、AIStack 库名、AIStack 的共用登录签名密钥（引用已有 Secret）、`GATEX_AISTACK_BASE_URL`、新 GateX 的 Redis DB 号等。

| 阶段 | 做什么 | `/v1` | AIStack |
|---|---|---|---|
| `check` | 只读：两个库的版本和大小、谁连着 AIStack 的库、只在 AIStack 有的人、同名团队、PG 版本、磁盘；估算窗口时长 | 旧 | 正常 |
| `prepare` | 建新 Deployment（副本 0，新镜像，连接先指向临时库）和配置；不碰流量 | 旧 | 正常 |
| `snapshot` | 在线 `pg_dump` 旧库 → 在 AIStack 的 PG 上恢复成 `gatex_next`；用新镜像跑一次性 Job 做迁移。记下快照时刻 | 旧 | 正常 |
| `merge` | 记下 AIStack 各 Deployment 的副本数并缩到 0，确认 AIStack 的库没有它的连接；复制 AIStack 的库作备份（`CREATE DATABASE … TEMPLATE`）；`merge.sh GATEX_DB=gatex_next AISTACK_DB=<AIStack 库>`；改 AIStack 的 `login_url` 指向 Portal 登录页，恢复副本数 | 旧 | **停**，结束时恢复 |
| `start` | 新 Deployment 连 AIStack 的库，扩到 1 → 冒烟（`/v1` 非流式和流式、登录、菜单、AIStack 接口）→ 扩到原副本数 | 旧 | 正常 |
| `switch` | Service selector 切到新 Deployment；等旧 Pod 上的请求结束 | **新** | 正常 |
| `rollback` | selector 切回旧的；可选：AIStack 的库换回备份 | 旧 | 视情况 |
| `finish` | 一周后：删旧 Deployment；旧库和 AIStack 库的备份由现场决定何时删 | 新 | 正常 |

`gatex-import-aistack`（只在 AIStack 有的人先导进 GateX）在 `snapshot` 之前对旧 GateX 跑，`check` 会提示。

前置代理的 Portal 入口和微前端静态文件不由脚本做，文档给出 nginx 和 Caddy 的片段。

## 4. 已定与待定

已定：

1. **新 Deployment 叫 `gatex-portal`**（Service `gatex` 的 selector 切到 `app=gatex-portal`）。以后的 `upgrade.sh` 要能指定或自动找到 Service 当前指向的 Deployment。
2. **快照之后的写入不补**：文档写明会丢什么，窗口尽量短。
3. **不合库的现场保留 `upgrade.sh` 原地升级**（第 7 节）。
4. **两个库不在同一个 PG 上时**（标准发布包里 GateX 用自带的 PG）：`snapshot` 本来就是把 GateX 的库复制到 AIStack 的 PG 上，所以都适用；要求 AIStack 的 PG ≥ 15、有管理员账号、放得下 GateX 的库。

5. **AIStack 的停和起由脚本做**：`cutover.env` 写 AIStack 的命名空间和 Deployment 名（前端、后端等），`merge` 前脚本记下各自的副本数并缩到 0，等 AIStack 的库上没有它的连接；合库后改 AIStack 的 `login_url`（配置所在的 ConfigMap 和键也写在 `cutover.env`），再恢复副本数。要求 AIStack 跑在同一个 K8s 集群上；AIStack 本身仍按它自己的方式发布和升级。

## 5. 会丢的东西（快照到切换之间）

- 旧 GateX 记的用量明细、扣费、Key 已用额度；
- 这段时间在 GateX 后台建的 Key、改的人和团队（窗口前通知不要改）；
- Codex 的应答号：用这段时间的应答号续聊会失败一次，重开会话即可。

窗口时长约等于：`pg_dump` + 恢复 + 迁移 + 合库（`usage_logs` 越大越久）+ AIStack 重启 + 冒烟。`check` 会按库的大小估算。

## 6. 测试

- kind CI 增加一条：装上一版 → 造数据 → 起一个最小 AIStack 库（AIStack 的迁移，不起 AIStack 本身）→ 跑完全部阶段 → 切换期间持续打 `/v1`（含流式），统计失败数为 0 → `rollback` → 再 `switch`。
- 发布前用一个真实现场的备份在本机完整走一遍，记录每阶段耗时。

## 7. 与原地升级的关系

不合库的现场用 `upgrade.sh` 原地升级。跨过 `gatex_0032` 这一版的原地升级必须停机：`upgrade.sh` 要检测到这一点，先缩到 0 再换镜像，`DRY_RUN` 明确显示停机，失败时提示用备份恢复，而不是 `rollout undo`。这一项和本方案分开做（已在 `74b3f0bad` 实现）。

## 8. 第一个现场的经验（2026-12，手工执行）

按第 3 节的阶段手工执行了一遍：`/v1` 全程没停；快照到切换约 19 分钟；AIStack 页面停约 9 分钟（大部分是合库第 4 步复制 GateX 的表）。脚本实现时要吸收：

1. **前置代理可能有多个 server 块**（例如 HTTP 端口一个、HTTPS 443 一个，各自一份 location 列表）。Portal 入口要加到**每个**对外的 server 块里；只改一个会出现「内网测试通过、公网 404」。`check` 阶段应列出所有 `location / {` 所在的文件让人确认。
2. **GateX 的库里可能有需要超级用户的扩展**（如 `pg_stat_statements`）和 DBA 加的默认权限。按非超级用户角色恢复快照时，先以管理员建扩展、跳过不属于该角色的 DEFAULT ACL（`merge.sh` 第 4 步已这样做，见 #106）。
3. **AIStack 前端的后端地址是构建时写进镜像的**（Next 的 `rewrites()`）。同一提交的镜像不能跨现场复用：前后端在同一个 Pod 时要以 `TOKEN_OPS_API_BASE_URL=http://127.0.0.1:8080` 构建。另外 Next 的构建在 QEMU 模拟的 amd64 下会崩溃，要在原生 amd64 机器上构建。
4. **AIStack 的 `login_url` 用环境变量设最简单**（`AUTH_LOGIN_URL`，配置库会用环境变量盖过配置文件），在 AIStack 停着的时候改，不会多一次滚动。Cookie 的 `Secure` 要与 GateX 的 `GATEX_SHARED_SESSION_COOKIE_SECURE` 一致。
5. **前置代理的 Portal 入口可以在合库期间就加**（只新增 location，没有流量依赖），能缩短窗口；VIP 所在节点放最后。
6. **切换后旧 Deployment 不要马上删**：保持运行、不接流量，回退只需把 selector 改回去。
7. **切换之后线上是 `gatex-portal`，`upgrade.sh` 还只认 `gatex`**：在它能指定 Deployment（及对应的 ConfigMap、Secret）之前，后续升级用 `kubectl set image deploy/gatex-portal …` 滚动，含停机迁移时先缩到 0。
