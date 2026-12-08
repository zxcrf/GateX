package logmirror

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

// This file is AIStack's service/body_log_higress_format.go (the document and
// its builder), ported unchanged in behaviour. Entry carries the fields
// AIStack's BodyLogEntry gives the builder; capture.go fills it from what
// GateX knows about a request (see there for the fields GateX derives).

// Entry is one captured request, the input of BuildDocument.
type Entry struct {
	Timestamp        time.Time // when the request was finished
	RequestStartedAt time.Time

	ClientRequestID string
	RequestID       string

	Method     string
	Host       string
	Scheme     string
	Path       string
	RequestURI string

	// RequestHeader has the credentials redacted; RawRequestHeader (only with
	// raw_credentials) does not.
	RequestHeader    map[string]string
	RawRequestHeader map[string]string

	// APIKey is the masked key (MaskAPIKey); RawAPIKey only with raw_credentials.
	APIKey     string
	RawAPIKey  string
	APIKeyName string
	GroupName  string

	RequestedModel string
	Model          string
	IPAddress      string

	RequestBody    []byte
	ResponseBody   []byte
	ResponseHeader map[string]string
	ResponseID     string
	StatusCode     int
	Stream         bool

	InputTokens         int
	CacheReadTokens     int
	CacheCreationTokens int
	OutputTokens        int

	FirstTokenMs                *int
	ClientFirstWriteMs          *int64
	ClientCompleteMs            *int64
	GatewayToClientFirstWriteMs *int64
	DurationMs                  *int

	SecurityDenied bool

	// pending: fields still to be derived from the bodies (capture.go).
	pending *pendingScan
}

// Document is the _source of the site's Higress/MSE AI gateway index
// ai_model_log_YYYYMM. Field order, names and value types (tokens are strings,
// bodies base64) follow the site's samples.
type Document struct {
	Method           string            `json:"method"`
	Host             string            `json:"host"`
	Path             string            `json:"path"`
	RequestHeader    map[string]string `json:"requestHeader"`
	RequestBody      *string           `json:"requestBody"`
	UUID             string            `json:"uuid"`
	ResponseHeader   map[string]string `json:"responseHeader"`
	ResponseBody     []string          `json:"responseBody"`
	STime            string            `json:"sTime"`
	Duration         int64             `json:"duration"`
	APIKey           string            `json:"apiKey"`
	APIKeySearch     string            `json:"apiKeySearch"`
	ResponseStatus   string            `json:"responseStatus"`
	Stream           bool              `json:"stream"`
	PromptTokens     string            `json:"promptTokens"`
	CompletionTokens string            `json:"completionTokens"`
	TotalTokens      string            `json:"totalTokens"`
	TokenDelay       int64             `json:"tokenDelay"`
	LogRecord        bool              `json:"logRecord"`
	ModelMessageID   string            `json:"modelMessageId"`
	ResponseContext  string            `json:"responseContext"`
	Comment          string            `json:"comment"`
	RequestClient    string            `json:"requestClient"`
	RequestContext   string            `json:"requestContext"`
	RouteName        string            `json:"routeName"`
	SafecheckStatus  string            `json:"safecheckStatus"`
	SecurityDenied   bool              `json:"securityDenied"`
}

// The site's sTime drops trailing zeros of the microseconds (.94853Z).
const sTimeLayout = "2006-01-02T15:04:05.999999Z"

// unroutedRouteName is the site's routeName of a request that matched no route
// (GET /v1/models 404).
const unroutedRouteName = "-"

// contentPattern takes the raw JSON text of "content":"..." (escapes such as
// \n kept), like the site's responseContext.
var contentPattern = regexp.MustCompile(`"content"\s*:\s*"((?:[^"\\]|\\.)*)"`)

// Eligible accepts HTTP request snapshots only; without a start time there is
// no access log entry.
func Eligible(e *Entry) bool {
	return e != nil && !e.RequestStartedAt.IsZero()
}

