package reqlog

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	bulkPath = "/_bulk?filter_path=errors,items.*.status,items.*.error.type,items.*.error.reason"
	// maxESResponseBytes bounds what is read of an Elasticsearch response.
	maxESResponseBytes = 8 << 20
	// bulkBytesPerSecond is the slowest transfer a bulk request is given time
	// for beyond tuning.httpTimeout: a 90 MB document gets about 22 seconds
	// more, an ordinary batch nothing noticeable.
	bulkBytesPerSecond = 4 << 20
	timeLayout         = "2006-01-02T15:04:05.000Z"
	// indexMonthLayout fills the {yyyy.mm} of the index pattern.
	indexMonthLayout = "2006.01"
)

// maxDocumentBytes bounds one encoded document (its two NDJSON lines). A
// document larger than bulk_max_bytes is sent alone, so this is also the
// largest bulk request: below Elasticsearch's default http.max_content_length
// (100 MB), whatever the escaping of the bodies costs (see docPlan.fit). It is
// a variable only so tests can shrink it.
var maxDocumentBytes = 90 << 20

// indexPrefix is the index pattern without its month placeholder.
func (c *Config) indexPrefix() string { return strings.TrimSuffix(c.IndexPattern, monthPlaceholder) }

// readPrefixes are the prefixes of every pattern whose indices are read and
// expired: the current one first, then the legacy ones (never written).
func (c *Config) readPrefixes() []string {
	out := []string{c.indexPrefix()}
	for _, p := range c.LegacyIndexPatterns {
		out = append(out, strings.TrimSuffix(p, monthPlaceholder))
	}
	return out
}

// indexOf is the monthly index of a document whose @timestamp is t.
func (s *Service) indexOf(t time.Time) string {
	return s.cfg.indexPrefix() + t.UTC().Format(indexMonthLayout)
}

// indexWildcard matches every monthly index of the pattern.
func (s *Service) indexWildcard() string { return s.cfg.indexPrefix() + "*" }

// templateName is the name GateX stores its index template under: a name of
// its own, so a template another pipeline keeps for the same indices is never
// overwritten: "gatex-" and the prefix. The default pattern's template is
// gatex-body-log (not gatex-gatex-body-log). An explicit pattern keeps the
// name earlier versions gave it, even one that starts with "gatex-": a second
// template over the same indices at the same priority would be refused by
// Elasticsearch, and every document dropped.
func (s *Service) templateName() string {
	name := strings.TrimSuffix(s.cfg.indexPrefix(), "-")
	if s.cfg.IndexPattern == DefaultIndexPattern {
		return name
	}
	return "gatex-" + name
}

// newHTTPClient builds the Elasticsearch client: plain net/http, no redirects.
func newHTTPClient(es ESConfig) (*http.Client, error) {
	tlsConfig := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: es.TLSSkipVerify, //nolint:gosec // operator opt-in (es.tls_skip_verify)
	}
	if es.CAFile != "" {
		pem, err := os.ReadFile(es.CAFile)
		if err != nil {
			return nil, fmt.Errorf("es.ca_file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("es.ca_file holds no PEM certificate")
		}
		tlsConfig.RootCAs = pool
	}
	// No proxy unless es.proxy_url names one: the environment's HTTP(S)_PROXY
	// must never carry prompts or the Elasticsearch credentials.
	var proxy func(*http.Request) (*url.URL, error)
	if es.ProxyURL != "" {
		u, err := url.Parse(es.ProxyURL)
		if err != nil {
			return nil, errors.New("es.proxy_url is not a valid URL")
		}
		proxy = http.ProxyURL(u)
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:               proxy,
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig:     tlsConfig,
			TLSHandshakeTimeout: 5 * time.Second,
			MaxIdleConns:        4,
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     90 * time.Second,
			ForceAttemptHTTP2:   true,
		},
		// A redirect is a failed request: credentials never follow one.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// newRequest builds an authenticated Elasticsearch request. The writer and the
// reader share it, and the client it is sent with: same credentials, TLS
// settings and proxy rule, and no redirects.
func (s *Service) newRequest(ctx context.Context, method, path string, body []byte, contentType string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.ES.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("building the Elasticsearch request failed")
	}
	req.Header.Set("Content-Type", contentType)
	switch {
	case s.cfg.ES.APIKey != "":
		req.Header.Set("Authorization", "ApiKey "+s.cfg.ES.APIKey)
	case s.cfg.ES.Username != "" || s.cfg.ES.Password != "":
		req.SetBasicAuth(s.cfg.ES.Username, s.cfg.ES.Password)
	}
	return req, nil
}

