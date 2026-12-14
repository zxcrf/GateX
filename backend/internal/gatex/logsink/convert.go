package logsink

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// keyInfo is what the request log does not store about the API key of a
// request: the key itself, its name and the name of the request's group.
type keyInfo struct {
	Key       string
	Name      string
	GroupName string
}

// statusClientClosedRequest is nginx's 499: the client left before an answer.
const statusClientClosedRequest = 499

// entryOf rebuilds the log mirror's view of a request from its request-log
// document, so the line is the very _source the mirror would have written.
func entryOf(doc *reqlog.Document, key keyInfo, rawCredentials bool) *logmirror.Entry {
	completed, _ := time.Parse(time.RFC3339Nano, doc.Timestamp)
	started, err := time.Parse(time.RFC3339Nano, doc.StartedAt)
	if err != nil {
		started = completed
	}
	status := doc.StatusCode
	if doc.ClientAborted && doc.ResponseBodyBytes == 0 {
		// Nothing was sent and the client is gone: no answer (the mirror's rule).
		status = statusClientClosedRequest
	}
	e := &logmirror.Entry{
		Timestamp:        completed.UTC(),
		RequestStartedAt: started.UTC(),
		ClientRequestID:  doc.ClientRequestID,
		RequestID:        doc.RequestID,
		Method:           doc.Method,
		Host:             doc.Host,
		Scheme:           doc.Scheme,
		Path:             doc.Path,
		RequestURI:       doc.Path,
		APIKey:           logmirror.MaskAPIKey(key.Key),
		APIKeyName:       key.Name,
		GroupName:        key.GroupName,
		RequestedModel:   doc.RequestedModel,
		Model:            doc.Model,
		IPAddress:        doc.ClientIP,
		ResponseHeader:   map[string]string(doc.ResponseHeader),
		ResponseID:       doc.ResponseID,
		StatusCode:       status,
		Stream:           doc.Stream,
	}
	headers := make(map[string]string, len(doc.RequestHeader)+1)
	for k, v := range doc.RequestHeader {
		headers[k] = v
	}
	if rawCredentials {
		e.RawAPIKey = key.Key
		raw := make(map[string]string, len(headers)+1)
		for k, v := range headers {
			raw[k] = v
		}
		if key.Key != "" {
			// The request log never stores credentials; the key it was
			// authenticated with is the one the client sent.
			raw["authorization"] = "Bearer " + key.Key
		}
		e.RawRequestHeader = raw
	}
	e.RequestHeader = headers
	if doc.RequestBody != "" {
		e.RequestBody = []byte(doc.RequestBody)
	}
	if doc.ResponseBody != "" {
		e.ResponseBody = []byte(doc.ResponseBody)
	}
	if doc.ClientFirstWriteMS != nil {
		ms := *doc.ClientFirstWriteMS
		e.ClientFirstWriteMs = &ms
	}
	duration := int(doc.DurationMS)
	e.DurationMs = &duration
	var tail []byte
	if doc.ResponseBodyTail != "" {
		tail = []byte(doc.ResponseBodyTail)
	}
	e.ScanBodies(doc.RequestBodyTruncated, doc.ResponseBodyTruncated, tail)
	return e
}

// lineOf is the JSONL line of a request, without the trailing newline.
func lineOf(doc *reqlog.Document, key keyInfo, cfg *Config) ([]byte, error) {
	e := entryOf(doc, key, cfg.RawCredentials)
	index, id, src := logmirror.BuildDocument(e, cfg.IndexPrefix, cfg.Location, cfg.RawCredentials, cfg.RouteNameTemplate)
	source, err := logmirror.MarshalDocument(src)
	if err != nil {
		return nil, err
	}
	if !cfg.Wrap {
		return source, nil
	}
	var buf bytes.Buffer
	buf.Grow(len(source) + len(index) + len(id) + 64)
	// bytes.Buffer writes never fail.
	_, _ = buf.WriteString(`{"_index":`)
	writeJSONString(&buf, index)
	_, _ = buf.WriteString(`,"_id":`)
	writeJSONString(&buf, id)
	_, _ = buf.WriteString(`,"_score":1,"_source":`)
	_, _ = buf.Write(source)
	_ = buf.WriteByte('}')
	return buf.Bytes(), nil
}

func writeJSONString(buf *bytes.Buffer, s string) {
	b, _ := json.Marshal(s)
	_, _ = buf.Write(b)
}
