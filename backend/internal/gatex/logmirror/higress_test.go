//go:build unit

package logmirror

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Ported from AIStack service/body_log_higress_format_test.go (same cases,
// same expectations).

func higressTestEntry() *Entry {
	start := time.Date(2026, 11, 9, 2, 59, 32, 319003000, time.UTC)
	firstWrite, complete, upstream := int64(27562), int64(27600), int64(27535)
	firstToken := 27540
	return &Entry{
		Timestamp:                   start.Add(28 * time.Second),
		RequestStartedAt:            start,
		ClientRequestID:             "0703a4f3-a859-44d4-a75e-3b50c9a4eccf",
		Method:                      "POST",
		Host:                        "qwen3.old-gateway.example.test",
		Scheme:                      "http",
		Path:                        "/v1/chat/completions",
		RequestURI:                  "/v1/chat/completions",
		RequestHeader:               map[string]string{"Authorization": "[redacted]", "Content-Type": "application/json"},
		RawRequestHeader:            map[string]string{"Authorization": "Bearer sk-m-raw", "Content-Type": "application/json"},
		APIKey:                      "sk-m...-raw:sha256:abc",
		RawAPIKey:                   "sk-m-raw",
		APIKeyName:                  "qwen3-32b-a01-public",
		GroupName:                   "ai-route-qwen3-a32b.internal",
		RequestedModel:              "Qwen3-32B",
		IPAddress:                   "10.233.96.0",
		RequestBody:                 []byte(`{"temperature":0.8,"messages":[{"role":"user","content":"你好"}]}`),
		ResponseBody:                []byte(`{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"<think>\n想\n</think>答"}}]}`),
		ResponseHeader:              map[string]string{"Content-Type": "application/json"},
		ResponseID:                  "chatcmpl-1",
		StatusCode:                  200,
		InputTokens:                 1300,
		CacheReadTokens:             41,
		OutputTokens:                1050,
		FirstTokenMs:                &firstToken,
		ClientFirstWriteMs:          &firstWrite,
		ClientCompleteMs:            &complete,
		GatewayToClientFirstWriteMs: &upstream,
	}
}

func TestBuildDocumentNonStream(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	index, id, doc := BuildDocument(higressTestEntry(), "ai_model_log_", loc, false, "")

	if index != "ai_model_log_202611" {
		t.Fatalf("index = %q", index)
	}
	if id != "0703a4f3a85944d4a75e3b50c9a4eccf-202611" || doc.UUID != id {
		t.Fatalf("id = %q uuid = %q", id, doc.UUID)
	}
	if doc.STime != "2026-11-09T02:59:32.319003Z" {
		t.Fatalf("sTime = %q", doc.STime)
	}
	if doc.Duration != 27562 || doc.TokenDelay != 27540 || doc.ResponseStatus != "200" {
		t.Fatalf("duration=%d tokenDelay=%d status=%q", doc.Duration, doc.TokenDelay, doc.ResponseStatus)
	}
	if doc.PromptTokens != "1341" || doc.CompletionTokens != "1050" || doc.TotalTokens != "2391" {
		t.Fatalf("tokens = %s/%s/%s", doc.PromptTokens, doc.CompletionTokens, doc.TotalTokens)
	}
	if doc.APIKey != "sk-m...-raw:sha256:abc" || doc.RequestHeader["authorization"] != "[redacted]" {
		t.Fatalf("credentials must stay masked by default: %q %q", doc.APIKey, doc.RequestHeader["authorization"])
	}
	// The raw JSON text is kept, like the site: a newline is the two characters \n.
	if doc.ResponseContext != `<think>\n想\n</think>答` {
		t.Fatalf("responseContext = %q", doc.ResponseContext)
	}
	if doc.RequestContext != `[{"role":"user","content":"你好"}]` {
		t.Fatalf("requestContext = %q", doc.RequestContext)
	}
	if len(doc.ResponseBody) != 1 {
		t.Fatalf("responseBody chunks = %d", len(doc.ResponseBody))
	}
	if raw, _ := base64.StdEncoding.DecodeString(*doc.RequestBody); !strings.Contains(string(raw), "temperature") {
		t.Fatalf("requestBody not base64 of original")
	}
	h := doc.RequestHeader
	if h[":authority"] != "qwen3.old-gateway.example.test" || h[":method"] != "POST" || h[":path"] != "/v1/chat/completions" || h[":scheme"] != "http" {
		t.Fatalf("pseudo headers = %v", h)
	}
	if h["x-higress-llm-model"] != "Qwen3-32B" || h["x-mse-consumer"] != "qwen3-32b-a01-public" || h["x-request-id"] != "0703a4f3-a859-44d4-a75e-3b50c9a4eccf" || h["x-forwarded-for"] != "10.233.96.0" {
		t.Fatalf("derived headers = %v", h)
	}
	rh := doc.ResponseHeader
	if rh[":status"] != "200" || rh["content-type"] != "application/json" || rh["req-cost-time"] != "27562" || rh["x-envoy-upstream-service-time"] != "27535" {
		t.Fatalf("response headers = %v", rh)
	}
	if rh["req-arrive-time"] != "1794193172319" || rh["resp-start-time"] != "1794193199881" {
		t.Fatalf("timing headers = %v", rh)
	}
	if doc.RouteName != "ai-route-qwen3-a32b.internal" || doc.RequestClient != "user" || !doc.LogRecord || doc.ModelMessageID != "chatcmpl-1" {
		t.Fatalf("misc fields = %+v", doc)
	}
}

func TestBuildDocumentRawCredentials(t *testing.T) {
	_, _, doc := BuildDocument(higressTestEntry(), "ai_model_log_", time.UTC, true, "")
	if doc.APIKey != "sk-m-raw" || doc.APIKeySearch != "skmraw" || doc.RequestHeader["authorization"] != "Bearer sk-m-raw" {
		t.Fatalf("raw credentials not applied: %q %q %q", doc.APIKey, doc.APIKeySearch, doc.RequestHeader["authorization"])
	}
}

func TestBuildDocumentNoResponseKeepsEmptyShape(t *testing.T) {
	entry := higressTestEntry()
	entry.StatusCode = 499
	entry.ResponseBody = nil
	_, _, doc := BuildDocument(entry, "ai_model_log_", time.UTC, false, "")

	raw, err := MarshalDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"responseStatus": "", "promptTokens": "", "completionTokens": "", "totalTokens": "",
		"modelMessageId": "", "responseContext": "", "routeName": "", "duration": float64(0), "tokenDelay": float64(0),
	} {
		if got[key] != want {
			t.Fatalf("%s = %#v, want %#v", key, got[key], want)
		}
	}
	if rb, ok := got["responseBody"].([]any); !ok || len(rb) != 0 {
		t.Fatalf("responseBody = %#v", got["responseBody"])
	}
	if rh, ok := got["responseHeader"].(map[string]any); !ok || len(rh) != 0 {
		t.Fatalf("responseHeader = %#v", got["responseHeader"])
	}
	if got["requestContext"] == "" || got["requestBody"] == "" {
		t.Fatalf("request side must remain populated")
	}
}