// post sends one request. The error and the returned values never contain the
// request body or credentials.
func (s *Service) post(method, path string, body []byte, contentType string) (status int, respBody []byte, retryAfter time.Duration, err error) {
	ctx, cancel := context.WithTimeout(s.runCtx, s.requestTimeout(len(body)))
	defer cancel()
	req, err := s.newRequest(ctx, method, path, body, contentType)
	if err != nil {
		return 0, nil, 0, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err = io.ReadAll(io.LimitReader(resp.Body, maxESResponseBytes))
	if err != nil {
		return resp.StatusCode, nil, 0, err
	}
	return resp.StatusCode, respBody, parseRetryAfter(resp.Header.Get("Retry-After")), nil
}

// requestTimeout bounds a request with a body of n bytes: the fixed timeout,
// plus the time n bytes take at bulkBytesPerSecond.
func (s *Service) requestTimeout(n int) time.Duration {
	return s.tun.httpTimeout + time.Duration(int64(n)*int64(time.Second)/bulkBytesPerSecond)
}

// parseRetryAfter reads a Retry-After value (seconds or an HTTP date).
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
	}
	return 0
}

// sleep waits for d; false means the service is stopping.
func (s *Service) sleep(d time.Duration) bool {
	if d <= 0 {
		return !s.stopped.Load()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.stopCh:
		return false
	}
}

// run is the single writer goroutine.
func (s *Service) run() {
	defer close(s.done)
	if s.cfg.ES.ManageTemplate && !s.ensureTemplate() {
		// Stopped before the template existed: nothing may be written.
		s.dropQueued()
		return
	}
	b := &batch{}
	ticker := time.NewTicker(s.cfg.FlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			s.finalFlush(b)
			return
		case d := <-s.q:
			s.add(b, d)
		case <-ticker.C:
			s.flush(b)
		}
	}
}

// ensureTemplate PUTs the index template until Elasticsearch accepts it.
// Without it bodies would be indexed by dynamic mapping, so nothing is written
// before: while it fails the circuit is open and documents are dropped.
func (s *Service) ensureTemplate() bool {
	body, err := json.Marshal(templateBody(s.indexWildcard(), s.cfg.ES.NumberOfReplicas))
	if err != nil {
		s.log.Error("gatex reqlog: building the index template failed", "error", err)
		return false
	}
	wait := s.tun.templateRetry
	for {
		if s.stopped.Load() {
			return false
		}
		status, _, _, err := s.post(http.MethodPut, "/_index_template/"+s.templateName(), body, "application/json")
		if err == nil && status/100 == 2 {
			s.log.Info("gatex reqlog: index template installed", "template", s.templateName(), "pattern", s.indexWildcard())
			return true
		}
		s.log.Error("gatex reqlog: installing the index template failed; request logs are dropped until it succeeds",
			"status", status, "error", err, "retry_in", wait)
		s.openCircuit(wait)
		s.dropQueued()
		if !s.sleep(wait) {
			return false
		}
		wait = min(wait*2, s.tun.templateRetryMx)
	}
}

// templateBody is indexTemplate plus the configured index settings. With
// replicas nil the template carries no "settings" at all (Elasticsearch's
// defaults apply); otherwise index.number_of_replicas is set, which is what a
// single-node cluster needs (0) to keep its indices green.
func templateBody(pattern string, replicas *int) map[string]any {
	tmpl := indexTemplate(pattern)
	if replicas != nil {
		if inner, ok := tmpl["template"].(map[string]any); ok {
			inner["settings"] = map[string]any{"index": map[string]any{"number_of_replicas": *replicas}}
		}
	}
	return tmpl
}