// BuildDocument returns the target index, the document id and the document.
// loc selects the month of the index and of the uuid suffix. The route name
// template knows {group} and {model}; empty means {group}.
func BuildDocument(entry *Entry, indexPrefix string, loc *time.Location, rawCredentials bool, routeNameTemplate string) (string, string, Document) {
	if loc == nil {
		loc = time.Local
	}
	start := entry.RequestStartedAt
	if start.IsZero() {
		start = entry.Timestamp
	}
	month := start.In(loc).Format("200601")
	docID := docIDOf(entry) + "-" + month

	apiKey := entry.APIKey
	if rawCredentials && entry.RawAPIKey != "" {
		apiKey = entry.RawAPIKey
	}
	requestedModel := entry.RequestedModel
	if requestedModel == "" {
		requestedModel = entry.Model
	}

	doc := Document{
		Method:         entry.Method,
		Host:           entry.Host,
		Path:           entry.Path,
		RequestHeader:  requestHeaderOf(entry, rawCredentials, requestedModel),
		UUID:           docID,
		ResponseHeader: map[string]string{},
		ResponseBody:   []string{},
		STime:          start.UTC().Format(sTimeLayout),
		APIKey:         apiKey,
		APIKeySearch:   apiKeySearch(apiKey),
		LogRecord:      true,
		RequestClient:  "user",
		RequestContext: requestContext(entry.RequestBody),
	}
	// No request body (GET and the like): requestBody is null, like the site.
	if len(entry.RequestBody) > 0 {
		encoded := base64.StdEncoding.EncodeToString(entry.RequestBody)
		doc.RequestBody = &encoded
	}
	doc.SecurityDenied = entry.SecurityDenied

	// No response reached the gateway (the client left): only the request side.
	if hasNoResponse(entry) {
		return indexPrefix + month, docID, doc
	}

	duration := durationMs(entry, start)
	doc.Duration = duration
	doc.ResponseStatus = strconv.Itoa(entry.StatusCode)
	doc.Stream = entry.Stream
	doc.ResponseBody = responseChunks(entry.ResponseBody, entry.Stream)
	prompt := entry.InputTokens + entry.CacheReadTokens + entry.CacheCreationTokens
	// An error without usage has empty token strings, not "0".
	if entry.StatusCode < http.StatusBadRequest || prompt+entry.OutputTokens > 0 {
		doc.PromptTokens = strconv.Itoa(prompt)
		doc.CompletionTokens = strconv.Itoa(entry.OutputTokens)
		doc.TotalTokens = strconv.Itoa(prompt + entry.OutputTokens)
	}
	// The site's stream records carry no response id; only non-stream ones do.
	if !entry.Stream {
		doc.ModelMessageID = entry.ResponseID
	}
	doc.ResponseContext = responseContext(entry.ResponseBody, entry.Stream)
	doc.RouteName = routeName(routeNameTemplate, entry.GroupName, requestedModel)
	// A request whose key was not resolved is the site's unrouted request: the
	// response header is only :status, without timing or first token.
	if entry.APIKeyName == "" && entry.GroupName == "" {
		doc.ResponseHeader = map[string]string{":status": doc.ResponseStatus}
		return indexPrefix + month, docID, doc
	}
	doc.ResponseHeader = responseHeaderOf(entry, start, duration)
	doc.TokenDelay = tokenDelayMs(entry)
	return indexPrefix + month, docID, doc
}

// MarshalDocument does not escape HTML: <think> and the like stay as they are,
// like the site.
func MarshalDocument(doc Document) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func hasNoResponse(entry *Entry) bool {
	return entry.StatusCode == 0 || (entry.StatusCode == statusClientClosedRequest && len(entry.ResponseBody) == 0)
}

// statusClientClosedRequest is nginx's 499: the client left before an answer.
const statusClientClosedRequest = 499

