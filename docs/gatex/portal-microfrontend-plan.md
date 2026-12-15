# GateX × AIStack 微前端集成方案

> 2026-12-09。状态：方案已明确，纵向 POC 已实现（AIStack 四个管理端模块已接入）。
>
> 本文只覆盖 AIStack `<AISTACK_REPO>/frontend/` 与 GateX `<GATEX_REPO>/gatex-web/` 的集成。上游 `frontend/`、AIStack `sub2api/frontend/`、`gpu-watch/web/` 等其他前端不进入集成菜单，也不对外暴露。
>
> 目录约定：`<GATEX_REPO>` = GateX 仓库根，`<AISTACK_REPO>` = AIStack 仓库根；文内路径相对各自仓库根，不依赖具体机器的绝对路径。
>
> 当前实施状态、配置分层、路径契约和部署方式见 [portal-configuration.md](./portal-configuration.md)。

## 1. 背景与现状

需要建设一个统一入口，用户只看到一套顶栏、侧边栏和菜单。点击不同菜单后，内容区可能渲染 GateX 页面，也可能渲染 AIStack 页面，菜单可以按业务混排，而不是分别提供两个系统入口。

当前约束：

- 不使用 iframe，采用 qiankun 做应用级微前端挂载。
- GateX 与 AIStack 都必须保持同一套业务源码，既能独立发布，也能集成发布，不维护多个业务版本。
- Portal 不单独占用端口，不新增 Portal Node 进程或容器。
- 为减少仓库和运行服务，Portal 作为 `gatex-web` 的第二入口，与 GateX 共用构建和 Go 静态服务。
- Portal 的集成菜单、布局和路由不写入 GateX 原菜单，不污染 GateX 独立模式。
- GateX 与 AIStack 的后端、用户体系和权限体系不同，不能通过简单共享前端 Token 实现统一认证。

已确认的代码事实：

- `gatex-web` 是 Vue 3 + TypeScript + Vite 5 + Vue Router + Pinia。
- AIStack `frontend` 是 Next.js 16 App Router + React 19，独立部署使用 standalone Node 服务。
- `gatex-web` 当前经 Vite 构建到 `backend/internal/web/gatexdist`，再由 Go `-tags embed` 嵌入并通过 Gin 提供静态文件。
- GateX 默认页面路径为 `/gatex`，由 `gatex.context_path` 控制；仓库部署示例使用 Caddy 反向代理到 Go `:8080`。
- GateX 主菜单在 `gatex-web/src/navigation/menu.ts` 静态定义，数据库不保存完整菜单树；角色和后端功能开关只负责过滤可见项。
- GateX 页面统一通过 `AppLayout` 提供菜单，集成时不能再次嵌套这套 Layout。

## 2. 目标与非目标

### 2.1 目标

1. Portal 提供唯一集成菜单、顶栏和侧边栏。
2. GateX 与 AIStack 页面可以在同一个内容区按菜单切换，无双菜单、无整页 iframe。
3. 两个业务前端均保持同源码、同 commit、同版本号的独立与集成两种发布能力。
4. Portal 与 GateX 共用现有构建和 Go 静态服务，不新增 Portal 端口。
5. AIStack micro 产物独立发布，更新 AIStack 不要求重新发布 GateX。
6. 支持深链接、页面刷新、前进后退、独立登出、统一权限和故障隔离。

### 2.2 非目标

- 不合并 GateX 与 AIStack 的数据库或用户表。
- 不复制业务页面，不维护另一套 GateX 或 AIStack。
- 不要求 AIStack 在 qiankun 集成模式继续使用 SSR；独立 Next.js 模式保留 SSR。
- 不在第一阶段迁移全部菜单，先完成一个 GateX 页面和一个 AIStack 页面的纵向 POC。
- 不将 AIStack micro 静态产物打入 GateX Go 镜像。

## 3. 总体架构

