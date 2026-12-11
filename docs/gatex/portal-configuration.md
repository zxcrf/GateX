# GateX × AIStack Portal 配置与部署说明

> 2026-12-10。本文是 `docs/gatex/portal-microfrontend-plan.md` 的配套运维文档，描述当前 Portal 的配置分层、构建、部署、路径契约和已知限制。
>
> 开发环境测试与生产部署完整步骤见 [portal-deployment.md](./portal-deployment.md)。

## 目录约定（机器无关）

- `<GATEX_REPO>`：GateX 仓库根目录，包含 `gatex-web/`、`backend/`、`docs/gatex/`。
- `<AISTACK_REPO>`：AIStack 仓库根目录，包含 `frontend/`。
- 文中相对路径都以对应仓库根为基准；**不要假设两台机器上的绝对路径相同**。
- 示例中的域名、端口、仓库名都只是占位/示例，使用时替换为真实值。

## 1. 当前状态

- GateX `gatex-web` 已作为独立 Portal 主应用，直接复用 GateX 的 `AppLayout / AppSidebar / TopBar`。
- AIStack 以 qiankun UMD micro 应用挂载，菜单按角色分两组：
  - 普通用户：「GPU 服务」工作台 5 个菜单页（模型训练 / GPU实例 / 实例模板 / 存储 / SSH公钥）。
  - 平台管理员：4 个管理端模块（推理服务 7 页、GPU 服务（管理端）5 页、Benchmark 9 页、资源 3 页）。
- GateX 独立入口保留，Portal 与 GateX 构建在同一份 `gatex-web` 产物中。
- 本地预览支持开发自动登录（环境变量开关）；生产两边共用登录状态，见 [portal-deployment.md](./portal-deployment.md) 5.7。

## 2. 配置分层

| 层级 | 文件 | 用途 | 生效时机 |
|---|---|---|---|
| 环境变量 | `gatex-web/.env.example` | 开发/构建期：代理地址、端口、自动登录 | 构建/启动时 |
| 运行时配置 | `gatex-web/public/portal.config.json` | 生产可改：站点标题、favicon、子应用入口与路径 | 运行时，可覆盖 |
| 部署路由 | Go `gatex.context_path` / Caddy / Ingress | `/gatex`、`/token` 对外入口是否放行 | 部署层 |

原则：

- 敏感信息（密码、Token、密钥）只放本机 env 或部署 Secret，不进代码和 JSON。
- 会随环境变化的“怎么连”放 `.env`。
- 线上希望不改代码就改的“展示/入口”信息放 `portal.config.json`。
- 菜单、权限、角色目前仍由代码管理，避免配置漂移。

## 3. portal.config.json

路径：

```text
gatex-web/public/portal.config.json
```

### 3.1 schema

```json
{
  "portal": {
    "title": "AIStack",
    "favicon": "/logo-aistack.png"
  },
  "apps": {
    "gatex": {
      "label": "GateX",
      "devEntry": "/",
      "prodEntry": "/gatex/",
      "routePrefix": "/app/gatex",
      "apiPrefix": "/api",
      "contextPath": "/gatex"
    },
    "aistack": {
      "label": "AIStack",
      "devEntry": "http://localhost:3002/app/aistack/micro.html",
      "prodEntry": "/remotes/aistack/micro.html",
      "routePrefix": "/app/aistack",
      "apiPrefix": "/token/api",
      "basePath": "/token",
      "remotePath": "/remotes/aistack"
    }
  },
  "development": {
    "portal": {
      "contextPath": "/aistack"
    },
    "apps": {
      "gatex": {
        "name": "gatex",
        "entry": "/portal/gatex/micro.html",
        "routePrefix": "/portal/gatex",
        "apiBaseURL": "/portal/gatex/api/v1"
      },
      "aistack": {
        "name": "aistack",
        "entry": "/portal/aistack/micro.html",
        "routePrefix": "/portal/aistack",
        "apiBaseURL": "/portal/aistack/api/v1"
      }
    }
  }
}
```