// indexTemplate is the composable template of the monthly indices (pattern is
// the wildcard of the index pattern). The field names are AIStack's gateway
// body log; nothing is mapped dynamically, ids are exact (term queries on
// client_request_id / request_id), and bodies and headers are stored but not
// indexed.
func indexTemplate(pattern string) map[string]any {
	keyword := map[string]any{"type": "keyword"}
	date := map[string]any{"type": "date"}
	long := map[string]any{"type": "long"}
	integer := map[string]any{"type": "integer"}
	boolean := map[string]any{"type": "boolean"}
	body := map[string]any{"type": "text", "index": false}
	headers := map[string]any{"type": "object", "enabled": false}
	// The guard summary is an object of its own. dynamic:false is inherited by
	// inner objects, so every field that must be searchable is declared here:
	// an undeclared one would only reach _source.
	guard := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"schema_version":    integer,
			"final_action":      keyword,
			"data_level":        integer,
			"sensitive_content": boolean,
			"attachment_hit":    boolean,
			"masked":            boolean,
			"exempt_applied":    keyword,
			"snapshot_version":  long,
			"policy_version":    long,
			"hit_count":         integer,
			"excerpt_mode":      keyword,
		},
	}
	return map[string]any{
		"index_patterns": []string{pattern},
		"priority":       200,
		"template": map[string]any{
			"mappings": map[string]any{
				"dynamic": false,
				"properties": map[string]any{
					"@timestamp":              date,
					"created_at":              date,
					"started_at":              date,
					"client_request_id":       keyword,
					"request_id":              keyword,
					"user_id":                 long,
					"api_key_id":              long,
					"group_id":                long,
					"account_id":              long,
					"platform":                keyword,
					"method":                  keyword,
					"path":                    keyword,
					"path_truncated":          boolean,
					"model":                   keyword,
					"requested_model":         keyword,
					"upstream_model":          keyword,
					"status_code":             map[string]any{"type": "integer"},
					"response_id":             keyword,
					"stream":                  boolean,
					"client_aborted":          boolean,
					"duration_ms":             long,
					"request_header":          headers,
					"response_header":         headers,
					"request_content_type":    keyword,
					"request_body":            body,
					"request_body_bytes":      long,
					"request_body_truncated":  boolean,
					"response_body":           body,
					"response_body_bytes":     long,
					"response_body_truncated": boolean,
					"response_body_tail":      body,
					"body_omitted_reason":     keyword,
					"guard":                   guard,
				},
			},
		},
	}
}

// batch is the NDJSON of the documents waiting for the next bulk request;
// ends[i] is the offset just past document i (action line and source line).
type batch struct {
	buf  []byte
	ends []int
	// held is what the batch holds of the encode budget: the encoded size of
	// its documents (add charges it, reset hands it back).
	held int64
	// alone is the metadata (no bodies) of a document sent alone because it is
	// at least bulk_max_bytes: what is sent in its place when Elasticsearch
	// refuses it for its size (sendWithoutBodies).
	alone *docPlan
}

// reset empties the batch and returns the budget it held. A buffer that one
// oversized document grew far past limit (bulk_max_bytes) is given back
// instead of being kept for good.
func (b *batch) reset(limit int) (held int64) {
	if cap(b.buf) > 2*limit {
		b.buf = nil
	} else {
		b.buf = b.buf[:0]
	}
	b.ends = b.ends[:0]
	held, b.held, b.alone = b.held, 0, nil
	return held
}

type bulkAction struct {
	Index bulkActionMeta `json:"index"`
}

type bulkActionMeta struct {
	Index string `json:"_index"`
	ID    string `json:"_id"`
}