```text
┌─────────────────────────────────────────────────────────┐
│ Portal（gatex-web 第二入口，Vue + qiankun）              │
│ 集成菜单 / Layout / RBAC / 主题 / 语言 / 远程应用生命周期 │
├──────────────────────────┬──────────────────────────────┤
│ GateX qiankun 子应用      │ AIStack qiankun 子应用        │
│ Vue 3，同源码双模式        │ React 19，同源码双模式        │
│ /portal/gatex/*           │ /portal/aistack/*         │
├──────────────────────────┴──────────────────────────────┤
│ 同域网关与认证                                            │
│ Portal SSO / 身份映射 / Token Exchange / API 路径隔离     │
├──────────────────────────┬──────────────────────────────┤
│ GateX Backend            │ AIStack Backend              │
│ /api/v1/*                │ /aistack-api/v1/*            │
└──────────────────────────┴──────────────────────────────┘
```

Portal 只是门户外壳，不实现 GateX 或 AIStack 的业务页面。GateX 与 AIStack 都在集成模式隐藏自己的 Layout，只向 Portal 内容区提供页面。

## 4. 源码与构建边界

### 4.1 GateX 仓库

```text
GateX/gatex-web/
├── index.html                  GateX 独立入口及 qiankun 子应用入口
├── portal.html                 Portal 集成入口
└── src/
    ├── main.ts                 GateX 独立启动 + qiankun 生命周期
    ├── portal/                 仅 Portal 代码
    │   ├── main.ts
    │   ├── App.vue
    │   ├── layouts/
    │   ├── menu/
    │   ├── routes/
    │   ├── micro/
    │   └── styles/
    └── ...                     GateX 原有业务代码
```

边界要求：

- Portal 与 GateX 共用一个 `package.json`、依赖安装和 Vite 构建，但不共用菜单、Layout 或业务页面。
- GateX 原 `navigation/menu.ts` 不加入 AIStack 菜单。
- Portal 不作为 GateX `AppLayout` 内的一条业务路由，而是通过独立 `portal.html` 启动。
- Vite 使用多入口构建，开发与生产都不新增 Portal 专用端口。

### 4.2 AIStack 仓库

```text
<AISTACK_REPO>/frontend/
├── src/
│   ├── app/                    原 Next.js App Router 入口
│   ├── micro.tsx               qiankun 生命周期入口
│   ├── micro-router.tsx        Client-Only 路由适配
│   └── ...                     原有页面、Provider、Service、 hooks 和状态
└── vite.micro.config.ts
```

同一个 AIStack commit 产出：

- `.next/standalone`：独立部署产物。
- `micro-dist`：qiankun 集成产物。

两种产物是两种构建目标，不是两个业务版本。`micro.tsx` 只负责运行适配，不复制页面或业务逻辑。

## 5. GateX 双模式改造

在现有 `gatex-web/src/main.ts` 中保留独立 `bootstrap()`，同时导出：

- `bootstrap`
- `mount`
- `unmount`

运行模式：

```text
standalone → 原 AppLayout + GateX 菜单 + GateX 页面
micro      → 不渲染 GateX AppLayout，只渲染页面内容
```

需要完成：

1. 增加通用运行上下文，至少包含 `mode`、`basename`、`apiBase`、`locale`、`theme`。
2. Router 根据独立或集成模式选择 basename。
3. Vite 支持 qiankun 运行时 publicPath 和懒加载资源。
4. 每次 `mount` 创建新的 Vue App 与 Pinia。
5. `unmount` 清理 Vue App、HTTP hooks、跨标签页监听、定时器、轮询和订阅。
6. 保持独立构建、登录、权限和页面行为不变。

GateX 适配代码不得包含 AIStack 菜单或 AIStack 业务知识。

## 6. AIStack 双模式改造

AIStack 保留 Next.js 独立入口，新增 Client-Only micro 入口。

`micro.tsx` 负责：