// docIDOf takes the 32 hex digits of the request id, like the site's uuid.
func docIDOf(entry *Entry) string {
	for _, candidate := range []string{entry.ClientRequestID, entry.RequestID} {
		if parsed, err := uuid.Parse(strings.TrimSpace(candidate)); err == nil {
			return strings.ReplaceAll(parsed.String(), "-", "")
		}
	}
	seed := entry.ClientRequestID + "|" + entry.RequestID
	if strings.Trim(seed, "|") == "" {
		return strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	return strings.ReplaceAll(uuid.NewSHA1(uuid.NameSpaceOID, []byte(seed)).String(), "-", "")
}

func apiKeySearch(apiKey string) string {
	var b strings.Builder
	for _, r := range apiKey {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			_, _ = b.WriteRune(r)
		}
	}
	return b.String()
}

func requestHeaderOf(entry *Entry, rawCredentials bool, requestedModel string) map[string]string {
	source := entry.RequestHeader
	if rawCredentials && entry.RawRequestHeader != nil {
		source = entry.RawRequestHeader
	}
	out := make(map[string]string, len(source)+8)
	for key, value := range source {
		out[strings.ToLower(key)] = value
	}
	path := entry.RequestURI
	if path == "" {
		path = entry.Path
	}
	scheme := entry.Scheme
	if scheme == "" {
		scheme = "http"
	}
	out[":authority"] = entry.Host
	out[":method"] = entry.Method
	out[":path"] = path
	out[":scheme"] = scheme
	setIfAbsent := func(key, value string) {
		if value == "" {
			return
		}
		if _, ok := out[key]; !ok {
			out[key] = value
		}
	}
	setIfAbsent("x-request-id", entry.ClientRequestID)
	setIfAbsent("x-higress-llm-model", requestedModel)
	setIfAbsent("x-mse-consumer", entry.APIKeyName)
	setIfAbsent("x-forwarded-for", entry.IPAddress)
	setIfAbsent("x-forwarded-proto", scheme)
	return out
}

func responseHeaderOf(entry *Entry, start time.Time, duration int64) map[string]string {
	out := make(map[string]string, len(entry.ResponseHeader)+6)
	for key, value := range entry.ResponseHeader {
		out[strings.ToLower(key)] = value
	}
	out[":status"] = strconv.Itoa(entry.StatusCode)
	startMs := start.UnixMilli()
	firstWrite := int64(0)
	if entry.ClientFirstWriteMs != nil {
		firstWrite = *entry.ClientFirstWriteMs
	}
	if _, ok := out["date"]; !ok {
		out["date"] = start.Add(time.Duration(firstWrite) * time.Millisecond).UTC().Format(http.TimeFormat)
	}
	out["req-arrive-time"] = strconv.FormatInt(startMs, 10)
	out["req-cost-time"] = strconv.FormatInt(duration, 10)
	out["resp-start-time"] = strconv.FormatInt(startMs+duration, 10)
	if entry.GatewayToClientFirstWriteMs != nil {
		out["x-envoy-upstream-service-time"] = strconv.FormatInt(*entry.GatewayToClientFirstWriteMs, 10)
	}
	return out
}

// durationMs is the site's req-cost-time: from arrival to the start of the
// answer (resp-start-time - req-arrive-time). A non-stream answer starts with
// its body, so it is about the whole time; a stream only to its first write,
// which may be less than tokenDelay.
func durationMs(entry *Entry, start time.Time) int64 {
	if entry.ClientFirstWriteMs != nil {
		return *entry.ClientFirstWriteMs
	}
	if entry.ClientCompleteMs != nil {
		return *entry.ClientCompleteMs
	}
	if entry.DurationMs != nil {
		return int64(*entry.DurationMs)
	}
	if !entry.Timestamp.IsZero() && entry.Timestamp.After(start) {
		return entry.Timestamp.Sub(start).Milliseconds()
	}
	return 0
}

// tokenDelayMs prefers the gateway's first-token time, else the first write to
// the client.
func tokenDelayMs(entry *Entry) int64 {
	if entry.FirstTokenMs != nil {
		return int64(*entry.FirstTokenMs)
	}
	if entry.ClientFirstWriteMs != nil {
		return *entry.ClientFirstWriteMs
	}
	return 0
}

func routeName(template, group, model string) string {
	if group == "" {
		return unroutedRouteName
	}
	if strings.TrimSpace(template) == "" {
		return group
	}
	return strings.NewReplacer("{group}", group, "{model}", model).Replace(template)
}