func TestBuildDocumentStreamChunksAndContext(t *testing.T) {
	entry := higressTestEntry()
	entry.Stream = true
	entry.ResponseBody = []byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"查询到\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"解决方案\"}}]}\n\n" +
		"data: [DONE]\n\n")
	_, _, doc := BuildDocument(entry, "ai_model_log_", time.UTC, false, "")
	if doc.ResponseContext != "查询到解决方案" {
		t.Fatalf("responseContext = %q", doc.ResponseContext)
	}
	if doc.ModelMessageID != "" {
		t.Fatalf("stream modelMessageId must be empty like site samples, got %q", doc.ModelMessageID)
	}
	if len(doc.ResponseBody) != 4 || !doc.Stream {
		t.Fatalf("stream chunks = %d stream=%v", len(doc.ResponseBody), doc.Stream)
	}
	last, _ := base64.StdEncoding.DecodeString(doc.ResponseBody[3])
	if string(last) != "data: [DONE]\n\n" {
		t.Fatalf("last chunk = %q", last)
	}
}

func TestResponseContextOtherProtocols(t *testing.T) {
	anthropicStream := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Hi\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{}\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"!\"}}\n\n"
	if got := responseContext([]byte(anthropicStream), true); got != "Hi!" {
		t.Fatalf("anthropic stream = %q", got)
	}
	if got := responseContext([]byte(`{"content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"ok"}]}`), false); got != "ok" {
		t.Fatalf("anthropic = %q", got)
	}
	if got := responseContext([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"a"},{"type":"output_text","text":"b"}]}]}`), false); got != "ab" {
		t.Fatalf("responses = %q", got)
	}
	if got := responseContext([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}\n\n"), true); got != "x" {
		t.Fatalf("responses stream = %q", got)
	}
}

func TestDocIDFallsBackToStableHash(t *testing.T) {
	a := docIDOf(&Entry{ClientRequestID: "not-a-uuid"})
	b := docIDOf(&Entry{ClientRequestID: "not-a-uuid"})
	if a != b || len(a) != 32 {
		t.Fatalf("doc id = %q / %q", a, b)
	}
}

func TestEligibleSkipsSnapshotsWithoutStart(t *testing.T) {
	if Eligible(&Entry{}) {
		t.Fatal("entries without request start must be skipped")
	}
}

func TestMarshalDocumentKeepsHTML(t *testing.T) {
	raw, err := MarshalDocument(Document{ResponseContext: "<think>"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"responseContext":"<think>"`) {
		t.Fatalf("html escaped: %s", raw)
	}
	if !strings.HasPrefix(string(raw), `{"method":"","host":"","path":"","requestHeader":`) {
		t.Fatalf("field order changed: %.80s", raw)
	}
}

