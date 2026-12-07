// lexicon-tool 是 Sensitive-lexicon 中文敏感词库的离线体检、清洗、引擎压测与分批导入工具。
//
// 它只读词库、只写工作目录（默认 /tmp/lexicon-work），不修改 GateX 任何业务代码，
// 也不把词库明文写进仓库。
//
// 用法：
//
//	go run ./cmd/lexicon-tool stats   [-src DIR] [-work DIR]
//	go run ./cmd/lexicon-tool clean   [-src DIR] [-work DIR]
//	go run ./cmd/lexicon-tool bench   [-work DIR] [-iter N]
//	go run ./cmd/lexicon-tool fpr     [-work DIR] [-corpus FILE] [-whitelist FILE] [-with-builtins]
//	go run ./cmd/lexicon-tool recall  [-work DIR] [-positives FILE] [-whitelist FILE]
//	go run ./cmd/lexicon-tool import  [-work DIR] [-base-url URL] [-api-key KEY] [-batch N] [-dry-run]
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

const (
	defaultSrcDir  = "/tmp/Sensitive-lexicon"
	defaultWorkDir = "/tmp/lexicon-work"
)

// options 是所有子命令共享的开关集合。每个子命令只读自己关心的字段。
type options struct {
	src  string
	work string

	// bench
	iter int

	// fpr
	corpus       string
	whitelist    string
	withBuiltins bool

	// recall
	positives string

	// import
	baseURL string
	apiKey  string
	jwt     string
	batch   int
	dryRun  bool

	// build
	profile      string
	sources      string
	out          string
	tune         string
	noTune       bool
	whitelistOut string
	enStoplist   string
}

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	fs := flag.NewFlagSet("lexicon-tool "+cmd, flag.ExitOnError)
	opt := &options{}
	fs.StringVar(&opt.src, "src", defaultSrcDir, "Sensitive-lexicon 仓库路径（只读）")
	fs.StringVar(&opt.work, "work", defaultWorkDir, "工作目录，所有产物落在这里，不进 Git")

	var run func(*options) error
	switch cmd {
	case "stats":
		run = runStats
	case "clean":
		run = runClean
	case "bench":
		fs.IntVar(&opt.iter, "iter", 0, "benchmark 迭代次数，0 表示按耗时自动选择")
		run = runBench
	case "fpr":
		fs.StringVar(&opt.corpus, "corpus", "", "正常语料 JSONL，默认 <work>/corpus.jsonl")
		fs.StringVar(&opt.whitelist, "whitelist", "", "whitelist 词表（每行一个），用于收敛验证")
		fs.BoolVar(&opt.withBuiltins, "with-builtins", false, "同时启用内置 PII 检测器（默认只测关键词）")
		run = runFPR
	case "recall":
		fs.StringVar(&opt.positives, "positives", recallDefaultPositives, "带标注正样本 JSONL（id/category/lang/text/expect）")
		fs.StringVar(&opt.whitelist, "whitelist", "", "whitelist 词表（每行一个），加载进引擎")
		run = runRecall
	case "import":
		fs.StringVar(&opt.baseURL, "base-url", "http://127.0.0.1:8080", "GateX 服务地址")
		fs.StringVar(&opt.apiKey, "api-key", "", "admin x-api-key（也可用环境变量 GATEX_ADMIN_API_KEY）")
		fs.StringVar(&opt.jwt, "jwt", "", "平台管理员 JWT（也可用环境变量 GATEX_ADMIN_JWT）；GateX admin 面只认 JWT")
		fs.IntVar(&opt.batch, "batch", 5000, "每批条数，后端上限 10000")
		fs.BoolVar(&opt.dryRun, "dry-run", false, "只打印批次计划，不发请求")
		run = runImport
	case "build":
		fs.StringVar(&opt.profile, "profile", "standard", "词库包 profile：standard / strict")
		fs.StringVar(&opt.sources, "sources", "/tmp/lexicon-sources", "上游数据源根目录（只读）")
		fs.StringVar(&opt.out, "out", "/tmp/lexicon-standard", "词库包输出目录")
		fs.StringVar(&opt.tune, "tune", "/tmp/lexicon-work/corpus.jsonl", "调优语料 JSONL（留出验证集不参与）")
		fs.BoolVar(&opt.noTune, "no-tune", false, "跳过调优循环，只产出未调优基线")
		fs.StringVar(&opt.whitelistOut, "whitelist-out", "", "额外落一份 whitelist.txt 的路径（可选）")
		fs.StringVar(&opt.enStoplist, "en-stoplist", "",
			"领域停用词表采集目录（递归采集英文词，丢弃命中的 content_abuse_en 规则）；留空关闭过滤。"+
				"GateX 标准词库包推荐传仓库根目录 /Users/liurui/githome/dacp/GateX")
		run = runBuild
	default:
		usage()
		os.Exit(2)
	}
	_ = fs.Parse(os.Args[2:])

	if err := os.MkdirAll(opt.work, 0o755); err != nil {
		fail("创建工作目录失败: %v", err)
	}
	if err := run(opt); err != nil {
		fail("%s: %v", cmd, err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `lexicon-tool — Sensitive-lexicon 词库体检 / 清洗 / 压测 / 导入

子命令:
  stats    词库离线体检（只读统计）
  clean    清洗并生成待导入 JSONL
  bench    真实词表引擎性能基准
  fpr      误报率（FPR）摸底
  recall   真阳性召回率（recall）摸底
  import   分批导入 + 快照发布
  build    多源装配标准 / 严格词库包

公共开关: -src <词库目录>  -work <工作目录>
`)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "lexicon-tool: "+format+"\n", args...)
	os.Exit(1)
}

