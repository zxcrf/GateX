# deploy/

## Responsibility

**部署与运维制品层**（Deployment Artifacts / Infrastructure-as-Config）。不含业务代码，只提供把 GateX 跑起来的一切：容器镜像构建、编排、配置模板、安装器、反向代理基线、systemd 单元、运维文档，以及针对这些配置的 shell 回归测试。

25 个条目：4 个 compose 变体、1 个多阶段 Dockerfile、2 个配置模板（`.env.example` / `config.example.yaml`）、4 个安装/运维脚本、1 个 Caddyfile、2 个 systemd unit、6 篇文档、`tests/` 配置断言套件。

## Design

**多阶段镜像（4 段）**。`Dockerfile` 用 `ARG` 参数化基础镜像（`NODE_IMAGE` / `GOLANG_IMAGE` / `ALPINE_IMAGE` / `GOPROXY` / `GOSUMDB`）：

1. `frontend-builder`：pnpm 9.15.9（corepack 固定大版本，保证 lockfile 兼容），`pnpm run build --base=/console/`，随后 `scripts/gatex/check-console-base.sh` **硬门禁**——base 不对就让镜像构建失败。
2. `gatex-web-builder`：新前端 `gatex-web/`，Vite `outDir` 直出 `backend/internal/web/gatexdist`。
3. `backend-builder`：`go build -tags embed`，版本优先级 `VERSION` build-arg > git tag > `cmd/server/VERSION`。
4. 运行时：`alpine` + 非 root `sub2api`(uid 1000) + `su-exec`，`HEALTHCHECK` 打 `/health`。

`GATEX-HOOK:` 注释标记本 fork 相对上游的偏离点（前端堆上限 4096MB、双前端、console base 门禁），便于上游同步时定位冲突。

**Compose 变体矩阵**（同一 `.env` 契约，切换存储与来源）：

| 文件 | 用途 | 存储 | 应用来源 |
|---|---|---|---|
| `docker-compose.yml` | 生产默认 | 命名卷 | `weishaw/sub2api:latest` |
| `docker-compose.local.yml` | 整目录可搬迁 | 绑定目录 `data/ postgres_data/ redis_data/` | 镜像 |
| `docker-compose.dev.yml` | 本地改码调试 | 命名卷 | `build: context: ..` |
| `docker-compose.standalone.yml` | 外部 PG/Redis | 仅 `sub2api_data` | 镜像 |

三者共享同一套加固：`security_opt: no-new-privileges`、`ulimits nofile 100000`、PG/Redis **不映射宿主端口**（仅内部网络）、`healthcheck` + `start_period`（PG 60s / 应用 120s，避免 bootstrap 期被误判 unhealthy）。PG 显式设 `PGDATA=/var/lib/postgresql/data`——否则 postgres:18 镜像的匿名卷会让命名卷失效、`down/up` 触发 initdb 丢数据。

**配置优先级**：环境变量（`AUTO_SETUP=true`）→ 首次启动自动生成 `/app/data/config.yaml`。`config.example.yaml` 是**完整参考 schema**（`server` / `gateway` / `security` / `database` / `redis` / `jwt` / `totp` / `billing` / `pricing` / `plugins` 等 30+ 顶层键），`backend/internal/config/config.go` 的注释直接引用它作为默认值依据。

**密钥生成约定**：`openssl rand -hex 32` 生成 `JWT_SECRET` / `TOTP_ENCRYPTION_KEY` / `POSTGRES_PASSWORD`；管理员邮箱随机化为 `admin-<hex6>@sub2api.local`，杜绝可猜默认账号。

**幂等安装器**：`apple-container.sh` 用 `LOCK_DIR` 文件锁 + `org.sub2api.stack=apple-container` 资源标签 + `preflight_stack_ownership` 校验，拒绝接管非本栈创建的容器/卷/网络；命令面 `init|up|down|restart|status|logs|pull|destroy`，`destroy` 需 `--volumes --yes` 才删数据。

**systemd 加固**：`sub2api.service` 用 `NoNewPrivileges` / `ProtectSystem=strict` / `ProtectHome` / `PrivateTmp` / `ReadWritePaths=/opt/sub2api`；`sub2api-datamanagementd.service` 单独跑数据管理守护进程（unix socket + sqlite）。

**测试即配置断言**：`tests/*.sh` 用 `awk` / `python3` 解析 compose 与 Caddyfile，断言"每个 compose 变体都有 `no-new-privileges`"、"gateway 环境变量在 compose 与 `.env.example` 中一致"、"Caddyfile 只有一个 canonical `encode` 块且不压缩 `text/event-stream`"。零运行时依赖，可直接进 CI。

## Flow

**Docker 路径（推荐）**：`docker-deploy.sh` 下载 `docker-compose.local.yml` + `.env.example` → 生成密钥与随机管理员邮箱 → `mkdir data postgres_data redis_data` → `docker compose up -d` → PG/Redis 通过 healthcheck → `sub2api` 容器 `docker-entrypoint.sh` 以 root 修正 `/app/data` 属主后 `exec su-exec sub2api` → 二进制 `AUTO_SETUP` 生成 `config.yaml` → 监听 `:8080` → 前置 `Caddyfile` 终结 TLS 并反代。

**裸机路径**：`install.sh`（`check_root` → `detect_platform` → `check_dependencies` → `get_latest_version`/`list_versions` → `download_and_extract` → `create_user` → `setup_directories` → `install_service` → `start_service` → `enable_autostart`），支持 `-y` / `--purge` / `-v <version>` 与 `upgrade` / `uninstall` 子流程；产物落在 `/opt/sub2api`，配置在 `/etc/sub2api`。

**Apple container 路径**：`apple-container.sh init` 生成 `.env` → `up` 建网络/卷/三容器并按依赖顺序启动 → `wait_for_probe` 探活 PG/Redis/应用 → `status` 复查。

**边缘**：`Caddyfile` 只信任 TCP 对端生成 `X-Real-IP`/`X-Forwarded-For`（`{remote_host}`，防伪造）；`EDGE_SECURITY.md` 给出 CDN 场景下改用可信代理 CIDR + `{client_ip}` 的改法与 Nginx 基线。

## Integration

**被 CI/构建消费**：根 `Dockerfile`（`deploy/docker-entrypoint.sh` 被 COPY 进镜像）、`build_image.sh`（本地快速构建，固定 goproxy.cn）、`deploy/Makefile`（`wire` / `build` / `build-embed` / 分 tag 测试；注意其路径是 backend 相对，实为 `backend/Makefile` 的遗留副本，需在 `backend/` 下执行）、`scripts/gatex/check-ci-paths.mjs`（把 `deploy/Dockerfile` 列为 CI 触发路径）。

**被后端消费**：`backend/internal/config/config.go` 以 `deploy/config.example.yaml` 为默认值参考；compose 注入的环境变量由 `internal/config` 的 env 覆盖层读取。

**文档面**：`README.md`（部署方式总览与版本对比）、`DOCKER.md`（镜像/标签/架构）、`APPLE_CONTAINER.md`（Apple container 支持级别与资源清单）、`EDGE_SECURITY.md`（请求体预算、可信 IP、Nginx/Caddy 基线、DDoS 边界）、`DATAMANAGEMENTD_CN.md`（数据管理守护进程联动）。

**关键钩子**：`AUTO_SETUP`（首启自举）、`/health`（compose + Dockerfile + Caddy 三处共用探针）、`docker-entrypoint.sh`（卷属主修复 + 降权）、`check-console-base.sh`（构建期前端 base 门禁）。