// Document is the stored document in AIStack's gateway body-log format: what
// the writer indexes and the reader returns. Headers are already allowlisted
// and bodies are verbatim. Tokens and cost are not here (PostgreSQL has them).
type Document struct {
	// Timestamp is the completion time; the month of the index is its month.
	Timestamp string `json:"@timestamp"`
	// CreatedAt equals Timestamp (AIStack's readers sort on either).
	CreatedAt string `json:"created_at"`
	StartedAt string `json:"started_at"`
	// ClientRequestID is the bare client request id: the document id, and the
	// join key of usage_logs.request_id ("client:" + it) and
	// ops_error_logs.client_request_id.
	ClientRequestID string `json:"client_request_id"`
	// RequestID is the server request id (the X-Request-Id of the answer).
	RequestID string `json:"request_id,omitempty"`
	UserID    int64  `json:"user_id"`
	APIKeyID  int64  `json:"api_key_id"`
	GroupID   *int64 `json:"group_id,omitempty"`
	// AccountID is the upstream account that served the request (the last one
	// tried), when the gateway selected one.
	AccountID      *int64 `json:"account_id,omitempty"`
	Platform       string `json:"platform,omitempty"`
	Method         string `json:"method"`
	Path           string `json:"path"`
	PathTruncated  bool   `json:"path_truncated,omitempty"`
	Model          string `json:"model,omitempty"`
	RequestedModel string `json:"requested_model,omitempty"`
	UpstreamModel  string `json:"upstream_model,omitempty"`
	StatusCode     int    `json:"status_code"`
	// ResponseID is the id the answer written to the client carried
	// (response_id.go); absent when it carried none.
	ResponseID    string `json:"response_id,omitempty"`
	Stream        bool   `json:"stream"`
	ClientAborted bool   `json:"client_aborted"`
	DurationMS    int64  `json:"duration_ms"`
	// RequestHeader and ResponseHeader are objects, as AIStack stores them.
	RequestHeader         HeaderMap `json:"request_header,omitempty"`
	ResponseHeader        HeaderMap `json:"response_header,omitempty"`
	RequestContentType    string    `json:"request_content_type,omitempty"`
	RequestBody           string    `json:"request_body,omitempty"`
	RequestBodyBytes      int64     `json:"request_body_bytes"`
	RequestBodyTruncated  bool      `json:"request_body_truncated"`
	ResponseBody          string    `json:"response_body,omitempty"`
	ResponseBodyBytes     int64     `json:"response_body_bytes"`
	ResponseBodyTruncated bool      `json:"response_body_truncated"`
	// ResponseBodyTail is the last 16 KiB of a truncated stream (not contiguous
	// with ResponseBody).
	ResponseBodyTail  string `json:"response_body_tail,omitempty"`
	BodyOmittedReason string `json:"body_omitted_reason,omitempty"`
	// Guard is the security dimension of the request: the verdict of the guard
	// gateway. Absent when the guard did not evaluate the request.
	Guard *GuardSummary `json:"guard,omitempty"`

	// hold is what a fetched document holds of the read budget (Release).
	hold *readHold
}

// GuardSummary is the guard verdict stored with a document. Its fields are the
// ones the index template declares (indexTemplate): a field added here must be
// declared there too, or it only reaches _source.
type GuardSummary struct {
	// SchemaVersion is the version of this summary object.
	SchemaVersion int `json:"schema_version"`
	// FinalAction is what the guard did: "allow" / "mask" / "block" / "warn".
	FinalAction string `json:"final_action"`
	// DataLevel is the highest data level the request was graded at.
	DataLevel int `json:"data_level"`
	// SensitiveContent reports that the request held sensitive content.
	SensitiveContent bool `json:"sensitive_content"`
	// AttachmentHit reports that a hit was in an attachment.
	AttachmentHit bool `json:"attachment_hit"`
	// Masked reports that the request body was masked in place. What the stored
	// request_body holds then depends on ExcerptMode: the inbound body under
	// raw_excerpt, the masked one under masked_context.
	Masked bool `json:"masked"`
	// ExemptApplied names the exemption that let the request through, if any.
	ExemptApplied string `json:"exempt_applied,omitempty"`
	// SnapshotVersion and PolicyVersion are the rule snapshot and the policy
	// the verdict was taken under.
	SnapshotVersion int64 `json:"snapshot_version"`
	PolicyVersion   int64 `json:"policy_version"`
	// HitCount is the number of rules that hit.
	HitCount int `json:"hit_count"`
	// ExcerptMode is the retention mode the audit row of this request was written
	// under. It is what makes Masked unambiguous: under raw_excerpt the stored
	// request_body is the inbound body, under masked_context it is the masked one,
	// and under strict_redacted there is no body at all. Empty means the guard did
	// not report one (a writer that predates the field).
	ExcerptMode string `json:"excerpt_mode,omitempty"`
}

// HeaderMap is a stored header object. Reading it accepts any JSON values (a
// document another pipeline wrote may hold numbers or lists) and keeps them as
// their JSON text.
type HeaderMap map[string]string

// UnmarshalJSON reads an object of strings or of any other JSON values.
func (h *HeaderMap) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if raw == nil {
		*h = nil
		return nil
	}
	out := make(HeaderMap, len(raw))
	for k, v := range raw {
		var s string
		if json.Unmarshal(v, &s) == nil {
			out[k] = s
			continue
		}
		out[k] = string(v)
	}
	*h = out
	return nil
}

// docPlan is one document ready to be written: its action line, the metadata
// of its source line (everything but the bodies, encoded by encoding/json) and
// its bodies as the captured bytes, escaped only as they are written into the
// batch (jsonbody.go). size is exactly what appendTo writes, known before any
// body is encoded.
type docPlan struct {
	src    Document // the metadata; its body fields stay empty
	action []byte   // the action line, newline included
	meta   []byte   // the source line without its closing "}\n"
	bodies [3]planBody
}