### 3.2 字段说明

| 字段 | 说明 |
|---|---|
| `portal.title` | Portal 默认文档标题 |
| `portal.favicon` | Portal favicon 路径 |
| `apps.*.label` | 子应用显示名（用于加载中/错误状态） |
| `apps.*.devEntry` | 开发 micro 上游；GateX 不读此字段，AIStack 用它派生 Host 代理的 preview origin/基路径 |
| `apps.*.prodEntry` | 生产环境 micro 入口 |
| `apps.*.routePrefix` | Portal 内部路由前缀，例如 `/app/gatex`、`/app/aistack` |
| `apps.*.apiPrefix` | 该应用 API 前缀 |
| `apps.*.contextPath` / `basePath` | 对外部署路径，如 `/gatex`、`/token` |
| `apps.*.remotePath` | AIStack micro 静态产物路径 |
| `development.portal.contextPath` | 开发 Portal context（与生产根值一致），例如 `/portal`；也是 Host Vite dev base |
| `development.apps.*.name` | 开发 micro 应用名（UMD 全局名/注册名） |
| `development.apps.*.entry` | 开发集成入口：GateX `/portal/gatex/micro.html`，AIStack `/portal/aistack/micro.html` |
| `development.apps.*.routePrefix` | 开发页面、资源与 basename 前缀：GateX `/portal/gatex`，AIStack `/portal/aistack` |
| `development.apps.*.apiBaseURL` | 开发集成 API 同源前缀，例如 `/portal/gatex/api/v1`、`/portal/aistack/api/v1` |

开发集成路径的唯一真源是上述 `development` 节，且与生产根值完全一致：Portal context `/portal`、GateX 前缀 `/portal/gatex`、AIStack 前缀 `/portal/aistack`。AIStack 现有 `apps.aistack.devEntry` 仅用于 Host 派生 `:3002` 上游，`basePath=/token` 用于 API rewrite（浏览器可见 `/portal/aistack/api/v1`，后端到 `/token/api/v1`）；浏览器不直连 `:3002`。生产 `/app` 路由与 AIStack 独立 `/token` 不变。

开发态三个值也可以用 env 覆盖，避免每次手改 JSON（`public/portal.config.json` 只留默认值）：

```bash
GATEX_CONTEXT_PATH=/gatex
PORTAL_CONTEXT_PATH=/portal
AISTACK_CONTEXT_PATH=/aistack
```

设置任意一个即按三者派生 `development.apps.*.entry/routePrefix/apiBaseURL`，Vite 会向浏览器下发派生后的 `portal.config.json`；不设置则用 JSON 里的 `development` 节。

### 3.3 生产覆盖方式（不改代码、不重建）

构建产物会被 Go `-tags embed` 内嵌。`FrontendServer` 支持本地覆盖目录优先：

```text
backend/data/public/portal.config.json
```

把改好的文件放到该路径即可，加载顺序为：本地覆盖 > 内嵌文件。

### 3.4 生产可配置前缀（Go 生成）

生产部署时若显式设置下面任一 env，Go 启动时会在内嵌 `portal.config.json` 基础上派生并覆盖路径字段（前端消费字段不变）：

| env | 默认 | 说明 |
|---|---|---|
| `GATEX_CONTEXT_PATH` | `/gatex` | GateX 独立站前缀（已有） |
| `PORTAL_CONTEXT_PATH` | `/portal` | Portal 基座前缀 |
| `AISTACK_CONTEXT_PATH` | `/aistack` | AIStack 应用段前缀 |

派生（组合，不简化 schema）：

```text
GateX 集成 routePrefix   = PORTAL + GATEX            = /portal/gatex
GateX 集成 apiPrefix     = routePrefix + /api        = /portal/gatex/api
AIStack 集成 routePrefix = PORTAL + AISTACK          = /portal/aistack
AIStack 集成 apiPrefix   = routePrefix + /api        = /portal/aistack/api（不带 /token）
AIStack basePath         = /token（保留，网关回写）
```

