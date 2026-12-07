//go:build unit

package guard

// Benchmarks for the cached request path. They answer the acceptance
// questions: how much of the 200 KiB full scan a warm cache removes, and what
// the cache's own overhead (extraction + hashing + empty-text grading) costs.

import (
	"context"
	"encoding/json"
	"testing"
)

// benchWarmCache fills the cache with every field of the request, using the
// same predicate the gateway uses: only a fully scanned, clean field is cached.
func benchWarmCache(b *testing.B, svc *Service, fc *FieldCache, ex ExtractedRequest) {
	b.Helper()
	ctx := context.Background()
	for _, f := range ex.Fields {
		res, err := svc.Evaluate(ctx, EvalInput{Text: f.Text})
		if err != nil {
			b.Fatalf("evaluate: %v", err)
		}
		if res.FinalAction == ActionAllow && res.HitCount == 0 && !res.Masked &&
			!res.AttachmentHit && res.DataLevel <= 1 && !res.SensitiveContent && !f.Truncated {
			fc.MarkClean(1, 1, []string{f.Text})
		}
	}
}

// benchCachedRequest runs one full request through the cached path: extract
// the body, check the cache, grade hits with an empty text, scan misses.
func benchCachedRequest(b *testing.B, svc *Service, fc *FieldCache, body []byte) {
	b.Helper()
	ctx := context.Background()
	ex, ok := ExtractRequest("/v1/chat/completions", body)
	if !ok {
		b.Fatalf("extract failed")
	}
	texts := make([]string, len(ex.Fields))
	for j, f := range ex.Fields {
		texts[j] = f.Text
	}
	clean := fc.CheckClean(ctx, 1, 1, texts)
	for j, f := range ex.Fields {
		text := f.Text
		if clean[j] {
			text = ""
		}
		if _, err := svc.Evaluate(ctx, EvalInput{Text: text}); err != nil {
			b.Fatalf("evaluate: %v", err)
		}
	}
}

// benchShortBody builds a request whose every field is below MinL1Bytes.
func benchShortBody() []byte {
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	msgs := make([]msg, 20)
	for i := range msgs {
		msgs[i] = msg{Role: "user", Content: benchCleanParagraph(256)}
	}
	body, err := json.Marshal(map[string]any{"model": "gpt-4o", "messages": msgs})
	if err != nil {
		panic(err)
	}
	return body
}

// BenchmarkGuardRequest200KiBL1Hit measures a fully warm L1: every history
// field is a hit, only the new turn is scanned.
func BenchmarkGuardRequest200KiBL1Hit(b *testing.B) {
	svc := benchCNPackService()
	fc := NewFieldCache(FieldCacheOptions{})
	body := benchChatBody200KiB()
	ex, ok := ExtractRequest("/v1/chat/completions", body)
	if !ok {
		b.Fatalf("extract failed")
	}
	benchWarmCache(b, svc, fc, ex)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchCachedRequest(b, svc, fc, body)
	}
}

// BenchmarkGuardShortTextWithCache measures the short-text path with the cache
// wired in: every field is below MinL1Bytes, so the cache is never consulted.
func BenchmarkGuardShortTextWithCache(b *testing.B) {
	svc := benchCNPackService()
	fc := NewFieldCache(FieldCacheOptions{})
	body := benchShortBody()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchCachedRequest(b, svc, fc, body)
	}
}

// BenchmarkGuardShortTextNoCache is the same request without the cache, so the
// pair proves the short-text path pays nothing for the cache being present.
func BenchmarkGuardShortTextNoCache(b *testing.B) {
	svc := benchCNPackService()
	body := benchShortBody()
	ctx := context.Background()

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
