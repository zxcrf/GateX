//go:build unit || integration

package audit

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

var base = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func sse(text, stop string) string {
	t, _ := json.Marshal(text)
	return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"%s\"}]}\n\ndata: [DONE]\n\n", t, stop)
}

// farmDoc: a script every 60 s, the same template with a counter, "as long as
// possible", repetitive answers cut at max_tokens.
func farmDoc(i int) *reqlog.Document {
	body, _ := json.Marshal(map[string]any{"model": "qwen3", "max_tokens": 8192, "messages": []any{map[string]any{"role": "user", "content": fmt.Sprintf("第%d轮：请写一篇关于春天的文章，越长越好，至少 10000 字", i)}}})
	return &reqlog.Document{Timestamp: base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano), ClientRequestID: fmt.Sprintf("farm-%d", i),
		Model: "qwen3", StatusCode: 200, RequestHeader: reqlog.HeaderMap{"user-agent": "python-requests/2.31"},
		RequestBody: string(body), ResponseBody: sse(strings.Repeat("春天来了，花开了。", 400), "length")}
}

// workDoc: a coding agent with tool loops at irregular times, varied tasks.
func workDoc(i int) *reqlog.Document {
	body, _ := json.Marshal(map[string]any{"model": "qwen3", "max_tokens": 4096, "system": "You are a coding agent.", "tools": []any{map[string]any{"name": "bash"}},
		"messages": []any{
			map[string]any{"role": "user", "content": fmt.Sprintf("修复 module%d.go 里的空指针", i%3)},
			map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "t", "name": "bash", "input": map[string]any{}}}},
			map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t", "content": "ok"}}},
		}})
	ans, _ := json.Marshal(map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("已修改第 %d 行，加了 nil 判断，并补了测试。", i*7)}}, "stop_reason": "end_turn"})
	at := base.Add(time.Duration(i*97+(i%7)*41+(i*i*13)%230) * time.Second)
	return &reqlog.Document{Timestamp: at.Format(time.RFC3339Nano), ClientRequestID: fmt.Sprintf("work-%d", i), Model: "qwen3", StatusCode: 200,
		RequestHeader: reqlog.HeaderMap{"user-agent": "claude-cli/2.0.1 (external, cli)"}, RequestBody: string(body), ResponseBody: string(ans)}
}

func traffic() []Features {
	var rows []Features
	for i := 0; i < 60; i++ {
		f, ok := FeaturesOf(farmDoc(i))
		if ok {
			rows = append(rows, f)
		}
	}
	for i := 0; i < 30; i++ {
		f, ok := FeaturesOf(workDoc(i))
		if ok {
			rows = append(rows, f)
		}
	}
	return rows
}
