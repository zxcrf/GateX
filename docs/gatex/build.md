# GateX 构建说明（双 SPA）

| 目录 | 来源 | base | 服务路径 |
|---|---|---|---|
| `backend/internal/web/dist` | 上游 `frontend/`（未修改） | `/console/` | `/console/*` |
| `backend/internal/web/gatexdist` | `gatex-web/` | `/` | 其余路径 |

两个输出目录相互独立、构建顺序无关，均被 git 忽略（`gatexdist/.keep` 除外）。

## 本地构建

```sh
pnpm --dir frontend install --frozen-lockfile && pnpm --dir gatex-web install --frozen-lockfile
make build-frontend            # = build-console + build-gatex-web
cd backend && go build -tags embed -o ../sub2api ./cmd/server
```

- `build-console` 执行 `pnpm --dir frontend run build --base=/console/`，再由
  `scripts/gatex/check-console-base.sh` 校验（所有以 `/` 开头的 `src`/`href`/`import()` 必须在 `/console/` 下）。
- **不带 `--base=/console/` 构建的控制台不可用**：资源 URL 指向 `/assets/...`，落到新前端，页面空白。
- 控制台包硬编码 `/logo.svg`，所以控制台显示的是新前端的 logo。
- `make test-frontend` 保持上游行为（不含 gatex-web，因为上游 `backend-ci.yml` 只安装 `frontend/`）；
  `make test-gatex-web` 跑 gatex-web 的 lint/类型检查/vitest；`make test` 两者都跑。
- `make build`（上游原有）先编译后端、且不带 `-tags embed`，之后才构建前端；发布请用 `-tags embed`。

## gatex-web 本地开发

gatex-web 默认连接真实后端，所有请求走同源的 `/api/v1/...`。

```sh
# 1. 连真实后端（默认）：Vite 把 /api、/v1、/setup 代理到后端
VITE_DEV_PROXY_TARGET=http://127.0.0.1:8080 pnpm --dir gatex-web dev     # 不设置时默认 http://localhost:8080

# 2. 不起后端，用浏览器内的模拟后端
VITE_GATEX_MOCK=1 pnpm --dir gatex-web dev
```

- 模拟后端（`gatex-web/src/api/mock`）只在开发服务器里、且显式设置 `VITE_GATEX_MOCK=1` 时启用。
  `vite build` 把编译期开关 `__GATEX_MOCK__` 固定为 `false`，模拟代码不会进入生产包
  （`grep -rE "gxs_mock_|gatex\.dev" backend/internal/web/gatexdist` 应无输出）。vitest 里由测试显式安装。
- 模拟后端的账号见 `gatex-web/src/api/mock/seed.ts`（密码 `gatex123`）。它的响应结构、错误码和状态码与
  `backend/internal/gatex/httpapi` 保持一致；改后端契约时要同步改 `src/api/types.ts`、模拟后端和
  `src/api/__tests__/fixtures.ts`。
- 开发服务器只提供新前端。`/console/` 需要用嵌入构建的后端访问（见上）。
- 可选变量：`VITE_DEV_PORT`（默认 3000）、`VITE_GATEX_MOCK_TTL`（模拟的访问令牌有效期，秒）、
  `VITE_GATEX_MOCK_BACKEND_MODE=1`（模拟后端模式）。

## 真实嵌入测试与降级模式

- 若 `gatexdist/index.html` 缺失，服务器启动时打印 `gatexdist/index.html not found, GateX app disabled`，
  进入降级模式：非控制台路径 302 到 `/console/`。
- 其余 `internal/web` 测试都用 fixture 文件系统，降级二进制也能通过。`gatex_embed_real_test.go`
  （`-tags embed`）检查真实嵌入内容：`gatexdist/index.html` 含占位 base `/__GATEX_BASE__/assets/` 且无根绝对
  `/assets/`、换成 `/gatex/` 后不留占位符，`dist/index.html` 含 `/console/assets/` 且无根绝对 `/assets/`，
  `gatexdist/console-guard.js` 存在；不满足则失败，
  因此降级产物不会被发布。CI 的 `embed` 作业、`release.yml` 与两个 Dockerfile 在 Go 构建前也做同样检查。
- 用临时 fixture（最小的 `dist/index.html`、`gatexdist/index.html`）本地跑测试时，必须显式设置
  `GATEX_ALLOW_FIXTURE_EMBED=1`，否则该测试默认失败。

