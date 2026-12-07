# 内容合规词表与 L1–L7 数据密级解耦

`content_*` 分类（涉政 / 色情 / 暴恐 / 违禁 / 辱骂 / 广告 / 其他）与 `prompt_injection`
原本按 L5 / L4 / L3 导入，和 `pii` / `secret` 这些企业数据定密类混在同一套密级里。
本次把两类规则彻底分开。

## 1. 为什么

**概念错位。** L1–L7 是**企业数据**的密级：它回答「本公司的数据流出边界会造成多大损害」。
一条辱骂词、一个公众人物的名字，不是本公司的商业秘密，给它评 L5 没有意义。

**路由副作用（更严重）。** 规则动作可以调成 `warn` 或 `shadow`，但事件的 `data_level`
是从规则复制的，所以事件仍然带着 L5 到达策略层。而 ≥ L4 正是 `hard_filter` 内网合规路由的
触发条件——运维只想对一句脏话告警，却把整个请求挪到了内网模型上。

## 2. 改了什么

| 层 | 改动 |
|---|---|
| 迁移 | `gatex_0022_guard_content_rules_level.sql`：内容合规类规则 `data_level` 收敛到 1 |
| 写入 | `normalizeRule` 对内容合规分类强制 `data_level = 1`（唯一写路径收口） |
| 词表工具 | 9 个内容分类的默认密级改为 1；`DataLevel()` 恒返回 1 |
| 管理台 | 密级列显示 `—`；编辑/导入时隐藏密级下拉；支持按分类一键启停 |
| 文档 | `deploy/lexicon/README.md` §3.5 表格同步 |

**边界**：内容合规类 = `category` 以 `content_` 开头，或等于 `prompt_injection`。
数据定密类（`pii` / `secret` / `classified` / `infra` / `general` 及客户自定义业务分类）
**完全不受影响**——密级、编辑、合规路由行为一律不变。

## 3. 唯一的行为变化：色情词表不再走内网路由

这是本次改动**唯一**会改变实际处置结果的地方。**已确认接受**（见本节末）。

| 分类 | 原密级 | 原处置 | 现密级 | 现处置 |
|---|---|---|---|---|
| `content_porn` | L4 | `mask` + **`hard_filter` 内网路由** | L1 | `mask`，**发往公网模型** |
| `content_illegal` / `content_politics` / `content_violence` | L5 | `block` | L1 | `block`（不变） |
| `prompt_injection` | L5 | `block` | L1 | `block`（不变） |
| `content_abuse*` / `content_ad` / `content_other` | L3 | `warn` / `mask` | L1 | 不变 |

原因：`hard_filter` 的触发条件是 `data_level ≥ 4`。涉政/暴恐/违禁/注入的严重度是 5，
本来就高于 `hard_filter` 的 4，所以它们一直是 `block`，密级降下来不改变结果。
**只有色情**是 `mask` + L4，降级后不再触发内网路由——命中词被遮挡成 `***`，
但请求本身会发往用户选择的公网模型。

**决策：接受现状。** 理由：

- 这本来就是解耦的正确语义——涉黄词不是企业机密数据，命中后已原地遮挡成 `***`，
  没有必要继续占用昂贵的内网机密模型；
- 若某个客户希望色情内容直接拒绝，把该规则的 `action` 改成 `block` 即可，
  不需要靠 L4 内网路由来曲线拦截。

因此不提供「保留 L4」的开关：那会让同一个分类在不同部署里有两套语义，
而 `block` 已经能表达「拒绝」这个意图。

## 4. 部署

**迁移在服务启动时自动执行，不需要重新发布快照。** runtime 直接从 `gatex_guard_rules`
读规则，迁移一提交，下一次 reload 就生效。

但控制台会显示「有未发布改动」——因为草稿（`gatex_guard_rules`）与当前 active snapshot
的 checksum 不再一致。这是提示，不是故障；点一次「发布生效」即可消除。

**上线前先跑这条查询**，确认没有漏网的行：

```sql
SELECT rule_type, count(*)
  FROM gatex_guard_rules
 WHERE (category LIKE 'content\_%' ESCAPE '\' OR category = 'prompt_injection')
   AND data_level <> 1
 GROUP BY 1;
```

期望结果：空。迁移覆盖**所有** `rule_type`——内容合规是分类的属性，不是规则类型的属性，
一条匹配涉政短语的 regex 规则同样不该有企业密级。

**迁移不写 `updated_at`。** 规则列表按 `updated_at DESC, id DESC` 排序，如果迁移把 2.7 万行
的时间戳刷成同一个值，整个词表会压到列表顶部，埋掉运维最近的手工编辑。

## 5. 按分类启停

`PUT /api/v1/gatex/admin/guard/rules/category-status`，body `{category, enabled}`，
返回 `{category, enabled, updated}`。

- 只改**草稿**的 `enabled`，不触发发布；管理员仍需点「发布生效」才对网关生效。
- 写 `updated_by`，所以「谁停用了整个涉政词表」在库里查得到。
- `version` 递增，与单条编辑的乐观锁口径一致。

## 6. 已知问题

| # | 项 | 影响 |
|---|---|---|
| 1 | 前端 `RULE_CATEGORIES` 缺 `content_abuse` / `content_abuse_en` / `content_ad` / `content_other` | 弹窗快捷按钮选不到这四类，但导入的规则能正常显示与筛选 |
| 2 | 前端 `RULE_FILTER_CATEGORIES` 缺全部 `content_*` | 列表筛选器选不到内容合规分类（既有问题） |
| 3 | 词表工具 `categorySpec.RiskRank` 与 `build.go` 的 `categoryRiskRank` 对 `content_other` 口径不一致（3 vs 4） | 跨源去重优先级，既有问题，与密级无关 |
| 4 | 从内容合规分类改回 `pii` 时，密级下拉沿用 1 | 可能存出一条 L1 的 `pii` 规则；下拉可见，但容易忽略 |
| 5 | `standard-v1` 归档包仍是旧密级 | 新密级从 `standard-v2` 起生效；存量库靠 `gatex_0022` 收敛 |
