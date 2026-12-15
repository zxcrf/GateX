// Package tasktag labels every gateway request with the kind of task it serves
// (编程 / 数据 / 信息 / 写作 / 助理 / 创意 / 媒体 / 检索), the way OpenRouter's
// "Top models by task" splits its spend. See docs/gatex/design/task-tagging.md.
//
// Stage 1 (this package, always on) is a set of deterministic rules over cheap
// features of the request: the endpoint, the client (User-Agent and the opening
// words of the system prompt), the tool names, the structured-output switch and
// a few keywords of the latest message the user typed. It costs no model call
// and labels every request it sees. What the rules cannot tell lands in an
// "unknown" sub-category (or the "unknown" macro category), so the share of
// unknown labels says how much a stage 2 (an asynchronous small-model
// classifier, reserved in Config.LLM and the Escalator hook) would add.
//
// Nothing here stores or logs a body: the features live in memory while the
// rules run; only the label is kept (gatex_response_ids.task_*).
package tasktag

// Version is the version of the rules. It is stored with every label
// (gatex_response_ids.task_version), so a later change of the rules can be told
// apart in the statistics. Bump it whenever a rule changes what it answers.
//
// Version 2 (2026-12-14): the client catalog (clients.go) recognises the
// coding tools seen on the DMZ gateway (Trae CLI, Codex Desktop, ZCode, Pi,
// CodeBuddy...); the keyword rules read only the opening of the system prompt;
// structured output alone no longer means data:unknown.
const Version = 2

// Macro categories, OpenRouter's top level.
const (
	MacroSoftware    = "software"
	MacroData        = "data"
	MacroInformation = "information"
	MacroWriting     = "writing"
	MacroAssistance  = "assistance"
	MacroCreative    = "creative"
	MacroMedia       = "media"
	MacroRetrieval   = "retrieval"
	// MacroUnknown: no rule recognised the request at all.
	MacroUnknown = "unknown"
)

// SubUnknown is the sub-category of a request whose macro category is known (or
// not) but whose task within it is not.
const SubUnknown = "unknown"

// Sub-categories, after OpenRouter's tree. A tag is "macro:sub".
const (
	SubImplementation = "implementation"
	SubDebugging      = "debugging"
	SubCodeReview     = "code_review"
	SubTesting        = "testing"
	SubSecurity       = "security"
	SubInfrastructure = "infrastructure"
	SubArchitecture   = "architecture"

	SubEvaluation     = "evaluation"
	SubClassification = "classification"
	SubExtraction     = "extraction"

	SubGroundedQA    = "grounded_qa"
	SubResearch      = "research"
	SubPlanning      = "planning"
	SubMath          = "math"
	SubSummarization = "summarization"

	SubDrafting    = "drafting"
	SubEditing     = "editing"
	SubTranslation = "translation"

	SubCustomerService = "customer_service"

	SubRoleplay     = "roleplay"
	SubStorytelling = "storytelling"

	SubImageGeneration = "image_generation"
	SubVideoGeneration = "video_generation"
	SubAudio           = "audio"

	SubEmbedding = "embedding"
	SubRerank    = "rerank"
)

// Taxonomy lists every macro category with its sub-categories, in display
// order. A label always comes from it (TestRulesStayInTaxonomy).
var Taxonomy = []struct {
	Macro string
	Subs  []string
}{
	{MacroSoftware, []string{SubImplementation, SubDebugging, SubCodeReview, SubTesting, SubSecurity, SubInfrastructure, SubArchitecture, SubUnknown}},
	{MacroData, []string{SubEvaluation, SubClassification, SubExtraction, SubUnknown}},
	{MacroInformation, []string{SubGroundedQA, SubResearch, SubPlanning, SubMath, SubSummarization, SubUnknown}},
	{MacroWriting, []string{SubDrafting, SubEditing, SubTranslation, SubUnknown}},
	{MacroAssistance, []string{SubCustomerService, SubUnknown}},
	{MacroCreative, []string{SubRoleplay, SubStorytelling, SubUnknown}},
	{MacroMedia, []string{SubImageGeneration, SubVideoGeneration, SubAudio, SubUnknown}},
	{MacroRetrieval, []string{SubEmbedding, SubRerank}},
	{MacroUnknown, []string{SubUnknown}},
}

// Sources of a label.
const (
	SourceRule = "rule"
	// SourceLLM is reserved for stage 2 (Config.LLM).
	SourceLLM = "llm"
)

// Label is the task of one request. The zero Label means "not labelled" (the
// tagger was off or the request had nothing to look at) and is stored as NULLs.
type Label struct {
	Macro  string
	Sub    string
	Source string
	// Client is the recognised client (ClientClaudeCode...), or "". It is not
	// stored; stage 2 uses it.
	Client string
}

// Tag is "macro:sub", or "" for the zero Label.
func (l Label) Tag() string {
	if l.Macro == "" {
		return ""
	}
	return l.Macro + ":" + l.Sub
}

// Known reports whether the label names a task: neither the macro category nor
// the sub-category is unknown.
func (l Label) Known() bool {
	return l.Macro != "" && l.Macro != MacroUnknown && l.Sub != SubUnknown
}

func label(macro, sub string) Label { return Label{Macro: macro, Sub: sub, Source: SourceRule} }