// planBody is one body member of the source line.
type planBody struct {
	key  string // the member name and the opening quote of the value
	raw  []byte
	size int // escapedLen(raw)
}

// The bodies of a docPlan, in the order they are written.
const (
	planRequest = iota
	planResponse
	planTail
)

// marshalLine encodes v as one NDJSON line (HTML characters left as they are).
func marshalLine(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// encodeMeta encodes the metadata again (after a flag changed).
func (p *docPlan) encodeMeta() error {
	line, err := marshalLine(&p.src)
	if err != nil {
		return err
	}
	// The bodies follow as further members: the closing "}\n" comes last.
	p.meta = line[:len(line)-2]
	return nil
}

// size is the exact length of what appendTo writes.
func (p *docPlan) size() int {
	n := len(p.action) + len(p.meta) + len("}\n")
	for _, b := range p.bodies {
		if len(b.raw) > 0 {
			n += len(b.key) + b.size + len(`"`)
		}
	}
	return n
}

// appendTo writes the two NDJSON lines of the document to dst.
func (p *docPlan) appendTo(dst []byte) []byte {
	dst = append(dst, p.action...)
	dst = append(dst, p.meta...)
	for _, b := range p.bodies {
		if len(b.raw) == 0 {
			continue
		}
		dst = append(dst, b.key...)
		dst = appendEscaped(dst, b.raw)
		dst = append(dst, '"')
	}
	return append(dst, '}', '\n')
}

// omitBodies leaves every body out, for reason.
func (p *docPlan) omitBodies(reason string) error {
	for i := range p.bodies {
		p.bodies[i].raw, p.bodies[i].size = nil, 0
	}
	p.src.RequestBodyTruncated, p.src.ResponseBodyTruncated = false, false
	p.src.BodyOmittedReason = reason
	return p.encodeMeta()
}

// fit makes a document larger than maxDocumentBytes fit. The body whose
// escaping is larger is cut first, by as many escaped bytes as the document is
// over (to within one character), the other only when that is not enough. A
// cut body keeps a prefix of the captured bytes that ends on a character
// boundary (invalid bytes stay and are written as U+FFFD, as everywhere) and is
// marked truncated; its _bytes field keeps the size the gateway saw. When the
// metadata alone is too large, the bodies are left out (too_large).
func (p *docPlan) fit() error {
	over := p.size() - maxDocumentBytes
	if over <= 0 {
		return nil
	}
	order := [2]int{planRequest, planResponse}
	if p.bodies[planResponse].size > p.bodies[planRequest].size {
		order = [2]int{planResponse, planRequest}
	}
	for _, i := range order {
		b := &p.bodies[i]
		if over <= 0 || len(b.raw) == 0 {
			continue
		}
		if b.size > over {
			n, size := escapedPrefix(b.raw, b.size-over)
			over -= b.size - size
			b.raw, b.size = b.raw[:n], size
		} else {
			over -= len(b.key) + b.size + len(`"`)
			b.raw, b.size = nil, 0
		}
		if i == planRequest {
			p.src.RequestBodyTruncated = true
		} else {
			p.src.ResponseBodyTruncated = true
		}
	}
	if err := p.encodeMeta(); err != nil {
		return err
	}
	if p.size() <= maxDocumentBytes {
		return nil
	}
	return p.omitBodies(omitTooLarge)
}

// encode writes the two NDJSON lines of d, made to fit maxDocumentBytes.
func (s *Service) encode(d *document) ([]byte, error) {
	p, err := s.plan(d)
	if err == nil {
		err = p.fit()
	}
	if err != nil {
		return nil, err
	}
	return p.appendTo(make([]byte, 0, p.size())), nil
}

// plan builds the docPlan of d. Bodies are stored verbatim: a body of
// undeclared type that is not UTF-8 text is omitted as binary; one of a
// declared text type is kept whatever it holds (invalid bytes are written as
// U+FFFD, three bytes each).
func (s *Service) plan(d *document) (*docPlan, error) {
	completed := d.completedAt.UTC()
	p := &docPlan{}
	p.src = Document{
		Timestamp:             completed.Format(timeLayout),
		CreatedAt:             completed.Format(timeLayout),
		StartedAt:             d.startedAt.UTC().Format(timeLayout),
		ClientRequestID:       d.id,
		RequestID:             d.serverRequestID,
		UserID:                d.userID,
		APIKeyID:              d.apiKeyID,
		GroupID:               d.groupID,
		AccountID:             d.accountID,
		Platform:              d.platform,
		Method:                d.method,
		Path:                  d.path,
		PathTruncated:         d.pathTruncated,
		Model:                 d.model,
		RequestedModel:        d.requestedModel,
		UpstreamModel:         d.upstreamModel,
		StatusCode:            d.status,
		ResponseID:            d.responseID,
		Stream:                d.stream,
		ClientAborted:         d.clientAborted,
		DurationMS:            d.completedAt.Sub(d.startedAt).Milliseconds(),
		RequestHeader:         d.reqHeaders,
		ResponseHeader:        d.respHeaders,
		RequestContentType:    d.reqContentType,
		RequestBodyBytes:      d.reqBytes,
		RequestBodyTruncated:  d.reqTruncated,
		ResponseBodyBytes:     d.respBytes,
		ResponseBodyTruncated: d.respTruncated,
		BodyOmittedReason:     d.omitted,
		Guard:                 d.guard,
	}
	var req, resp, tail []byte
	if len(d.reqBody) > 0 {
		text, ok := textHead(d.reqBody, d.reqTruncated)
		switch {
		case ok:
			req = text
		case d.reqSniff:
			p.src.RequestBodyTruncated = false
			if p.src.BodyOmittedReason == "" {
				p.src.BodyOmittedReason = omitBinary
			}
		default:
			req = d.reqBody
		}
	}
	if len(d.respBody) > 0 {
		text, ok := textHead(d.respBody, d.respTruncated)
		switch {
		case ok:
			resp = text
		case d.respSniff:
			p.src.ResponseBodyTruncated = false
			if p.src.BodyOmittedReason == "" {
				p.src.BodyOmittedReason = omitBinary
			}
		default:
			resp = d.respBody
		}
		if len(d.respTail) > 0 && (ok || !d.respSniff) {
			if t, tailOK := textTail(d.respTail); tailOK {
				tail = t
			} else if !d.respSniff {
				tail = d.respTail
			}
		}
	}
	// The member names are the json tags of Document's body fields.
	p.bodies = [3]planBody{
		{key: `,"request_body":"`, raw: req},
		{key: `,"response_body":"`, raw: resp},
		{key: `,"response_body_tail":"`, raw: tail},
	}
	for i := range p.bodies {
		p.bodies[i].size = escapedLen(p.bodies[i].raw)
	}
	var err error
	if p.action, err = marshalLine(bulkAction{Index: bulkActionMeta{Index: s.indexOf(completed), ID: d.id}}); err != nil {
		return nil, err
	}
	if err := p.encodeMeta(); err != nil {
		return nil, err
	}
	return p, nil
}

// add encodes d into the batch and flushes when the batch is full.
//
// Memory: the encoded document is written straight into the batch buffer
// (growBuffer: a document sent alone gets exactly its size) and is charged to
// the writer's encode budget before it is written; it stays charged until the
// batch is sent (batch.reset). The raw bodies it is made of stay charged to
// the in-flight budget until it is written, then are released. Should the
// encode budget ever not hold it, it is written without bodies
// (body_omitted_reason budget).
func (s *Service) add(b *batch, d *document) {
	p, err := s.plan(d)
	if err == nil {
		err = p.fit()
	}
	if err != nil {
		s.discard(d)
		s.stats.rejected.Add(1)
		s.warnRateLimited(&s.warnEncode, "gatex reqlog: encoding a document failed", "error", err)
		return
	}
	size := p.size()
	if len(b.ends) > 0 && len(b.buf)+size > s.cfg.BulkMaxBytes {
		s.flush(b)
	}
	if !s.reserveEncoded(int64(size)) {
		s.stats.droppedBudget.Add(1)
		if err := p.omitBodies(omitBudget); err != nil {
			s.discard(d)
			s.stats.rejected.Add(1)
			return
		}
		size = p.size()
		// Metadata only, which capture already bounded: always charged.
		s.encoded.Add(int64(size))
	}
	b.held += int64(size)
	b.buf = p.appendTo(growBuffer(b.buf, size, s.cfg.BulkMaxBytes))
	b.ends = append(b.ends, len(b.buf))
	s.discard(d)
	if size >= s.cfg.BulkMaxBytes {
		// Sent alone (the batch was flushed before it). Keep what could stand in
		// for it, without the bodies: they belong to d, which is gone.
		for i := range p.bodies {
			p.bodies[i].raw = nil
		}
		b.alone = p
	}
	if len(b.buf) >= s.cfg.BulkMaxBytes {
		s.flush(b)
	}
}

// finalFlush is the bounded flush of Stop: one attempt per batch, no retries.
func (s *Service) finalFlush(b *batch) {
	for {
		select {
		case d := <-s.q:
			s.add(b, d)
		default:
			s.flush(b)
			return
		}
	}
}

type bulkResponse struct {
	Errors bool                  `json:"errors"`
	Items  []map[string]bulkItem `json:"items"`
}

type bulkItem struct {
	Status int `json:"status"`
	Error  *struct {
		Type   string `json:"type"`
		Reason string `json:"reason"`
	} `json:"error"`
}

// flush sends the batch and empties it. Whatever happens, the batch is gone
// afterwards: written, rejected, or lost with a failed batch.
func (s *Service) flush(b *batch) {
	n := len(b.ends)
	if n == 0 {
		return
	}
	defer func() { s.encoded.Add(-b.reset(s.cfg.BulkMaxBytes)) }()
	if s.circuitIsOpen() {
		s.stats.droppedCircuit.Add(uint64(n))
		return
	}
	resp, outcome := s.sendBulk(b.buf, n, true, b.alone != nil)
	switch {
	case outcome == bulkFailed:
		return
	case outcome == bulkRefused, b.alone != nil && refusedForSize(resp):
		s.sendWithoutBodies(b.alone)
		return
	}
	retry, _ := s.settle(resp, n, false)
	if len(retry) == 0 {
		return
	}
	// Items refused with 429/5xx get exactly one more request, after the same
	// backoff a refused batch gets. While stopping there is no time for it.
	if !s.sleep(s.tun.retryBackoff) {
		s.stats.rejected.Add(uint64(len(retry)))
		return
	}
	again := b.buf // every item: the batch as it is, no copy
	if len(retry) < n {
		again = nil
		for _, i := range retry {
			start := 0
			if i > 0 {
				start = b.ends[i-1]
			}
			again = append(again, b.buf[start:b.ends[i]]...)
		}
	}
	resp, outcome = s.sendBulk(again, len(retry), false, b.alone != nil)
	switch {
	case outcome == bulkFailed:
		return
	case outcome == bulkRefused, b.alone != nil && refusedForSize(resp):
		s.sendWithoutBodies(b.alone)
		return
	}
	// Elasticsearch still pushes back on most of the batch: stop feeding it.
	if _, busy := s.settle(resp, len(retry), true); 2*busy > n {
		s.openCircuit(s.tun.circuitOpen)
		s.dropQueued()
		s.warnRateLimited(&s.warnOverload, "gatex reqlog: Elasticsearch is overloaded (most items answered 429/5xx); capture paused",
			"busy_items", busy, "batch", n, "paused_for", s.tun.circuitOpen)
	}
}

// isTimeout reports a request that ran into its deadline (a hanging or
// unreachable Elasticsearch), as opposed to one that failed fast.
func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// sendWithoutBodies stands in for a document sent alone that Elasticsearch
// refused for its size: it counts as rejected, and its metadata is sent once
// more without the bodies (body_omitted_reason too_large), so the call keeps
// its detail. That second request is an ordinary one: if it fails too,
// Elasticsearch is in trouble and the usual failure handling applies.
func (s *Service) sendWithoutBodies(p *docPlan) {
	s.stats.rejected.Add(1)
	s.warnRateLimited(&s.warnRejected, "gatex reqlog: Elasticsearch refused a large document (413/429); it is written again without its bodies")
	if p == nil || p.omitBodies(omitTooLarge) != nil {
		return
	}
	if resp, outcome := s.sendBulk(p.appendTo(nil), 1, true, false); outcome == bulkSent {
		s.settle(resp, 1, true)
	}
}

// refusedForSize reports the one item of a document sent alone answered 413
// or 429: the request was accepted, but the node holding the primary refused
// the document (its indexing pressure limit, on a cluster of several nodes).
// Sent again with the same bytes it would be refused again, and counted as
// Elasticsearch being overloaded.
func refusedForSize(resp bulkResponse) bool {
	item, ok := bulkItemAt(resp, 0)
	return ok && (item.Status == http.StatusRequestEntityTooLarge || item.Status == http.StatusTooManyRequests)
}

// closedMidBody reports a request Elasticsearch cut off while it was still
// being sent (a 413 answered before the body was read, then the connection
// closed): the write fails with a broken pipe or a reset, unlike an
// Elasticsearch that is down (refused connection) or hangs (timeout).
func closedMidBody(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET)
}

