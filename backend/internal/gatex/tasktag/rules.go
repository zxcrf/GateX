package tasktag

import "strings"

// Classify labels a request from its features. The rules run in this order;
// the first that applies answers:
//
//  1. The endpoint alone: embeddings / rerank (检索), images, videos, audio
//     (媒体), standalone search (信息 · 调研).
//  2. A coding agent (a known coding client, or two or more coding tools):
//     编程, the sub-category from keywords of the latest user text, else
//     software:unknown.
//  3. Role play (a role-play client, or character-card markers in the system
//     prompt): 创意 · 角色扮演.
//  4. Keywords of the opening of the system prompt (systemHeadBytes) and the
//     latest user text, most specific first: data tasks (classification,
//     evaluation, extraction), translation, summarisation, editing, drafting,
//     customer service, grounded Q&A (a search / retrieval tool or a "based on
//     the context" prompt), maths, planning, stories. Structured output alone
//     says nothing of the task (rules version 1 called it data:unknown).
//  5. Nothing matched: a chat client gives assistance:unknown, anything else
//     unknown:unknown.
//
// Keywords are matched on lower-case text; Chinese and English both count.
func Classify(f Features) Label {
	l := classify(f)
	l.Client = f.Client
	return l
}

func classify(f Features) Label {
	switch f.Endpoint {
	case EndpointEmbedding:
		return label(MacroRetrieval, SubEmbedding)
	case EndpointRerank:
		return label(MacroRetrieval, SubRerank)
	case EndpointImage:
		return label(MacroMedia, SubImageGeneration)
	case EndpointVideo:
		return label(MacroMedia, SubVideoGeneration)
	case EndpointAudio:
		return label(MacroMedia, SubAudio)
	case EndpointSearch:
		return label(MacroInformation, SubResearch)
	}
	if f.ImageOutput {
		return label(MacroMedia, SubImageGeneration)
	}

	if isCoding(f) {
		return label(MacroSoftware, softwareSub(f.User))
	}

	if f.Client == ClientRoleplay || containsAny(f.System, roleplayMarkers...) {
		return label(MacroCreative, SubRoleplay)
	}

	// The system prompt counts by its opening only: a single-purpose prompt
	// states its task there ("Classify the ticket..."), while a long agent or
	// product prompt mentions every task somewhere ("summary", "extract") and
	// would land anywhere.
	head := cut(f.System, systemHeadBytes)
	both := head + "\n" + f.User
	switch {
	case containsAny(both, classifyWords...):
		return label(MacroData, SubClassification)
	case containsAny(both, evaluateWords...):
		return label(MacroData, SubEvaluation)
	case containsAny(both, extractWords...):
		return label(MacroData, SubExtraction)
	case containsAny(both, translateWords...):
		return label(MacroWriting, SubTranslation)
	case containsAny(both, summarizeWords...):
		return label(MacroInformation, SubSummarization)
	case containsAny(both, editWords...):
		return label(MacroWriting, SubEditing)
	case containsAny(f.User, draftWords...):
		return label(MacroWriting, SubDrafting)
	case containsAny(head, customerServiceWords...):
		return label(MacroAssistance, SubCustomerService)
	case hasAnyTool(f.Tools, searchTools...) || containsAny(head, groundedWords...):
		return label(MacroInformation, SubGroundedQA)
	case containsAny(f.User, mathWords...):
		return label(MacroInformation, SubMath)
	case containsAny(f.User, planWords...):
		return label(MacroInformation, SubPlanning)
	case containsAny(f.User, storyWords...):
		return label(MacroCreative, SubStorytelling)
	}

	if f.Client == ClientChatUI {
		return label(MacroAssistance, SubUnknown)
	}
	return label(MacroUnknown, SubUnknown)
}

// systemHeadBytes: the opening of the system prompt the keyword rules read.
const systemHeadBytes = 400

// codingClients are the clients whose requests are coding work.
var codingClients = map[string]bool{
	ClientClaudeCode: true, ClientCodex: true, ClientCline: true, ClientCursor: true,
	ClientOpenCode: true, ClientGeminiCLI: true, ClientCodingOther: true,
}

// codingTools are tool names of coding agents (file edits and shells). Two of
// them make a request coding work whatever the client.
var codingTools = []string{
	"bash", "shell", "local_shell", "exec_command", "execute_command", "run_terminal_cmd", "run_shell_command",
	"edit", "multiedit", "write", "read", "glob", "grep", "ls", "notebookedit",
	"str_replace_editor", "str_replace_based_edit_tool", "apply_patch", "read_file", "write_file", "write_to_file",
	"replace_in_file", "edit_file", "list_files", "search_files", "codebase_search", "list_dir", "replace",
}

