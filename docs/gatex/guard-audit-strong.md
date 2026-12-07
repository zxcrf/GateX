# 安全审计强管控：部署与容量说明

本文对应 `feat/guard-audit-enhance` 分支的两个提交（PR1 筛选反显 + 审计重构）。
审计表从「30 分钟桶 UPSERT 折叠 + 内容寻址 payload 大表」改为「每请求 1 行纯 INSERT +
统一处置意见 Schema」，完整报文改由请求日志（Elasticsearch）承载。

## 1. 部署顺序是硬约束

**必须先迁移，再滚动发布。** 新代码写入 `decision_json` / `dedup_key` 等列，旧库没有这些列，
先上代码会让 guard 审计写入全量失败。

```
1. 停写（或接受短暂审计缺口）
2. 跑迁移 gatex_0020 + gatex_0021
3. 滚动发布新版本
```

**「短暂审计缺口」的形状要说清**：迁移完成、滚动发布结束之前，旧二进制仍在写这张表，它写出的行
`decision_json = '{}'`、`dedup_key = ''`。这些行**存在，但聚合视图看不见**（聚合只取
`dedup_key <> ''`），详情页会渲染一张空的处置意见卡。这是「隐形行」而不是「缺失行」——
排查时不要因为聚合视图里没有就以为没记录。

`gatex_0020` 与 `gatex_0021` 必须**同批**发布：0020 建列，0021 建索引。只上 0020 会让聚合视图
退化为全表扫描。

### 已经跑过旧 0020~0023 的库

旧迁移文件已被删除并重写，`schema_migrations` 里的 checksum 与新文件不匹配，**实例会拒绝启动**。
两条路：

- **推荐**：删库重建（本分支未上生产，无历史包袱）。
- 保留数据：手工删掉 `schema_migrations` 里 `gatex_0020`~`gatex_0023` 四行，再跑迁移。
  新 0020 的「预发布收敛」段会 DROP 掉 5 个旧列与 `gatex_guard_payloads` 表，并级联带走
  旧唯一索引 `uq_gatex_guard_events_dedup`。

**不要**用 `migrationChecksumCompatibilityRules` 白名单绕过——那是给已发布迁移的兼容用的，
这里应该让 schema 真正收敛。

### 迁移耗时

- `ADD COLUMN ... NOT NULL DEFAULT` 在 PG 11+ 是元数据操作，不重写表。
- `DROP COLUMN` 同样是元数据操作，但持 ACCESS EXCLUSIVE；`gatex_0020` 有
  `SET LOCAL lock_timeout = '5s'`，抢不到锁会整文件回滚并拒绝启动。大表上请在低峰执行。
- `gatex_0021` 的两个索引是 `CREATE INDEX CONCURRENTLY`，不阻塞写入。它们都带
  `WHERE dedup_key <> ''`，而存量行的 `dedup_key` 全是默认空串，所以**索引是空的，构建近乎瞬时**。

## 2. 容量前提

### PostgreSQL

- 每请求 1 行，不再折叠。命中行数随请求数线性增长（重试客户端会放大）。
- `input_excerpt` 上限 1024 字。千万行约 20 GB，亿行约 200 GB（含 TOAST）。
- 保留期默认 90 天（`AuditRetentionDays`）。**发布前请按实际 QPS 估算 90 天行数**，
  必要时下调保留期。
- 放行请求按 `audit_sample_rate` 采样（默认 100，即全量）；命中与拦截**永远记录**，不采样。

### Elasticsearch

- 完整报文只在开启请求日志（`gatex.request_log.enabled`）时可用。
- 请求日志的保留期由「系统设置」页单独配置，与 PG 的 90 天**互不联动**。ES 保留期短于 PG 时，
  老事件的「查看原文」会降级为 PG 摘录——这是设计内行为，页面会标明来源。
- guard 拦截的 403 现在也会落 ES（此前 `capture_errors=false` 时会跳过），ES 写入量会上升。
- `strict_redacted` 策略下**不记录请求体**，ES 只留元数据。

## 3. 双模式行为

