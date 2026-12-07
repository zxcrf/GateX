//go:build unit

package guard

// Benchmarks for the multi-turn request shape the field cache targets: a
// ~200 KiB OpenAI chat body whose history repeats on every turn. They answer
// three questions the cache design needs before it can set a target:
//
//   - what a full 200 KiB scan costs (the number the cache must beat),
//   - what extraction alone costs (the floor no cache can go below),
//   - what hashing the same 200 KiB costs (the cache's own overhead).

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// benchCleanParagraph builds text that matches no rule, so the benchmark
// measures scanning cost rather than masking cost. Repeated history is exactly
// this shape: text the guard has already cleared.
func benchCleanParagraph(n int) string {
	var b strings.Builder
	b.Grow(n)
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "第%d段：这是一段中英混合的多轮对话历史，讨论产品设计、工程实现与发布节奏。\n", i)
	}
	return b.String()
}

// benchChatBody200KiB builds an OpenAI chat request whose extracted text is
// about 200 KiB: a 20 KiB system prompt, 18 history turns of 10 KiB and one
// 2 KiB new question.
func benchChatBody200KiB() []byte {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	msgs := make([]msg, 0, 20)
	msgs = append(msgs, msg{Role: "system", Content: benchCleanParagraph(20 << 10)})
	for i := 0; i < 18; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msgs = append(msgs, msg{Role: role, Content: benchCleanParagraph(10 << 10)})
	}
	msgs = append(msgs, msg{Role: "user", Content: benchCleanParagraph(2 << 10)})

	body, err := json.Marshal(map[string]any{
		"model":    "gpt-4o",
		"messages": msgs,
	})
	if err != nil {
		panic(err)
	}
	return body
}

// benchCNPackService builds the production-shaped snapshot: standard-v1 word
// count, all twelve builtin recognisers and the thirteen anchored rules.
func benchCNPackService() *Service {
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
	return testService(testSnapshot(testPolicy(), rules, nil))
}

// BenchmarkGuardRequest200KiB measures the whole request path the cache sits
// on: extract the body, then evaluate every field. This is the number the
// cache has to beat.
func BenchmarkGuardRequest200KiB(b *testing.B) {
	svc := benchCNPackService()
	body := benchChatBody200KiB()
	ctx := context.Background()

	ex, ok := ExtractRequest("/v1/chat/completions", body)
	if !ok {
		b.Fatalf("extract failed")
	}
	var total int
	for _, f := range ex.Fields {
		total += len(f.Text)
	}
	b.Logf("body=%d bytes, fields=%d, text=%d bytes", len(body), len(ex.Fields), total)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ex, ok := ExtractRequest("/v1/chat/completions", body)
		if !ok {
			b.Fatalf("extract failed")
		}
		for _, f := range ex.Fields {
			if _, err := svc.Evaluate(ctx, EvalInput{Text: f.Text}); err != nil {
				b.Fatalf("evaluate: %v", err)
			}
		}
	}
}

// BenchmarkGuardExtract200KiB measures extraction alone: the floor every cache
// design pays on every turn, because the body changes each time.
func BenchmarkGuardExtract200KiB(b *testing.B) {
	body := benchChatBody200KiB()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := ExtractRequest("/v1/chat/completions", body); !ok {
			b.Fatalf("extract failed")
		}
	}
}

// BenchmarkGuardHash200KiB measures hashing the extracted text: the cache's own
// per-turn overhead on top of extraction.
func BenchmarkGuardHash200KiB(b *testing.B) {
	ex, ok := ExtractRequest("/v1/chat/completions", benchChatBody200KiB())
	if !ok {
		b.Fatalf("extract failed")
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, f := range ex.Fields {
			_ = sha256.Sum256([]byte(f.Text))
		}
	}
}

// BenchmarkGuardEvaluate2KiB measures one new turn's field: what the cache
// still has to scan after every history field hits.
func BenchmarkGuardEvaluate2KiB(b *testing.B) {
	svc := benchCNPackService()
	text := benchCleanParagraph(2 << 10)
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.Evaluate(ctx, EvalInput{Text: text}); err != nil {
			b.Fatalf("evaluate: %v", err)
		}
	}
}