// bulkOutcome is how a bulk request ended.
type bulkOutcome int

const (
	bulkSent    bulkOutcome = iota // answered 2xx: the items say the rest
	bulkFailed                     // given up on: failed batch, circuit opened, queue dropped
	bulkRefused                    // a document sent alone refused for its size (413/429)
)

// sendBulk posts one bulk body. A transport error, 429 or 5xx is retried with
// backoff when retry is set; giving up counts a failed batch, opens the
// circuit and drops what is queued (bulkFailed).
//
// alone: the body is one document sent alone for its size. Elasticsearch
// answering it 413 (larger than http.max_content_length) or 429 (its indexing
// pressure limit), or cutting it off mid-body (closedMidBody), is about that
// document, not about Elasticsearch's health: bulkRefused at once, no retry
// with the same bytes, the circuit stays closed. (Its item answered 413/429 in
// an accepted request is the same: flush, refusedForSize.)
func (s *Service) sendBulk(body []byte, docs int, retry, alone bool) (bulkResponse, bulkOutcome) {
	var (
		status int
		err    error
	)
	for attempt := 0; ; attempt++ {
		var (
			respBody   []byte
			retryAfter time.Duration
		)
		status, respBody, retryAfter, err = s.post(http.MethodPost, bulkPath, body, "application/x-ndjson")
		if err == nil && status/100 == 2 {
			var resp bulkResponse
			if err = json.Unmarshal(respBody, &resp); err == nil {
				return resp, bulkSent
			}
			err = errors.New("unreadable bulk response")
		}
		if alone && (err == nil && (status == http.StatusRequestEntityTooLarge || status == http.StatusTooManyRequests) || closedMidBody(err)) {
			return bulkResponse{}, bulkRefused
		}
		retryable := err != nil || status == http.StatusTooManyRequests || status >= 500
		// A timeout is not retried: every retry of a hanging Elasticsearch
		// would cost another full timeout before the circuit opens.
		if !retry || !retryable || isTimeout(err) || attempt >= s.tun.maxRetries || s.stopped.Load() {
			break
		}
		wait := s.tun.retryBackoff << attempt
		if status == http.StatusTooManyRequests && retryAfter > 0 {
			wait = min(retryAfter, s.tun.maxRetryAfter)
		}
		if !s.sleep(wait) {
			break
		}
	}
	s.stats.failedBatches.Add(1)
	s.log.Error("gatex reqlog: bulk request failed; documents dropped and capture paused",
		"status", status, "error", err, "documents", docs, "paused_for", s.tun.circuitOpen)
	s.openCircuit(s.tun.circuitOpen)
	s.dropQueued()
	return bulkResponse{}, bulkFailed
}