func isCoding(f Features) bool {
	if codingClients[f.Client] {
		return true
	}
	n := 0
	for _, t := range f.Tools {
		for _, c := range codingTools {
			if t == c {
				n++
				break
			}
		}
		if n >= 2 {
			return true
		}
	}
	return false
}

// softwareSub is the sub-category of coding work from the latest user text.
func softwareSub(user string) string {
	switch {
	case user == "":
		return SubUnknown
	case containsAny(user, securityWords...):
		return SubSecurity
	case containsAny(user, reviewWords...):
		return SubCodeReview
	case containsAny(user, testWords...):
		return SubTesting
	case containsAny(user, debugWords...):
		return SubDebugging
	case containsAny(user, infraWords...):
		return SubInfrastructure
	case containsAny(user, archWords...):
		return SubArchitecture
	case containsAny(user, implementWords...):
		return SubImplementation
	}
	return SubUnknown
}

func hasAnyTool(tools []string, names ...string) bool {
	for _, t := range tools {
		for _, n := range names {
			if strings.Contains(t, n) {
				return true
			}
		}
	}
	return false
}

// Keyword lists. Lower case. Keep them specific: a word that is common in any
// prompt ("error", "test") only counts in the coding sub-categories, where the
// request is already known to be coding work.
var (
	securityWords = []string{"security", "vulnerab", "cve-", "xss", "sql injection", "csrf", "安全漏洞", "漏洞", "安全审计", "安全检查"}
	reviewWords   = []string{"code review", "review this", "review the", "review my", "/review", "pull request", "diff --git",
		"代码审查", "代码评审", "审查", "评审", "review 一下", "帮我看看这段代码"}
	testWords = []string{"unit test", "write test", "write a test", "add test", "add a test", "test case", "testcase", "test coverage",
		"e2e test", "单测", "单元测试", "测试用例", "补测试", "写测试", "覆盖率"}
	debugWords = []string{"traceback", "stack trace", "stacktrace", "exception", "error:", "panic:", "segfault", "bug", "fix ", "fix:",
		"doesn't work", "does not work", "not working", "fails", "failing", "failed", "broken", "crash",
		"报错", "错误", "异常", "修复", "修一下", "崩溃", "不生效", "失败", "排查", "问题出在"}
	infraWords = []string{"dockerfile", "docker-compose", "docker compose", "kubernetes", "k8s", "helm", "terraform", "ansible", "nginx",
		"ci/cd", "github actions", "workflow yaml", "deploy", "部署", "运维", "流水线"}
	archWords      = []string{"architecture", "design doc", "system design", "tech design", "架构", "技术方案", "设计方案", "系统设计"}
	implementWords = []string{"implement", "add a ", "add an ", "add support", "create a ", "build a ", "write a ", "refactor", "migrate", "feature",
		"实现", "新增", "添加", "增加", "写一个", "开发", "重构", "迁移", "功能", "支持"}

	roleplayMarkers = []string{"{{char}}", "{{user}}", "roleplay", "role-play", "role play", "in character", "stay in character",
		"角色扮演", "你扮演", "你将扮演", "扮演一个", "扮演一名"}

	classifyWords  = []string{"classify", "classification", "categorize", "categorise", "intent detection", "label the", "assign a label", "分类", "归类", "打标签", "打标", "意图识别"}
	evaluateWords  = []string{"evaluate the", "grade the", "score the", "rate the", "as a judge", "llm-as-a-judge", "rubric", "评分", "打分", "评估以下", "评判"}
	extractWords   = []string{"extract", "提取", "抽取", "结构化输出"}
	translateWords = []string{"translate", "translation", "翻译", "译成", "译为"}
	summarizeWords = []string{"summarize", "summarise", "summary", "tl;dr", "tldr", "总结", "摘要", "概括", "归纳"}
	editWords      = []string{"rewrite", "rephrase", "paraphrase", "polish", "proofread", "润色", "改写", "校对", "重写", "改进这段"}
	draftWords     = []string{"write an email", "write a email", "draft", "write a blog", "write an article", "cover letter", "write a post",
		"写一封", "起草", "写一篇", "文案", "撰写", "拟写", "写个邮件"}
	customerServiceWords = []string{"customer service", "customer support", "support agent", "客服", "售后", "售前"}
	searchTools          = []string{"web_search", "google_search", "file_search", "retriev", "search"}
	groundedWords        = []string{"based on the following", "based on the context", "use the following context", "<context>", "<documents>",
		"根据以下", "根据下面", "参考资料", "参考以下", "知识库", "已知信息"}
	mathWords  = []string{"solve", "prove that", "equation", "integral", "derivative", "求解", "证明", "方程", "积分", "导数", "数学题"}
	planWords  = []string{"itinerary", "plan a ", "make a plan", "schedule for", "计划", "规划", "行程", "日程"}
	storyWords = []string{"write a story", "short story", "a poem", "写一个故事", "写个故事", "小说", "写一首诗", "写首诗"}
)
