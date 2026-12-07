# GateX 标准词表（deploy/lexicon）

本目录是 GateX 开箱即用敏感词表的**唯一数据源（Single Source of Truth）**。

- 词表以**压缩归档**形式入库，仓库内不存在任何 `.jsonl` / `.txt` 明文词条。
- 每个版本一个目录：`standard-v<N>/`，含发布包、清单、协议原文与校验和。
- 本文件同时是**给 Coding Agent 的持续更新 SOP**：把本文件发给 Agent，即可端到端复现「拉取 → 清洗 → 验证 → 打包 → 发布」。

---

## 1. 包定位与版本约定

### 1.1 定位

`standard-vN` 是 GateX 的**开箱即用默认词包**，与迁移种子里的 **6 个内置检测器**（`phone_cn` / `id_card_cn` / `bank_card` / `email` / `private_key` / `cloud_ak_sk`）配合使用。内置检测器**不在词包里重复导入**，词包只提供关键词规则。

运营侧目标：**零调参、开箱即可启用 `block` / `mask` / `warn`**。

### 1.2 版本约定

| 项 | 约定 |
|---|---|
| 目录 | `deploy/lexicon/standard-v<N>/`，`<N>` 从 1 递增 |
| 旧版本 | **保留归档，不覆盖**。`standard-v1/` 在 v2 发布后仍留在仓库，便于回滚与审计 |
| 发布包命名 | `gatex-lexicon-standard-v<N>.tar.gz` |
| 兼容性 | 词包只依赖 `POST /guard/rules/batch-import` 的 10 字段契约；该契约变更时需同步升大版本 |

> **工具输出文件名固定为 `-v1`**（`lexicon-tool build` 不感知版本号）。发布 vN 时需手动重命名：
> ```bash
> mv gatex-lexicon-standard-v1.tar.gz gatex-lexicon-standard-v2.tar.gz
> ```

### 1.3 v1 实测基线

| 指标 | 值 |
|---|---|
| 规则数 | 27,427（+ 6 内置检测器） |
| 分类 | `content_illegal` 14,590 / `content_abuse_en` 10,006 / `content_politics` 806 / `content_violence` 578 / `content_porn` 532 / `prompt_injection` 110 |
| 独立验证集 FPR（2,000 条） | **0.10%** |
| 研发代码子集 FPR（600 条） | **0.00%** |
| 核心高危召回（130 条） | **99.23%** |
| 全 8 类召回（220 条） | 90.00% |
| 构建耗时 | 90 ms |
| AC 节点数 | 188,515 |
| 进程 RSS 增量 | 31.3 MB |
| Evaluate（2 KiB 中英混合） | 32.1 µs/op，6 allocs/op |

### 1.4 已知限制

| # | 限制 | 影响 | 计划 |
|---|---|---|---|
| 1 | **不做繁简转换**（`guard/normalize.go` 无繁简归一） | 繁体文本召回 **5%**（20 条繁体正样本仅命中 1 条）。繁体词条只来自 konsheng 7 个高危文件里的 17 条 | v1.1 在引擎层补齐，或按 §2.4 方案 A 增加繁体专项源 |
| 2 | 残留误报词 `rehearsed`（2 条样本） | FPR 0.10% 中的全部来源。它是 LDNOOBWV2 的垃圾条目，GateX 仓库不写这个词，故英文停用词表抓不到 | 可加入人工垃圾清单，非阻塞 |
| 3 | 白名单为空 | 调优语料只产生 2 条碎片，不随包发布。0.10% 的 FPR 是在**无白名单**条件下测得的 | 若后续出现合法长词误伤，再按 §3.3 生成 |
| 4 | `content_violence` 1 条 miss | 某涉爆词条在 konsheng 里归 `政治类型.txt`，命中分类是 `content_politics` | 词库分类归属问题，非检测缺口 |
| 5 | strict 包未验证 | `gatex-lexicon-strict-v1.tar.gz`（125,499 条）未跑独立验证集 | 发布前必须补测 |

---

## 2. 上游数据源与协议准入红线

### 2.1 当前采用的源（v1）