// settle counts the per-item results of an accepted bulk request. It returns
// the positions that may be retried (429/5xx, unless final) and how many items
// were answered 429/5xx.
func (s *Service) settle(resp bulkResponse, docs int, final bool) (retry []int, busy int) {
	if !resp.Errors {
		s.stats.written.Add(uint64(docs))
		return nil, 0
	}
	var (
		rejected    int
		firstStatus int
		firstType   string
		firstReason string
	)
	for i := 0; i < docs; i++ {
		item, ok := bulkItemAt(resp, i)
		switch {
		case ok && item.Status/100 == 2:
			s.stats.written.Add(1)
			continue
		case ok && (item.Status == http.StatusTooManyRequests || item.Status >= 500):
			busy++
			if !final {
				retry = append(retry, i)
				continue
			}
		}
		rejected++
		if rejected == 1 && ok {
			firstStatus = item.Status
			if item.Error != nil {
				firstType, firstReason = item.Error.Type, truncateText(item.Error.Reason, 256)
			}
		}
	}
	if rejected > 0 {
		s.stats.rejected.Add(uint64(rejected))
		s.warnRateLimited(&s.warnRejected, "gatex reqlog: Elasticsearch rejected documents",
			"count", rejected, "status", firstStatus, "type", firstType, "reason", firstReason)
	}
	return retry, busy
}

func bulkItemAt(resp bulkResponse, i int) (bulkItem, bool) {
	if i >= len(resp.Items) {
		return bulkItem{}, false
	}
	for _, item := range resp.Items[i] {
		return item, true
	}
	return bulkItem{}, false
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}
