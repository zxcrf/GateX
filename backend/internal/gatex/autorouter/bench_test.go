//go:build unit

package autorouter

import (
	"strings"
	"testing"
)

func BenchmarkScoreHeuristic(b *testing.B) {
	sig := Signals{
		TotalChars:    9000,
		UserChars:     3000,
		SystemText:    strings.Repeat("s", 1000),
		MessageCount:  6,
		CodeBlocks:    2,
		HasDiff:       true,
		HasTools:      true,
		ToolCount:     3,
		IsToolTurn:    true,
		HasToolError:  true,
		HasStacktrace: true,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ScoreHeuristic(sig, BiasBalanced)
	}
}

func BenchmarkExtractSignals(b *testing.B) {
	user := strings.Repeat("x", 1<<20)
	body := []byte(`{"messages":[{"role":"user","content":"` + user + `"}],"tools":[{"type":"function","function":{"name":"a"}}]}`)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ExtractSignals("/v1/chat/completions", nil, body)
	}
}