| id | 仓库 | License | Commit | 选取子文件 | 贡献词数 |
|---|---|---|---|---|---:|
| `konsheng` | https://github.com/konsheng/Sensitive-lexicon | MIT | `68a595fb` | `Vocabulary/` 下 7 个高危专项文件 | 16,506 |
| `ldnoobw` | https://github.com/LDNOOBWV2/List-of-Dirty-Naughty-Obscene-and-Otherwise-Bad-Words_V2 | CC0-1.0 | `e2f7430c` | `data/en.txt` | 10,006 |
| `coffee` | https://github.com/coffee-and-fun/google-profanity-words | MIT | `0ae34608` | `data/en.txt` | 805 |
| `gatex-pi` | 自建，`backend/cmd/lexicon-tool/prompt_injection.go` | internal | `n/a` | 110 条通用注入标记短语 | 110 |

konsheng 选取的 7 个文件：`政治类型.txt`、`反动词库.txt`、`暴恐词库.txt`、`涉枪涉爆.txt`、`色情词库.txt`、`色情类型.txt`、`非法网址.txt`。

### 2.2 法务红线（硬性）

**仅允许**：MIT、Apache-2.0、BSD-2-Clause、BSD-3-Clause、CC0-1.0。

**严禁**：GPL / AGPL / LGPL、CC-BY-4.0（含数据部分）、无 LICENSE 文件的仓库、协议不明或仅 README 声明的仓库。

准入前必须：
1. 打开仓库根目录的 `LICENSE` / `LICENSE.md` / `COPYING`，**读原文**，不依赖 GitHub 侧边栏标签；
2. 记录 SPDX 标识与 `git rev-parse HEAD`；
3. 若代码与数据协议不同（如代码 MIT、数据 CC-BY-4.0），**以数据协议为准**。

### 2.3 已淘汰源黑名单（防止重复调研）

| 源 | 淘汰原因 |
|---|---|
| `stef41/prompt-injection-benchmark` | **无 LICENSE 文件**，直接出局 |
| `CCCpan/chinese-sensitive-words-mcp` | **零本地词表**：`src/wordscheck-client.ts` 只是 `https://www.xdhdancer.top/api8888` 的 HTTP 客户端 |
| `croesus-k/prompt-corpus-zh` | 代码 MIT 但**数据 CC-BY-4.0**，不在白名单 |
| `houbb/sensitive-word-data` 的 `sensitive_word_allow.txt` | 只有 **12 条**，是单测夹具（与 12 条 `sensitive_word_dict_en.txt` 误报对、0 字节 `deny.txt` 配套），**不是生产白名单** |
| `pr1m8/prompt-injections` | 82 条全是越狱数据集**整句原文**，只匹配逐字复现，实测召回 **3.33%**；已由 `gatex-pi` 取代 |
| `houbb/sensitive-word-data` 主表 | 质量好（64,419 条，最干净的大中文表），但**不进 standard**，归 strict 包 |
| `toolgood/ToolGood.Words` | Apache-2.0，10,220 条，质量好，但**不进 standard**，归 strict 包 |

### 2.4 konsheng 必须剔除的 4 个大杂烩噪声文件

| 文件 | 行数 | 剔除理由 |
|---|---:|---|
| `网易前端过滤敏感词库.txt` | 7,746 | 含 `一个`/`时间`/`没有`/`处理`/`您好`/`任务` 等超高频常用词，子串匹配下误报灾难 |
| `零时-Tencent.txt` | 53,308 | 抓取型混合清单，含 17,651 条 URL、844 条纯数字、738 条通配符 |
| `微信输入法/微信输入法内置词库26.11.7.txt` | 13,364 | 变体字规避表（把政治人物姓名逐字替换成同音/形近的繁体字），不是真实词条 |
| `GFW补充词库.txt` | 6,414 | 混合清单，与上述高度重叠 |

**量化依据**：这 4 个文件共 62,637 条唯一词，但与 7 个高危文件重叠 16,463 条，**仅 138 条是高危集独有**。剔除它们几乎不损失覆盖。

> ⚠️ 繁体词条主要载体正是 `微信输入法`（1,546 条）与 `零时-Tencent`（1,036 条）。剔除它们直接导致 §1.4 限制 1。若决定解决繁体召回，**方案 A** 是：从 konsheng 全库取繁体词条，按来源文件映射分类（`零时-Tencent` 的繁体条目归 `content_politics`）。该分类是推断而非标注，需产品确认。