// responseChunks: a non-stream answer is one chunk; a stream is split into its
// SSE events, each with its separator. An answer with an empty body is null,
// like the site.
func responseChunks(body []byte, stream bool) []string {
	if len(body) == 0 {
		return nil
	}
	if !stream {
		return []string{base64.StdEncoding.EncodeToString(body)}
	}
	normalized := bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
	parts := bytes.SplitAfter(normalized, []byte("\n\n"))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(bytes.TrimSpace(part)) == 0 {
			continue
		}
		out = append(out, base64.StdEncoding.EncodeToString(part))
	}
	return out
}

// requestContext is the raw messages, like the site; Responses and completion
// requests fall back to input / prompt.
func requestContext(body []byte) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	for _, path := range []string{"messages", "input", "prompt"} {
		value := gjson.GetBytes(body, path)
		if !value.Exists() {
			continue
		}
		if value.Type == gjson.String {
			return value.String()
		}
		return value.Raw
	}
	return ""
}

// responseContext is the raw JSON text of the content field (escapes such as
// \n are not decoded), like the site: the first one of a non-stream answer,
// the first one of every SSE event of a stream, joined.
// The site cuts at \" and takes only the first event of a network segment;
// the full text is joined here, those two losses are not reproduced.
// Protocols without a content field (Anthropic, Responses) are parsed.
func responseContext(body []byte, stream bool) string {
	if len(body) == 0 {
		return ""
	}
	if !stream {
		if m := contentPattern.FindSubmatch(body); m != nil {
			return string(m[1])
		}
		if gjson.ValidBytes(body) {
			return nonStreamContent(gjson.ParseBytes(body))
		}
		return ""
	}
	normalized := bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
	var raw strings.Builder
	matched := false
	for _, event := range bytes.Split(normalized, []byte("\n\n")) {
		if m := contentPattern.FindSubmatch(event); m != nil {
			matched = true
			_, _ = raw.Write(m[1])
		}
	}
	if matched {
		return raw.String()
	}
	var b strings.Builder
	for _, line := range bytes.Split(normalized, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(payload) == 0 || string(payload) == "[DONE]" || !gjson.ValidBytes(payload) {
			continue
		}
		event := gjson.ParseBytes(payload)
		switch event.Get("type").String() {
		case "content_block_delta":
			if event.Get("delta.type").String() == "text_delta" {
				_, _ = b.WriteString(rawString(event.Get("delta.text")))
			}
		case "response.output_text.delta":
			_, _ = b.WriteString(rawString(event.Get("delta")))
		}
	}
	return b.String()
}

// rawString is a JSON string without its quotes, escapes kept like the
// content field.
func rawString(value gjson.Result) string {
	if value.Type != gjson.String || len(value.Raw) < 2 {
		return ""
	}
	return value.Raw[1 : len(value.Raw)-1]
}

func nonStreamContent(root gjson.Result) string {
	if content := root.Get("choices.0.message.content"); content.Exists() {
		if content.Type == gjson.String {
			return rawString(content)
		}
		return joinTextParts(content, "text")
	}
	if content := root.Get("content"); content.IsArray() {
		return joinTextParts(content, "text")
	}
	if text := root.Get("output_text"); text.Exists() && text.Type == gjson.String {
		return rawString(text)
	}
	if output := root.Get("output"); output.IsArray() {
		var b strings.Builder
		output.ForEach(func(_, item gjson.Result) bool {
			item.Get("content").ForEach(func(_, part gjson.Result) bool {
				if part.Get("type").String() == "output_text" {
					_, _ = b.WriteString(rawString(part.Get("text")))
				}
				return true
			})
			return true
		})
		return b.String()
	}
	return ""
}

func joinTextParts(parts gjson.Result, textType string) string {
	var b strings.Builder
	parts.ForEach(func(_, part gjson.Result) bool {
		if part.Get("type").String() == textType {
			_, _ = b.WriteString(rawString(part.Get("text")))
		}
		return true
	})
	return b.String()
}
