package tasktag

import (
	"hash/fnv"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// Sampled reports whether the call with this request id (usage_logs.request_id
// form) is in the sample of rate (0 to 1). It depends on the id alone, so the
// answer is the same on every instance and every time: the request log
// (body_scope sampled) and the classifier pick the same calls.
func Sampled(requestID string, rate float64) bool {
	if rate <= 0 || requestID == "" {
		return false
	}
	if rate >= 1 {
		return true
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(requestID))
	// FNV spreads the low bits poorly over ids that differ in a few
	// characters; a 64-bit finalizer (splitmix64) mixes them.
	x := h.Sum64()
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return float64(x>>11)/float64(uint64(1)<<53) < rate
}

// Serialize writes the conversation of a request body as the text the
// classifier reads, like OpenRouter's custom classifiers:
//
//	SYSTEM: <system prompt>
//	TOOLS: name, name, ...
//	USER: <first user message>
//	...
//	USER: <latest user message>
//
// Every part is cut to turnChars characters and the whole to totalChars. Only
// tool names are given, never their definitions; tool results and the
// <system-reminder> blocks agents add are not user text. model is the model
// the request named. The text is held in memory only.
func Serialize(body []byte, turnChars, totalChars int) (text, model string) {
	if len(body) == 0 || len(body) > maxParseBytes {
		return "", ""
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return "", ""
	}
	limit := turnChars * 4 // bytes read per part before cutting to characters
	var system string
	var users []string
	var tools []string
	seen := map[string]bool{}
	addTool := func(n string) {
		n = strings.TrimSpace(n)
		if n != "" && !seen[n] && len(tools) < maxTools {
			seen[n] = true
			tools = append(tools, cutChars(n, 64))
		}
	}
	turns := func(list gjson.Result, content string) {
		list.ForEach(func(_, m gjson.Result) bool {
			switch r := m.Get("role").Str; {
			case r == "system" || r == "developer":
				if len(system) < limit {
					system = joinText(system, textOfN(m.Get(content), limit))
				}
			case r == "user" || (r == "" && content == "parts"):
				if t := strings.TrimSpace(stripReminders(textOfN(m.Get(content), limit+1024))); t != "" {
					users = append(users, cutChars(t, turnChars))
				}
			}
			return true
		})
	}
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "model":
			model = cutChars(v.Str, 128)
		case "system":
			system = joinText(textOfN(v, limit), system)
		case "instructions":
			if v.Type == gjson.String {
				system = joinText(v.Str, system)
			}
		case "systemInstruction", "system_instruction":
			system = joinText(textOfN(v.Get("parts"), limit), system)
		case "messages":
			turns(v, "content")
		case "input":
			if v.Type == gjson.String {
				users = append(users, cutChars(strings.TrimSpace(v.Str), turnChars))
			} else if v.IsArray() {
				turns(v, "content")
			}
		case "contents":
			turns(v, "parts")
		case "prompt": // completions, images
			if v.Type == gjson.String {
				users = append(users, cutChars(strings.TrimSpace(v.Str), turnChars))
			}
		case "tools":
			v.ForEach(func(_, t gjson.Result) bool {
				if n := t.Get("name"); n.Type == gjson.String {
					addTool(n.Str)
				} else if n := t.Get("function.name"); n.Type == gjson.String {
					addTool(n.Str)
				} else if ty := t.Get("type"); ty.Type == gjson.String && ty.Str != "function" && ty.Str != "custom" {
					addTool(ty.Str)
				}
				t.Get("functionDeclarations").ForEach(func(_, d gjson.Result) bool {
					addTool(d.Get("name").Str)
					return true
				})
				return len(tools) < maxTools
			})
		}
		return true
	})
	var b strings.Builder
	if s := cutChars(strings.TrimSpace(system), turnChars); s != "" {
		_, _ = b.WriteString("SYSTEM: " + s + "\n")
	}
	if len(tools) > 0 {
		_, _ = b.WriteString("TOOLS: " + strings.Join(tools, ", ") + "\n")
	}
	switch n := len(users); {
	case n == 1:
		_, _ = b.WriteString("USER: " + users[0] + "\n")
	case n >= 2:
		_, _ = b.WriteString("USER: " + users[0] + "\n")
		if n > 2 {
			_, _ = b.WriteString("...\n")
		}
		_, _ = b.WriteString("USER: " + users[n-1] + "\n")
	}
	return cutChars(strings.TrimRight(b.String(), "\n"), totalChars), model
}

// textOfN is textOf with a byte budget of its own.
func textOfN(r gjson.Result, n int) string {
	if r.Type == gjson.String {
		return cut(r.Str, n)
	}
	var out string
	r.ForEach(func(_, p gjson.Result) bool {
		if p.Type == gjson.String {
			out = joinText(out, p.Str)
		} else {
			switch p.Get("type").Str {
			case "", "text", "input_text", "output_text":
				if t := p.Get("text"); t.Type == gjson.String {
					out = joinText(out, t.Str)
				}
			}
		}
		return len(out) < n
	})
	return cut(out, n)
}

// cutChars returns at most n characters of s.
func cutChars(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// clampRate keeps a rate in [0, 1].
func clampRate(r float64) float64 {
	if math.IsNaN(r) || r < 0 {
		return 0
	}
	return math.Min(r, 1)
}
