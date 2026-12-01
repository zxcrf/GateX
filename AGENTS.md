# GateX 项目指令

GateX 是 **Sub2API**（AI API Gateway Platform for Subscription Quota Distribution）的 fork，在其之上叠加团队/多租户计费系统。上游提供「单用户 + API Key + 渠道调度」，GateX 增加「团队树 + 余额划转 + 模型授权 + 投影对账」。

## Repository Map

完整 codemap 见根目录 `codemap.md`（Repository Atlas，含 64 个子目录的职责表与链接）。

开始任何任务前先读 `codemap.md`，理解：
- 项目架构与入口点
- 各目录职责与设计模式
- 模块间的数据流与集成点

深入某个目录时，再读该目录自己的 `codemap.md`。

## 技术栈

| 层 | 技术 | 位置 |
|---|---|---|
| 后端 | Go 1.27.4 + Gin + Ent ORM + Wire DI | `backend/` |
| 控制台前端 | Vue 3 + TS + Vite + Pinia + Tailwind | `frontend/` |
| GateX 前端 | Vue 3 + TS + Vite（独立 design system） | `gatex-web/` |
| 存储 | PostgreSQL 15+ / Redis 7+ / Elasticsearch | `deploy/` |

单个 Go 二进制内嵌两个 SPA 构建产物（`//go:embed`），无独立 CDN。

## 构建与测试

```bash
# 全量构建（后端 + 两个前端）
make build

# 后端
make build-backend
make test-backend

# 控制台前端（产物 → backend/internal/web/dist，base=/console/）
make build-console
make test-frontend          # lint + typecheck + 关键用例
make test-frontend-critical # 仅关键 vitest 用例

# GateX 前端（产物 → backend/internal/web/gatexdist）
make build-gatex-web
make test-gatex-web         # lint + typecheck + vitest

# 全量测试
make test
```

后端直接命令：

```bash
cd backend && go test -tags=unit ./...
cd backend && go test -tags=integration ./...
cd backend && golangci-lint run ./...
```

## 关键约定

### GATEX-HOOK 标记

fork 对上游文件的每一处改动都带 `GATEX-HOOK` 注释（Go / Makefile / Dockerfile / shell 均有）。rebase 上游时用它定位所有侵入点。**新增 fork 改动必须同样加此标记。**

### 分层依赖方向

严格单向，不可反向：

```
handler → service → repository → DB/Redis
```

- `internal/service` 声明 232 个 `interface` 作为 port，`internal/repository` 实现它们并写 `var _ service.Foo = (*fooRepo)(nil)` 断言。
- **service 从不 import repository**。新增仓储能力时，先在 service 定义接口，再在 repository 实现。
- `internal/service` 是单一扁平 package（628 文件），靠文件名前缀消歧（`openai*` / `gateway*` / `account*` / `ops*` …）。新增文件必须遵循既有前缀。

### GateX 子系统

`backend/internal/gatex/` 是独立 Composition Root，通过窄接口（port）适配上游 service，不直接依赖上游实现。GateX 为真值源，上游行为投影目标——写操作走 projector + 投影队列单向收敛，不要在 GateX 代码里直接改上游表。

### 前端

- 包管理**必须用 pnpm**，不是 npm。`pnpm-lock.yaml` 必须同步提交（CI 用 `--frozen-lockfile`）。
- 两个前端产物目录互相独立，不要混用：`frontend` → `backend/internal/web/dist`，`gatex-web` → `backend/internal/web/gatexdist`。
- 控制台前端必须以 `--base=/console/` 构建，否则挂在 `/console/` 下不可用（`make build-console` 已含校验脚本）。
- `gatex-web` 的 UI 原子组件统一从 `@/components/base` barrel 导入，不直接 import 单文件。

### Go 版本

CI 硬断言 `go1.27.4`。升级 Go 需同时改：`backend/go.mod`、`backend-ci.yml`（两处）、`release.yml`、`security-scan.yml` 的版本断言，以及三个 Dockerfile 的 Go 构建镜像（`Dockerfile` / `deploy/Dockerfile` 的 `ARG GOLANG_IMAGE`、`backend/Dockerfile` 的 `FROM golang:`）。漏改 Dockerfile 不会在 CI 报错，只会在实际构建时失败。

## 常见坑

| 坑 | 处理 |
|---|---|
| `pnpm-lock.yaml` 未同步 | `cd frontend && pnpm install` 后提交 lock 文件 |
| npm 与 pnpm 的 `node_modules` 冲突 | `rm -rf node_modules` 后重新 `pnpm install` |
| PowerShell 吃掉 bcrypt hash 的 `$` | 写入 `.sql` 文件后用 `psql -f` 执行 |
| 前端构建产物未更新 | 后端 embed 的是构建产物，改前端后必须重新 `make build-console` / `make build-gatex-web` |

## 文档位置

| 内容 | 位置 |
|---|---|
| 仓库地图 | `codemap.md` + 各目录 `codemap.md` |
| 开发环境与坑点 | `DEV_GUIDE.md` |
| 功能文档 | `docs/`（部分被 gitignore，见 `.gitignore` 的 `!docs/...` 例外） |
| 变更提案 | `openspec/` |
| 管理端操作技能 | `skills/sub2api-admin/` |