- 未设置 `PORTAL_CONTEXT_PATH` 与 `AISTACK_CONTEXT_PATH` 时行为与现有完全一致（继续 `/app/*`），老部署不受影响。
- 本地覆盖 `backend/data/public/portal.config.json` 仍最高优先。
- 前端零改动；切换前缀只改 env、重启 GateX，不需要重建前端。
- **约束**：三个值必须互不相同且互不嵌套（例如 `PORTAL=/a`、`AIStack=/a/b` 视为非法用法）；建议使用平级独立段（`/portal`、`/gatex`、`/aistack`）。

## 4. 环境变量（.env.example）

复制：

```bash
cp gatex-web/.env.example .env.local
```

| 变量 | 说明 | 默认 |
|---|---|---|
| `VITE_DEV_PROXY_TARGET` | GateX 开发代理目标 | `http://localhost:8080` |
| `VITE_AISTACK_PROXY_TARGET` | AIStack 代理目标（origin，不带 `/token`） | `https://aistack.token-go.click` |
| `VITE_DEV_PORT` | Portal Host 开发端口（浏览器只访问该端口） | `3001` |
| `VITE_GATEX_MICRO_PREVIEW_PORT` | GateX micro UMD preview 端口，Host 同源代理到该端口 | `3012` |
| `AISTACK_DEV_AUTO_LOGIN` | 本地自动登录开关，`1`=开 | `0` |
| `AISTACK_DEV_ACCOUNT` | 本地自动登录账号（仅开发） | 空 |
| `AISTACK_DEV_PASSWORD` | 本地自动登录密码（仅开发） | 空 |

注意：`AISTACK_DEV_*` 只用于本地开发，生产必须关闭，改为共用登录状态（portal-deployment.md 5.7）。

## 5. 构建与开发

### 5.1 依赖安装

```bash
cd gatex-web
pnpm install --frozen-lockfile
```

### 5.2 开发启动（两个工程）

GateX Portal（含 GateX + AIStack 挂载）：

```bash
cd gatex-web
VITE_DEV_PROXY_TARGET=https://aistack.token-go.click/gatex \
VITE_AISTACK_PROXY_TARGET=https://aistack.token-go.click \
pnpm dev
```

`pnpm dev` 一次启动三项流程：先构建 GateX micro UMD，再用 `vite preview` 在 `:3012` 提供产物，最后启动 Portal Host Vite dev `:3001`。**浏览器只访问 Host `:3001`**，micro HTML/JS/CSS 与 API 都由 Host 同源代理。

开发入口与请求前缀：

```text
http://localhost:3001/portal/                       → Portal landing
http://localhost:3001/portal/gatex/dashboard        → GateX 页面
http://localhost:3001/portal/aistack/admin/gpu-instances → AIStack 页面

GateX micro API：/portal/gatex/api/v1/...
AIStack micro API：/portal/aistack/api/v1/...（Host rewrite 到上游 /token/api/v1/...）
Portal Host 自身 API：/portal/api/v1/...
```

- preview 端口可用 `VITE_GATEX_MICRO_PREVIEW_PORT` 修改，Host 代理使用同一变量。
- GateX micro 是 preview 静态 UMD，**没有 HMR**：改代码后执行 `pnpm build:micro-gatex` 重新构建，再刷新浏览器。
- AIStack 仍按下面方式独立构建/preview `:3002`；Host 将 `/portal/aistack` 的 micro 资源代理到该上游，浏览器只访问 Host。

AIStack micro 静态产物预览（qiankun 需要 UMD 入口）：

```bash
cd <AISTACK_REPO>/frontend
npm run build:micro
npx vite preview --config vite.micro.config.ts --port 3002
```

### 5.3 生产构建

```bash
cd gatex-web
pnpm run build
```

产物：