1. 导出 qiankun 生命周期。
2. 使用 React `createRoot` 挂载到 Portal 提供的容器。
3. 复用原页面组件、Provider、hooks、services、lib 和 theme。
4. 不渲染 AIStack 自己的 AppLayout、顶栏或侧边栏。
5. 使用 React Router 或等价适配层处理集成路由。
6. 每次挂载创建新的 React Query Client，卸载时清理 Query Cache、Zustand 和订阅。
7. 将 Axios baseURL、静态资源地址和路由 basename 改为运行时可配置。

需要重点排查：

- `next/link`、`next/navigation` 的耦合。
- Next `proxy.ts` 与 `next.config.ts` rewrites 的替代路径。
- App Router 页面是否依赖 Server Component、Metadata 或 Next 专属运行时。
- Modal、Drawer、Toast 等挂载到 `document.body` 后的样式与层级。

集成模式不追求 SSR，独立 Next.js 模式继续保留原能力。

## 7. 菜单与路由

### 7.1 菜单原则

- Portal 的集成菜单由 Portal 自己的菜单注册表维护。
- GateX 与 AIStack 独立模式的菜单保持原样。
- 集成模式不读取或展示子应用菜单。
- 菜单可以按业务混排，不按技术栈划分两个入口。
- 初版菜单结构使用静态注册表，用户角色和权限动态过滤；后端继续执行最终权限校验。

菜单注册项至少包含：

```text
label / app / path / requiredPermission / order / icon
```

### 7.2 URL 约定

```text
/                              Portal 首页
/portal/gatex/*                Portal 集成 GateX 页面（三值配置，未设 env 时回退 /app/gatex/*）
/portal/aistack/*              Portal 集成 AIStack 页面（三值配置，未设 env 时回退 /app/aistack/*）

/gatex/                        GateX 独立入口
/token/                        AIStack 原独立入口（按现有部署）

/remotes/aistack/*             AIStack micro 静态产物
/api/v1/*                      GateX API
/aistack-api/v1/*              AIStack API
```

Portal 使用通用 `MicroAppHost`：

- 根据路由选择子应用和内部页面。
- 管理加载、卸载、重试和错误状态。
- 将跨应用跳转统一交给 Portal Router。
- 保证浏览器刷新、深链接和前进后退可用。

## 8. 单端口部署与独立发布

### 8.1 部署链路

```text
                           同一个 443 端口
                                 │
                             Caddy
                                 │
        ┌────────────────────────┼─────────────────────────┐
        │                        │                         │
        ▼                        ▼                         ▼
GateX Go :8080          AIStack micro 静态产物       AIStack Go :8080
        │                        │                         │
Portal + GateX           独立发布、独立更新             AIStack API
GateX micro
GateX API
```

AIStack micro 可由 AIStack 现有服务、Caddy 可读发布目录或对象存储/CDN 提供，但必须通过同域 `/remotes/aistack/*` 暴露，且不放入 GateX Go 镜像。

### 8.2 Go 静态服务调整

现有 Go 服务需要识别 `portal.html`：

```text
/                  → portal.html
/app/*             → portal.html，支持 SPA 深链接
/gatex/*           → 原 GateX index.html
```

兼容要求：

- Portal 文件存在时，根路径进入 Portal。
- Portal 文件不存在时，保留原来的根路径跳转 `/gatex/` 行为。
- 静态资源缺失继续返回 404，不能回退为 SPA HTML。
- 沿用 Go `embed`、HTML 配置注入和静态缓存机制，不新增服务或端口。

### 8.3 发布边界

GateX 发布物：

```text
Portal + GateX standalone + GateX micro
```

AIStack 发布物：

```text
Next standalone + AIStack micro
```

要求：

- Portal 与 GateX 可以同包发布。
- AIStack micro 独立更新时不需要重建或重启 GateX。
- GateX 更新不要求发布 AIStack。
- AIStack remote 地址通过运行时配置提供，不写死在 Portal 构建包中。
- AIStack 发布失败时，Portal 和其他 GateX 菜单仍可使用。