// Site stream sample duration=30, tokenDelay=131: duration only to the start
// of the answer, tokenDelay is the first token.
func TestBuildDocumentStreamTimingMatchesSite(t *testing.T) {
	entry := higressTestEntry()
	entry.Stream = true
	entry.ResponseBody = []byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
	firstWrite, complete, firstToken := int64(30), int64(140), 131
	entry.ClientFirstWriteMs, entry.ClientCompleteMs, entry.FirstTokenMs = &firstWrite, &complete, &firstToken
	_, _, doc := BuildDocument(entry, "ai_model_log_", time.UTC, false, "")
	if doc.Duration != 30 || doc.TokenDelay != 131 || doc.ResponseHeader["req-cost-time"] != "30" {
		t.Fatalf("duration=%d tokenDelay=%d req-cost-time=%s", doc.Duration, doc.TokenDelay, doc.ResponseHeader["req-cost-time"])
	}
	start := entry.RequestStartedAt.UnixMilli()
	if doc.ResponseHeader["resp-start-time"] != strconv.FormatInt(start+30, 10) {
		t.Fatalf("resp-start-time = %s", doc.ResponseHeader["resp-start-time"])
	}
}

// Site error sample: GET /v1/models unrouted 404, bodies null, empty token
// strings, routeName "-".
func TestBuildDocumentUnroutedErrorMatchesSite(t *testing.T) {
	entry := higressTestEntry()
	entry.Method, entry.Path, entry.RequestURI = "GET", "/v1/models", "/v1/models"
	entry.RequestBody, entry.ResponseBody = nil, nil
	entry.StatusCode = 404
	entry.GroupName, entry.APIKeyName = "", ""
	entry.InputTokens, entry.CacheReadTokens, entry.OutputTokens = 0, 0, 0
	entry.RequestStartedAt = time.Date(2026, 11, 10, 0, 59, 12, 948530000, time.UTC)
	_, _, doc := BuildDocument(entry, "ai_model_log_", time.UTC, true, "ai-route-{group}.internal")

	raw, err := MarshalDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["requestBody"] != nil || got["responseBody"] != nil {
		t.Fatalf("bodies must be null: %v %v", got["requestBody"], got["responseBody"])
	}
	for key, want := range map[string]any{
		"responseStatus": "404", "promptTokens": "", "completionTokens": "", "totalTokens": "",
		"routeName": "-", "tokenDelay": float64(0), "requestContext": "", "responseContext": "",
		"sTime": "2026-11-10T00:59:12.94853Z", "apiKey": "sk-m-raw",
	} {
		if got[key] != want {
			t.Fatalf("%s = %#v, want %#v", key, got[key], want)
		}
	}
	if rh := got["responseHeader"].(map[string]any); len(rh) != 1 || rh[":status"] != "404" {
		t.Fatalf("responseHeader = %v", rh)
	}
}

func TestBuildDocumentRoutedErrorWithoutUsageHasEmptyTokens(t *testing.T) {
	entry := higressTestEntry()
	entry.StatusCode = 400
	entry.ResponseBody = []byte(`{"error":{"message":"bad"}}`)
	entry.InputTokens, entry.CacheReadTokens, entry.OutputTokens = 0, 0, 0
	_, _, doc := BuildDocument(entry, "ai_model_log_", time.UTC, false, "")
	if doc.PromptTokens != "" || doc.CompletionTokens != "" || doc.TotalTokens != "" || doc.ResponseStatus != "400" {
		t.Fatalf("tokens = %q/%q/%q status=%q", doc.PromptTokens, doc.CompletionTokens, doc.TotalTokens, doc.ResponseStatus)
	}
	if doc.RouteName != entry.GroupName || len(doc.ResponseBody) != 1 {
		t.Fatalf("routed error must keep route and body: %q %d", doc.RouteName, len(doc.ResponseBody))
	}
}

// Site stream sample: only the raw delta.content is joined; reasoning and
// tool_calls are not, escapes stay as they are.
func TestStreamResponseContextKeepsRawEscapes(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"reasoning\":\" need\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"\\n\\n本条为 **任务**\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\" 说\\\"好\\\"\",\"reasoning_content\":null}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"function\":{\"arguments\":\"{\\\"content\\\":\\\"x\\\"}\"}}]}}]}\n\n" +
		"data: [DONE]\n\n"
	want := `\n\n本条为 **任务** 说\"好\"`
	if got := responseContext([]byte(body), true); got != want {
		t.Fatalf("responseContext = %q, want %q", got, want)
	}
}

func TestRouteNameTemplate(t *testing.T) {
	if got := routeName("ai-route-{group}.internal", "qwen3-a32b", "Qwen3-32B"); got != "ai-route-qwen3-a32b.internal" {
		t.Fatalf("route = %q", got)
	}
	if got := routeName("", "g", "m"); got != "g" {
		t.Fatalf("default route = %q", got)
	}
	if got := routeName("ai-route-{model}.internal", "g", "qwen36-27b"); got != "ai-route-qwen36-27b.internal" {
		t.Fatalf("model route = %q", got)
	}
}