```text
backend/internal/web/gatexdist/
├── index.html          GateX 独立入口
├── portal/index.html   Portal 入口
├── portal.config.json  Portal 运行时配置
└── assets/
```

AIStack：

```bash
cd <AISTACK_REPO>/frontend
npm run build:micro     # micro-dist/
npm run build           # Next standalone
```

## 6. 路径契约

| 路径 | 谁负责 | 能否运行时改 |
|---|---|---|
| `/gatex` | GateX Go context path + 网关 | 需同时改部署层；Portal `prodEntry` 同步 |
| `/token` | AIStack 部署 + 网关 | 需同时改部署层；Portal `basePath/apiPrefix` 同步 |
| `/portal/gatex`、`/portal/aistack` | Portal 内部路由契约（默认；未设 env 时回退 `/app/gatex`、`/app/aistack`） | 由三值 env 派生，Go 启动生成；改 env + 重启即生效，前端无需重建 |
| `/remotes/aistack` | AIStack micro 静态产物 | 可改 `prodEntry` 与 `remotePath` |

网关必须放行 Portal 会用到的路径，包括：

```text
/gatex/...
/app/*（回退 Portal HTML）
/api/*（GateX API）
/token/api/*（AIStack API）
/remotes/aistack/*（AIStack micro 静态）
```

### 6.1 Portal 菜单由接口提供

`GET /api/v1/gatex/team/menu` 按登录人在当前团队的角色（`platform_admin`、`team_admin`、`team_member`）返回菜单。Portal 侧栏和 AIStack 页面的标题都取自它，前端不再写死菜单。

- 菜单内容在 `backend/internal/gatex/httpapi/portal_menu.json`，随后端编译。`roles` 写谁能看到（不写就是都能看到），`path_for` 写某个角色打开的是另一个地址。
- 接口返回的是菜单名的 i18n 键（`label_key`），加菜单时在 `gatex-web/src/i18n/zh-CN.ts` 补上名称。
- 菜单只决定显示什么，不是权限控制；每个页面的接口各自校验权限。

## 7. AIStack micro 构建说明

- 产物：`micro-dist/aistack-micro.js` + `token-ops-frontend.css` + `micro.html`（build 时生成）。
- 开发预览使用 `vite preview` 提供 UMD，qiankun 才能识别生命周期。
- micro 路由复用 AIStack 现有 `page.tsx`，不复制页面。
- `process.env` 已注入完整浏览器对象，避免 `process.env.NODE_ENV` / `process.env.__NEXT_IMAGE_OPTS` 运行时崩溃。
- 已知：micro UMD 目前约 7.58MB（gzip 约 2.09MB），上线前需要分包优化。

## 8. 本地自动登录（仅开发）

GateX Vite 开发中间件在 Portal fallback 前完成 AIStack 登录并转发 cookies：

- 启用条件：`AISTACK_DEV_AUTO_LOGIN=1` 且提供 `AISTACK_DEV_ACCOUNT`、`AISTACK_DEV_PASSWORD`。
- 触发时机：配置 `development.portal.contextPath`（`/portal`）下的 Portal 页面整页加载（例如 `/portal/aistack/admin/gpu-instances`），并兼容旧 `/app/*`。micro 资源/API 不触发；SPA 跳转不经过中间件。
- 行为：**每次都强制重新登录并覆盖已有 cookie**（即使浏览器里残留了其他账号——例如之前在 AIStack 独立站登录过的平台管理员）——确保 AIStack 预览身份始终等于 `AISTACK_DEV_ACCOUNT`。
- 凭据不入库、不进 bundle。
- 生产必须关闭；正式环境两边共用登录状态（portal-deployment.md 5.7）。

### 8.1 环境变量优先级陷阱

Vite 的优先级：**shell 环境变量 > `.env.local` > `.env`**。如果同事在 shell 或启动脚本里 `export` 了 `AISTACK_DEV_ACCOUNT`，`.env.local` 里写的值不会生效。

