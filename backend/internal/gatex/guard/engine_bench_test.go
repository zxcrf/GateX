//go:build unit

package guard

// Benchmarks for the two costs that decide whether the guard can sit on the
// request path: building the snapshot and evaluating one request. Both run
// against a hand-built snapshot, so no database is involved.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// benchWordList builds the mixed word list: half Chinese, half ASCII, so the
// automaton carries both a multi-byte and a single-byte alphabet.
func benchWordList(n int) []Rule {
	rules := make([]Rule, 0, n)
	for i := 0; i < n; i++ {
		var pattern string
		if i%2 == 0 {
			pattern = fmt.Sprintf("词条%06d", i)
		} else {
			pattern = fmt.Sprintf("keyword%06d", i)
		}
		rules = append(rules, Rule{
			ID:        int64(i + 1),
			RuleType:  RuleTypeKeyword,
			Category:  "sensitive",
			Name:      pattern,
			Pattern:   pattern,
			MatchMode: MatchModeAuto,
			Action:    ActionMask,
			MaskStyle: MaskStyleReplace,
			DataLevel: 3,
			Enabled:   true,
		})
	}
	return rules
}

// benchText2KiB builds a mixed Chinese/English request body of about 2 KiB.
func benchText2KiB() string {
	var b strings.Builder
	b.Grow(2048)
	for i := 0; b.Len() < 2048; i++ {
		fmt.Fprintf(&b,
			"第%d段：这是一段中英混合的请求文本，包含 keyword%06d 与 词条%06d，以及 13812345678 和 a.b@example.com。\n",
			i, i, i)
	}
	return b.String()
}

// BenchmarkEngineBuild100k measures one full CompiledRuleSet build over 100k
// word-list entries: the cost a snapshot publish pays on every instance.
func BenchmarkEngineBuild100k(b *testing.B) {
	rules := benchWordList(100_000)

	b.ReportAllocs()
	b.ResetTimer()
	var (
		last  time.Duration
		nodes int
	)
	for i := 0; i < b.N; i++ {
		start := time.Now()
		set := compileRuleSet(rules, 1, nil)
		last = time.Since(start)
		nodes = set.ACNodes
		if set.NormAC.NodeCount() == 0 {
			b.Fatalf("the automaton has no states")
		}
	}
	b.StopTimer()
	b.Logf("one 100k build: %s, %d AC states", last, nodes)
}

// BenchmarkEngineEvaluate2KiB measures one Evaluate over a 2 KiB mixed text
// against a pre-built snapshot, with every recogniser enabled.
func BenchmarkEngineEvaluate2KiB(b *testing.B) {
	rules := benchWordList(100_000)

	phone := mkRule(200_001, RuleTypeBuiltin, "")
	phone.DetectorCode = DetectorCodePhoneCN
	phone.Category = "pii"
	phone.DataLevel = 3
	rules = append(rules, phone)

	free := mkRule(200_002, RuleTypeRegex, `\d{4}-\d{4}`)
	free.Category = "identifier"
	free.DataLevel = 3
	rules = append(rules, free)

	anchored := mkRule(200_003, RuleTypeRegex, `EMP-\d{6}`)
	anchored.AnchorPrefix = "EMP-"
	anchored.Category = "identifier"
	anchored.DataLevel = 3
	rules = append(rules, anchored)

	svc := testService(testSnapshot(testPolicy(), rules, nil))
	text := benchText2KiB()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.Evaluate(ctx, EvalInput{Text: text}); err != nil {
			b.Fatalf("evaluate: %v", err)
		}
	}
}

// BenchmarkEngineEvaluate2KiBCNPack measures the production shape rather than
// the synthetic one: the standard-v1 word-list size, all twelve builtin
// recognisers and the thirteen anchored rules of gatex_0018. It is the number
// that answers "what does the Chinese rule pack cost on the request path".
func BenchmarkEngineEvaluate2KiBCNPack(b *testing.B) {
	rules := benchWordList(27_427)

	codes := []DetectorCode{
		DetectorCodePhoneCN, DetectorCodeIDCardCN, DetectorCodeBankCard,
		DetectorCodeEmail, DetectorCodePrivateKey, DetectorCodeCloudAKSK,
		DetectorCodeUSCCCN, DetectorCodeJWTToken, DetectorCodeDBConnURI,
		DetectorCodeInternalIP, DetectorCodeCNPlate, DetectorCodeCNTravelID,
	}
	for i, code := range codes {
		r := mkRule(int64(300_000+i), RuleTypeBuiltin, "")
		r.DetectorCode = code
		r.Category = "pii"
		r.DataLevel = 3
		rules = append(rules, r)
	}
	for i, r := range cnRegexRules() {
		rule := cnRegexRuleToRule(int64(400_000+i), r)
		rule.Enabled = true
		rules = append(rules, rule)
	}

	svc := testService(testSnapshot(testPolicy(), rules, nil))
	text := benchText2KiB()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.Evaluate(ctx, EvalInput{Text: text}); err != nil {
			b.Fatalf("evaluate: %v", err)
		}
	}
}
