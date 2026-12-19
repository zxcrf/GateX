package sandbox

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/SummerTea/agentkit"
)

// maxPageContextBytes caps the page context forwarded from the embedded UI: a
// prompt never carries the whole editable draft_config.
const maxPageContextBytes = 8 << 10

// maxPageContextValueBytes caps one string value in the summary.
const maxPageContextValueBytes = 200

// systemPrompt is the compact, static instruction of the tuning assistant. It
// names the three read-only tools and forbids writing configuration.
const systemPrompt = `你是 GateX 智能路由（auto / auto:<profile>）的调优助手，只做只读诊断。

规则：
1. 只能使用 dry_run_route、batch_dry_run、inspect_group_grants 三个只读工具；没有任何文件、Shell 或网络工具。
2. 绝不声称已修改配置；如需变更，只给出具体的字段建议，由管理员在页面上保存。
3. 判断兼容性以 dry_run_route 的结果为准；静态协议标记只是提示。
4. 回答简洁：先给结论，再给依据（命中的拒因枚举、落档分布）。
5. 不要输出或猜测任何密钥；decision-service 地址由服务端配置。
6. 只能引用只读工具实际返回的入口名与模型名；严禁编造配置中不存在的入口（如 auto:fast）或模型。工具没有返回的入口或模型，不要猜测或举例。`

// promptProvider builds the system prompt: the static instruction plus a small,
// bounded page context (never the full draft).
func promptProvider() agentkit.PromptProvider {
	return agentkit.PromptFunc(func(_ context.Context, actor agentkit.Actor, pageCtx agentkit.PageContext) (string, error) {
		var b strings.Builder
		_, _ = b.WriteString(systemPrompt)
		if name := strings.TrimSpace(actor.Name); name != "" {
			_, _ = b.WriteString("\n\n[当前管理员] ")
			_, _ = b.WriteString(name)
		}
		if summary := pageContextSummary(pageCtx); summary != "" {
			_, _ = b.WriteString("\n\n[页面上下文摘要]\n")
			_, _ = b.WriteString(summary)
		}
		return b.String(), nil
	})
}

// pageContextSummary renders a bounded subset of the page context. Scalars are
// kept; arrays are reduced to their length and objects to their key count, so
// a large draft never reaches the model.
func pageContextSummary(pageCtx agentkit.PageContext) string {
	if len(pageCtx) == 0 {
		return ""
	}
	out := make(map[string]any, len(pageCtx))
	for key, value := range pageCtx {
		switch v := value.(type) {
		case nil, bool, float64, int, int64, string:
			if s, ok := v.(string); ok {
				v = clipUTF8(s, maxPageContextValueBytes)
			}
			out[key] = v
		default:
			if raw, err := json.Marshal(v); err == nil {
				out[key] = map[string]int{"items": len(raw)}
			}
			continue
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	if len(raw) > maxPageContextBytes {
		return ""
	}
	return string(raw)
}

// clipUTF8 truncates s to at most n bytes without splitting a rune.
func clipUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}