## 9. SSO、身份映射与权限

统一菜单不等于统一用户数据库。禁止在前端保存两个系统的密码，或通过 URL、props 传递长效 Token。

推荐认证链路：

```text
用户登录 Portal
  → 建立 Portal HttpOnly 会话
  → 后端映射 GateX 用户与 AIStack 用户
  → 通过 OIDC/OAuth2 或后端 Token Exchange 获取下游授权
  → 子应用分别访问自己的 API
```

权限分两层：

1. Portal 根据门户权限控制菜单和路由可见性。
2. GateX 与 AIStack 后端继续校验自己的角色、团队范围和数据权限。

必须处理：

- Portal 会话与两个下游会话的创建、刷新和撤销。
- 单个子应用 401 不应意外清除另一个系统的会话。
- Portal 登出时撤销相关会话并清空两个子应用缓存。
- 切换用户后不得保留 React Query、Pinia 或 Zustand 中的上一用户数据。
- Portal 自有存储使用独立命名空间，不与 GateX、AIStack 的 key 混用。

SSO 身份源、账号映射规则和 Token Exchange 的具体承载模块在第 0 步确认；不得为了集成绕过 GateX 现有管理员登录防护。

## 10. API 与运行时配置

同域下不能让两个子应用继续争抢 `/api/v1`：

```text
/api/v1/*         → GateX Backend
/aistack-api/v1/* → AIStack Backend
```

需要调整：

- GateX API baseURL 与认证刷新地址。
- AIStack `services/http.ts` 的 baseURL。
- 登录、刷新、OAuth 回调、SSE 和 WebSocket 路径。
- Caddy 对 `/aistack-api/*` 的 rewrite 与反向代理。

Portal 通过 `/micro-apps.json` 等运行时配置读取：

- 子应用 entry。
- 子应用 API base。
- 路由前缀。
- 可选版本与兼容信息。

缓存原则：HTML 和运行时配置使用 no-cache，带内容 hash 的静态资源使用长期缓存。

## 11. 样式、状态与跨应用通信

重点处理：

- Tailwind preflight 与全局 CSS 冲突。
- CSS 变量、主题 token 和 `dark` 类的作用域。
- Modal、Drawer、Toast 的 body 挂载、z-index 和遮罩。
- GateX、AIStack、Portal 的 storage key 隔离。
- qiankun 样式隔离对第三方组件和懒加载样式的实际效果。

Portal 只通过版本化 props/events 下发：

- 用户摘要。
- 语言与主题。
- 菜单权限摘要。
- 跨应用 `navigate()`。
- 全局通知事件。

不共享 Pinia/Zustand Store、原始密码、长效 Token 或可伪造的管理员角色。

## 12. 分阶段实施计划

### 第 0 步：菜单、路由和认证清单

产出菜单矩阵：集成菜单、所属应用、原页面路由、集成路由、权限、API 和认证要求。

同时确定：

- Portal 是否使用根路径 `/`。
- GateX 独立入口是否继续保留 `/gatex/`。
- Portal 用户到两个后端用户的映射。
- 第一批一个 GateX 页面和一个 AIStack 页面。

验收：菜单归属、URL、权限和账号映射无歧义。

### 第 1 步：GateX 双模式

完成生命周期、basename、publicPath、Layout 切换和卸载清理。

验收：独立行为不变，qiankun 模式无 GateX 菜单，多次挂载无重复监听和状态串用。

### 第 2 步：AIStack micro 构建

完成 `micro.tsx`、路由适配、Provider 复用、API 配置和独立 `micro-dist`。

验收：Next 独立构建不受影响，micro 可挂载和卸载，无 AIStack 菜单，产物与独立版来自同一 commit。

第 1、2 步可并行。

### 第 3 步：Portal 第二入口

完成 `portal.html`、集成 Layout、菜单注册表、通用 `MicroAppHost` 和 Vite 多入口构建。