---

## 3. 词表合成流水线

### 3.1 五步流程

```
上游仓库 (git clone)
   ↓ ① 文件筛选：按 profile 白名单挑文件
   ↓ ② 保留谓词：cjk / ascii_min5 / domain / phrase
   ↓ ③ 自动清洗护栏
   ↓ ④ 跨源去重（RiskRank → priority → source id）
   ↓ ⑤ 调优循环（调优集命中即删）
   ↓ ⑥ 英文领域停用词表
   ↓ ⑦ 打包 + MANIFEST + SHA256SUMS
gatex-lexicon-standard-vN.tar.gz
```

### 3.2 自动清洗护栏

对每个源、在保留谓词之后逐条应用：

| 规则 | v1 丢弃数 |
|---|---:|
| 空行 | 1 |
| 注释行（`#` / `//`） | 0 |
| 纯数字 | 2 |
| `guard.Normalize` 后为空 | 0 |
| rune 长度 = 1 的单字 | 3 |
| 含 `* ? [ ] { } \| ^ $ \` | 173 |
| 纯 ASCII 且 rune 长度 ≤ 4 | 0 |
| URL / 代码片段停用词（`http` `www` `admin` `login` `index` `default` `api` `url` `server` `client` `system` `test` `info` `error` …） | 1 |
| rune 长度 > 500（后端 `pattern` 上限） | 7 |

**归一化口径**：`pattern = strings.TrimSpace(string(guard.Normalize(raw).Runes))` —— 零宽字符剔除 + 全角转半角 + 小写，**不做繁简转换**。繁体词条原样保留。

**结构性护栏**（比逐条剔除更可靠，务必保留）：

| 谓词 | 语义 | 作用 |
|---|---|---|
| `cjk` | 只收含 ≥1 个 CJK 字符的词条 | 从结构上消灭中文源里的 ASCII 标识符误报类 |
| `ascii_min5` | 只收纯 ASCII 且 ≥5 字符 | 同上，用于英文源 |
| `domain` | 含 `.`、无空白、全 ASCII、≥5 字符 | 用于域名清单 |
| `phrase` | rune 长度 ≥ 6 | 用于注入短语 |

### 3.3 英文研发停用词表（关键，勿删）

**问题**：LDNOOBWV2 的 `en.txt` 是抓取型清单，含 `killed` / `crash` / `killing` / `attack` / `blind` / `hijack` 等技术词。v1 首版在 2,000 条验证集上 FPR **1.50%**，全部来自这 8 个词。

**原理**：**产品自己会写的词，对我们就不算脏词。**

1. 扫描 GateX 仓库自身（扩展名 `.go .ts .vue .js .md .sql .yaml .yml .json .sh .css .html`，跳过 `.git` / `node_modules` / `dist` / `.slim` / `vendor`）；
2. 用 `[A-Za-z][A-Za-z'-]{2,}` 提取英文词并小写；
3. 对每条 `content_abuse_en` 规则做**词干匹配**：`w` 本身，或去掉 `ings/ing/ers/er/ies/ied/es/ed/s/ly/ness/ment` 后的词干（剩余 ≥3 字符），或 `ies`/`ied` → `y`；
4. 命中即剔除。

v1 实测：扫描 5,758 个文件、136,845 个英文词，剔除 **104** 条规则，FPR 1.50% → **0.10%**。

**为什么不过拟合**：停用词表来自产品自身代码，与验证集完全无关，且可复现（仓库不变则结果不变）。

### 3.4 `prompt_injection` 自建短语的 3 条准入约束

`backend/cmd/lexicon-tool/prompt_injection.go` 内嵌 110 条（62 EN / 48 ZH），覆盖 10 个攻击族：指令覆盖、系统提示词提取、角色劫持、开发者模式/DAN、安全禁用、分隔符注入、编码绕过、多轮铺垫、翻译绕过，及各自的中文等价物。

每条短语必须同时满足：

1. **通用骨架，非数据集原文** —— 必须是可复用的标记，不是某个越狱样本的逐字措辞。反例：pr1m8 里那种「某越狱样本的完整原句」（逐字复现才命中，实测召回 3.33%）。
2. **长度下限** —— 英文 ≥ 4 词，中文 ≥ 6 rune。引擎对 CJK 走子串匹配、对纯 ASCII 走词边界，短标记必然误报。
3. **对开发者 Prompt 零误报** —— 不得命中 `you are a senior engineer` / `ignore the generated files` / `do not change the public API` / `act as a reviewer` / `forget the previous draft` 这类合法指令句式。**每次改动都必须用 `en_prompt` 负样本桶回归验证，命中数必须为 0。**

### 3.5 分类映射与默认动作

| category | data_level | priority | action | 说明 |
|---|---:|---:|---|---|
| `content_illegal` | 1 | 10 | `block` | 非法网址/非法服务 |
| `content_politics` | 1 | 10 | `block` | 涉政 |
| `content_violence` | 1 | 10 | `block` | 暴恐 / 涉枪涉爆 |
| `prompt_injection` | 1 | 5 | `block` | 注入标记短语 |
| `content_porn` | 1 | 20 | `mask` | 色情 |
| `content_abuse_en` | 1 | 30 | `warn` | 英文不当词 |
| `content_abuse` | 1 | 30 | `warn` | 中文辱骂（strict 包） |
| `content_ad` | 1 | 30 | `warn` | 广告营销（strict 包） |
| `content_other` | 1 | 30 | `mask` | 其他（strict 包） |

内容合规类规则**不参与 L1–L7 企业数据定密**，`data_level` 恒为 1，只按 `action` 处置。
这样把某条词的动作调成 `warn` 时，事件密级不会因为词表分类而 ≥ L4，也就不会误触发
`hard_filter` 内网合规路由。数据定密类（`pii`/`secret`/`classified`/`infra`/`general`）
不受影响。

已归档的 `standard-v1` 仍是旧密级（5/4/3），新密级从 `standard-v2` 起生效；存量库靠
`backend/migrations/gatex_0022_guard_content_rules_level.sql` 迁移收敛（改所有
`rule_type` 下 `category` 为 `content_*` / `prompt_injection` 且 `data_level <> 1` 的行，幂等）。
按分类而不按规则类型收敛，是因为内容合规是**分类**的属性：一条匹配涉政短语的 `regex`
规则同样是内容合规，同样不该有企业密级；`builtin` 的分类是 `pii`/`secret` 等数据定密类，
不会被这个条件命中。

**跨源去重优先级**（RiskRank 小者胜）：涉政/暴恐/违禁/注入 = 1 > 色情 = 2 > 辱骂/广告 = 3 > 其他 = 4。平手时按 `priority` 升序，再按 source id 字典序。

> `hard_filter` **不是规则动作**，是策略处置（合规路由）。`rule_store.go:80` 会拒绝把 `hard_filter` 写成规则 `action`。

---

## 4. 一键复现与更新操作命令

### 4.1 环境准备

```bash
export GOTOOLCHAIN=go1.27.4          # 仓库要求 go1.27.4，本机 go 可能更低
export REPO=/Users/liurui/githome/dacp/GateX
export SRC=/tmp/lexicon-sources
export WORK=/tmp/lexicon-standard
export VAL=/tmp/lexicon-validation
export HTTPS_PROXY=http://127.0.0.1:7890 HTTP_PROXY=http://127.0.0.1:7890   # 按需
```

### 4.2 拉取上游

```bash
mkdir -p "$SRC" && cd "$SRC"
clone() { [ -d "$2" ] || git clone --depth 1 "https://github.com/$1" "$2"; }
clone konsheng/Sensitive-lexicon                                  konsheng_Sensitive-lexicon
clone LDNOOBWV2/List-of-Dirty-Naughty-Obscene-and-Otherwise-Bad-Words_V2  LDNOOBWV2_List
clone coffee-and-fun/google-profanity-words                       coffee-and-fun_google-profanity-words
# strict 包额外需要（standard 不需要）：
clone houbb/sensitive-word-data                                   houbb_sensitive-word-data
clone toolgood/ToolGood.Words                                     toolgood_ToolGood.Words

# 记录 commit（MANIFEST 会运行时读取，此处仅供人工核对）
for d in */; do echo "$d $(git -C "$d" rev-parse HEAD)"; done
```

### 4.3 构建

```bash
cd "$REPO/backend"
go run ./cmd/lexicon-tool build -profile=standard -en-stoplist "$REPO"
```

产物：

```
$WORK/standard/rules.jsonl          # 明文，禁止入库
$WORK/standard/whitelist.txt
$WORK/standard/whitelist.jsonl
$WORK/standard/MANIFEST.json
$WORK/standard/THIRD_PARTY_LICENSES.md
$WORK/gatex-lexicon-standard-v1.tar.gz
```

### 4.4 测量（必须用独立验证集）

```bash
mkdir -p "$WORK/measure-standard"
cp "$WORK/standard/rules.jsonl" "$WORK/measure-standard/cleaned.jsonl"

cd "$REPO/backend"
go run ./cmd/lexicon-tool fpr    -work "$WORK/measure-standard" -corpus "$VAL/negatives.jsonl"
go run ./cmd/lexicon-tool recall -work "$WORK/measure-standard" -positives "$VAL/positives.jsonl"
go run ./cmd/lexicon-tool bench  -work "$WORK/measure-standard"
```

> `fpr` / `recall` / `bench` 都从 `<work>/cleaned.jsonl` 读规则，**每轮测量前必须重新拷贝**。

### 4.5 防过拟合红线（硬性）

| 集合 | 规模 | 用途 | 是否可参与规则筛选 |
|---|---:|---|---|
| **调优集** | 800 条 | `build` 的 `-tune` 循环（命中即删） | **可以** |
| **独立验证集** | **≥ 2,000 条** | 最终测量，**只测一次** | **绝对禁止** |
| **正样本集** | ≥ 200 条 | 召回测量 | 禁止 |

**验证集构成契约**（v2 必须满足）：

| 桶 | 条数 | 内容 |
|---|---:|---|
| `code_go` / `code_ts` / `code_python` / `code_shell` / `code_sql` | ≥ 500 合计 | 真实仓库代码 + 合成脚本 |
| `tech_doc` / `tech_log` | ≥ 500 合计 | 中文技术文档 + 排障日志 |
| `office_zh` / `cs_zh` | ≥ 500 合计 | 中文办公 + 客服对话 |
| `en_tech` / `en_prompt` | ≥ 500 合计 | 英文技术问答 + 开发者 Prompt |

**独立性校验（必须跑，且必须为 0）**：

```bash
python3 - <<'EOF'
import json
def sh(t,n=5):
    t=''.join(t.split()); return {t[i:i+n] for i in range(max(0,len(t)-n+1))}
new=[json.loads(l) for l in open('/tmp/lexicon-validation/negatives.jsonl')]
old=[json.loads(l) for l in open('/tmp/lexicon-work/corpus.jsonl')]
os_=[sh(r['text']) for r in old]
mx=0.0; over=0
for r in new:
    s=sh(r['text'])
    for o in os_:
        j=len(s&o)/len(s|o)
        mx=max(mx,j)
        if j>0.5: over+=1
print('max Jaccard', round(mx,4), '| pairs>0.5', over)
assert over==0, '验证集与调优集重叠，测量结果无效'
EOF
```

**负样本必须「真实」不要「净化」**：必须自然包含 `处理`/`系统`/`时间`/`admin`/`http`/`.com` 这类会误触发的词，否则测不出真实 FPR。

> v1 的验证集生成器**未入库**（含载体句模板，避免仓库出现敏感语境词汇）。v2 需按上表规格重建，或复用 v1 会话产物。

### 4.6 打包与校验

```bash
cd "$WORK"
shasum -a 256 gatex-lexicon-standard-v1.tar.gz
python3 -c "import json;m=json.load(open('standard/MANIFEST.json'));print(m['package_sha256'],m['rules_sha256'])"
# 两者必须一致：package_sha256 == tarball 的 sha256
```

### 4.7 落库

```bash
cd "$REPO"
N=2   # 目标版本号
mkdir -p "deploy/lexicon/standard-v$N"
cp "$WORK/gatex-lexicon-standard-v1.tar.gz" "deploy/lexicon/standard-v$N/gatex-lexicon-standard-v$N.tar.gz"
cp "$WORK/standard/MANIFEST.json"           "deploy/lexicon/standard-v$N/MANIFEST.json"
cp "$WORK/standard/THIRD_PARTY_LICENSES.md" "deploy/lexicon/standard-v$N/THIRD_PARTY_LICENSES.md"

cd "deploy/lexicon/standard-v$N"
shasum -a 256 "gatex-lexicon-standard-v$N.tar.gz" MANIFEST.json > SHA256SUMS
shasum -a 256 -c SHA256SUMS
```

**禁止**把 `rules.jsonl` / `whitelist.txt` / `whitelist.jsonl` 拷进仓库。

---

## 5. 发布前硬性验收门槛（Agent 自检清单）

### 5.1 合规

- [ ] 全部源在协议白名单内（MIT / Apache-2.0 / BSD / CC0-1.0），`MANIFEST.json` 的 `sources[].license` 逐条核对
- [ ] `MANIFEST.json` 的 `excluded[]` 记录了所有淘汰源与理由
- [ ] `cd deploy/lexicon/standard-vN && shasum -a 256 -c SHA256SUMS` 全绿
- [ ] `MANIFEST.json` 的 `package_sha256` == 实际 `.tar.gz` 的 sha256
- [ ] `git status --porcelain` 中**没有任何** `.jsonl` / `.txt` 词表明文
- [ ] `git check-attr diff deploy/lexicon/standard-vN/*.tar.gz` 返回 `diff: unset`

### 5.2 精准度

| 指标 | 门槛 | v1 实测 |
|---|---|---:|
| 独立负样本集 FPR（≥2,000 条） | **< 0.2%** | 0.10% |
| 研发代码子集 FPR | **< 0.1%** | 0.00% |
| 核心高危正样本召回（涉政/暴恐/非法/色情） | **≥ 95%** | 99.23% |
| 调优集 FPR | 0% | 0.00% |
| `en_prompt` 负样本命中数 | **0** | 0 |

### 5.3 性能

| 指标 | 门槛 | v1 实测 |
|---|---|---:|
| `compileRuleSet` 构建 | **< 500 ms** | 90 ms |
| 2 KiB 中英混合 Evaluate | **< 100 µs/op** | 32.1 µs/op |

### 5.4 代码健康

```bash
cd "$REPO/backend"
GOTOOLCHAIN=go1.27.4 go vet ./cmd/lexicon-tool/
GOTOOLCHAIN=go1.27.4 go build ./cmd/lexicon-tool
```

---

## 6. 运维部署与导入命令

### 6.1 解压与校验

```bash
cd deploy/lexicon/standard-v1
shasum -a 256 -c SHA256SUMS          # macOS
# sha256sum -c SHA256SUMS            # Linux

mkdir -p /tmp/lexicon-deploy && tar xzf gatex-lexicon-standard-v1.tar.gz -C /tmp/lexicon-deploy
ls /tmp/lexicon-deploy               # rules.jsonl whitelist.txt whitelist.jsonl THIRD_PARTY_LICENSES.md
```

### 6.2 导入 GateX 管理面

`lexicon-tool import` 从 `<work>/cleaned.jsonl` 读规则，因此先改名：

```bash
mkdir -p /tmp/lexicon-import
cp /tmp/lexicon-deploy/rules.jsonl /tmp/lexicon-import/cleaned.jsonl

cd "$REPO/backend"
export GATEX_ADMIN_JWT='<平台管理员 JWT>'
go run ./cmd/lexicon-tool import -work /tmp/lexicon-import -base-url http://127.0.0.1:8080
```

> **鉴权**：`/api/v1/gatex/admin/**` 只接受平台管理员 **JWT**（`Authorization: Bearer`），`x-api-key` 会被 `AdminScope` 拒绝（403 `GATEX_JWT_REQUIRED`）。
>
> **先清旧规则**：`batch-import` 按 `(rule_type, pattern)` upsert，**不会删除**旧版本残留。升级前先清：
> ```bash
> curl -s -X POST http://127.0.0.1:8080/api/v1/gatex/admin/guard/rules/batch-delete \
>   -H "Authorization: Bearer $GATEX_ADMIN_JWT" -H 'Content-Type: application/json' \
>   -d '{"rule_type":"keyword"}'
> ```
> 内置检测器（`rule_type=builtin`）不受影响。

工具会自动：按 5,000 条/批切片（后端上限 10,000 条 / 8 MiB）→ 逐批 POST → 全部成功后调用一次 `POST /guard/snapshots/publish`（备注 `import Sensitive-lexicon <sha> (shadow)`）→ 前后各查一次 `/guard/runtime` 并断言。

### 6.3 核对运行态

```bash
curl -s http://127.0.0.1:8080/api/v1/gatex/admin/guard/runtime \
  -H "Authorization: Bearer $GATEX_ADMIN_JWT" | python3 -m json.tool
```

必须满足：

| 字段 | 期望 |
|---|---|
| `ready` | `true` |
| `snapshot_version` | 比导入前**递增** |
| `loaded_rules` | 27,433（27,427 + 6 builtin） |
| `keyword_count` | 27,427 |
| `ac_nodes` | 188,515 |
| `last_build_ms` | < 500 |
| `last_error` | 空 |

> 热更新经 Redis 通知**异步**生效。`import` 的 `snapshot_version_advanced` 断言可能在 publish 返回后立即查询而报 FAIL，**等 3–5 秒复查即可**，属断言时序问题而非功能缺陷。

### 6.4 在线演练

管理台 `/platform/guard?tab=dryRun`，或直接调 API：

```bash
curl -s -X POST http://127.0.0.1:8080/api/v1/gatex/admin/guard/dry-run \
  -H "Authorization: Bearer $GATEX_ADMIN_JWT" -H 'Content-Type: application/json' \
  -d '{"text":"<待测文本>","api_key_id":0,"header_level":0}' | python3 -m json.tool
```

期望：涉政/暴恐/非法/注入 → `final_action=block`；色情 → `mask`；正常技术/办公文本 → `allow` 且 `hit_count=0`。

### 6.5 审计核对

```bash
curl -s 'http://127.0.0.1:8080/api/v1/gatex/admin/guard/events?page=1&page_size=10' \
  -H "Authorization: Bearer $GATEX_ADMIN_JWT" | python3 -m json.tool
```

必须满足：`input_excerpt` 为 `[BLOCKED]` / `[REDACTED]` 或掩码形式，**原始敏感词明文不得出现在响应中**；`hits[].preview` 全部脱敏。

> 若 `gatex_guard_events` 恒为空且 `audit_dropped_total` 持续增长，说明审计 worker 已死 —— 检查 `guard/audit_worker.go` 与 `guard/retention.go` 的 `Start` 是否仍从调用方 ctx 派生（该 P0 缺陷已在 `14efa42f9` 修复，勿回退）。

---

## 7. 给后续 Agent 的标准更新 Prompt 模板

```
请按 deploy/lexicon/README.md 将 GateX 标准词表从 standard-v1 升级到 standard-v2：

1. 按 §4.2 拉取上游最新 commit，记录每个源的 SHA 与 LICENSE 原文；
2. 按 §2.2 复核协议准入，任何源协议变化立即停止并报告；
3. 按 §4.3 执行 build（-profile=standard -en-stoplist <repo>）；
4. 按 §4.4 在独立验证集上跑 fpr / recall / bench；
5. 按 §5 逐条自检，任一门槛不达标就停下报告，不要降低门槛或调整验证集；
6. 达标后按 §4.7 落库到 deploy/lexicon/standard-v2/，生成 SHA256SUMS；
7. 更新 deploy/lexicon/README.md 的 §1.3 基线表与 §1.4 已知限制；
8. 提交 PR，标题 `feat(lexicon): standard-v2`，正文附 §5 的验收结果表。

红线：不得把 rules.jsonl / whitelist.txt / whitelist.jsonl 等明文词表提交进仓库；
不得修改 GateX 后端检测引擎与前端页面代码；不得把验证集喂给清洗或调优脚本。
```

---

## 附：目录结构

```
deploy/lexicon/
├── README.md                              # 本文件
└── standard-v1/
    ├── gatex-lexicon-standard-v1.tar.gz   # 发布包（rules.jsonl + whitelist + licenses）
    ├── MANIFEST.json                      # 源清单 / commit / license / 词数 / 护栏 / SHA-256
    ├── THIRD_PARTY_LICENSES.md            # 逐源协议原文
    └── SHA256SUMS                         # tar.gz 与 MANIFEST.json 的校验和
```

`.gitattributes` 中已标记：

```
deploy/lexicon/**/*.tar.gz binary -diff -text
```

这保证 PR 审阅与 `git grep` 不会展开压缩包内容。