| | 开启 ES（`es_full`） | 未开启 ES（`pg_fallback`） |
|---|---|---|
| 列表 | PG 索引 | PG 索引 |
| 处置意见 | `decision_json` | `decision_json` |
| 命中明细 | `hits_json` | `hits_json` |
| 原文 | ES 完整报文 + 字段级 `<mark>` 高亮 | PG 摘录（≤1024 字），**无高亮** |
| 完整报文 JSON | 可查看 / 下载 | 按钮置灰 |
| 查阅留痕 | 写 `audit_logs` | 写 `audit_logs` |

**「完整强审计」= 必须开启 ES。** 未开启时是「基础兜底模式」，页面顶部状态条会如实提示。

### 高亮的适用条件

字段级高亮只在**存储的报文是遮挡前原文**时可用：

- `raw_excerpt`：总是存遮挡前原文 → 可高亮。
- `masked_context`：存遮挡后报文；本次请求**未发生遮挡**时可高亮，发生过遮挡则降级为摘录。
- `strict_redacted`：不存报文 → 降级为摘录。

原因是 hits 里的 `offset` 是遮挡前文本的字节偏移，遮挡会改变片段长度，按旧偏移切遮挡后文本
会落到错误字节。

## 4. 查阅留痕

`POST /guard/events/:id/reveal` 与 `GET /guard/events/:id/body` 都**先写 `audit_logs`**，
写失败返回 503 且不下发任何原文/报文。审计条目 `Extra.outcome = "attempt"` 标明这是「尝试」，
因为审计写入成功后请求仍可能因无报文而被拒。

在「审计日志」页按 action 检索：

- `gatex.guard.event.reveal`
- `gatex.guard.event.body.read`

## 5. 运维注意

- **聚合视图的索引依赖可见性映射**：`Index Only Scan` 需要 all-visible 位。autovacuum 正常运行时
  无需干预；若表刚批量导入且未 VACUUM，计划会退化为 Seq Scan。实测 20 万行 / 2500 组：
  VACUUM 后 20–22ms，未 VACUUM 时走 Seq Scan。
  仓库里的 EXPLAIN 用例**自己会跑 `VACUUM (ANALYZE)`**，所以它防的是「查询形状回归」，
  **不能**证明生产环境的计划——可见性映射这一层只能靠运维保证。
- **聚合视图时间窗 ≤7 天**，明细视图 ≤93 天。超限返回 400 `GATEX_GUARD_INVALID_INPUT`。
- **审计队列满时丢弃并计数**（`Stats.DroppedGuard` 单独统计携带 guard 裁决的丢弃），不阻塞网关。
  该计数器非零即表示合规行有丢失，应告警。
- **批量写入是全有全无**：一批 100 行（`audit_worker.go` 的 `defaultAuditBatchSize`），
  `flush` 失败整批丢弃且不重试。两个 CHECK 是 `NOT VALID`——对新行照常校验。将来新增第 4 种
  `excerpt_mode` 而忘了同步 CHECK，含该值的每一批 100 行会**静默全丢**。`Stats().failed`
  必须接告警。
- 策略/规则版本变更会改变 `dedup_key`，聚合视图会重新分组。页面已注明。

## 6. 已知问题

| # | 项 | 影响 |
|---|---|---|
| 1 | 前端 7 天窗按本地 23:59:59.999 转 UTC，后端按 7×24h 硬比 | 夏令时回拨那周可能前端放行、后端 400 |
| 2 | `ListEventGroups` 未复用 `ListEvents` 的 `user_ids` 上限防御 | handler 已封顶，不构成漏洞 |
| 3 | `RevealField.Expired` 恒 false | 前端 `allFieldsExpired` 是防御性死分支 |
| 4 | 聚合查询 `COUNT(DISTINCT dedup_key)` 把窗口扫第二遍 | 高流量下 total 计数可能成为瓶颈，可复用同一 CTE |
| 5 | moderation 路径的行没有 `field_path` | `hit_field_count` 恒 0 |
| 6 | `indexIsInvalid` 硬编码 `public` schema | 非 public schema 下无效索引恢复静默失效（既有模式） |
| 7 | 批量写入无逐行降级 | 单行违反 CHECK 会带走整批 100 行（见 §5） |