```bash
# 错误示范：shell 里 export 后，.env.local 的同名变量失效
export AISTACK_DEV_ACCOUNT=admin@token.local
pnpm dev   # AIStack 会话仍是管理员

# 正确做法：不要 export，统一放 .env.local
# cp gatex-web/.env.example .env.local
AISTACK_DEV_AUTO_LOGIN=1
AISTACK_DEV_ACCOUNT=<普通用户账号>
AISTACK_DEV_PASSWORD=<密码>
```

### 8.2 开发常见问题排查

| 现象 | 原因 | 处理 |
|---|---|---|
| GateX 平台管理员打开 AIStack 页面全是 403 / 跳 `/forbidden` | 未开 `gatex.shared_session` 时 AIStack 用的是开发自动登录的账号，`AISTACK_DEV_ACCOUNT` 配成了普通用户 | `.env.local` 里换成 AIStack 平台管理员账号 → 重启 `pnpm dev` → 整页刷新一次 `/portal/aistack/admin/gpu-instances`（或任一 AIStack 页面） |
| 非平台管理员登录 Portal，侧栏没有 AIStack 分组 | 按设计：普通用户只用 AI 网关，AIStack 分组只给平台管理员 | — |
| 登录后侧栏**完全没有** AIStack 分组 | 打开的不是 Portal 页面（例如直接打开 GateX micro 独立入口），侧栏是 GateX 自己的菜单，不含 AIStack | 访问 `http://localhost:3001/portal/` 或 `/portal/gatex/dashboard`；开发 fallback 按 `development.portal.contextPath` 与 GateX `routePrefix` 分发，并保留旧 `/app/*`、`/portal/*` |
| AIStack 分组和预期角色对不上 | 菜单按 GateX 会话角色切换：普通用户=「GPU 服务」工作台组 5 项；平台管理员=管理端 4 组（GPU 服务（管理端）/推理服务/Benchmark/资源）。**互斥**，角色来自 GateX 会话（团队角色 + platform 标记），与 AIStack 用户体系无关 | 判断：侧栏有「系统」管理分组 = GateX 账号是平台管理员（工作台组按设计隐藏）；没有 = 普通用户，应看到「GPU 服务」工作台组 |
| 改了 `.env.local` 但启动后还是旧账号 | shell 环境变量优先级高于 `.env.local`（见 8.1） | 去掉 shell / 启动脚本里的 `export AISTACK_DEV_ACCOUNT`、`AISTACK_DEV_PASSWORD`，统一放 `.env.local` |

快速验证 AIStack 会话身份（整页打开 Portal 后，用浏览器 cookie 请求）：

```bash
curl -b <浏览器导出的 cookie> http://localhost:3001/portal/aistack/api/v1/users/me
# system_role=user → 普通用户（工作台路由可进）
# system_role=platform_admin → 管理员（工作台路由按设计 forbidden）
```

## 9. 认证边界

- GateX 与 AIStack 共用用户表和登录 cookie（portal-deployment.md 5.7），Portal 不传任何凭证。
- AIStack 菜单只对平台管理员可见。
- 本地开发可不开 `gatex.shared_session`：AIStack 沿用开发自动登录的 Cookie。
- Portal 只负责菜单与入口可见性，两个后端仍是最终权限边界。

## 10. 验证命令

```bash
# GateX
cd gatex-web
pnpm run check:i18n
pnpm run typecheck
pnpm run lint:check
pnpm run build

# AIStack
cd <AISTACK_REPO>/frontend
npm run test:run -- src/micro/... 
npm run check:architecture
npm run build:micro
npm run build
```

## 11. 已知限制与待办

- AIStack micro bundle 体积过大，需要分包。
- Portal 内部路由前缀（`/app/*`）目前是代码契约。
- `ant-design-vue` 未引入；GateX 基础组件为自研 `Gx*`。
- 本次相关 Oracle 架构门禁因会话恢复问题尚未补录。