## 运行时

- 新前端的访问路径（context path）：`gatex.context_path`，环境变量 `GATEX_CONTEXT_PATH`，默认 `/gatex`；
  填 `/` 回到根路径。只挪页面：LLM API（`/v1`、`/v1beta` 等）、`/api/v1`、`/health`、`/console` 不变。
  - 前端只构建一次：`vite build` 用占位 base `/__GATEX_BASE__/`，后端启动时在 `gatexdist` 的文本文件里换成配置值
    （`backend/internal/web/context_path.go`、`context_path_fs.go`）。`pnpm dev` 仍在根路径。
  - 页面的 API 走 `<context path>/api/v1/...`，后端在 HTTP 入口把它当 `/api/v1/...` 处理；反向代理只需转发
    `<context path>/` 和 `/v1/`（LLM API）。`/api/v1/...` 照常可用。
  - 不在 context path 下的页面请求（`/`、`/login`、旧书签）GET/HEAD 302 到 `<context path>` + 原路径。
  - 取值：段内只允许字母数字和 `._~-`，第一段不能是服务已占用的路径（`api`、`v1`、`console`、`assets`、`health` 等）；
    不合法时日志警告并用默认 `/gatex`。
- 未配置（setup 模式）时：向导在 `/console/setup`，其余路径 302 到该地址。
- 迁移 `gatex_0001_core.sql` 启动时若报 `canceling statement due to lock timeout`：安全，未记录任何迁移，重启重试即可。
- `data/public/` 覆盖按 SPA 划分：`data/public/<file>` -> 新前端，`data/public/console/<file>` -> 控制台。
  已有覆盖文件（原先面向上游前端）需要移到 `data/public/console/`。

## 镜像与 CI

- `Dockerfile`、`deploy/Dockerfile` 新增 `gatex-web-builder` 阶段；控制台以 `--base=/console/` 构建并在同一 `RUN`
  里运行 base 校验；Go 阶段再校验两个输出。
- `deploy/Dockerfile` 的上游前端阶段原固定 `--max-old-space-size=1536`，`vue-tsc -b` 会耗尽 V8 堆，镜像无法构建；
  现为构建参数 `FRONTEND_NODE_HEAP_MB`（默认 4096，两个 Node 阶段共用）。
- `.github/workflows/gatex-web-ci.yml` 在以下路径变更时运行（push 与 pull_request 相同）：`frontend/src/router/**`、
  `frontend/package.json`、`frontend/vite.config.ts`、`frontend/index.html`、`Makefile`、两个 Dockerfile、`release.yml`、
  `backend/internal/web/**`、`backend/cmd/server/main.go`、`scripts/gatex/**`、`gatex-web/**`。因此合并上游时只改动路由/构建配置也会触发。
  作业：gatex-web 检查与构建；路由漂移（先跑各 `--self-test` 与 `check-ci-paths.mjs`）；控制台 base 检查、
  `go build -tags embed`、`go test -tags embed ./internal/web/...`。
- `.github/workflows/backend-ci.yml`（CI）与 `security-scan.yml` 对纯文档改动不运行：只改 Markdown（任意目录的 `*.md`）、
  `docs/**`、`openspec/**` 的提交和 PR 会跳过；`docs/legal/**` 例外（控制台构建时会导入其中的合规文档）。
  每周的安全扫描定时任务照常全量跑。两个文件的 push 与 pull_request 过滤必须一致，`check-ci-paths.mjs` 会校验，
  并在 CI 的 test 作业里运行。改动同时涉及代码和文档时照常全量跑。
- 路由漂移失败时按提示处理：上游新增公开路由 -> 加入 `gatex_routes.go` 转发列表，或（新前端接管）加入
  `scripts/gatex/route-drift-allowlist.json` 并写明理由。

## 发版

- K8s 发布包由 `.github/workflows/k8s-release.yml` 构建、测试和发布（推 `gatex-*` tag，或手动运行并勾选 publish），
  模板和脚本在 `deploy/k8s/`。
- **每发布一个 Release，都要写一份从上一个 Release 升到这一版的升级文档**，放在 main 的 `docs/gatex/upgrade/`。
  publish 前流水线会检查（`deploy/k8s/ci/upgrade-doc.sh`）：没有这份文档就不发布；有的话自动作为 `UPGRADE.md`
  传到 Release 上。文件名、写法、发版流程和核对方法见 `docs/gatex/upgrade/README.md`。