验收：一个 GateX 菜单项和一个 AIStack 菜单项可在同一内容区切换，只有 Portal 一套菜单，开发时不增加 Portal 端口。

### 第 4 步：Go 单端口静态服务

完成 Portal HTML、SPA fallback、兼容旧根路径行为和静态缓存。

验收：`/`、`/app/*`、`/gatex/*`、静态资源和 API 的响应均正确，无新增服务端口。

### 第 5 步：AIStack 静态发布与 Caddy 分流

完成 `/remotes/aistack/*`、`/aistack-api/*` 和运行时 remote 配置。

验收：AIStack 可独立更新，GateX 无需重新发布；AIStack 故障不影响 Portal 和 GateX 页面。

第 4、5 步可并行。

### 第 6 步：SSO 与权限

实现 Portal 会话、账号映射、Token Exchange、菜单 RBAC、单点登出和缓存清理。

验收：登录、刷新、过期、重新登录、切换用户、登出和越权访问全部通过。

### 第 7 步：样式与跨应用行为

完成样式隔离、主题、语言、弹窗层级、storage 隔离和跨应用跳转。

验收：无双菜单、无样式串扰、无后台轮询泄漏、无错误跨域跳转。

### 第 8 步：分批接入菜单

按业务域推进：仪表盘与用量，Key/模型/推理，团队/工作区，账单/审计，系统管理。

每批均验证独立模式不变、集成模式无子菜单、深链接、权限、API 隔离和卸载清理。

### 第 9 步：发布验收与回滚

完成构建、E2E、独立发布、故障隔离、安全与回滚验证后再扩大流量。

## 13. 最终验证矩阵

| 验证项 | 必须结果 |
|---|---|
| GateX 独立构建和启动 | 与改造前一致 |
| AIStack Next 独立构建和启动 | 与改造前一致 |
| Portal 集成构建 | 无独立端口、无独立 Node 进程 |
| GateX micro | 与独立版同源码、同 commit |
| AIStack micro | 与独立版同源码、同 commit |
| 菜单混排 | 只有 Portal 一套菜单 |
| 深链接、刷新、前进后退 | 正常 |
| 多次 mount/unmount | 无状态、监听、轮询泄漏 |
| SSO 与 RBAC | 不串用户、不越权 |
| AIStack 单独发布 | 不需要重新发布 GateX |
| GateX 单独发布 | 不影响 AIStack |
| 子应用故障 | 不影响 Portal 和其他菜单 |
| 登出和切换用户 | 无缓存及会话泄漏 |
| 其他前端 | 不注册菜单且不对公网暴露 |

## 14. 风险与取舍

1. **Portal 与 GateX 发布耦合**：修改 Portal 菜单需要发布 GateX 前端/镜像，这是为减少工程和端口接受的取舍。
2. **AIStack micro 无 SSR**：管理后台通常可接受，独立 Next.js 模式不受影响。
3. **Next App Router 适配成本**：AIStack 是最大技术风险，必须先完成页面 POC，再批量迁移。
4. **SSO 复杂度**：同域和同端口不会自动统一用户或权限，身份映射仍需后端实现。
5. **构建复杂度**：Vite 多入口、动态 publicPath、懒加载、CSP 和 qiankun 生命周期需要专项验证。
6. **静态资源故障传播**：必须使用局部错误边界、超时和重试，避免单个子应用导致 Portal 白屏。

## 15. POC 完成标准

第一阶段只交付：

- 一个 Portal。
- 一个 GateX 菜单项和一个 AIStack 菜单项。
- 两个页面均来自各自原有业务源码。
- 无 iframe、无双菜单。
- Portal 无新增端口。
- GateX 与 AIStack 均可独立构建和运行。
- AIStack micro 可独立更新。
- 页面刷新、路由切换、卸载和局部错误正常。

POC 通过后，才进入批量菜单接入。