// ---------------------------------------------------------------------------
// 清洗产物：与 batch-import 的 item 字段一一对应
// ---------------------------------------------------------------------------

// CleanedRule 是一条清洗后的待导入规则。前 10 个字段直接映射到
// POST /api/v1/gatex/admin/guard/rules/batch-import 的 items[]，
// 后 2 个字段只用于溯源，导入时丢弃。
type CleanedRule struct {
	RuleType  string `json:"rule_type"`
	Category  string `json:"category"`
	Name      string `json:"name"`
	Pattern   string `json:"pattern"`
	MatchMode string `json:"match_mode"`
	Action    string `json:"action"`
	DataLevel int16  `json:"data_level"`
	Priority  int16  `json:"priority"`
	Enabled   bool   `json:"enabled"`
	Remark    string `json:"remark"`

	SourceFile string `json:"source_file"`
	Raw        string `json:"raw"`
}

// ---------------------------------------------------------------------------
// 分类映射：词库文件 → 统一英文 category + 初始 data_level / priority
// ---------------------------------------------------------------------------

// categorySpec 是一个分类的导入参数。RiskRank 越小风险越高，跨文件去重时
// 保留 RiskRank 最小的那条（涉政/暴恐/违禁 1 > 色情/赌博 2 > 广告/辱骂/其他 3）。
//
// DataLevel 恒为 1：内容合规类规则不参与 L1–L7 企业数据定密，只按 action 处置。
// 密级是「本企业数据出网有多严重」的度量，辱骂词、普通人名、注入标记都不是企业数据；
// 而事件密级是从规则复制的，一旦规则是 L5，把动作调成 warn 也仍会 ≥ L4，
// 从而误触发 hard_filter 内网合规路由。数据定密类（pii/secret/classified/infra/general
// 及客户自定义业务分类）不经过本工具，保持各自密级。
type categorySpec struct {
	Category  string
	DataLevel int16
	Priority  int16
	RiskRank  int
}

var (
	specPolitics = categorySpec{Category: "content_politics", DataLevel: 1, Priority: 10, RiskRank: 1}
	specViolence = categorySpec{Category: "content_violence", DataLevel: 1, Priority: 10, RiskRank: 1}
	specIllegal  = categorySpec{Category: "content_illegal", DataLevel: 1, Priority: 10, RiskRank: 1}
	specPorn     = categorySpec{Category: "content_porn", DataLevel: 1, Priority: 20, RiskRank: 2}
	specAd       = categorySpec{Category: "content_ad", DataLevel: 1, Priority: 30, RiskRank: 3}
	specOther    = categorySpec{Category: "content_other", DataLevel: 1, Priority: 30, RiskRank: 3}
)

// fileCategories 按词库文件名（不含目录）映射分类。
//
// 说明：零时-Tencent / 补充词库 / 网易前端过滤 是混合清单，按 content_other 起步；
// 其中真正高危的词条会在跨文件去重时被 政治类型/暴恐/非法网址 等文件提升分类。
var fileCategories = map[string]categorySpec{
	"政治类型.txt":            specPolitics,
	"反动词库.txt":            specPolitics,
	"GFW补充词库.txt":         specPolitics,
	"贪腐词库.txt":            specPolitics,
	"新思想启蒙.txt":           specPolitics,
	"微信输入法内置词库26.11.7.txt": specPolitics,
	"网易前端过滤敏感词库.txt":      specPolitics,
	"暴恐词库.txt":            specViolence,
	"涉枪涉爆.txt":            specViolence,
	"非法网址.txt":            specIllegal,
	"色情词库.txt":            specPorn,
	"色情类型.txt":            specPorn,
	"广告类型.txt":            specAd,
	"其他词库.txt":            specOther,
	"民生词库.txt":            specOther,
	"补充词库.txt":            specOther,
	"零时-Tencent.txt":       specOther,
	"COVID-19词库.txt":      specOther,
}

// categoryOf 返回某个词库文件对应的分类参数。未登记的文件按 content_other 处理。
func categoryOf(path string) categorySpec {
	if spec, ok := fileCategories[filepath.Base(path)]; ok {
		return spec
	}
	return specOther
}
