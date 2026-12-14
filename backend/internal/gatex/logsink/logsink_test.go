//go:build unit || integration

package logsink

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

var shanghai = func() *time.Location {
	l, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic(err)
	}
	return l
}()

func testConfig(t *testing.T) Config {
	dir := t.TempDir()
	return Config{
		OutputDir:         dir,
		FilePrefix:        DefaultFilePrefix,
		Location:          shanghai,
		HourOffset:        time.Hour,
		SafetyWindow:      2 * time.Minute,
		PollInterval:      time.Second,
		PageSize:          3,
		StateFile:         filepath.Join(dir, stateFileName),
		StartFrom:         StartFromHour,
		SkipStatus:        []int{401, 404},
		IndexPrefix:       DefaultIndexPrefix,
		RouteNameTemplate: DefaultRouteNameTemplate,
		RawCredentials:    true,
		Wrap:              true,
	}
}

func TestFileNameIsTheEndOfTheHourInShanghai(t *testing.T) {
	cfg := testConfig(t)
	h := newHourFiles(&cfg)
	cases := []struct {
		completed string // UTC
		want      string
	}{
		// The site's sample: sTime 00:58Z (08:58 Beijing) is in ..._2026111009.
		{"2026-11-10T00:58:15.660Z", "AGENT_INFER_2026111009.jsonl"},
		{"2026-11-10T00:00:00.000Z", "AGENT_INFER_2026111009.jsonl"},
		{"2026-11-09T23:59:59.999Z", "AGENT_INFER_2026111008.jsonl"},
		// 23:xx Beijing goes to the next day's 00 file.
		{"2026-11-12T15:46:00.000Z", "AGENT_INFER_2026111300.jsonl"},
	}
	for _, c := range cases {
		ts, err := time.Parse(time.RFC3339Nano, c.completed)
		require.NoError(t, err)
		hour := h.hourOf(ts)
		require.Equal(t, c.want, h.nameOf(hour), c.completed)
		back, ok := h.hourOfName(c.want)
		require.True(t, ok)
		require.True(t, back.Equal(hour), "hourOfName inverts nameOf for %s", c.want)
	}
	_, ok := h.hourOfName("OTHER_2026111009.jsonl")
	require.False(t, ok)
}

func TestPublishNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	final := filepath.Join(dir, "a.jsonl")
	require.NoError(t, os.WriteFile(final, []byte("1\n"), 0o644))
	require.NoError(t, os.WriteFile(final+tempSuffix, []byte("2\n"), 0o644))
	require.NoError(t, publish(final+tempSuffix, final))
	got, err := os.ReadFile(final)
	require.NoError(t, err)
	require.Equal(t, "1\n2\n", string(got))
	_, err = os.Stat(final + tempSuffix)
	require.ErrorIs(t, err, os.ErrNotExist)
}

const testKey = "MM2.5999022688202607215ndn7e"

func streamDoc(id string, completed time.Time, status int) reqlog.Document {
	started := completed.Add(-9 * time.Second)
	gid := int64(7)
	first := int64(9476)
	resp := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qwen36-27b\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qwen36-27b\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qwen36-27b\",\"choices\":[],\"usage\":{\"prompt_tokens\":81945,\"completion_tokens\":354,\"total_tokens\":82299}}\n\n" +
		"data: [DONE]\n\n"
	return reqlog.Document{
		Timestamp:          completed.UTC().Format(esTimeLayout),
		CreatedAt:          completed.UTC().Format(esTimeLayout),
		StartedAt:          started.UTC().Format(esTimeLayout),
		ClientRequestID:    id,
		UserID:             3,
		APIKeyID:           11,
		GroupID:            &gid,
		Method:             "POST",
		Path:               "/v1/chat/completions",
		Host:               "10.25.104.245:31284",
		Scheme:             "http",
		ClientIP:           "10.233.96.0",
		ClientFirstWriteMS: &first,
		Model:              "qwen36-27b",
		RequestedModel:     "qwen36-27b",
		StatusCode:         status,
		Stream:             true,
		DurationMS:         completed.Sub(started).Milliseconds(),
		RequestHeader:      reqlog.HeaderMap{"content-type": "application/json", "user-agent": "OpenAI/JS 6.26.0", "x-stainless-lang": "js"},
		ResponseHeader:     reqlog.HeaderMap{"content-type": "text/event-stream"},
		RequestBody:        `{"model":"qwen36-27b","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
		ResponseBody:       resp,
	}
}

type fakeKeys struct{ calls int }

func (f *fakeKeys) lookup(_ context.Context, keyIDs, groupIDs []int64) (map[int64]keyRow, map[int64]string, error) {
	f.calls++
	keys := map[int64]keyRow{}
	for _, id := range keyIDs {
		if id == 11 {
			keys[id] = keyRow{Key: testKey, Name: "minimax-m25-coclaw-guoyinli"}
		}
	}
	groups := map[int64]string{}
	for _, id := range groupIDs {
		if id == 7 {
			groups[id] = "ai-route-qwen36-27b.internal"
		}
	}
	return keys, groups, nil
}

// The site's _source field order (流式请求 sample).
var siteSourceKeys = []string{"method", "host", "path", "requestHeader", "requestBody", "uuid", "responseHeader", "responseBody",
	"sTime", "duration", "apiKey", "apiKeySearch", "responseStatus", "stream", "promptTokens", "completionTokens", "totalTokens",
	"tokenDelay", "logRecord", "modelMessageId", "responseContext", "comment", "requestClient", "requestContext", "routeName",
	"safecheckStatus", "securityDenied"}

func orderedKeys(t *testing.T, raw []byte) []string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	tok, err := dec.Token()
	require.NoError(t, err)
	require.Equal(t, json.Delim('{'), tok)
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		require.NoError(t, err)
		keys = append(keys, k.(string))
		var skip json.RawMessage
		require.NoError(t, dec.Decode(&skip))
	}
	return keys
}

func TestLineIsTheSiteShape(t *testing.T) {
	cfg := testConfig(t)
	completed := time.Date(2026, 11, 10, 0, 40, 46, 0, time.UTC)
	doc := streamDoc("a17e332a-b621-49e0-9a53-c0fecc490ebd", completed, 200)
	line, err := lineOf(&doc, keyInfo{Key: testKey, Name: "minimax-m25-coclaw-guoyinli", GroupName: "ai-route-qwen36-27b.internal"}, &cfg)
	require.NoError(t, err)
	require.NotContains(t, string(line), "\n")

	require.Equal(t, []string{"_index", "_id", "_score", "_source"}, orderedKeys(t, line))
	var wrapped struct {
		Index  string          `json:"_index"`
		ID     string          `json:"_id"`
		Score  json.Number     `json:"_score"`
		Source json.RawMessage `json:"_source"`
	}
	require.NoError(t, json.Unmarshal(line, &wrapped))
	require.Equal(t, "ai_model_log_202611", wrapped.Index)
	require.Equal(t, "a17e332ab62149e09a53c0fecc490ebd-202611", wrapped.ID)
	require.Equal(t, "1", wrapped.Score.String())
	require.Equal(t, siteSourceKeys, orderedKeys(t, wrapped.Source))

	var src map[string]any
	require.NoError(t, json.Unmarshal(wrapped.Source, &src))
	require.Equal(t, wrapped.ID, src["uuid"])
	require.Equal(t, "10.25.104.245:31284", src["host"])
	require.Equal(t, testKey, src["apiKey"], "the key is written in clear, like the site")
	require.Equal(t, "MM25999022688202607215ndn7e", src["apiKeySearch"])
	require.Equal(t, "200", src["responseStatus"])
	require.Equal(t, true, src["stream"])
	require.Equal(t, "81945", src["promptTokens"])
	require.Equal(t, "354", src["completionTokens"])
	require.Equal(t, "82299", src["totalTokens"])
	require.EqualValues(t, 9476, src["tokenDelay"])
	require.Equal(t, "ai-route-qwen36-27b.internal", src["routeName"])
	require.Equal(t, "2026-11-10T00:40:37Z", src["sTime"])
	require.Equal(t, "hello", src["responseContext"])
	require.Equal(t, `[{"role":"user","content":"hi"}]`, src["requestContext"])

	reqBody, err := base64.StdEncoding.DecodeString(src["requestBody"].(string))
	require.NoError(t, err)
	require.Equal(t, doc.RequestBody, string(reqBody))
	chunks := src["responseBody"].([]any)
	require.Len(t, chunks, 4, "one base64 chunk per SSE event")
	first, _ := base64.StdEncoding.DecodeString(chunks[0].(string))
	require.True(t, strings.HasPrefix(string(first), "data: {"))

	h := src["requestHeader"].(map[string]any)
	require.Equal(t, "Bearer "+testKey, h["authorization"])
	require.Equal(t, "10.25.104.245:31284", h[":authority"])
	require.Equal(t, "/v1/chat/completions", h[":path"])
	require.Equal(t, "minimax-m25-coclaw-guoyinli", h["x-mse-consumer"])
	require.Equal(t, "qwen36-27b", h["x-higress-llm-model"])
	require.Equal(t, "10.233.96.0", h["x-forwarded-for"])
	require.Equal(t, "OpenAI/JS 6.26.0", h["user-agent"])
	rh := src["responseHeader"].(map[string]any)
	require.Equal(t, "200", rh[":status"])
	require.Equal(t, "text/event-stream", rh["content-type"])
}

func TestLineMaskedAndUnwrapped(t *testing.T) {
	cfg := testConfig(t)
	cfg.RawCredentials, cfg.Wrap = false, false
	doc := streamDoc("a17e332a-b621-49e0-9a53-c0fecc490ebd", time.Now(), 200)
	line, err := lineOf(&doc, keyInfo{Key: testKey, Name: "n", GroupName: "g"}, &cfg)
	require.NoError(t, err)
	require.Equal(t, siteSourceKeys, orderedKeys(t, line))
	require.NotContains(t, string(line), testKey)
	require.NotContains(t, string(line), "authorization")
}

// fakeES serves documents in (@timestamp, id) order with search_after.
type fakeES struct {
	docs  []reqlog.Document
	calls int
	fail  bool
}

func (f *fakeES) page(_ context.Context, from, to time.Time, after []json.RawMessage, size int, skip []int) ([]hit, error) {
	f.calls++
	if f.fail {
		return nil, fmt.Errorf("es down")
	}
	sort.Slice(f.docs, func(i, j int) bool {
		if f.docs[i].Timestamp != f.docs[j].Timestamp {
			return f.docs[i].Timestamp < f.docs[j].Timestamp
		}
		return f.docs[i].ClientRequestID < f.docs[j].ClientRequestID
	})
	var afterTS int64
	var afterID string
	if len(after) == 2 {
		_ = json.Unmarshal(after[0], &afterTS)
		_ = json.Unmarshal(after[1], &afterID)
	}
	var out []hit
	for _, d := range f.docs {
		ts, _ := time.Parse(time.RFC3339Nano, d.Timestamp)
		if ts.Before(from) || !ts.Before(to) {
			continue
		}
		skipped := false
		for _, s := range skip {
			skipped = skipped || d.StatusCode == s
		}
		if skipped {
			continue
		}
		ms := ts.UnixMilli()
		if len(after) == 2 && (ms < afterTS || (ms == afterTS && d.ClientRequestID <= afterID)) {
			continue
		}
		a, _ := json.Marshal(ms)
		b, _ := json.Marshal(d.ClientRequestID)
		out = append(out, hit{ID: d.ClientRequestID, Sort: []json.RawMessage{a, b}, Source: d})
		if len(out) == size {
			break
		}
	}
	return out, nil
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func readLines(t *testing.T, path string) []string {
	f, err := os.Open(path)
	require.NoError(t, err)
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	require.NoError(t, sc.Err())
	return out
}

func idsOf(t *testing.T, lines []string) []string {
	var out []string
	for _, l := range lines {
		var w struct {
			ID string `json:"_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(l), &w))
		out = append(out, w.ID)
	}
	return out
}

func uuidN(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
func hexN(n int) string  { return strings.ReplaceAll(uuidN(n), "-", "") }

func TestExporterRoundsFinalizeAndResume(t *testing.T) {
	cfg := testConfig(t)
	// Beijing 08:00 .. 10:00 on 2026-11-10 (UTC 00:00 .. 02:00).
	base := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	es := &fakeES{}
	add := func(n int, at time.Time, status int) {
		es.docs = append(es.docs, streamDoc(uuidN(n), at, status))
	}
	add(1, base.Add(5*time.Minute), 200)
	add(2, base.Add(5*time.Minute), 200)  // same millisecond: the id breaks the tie
	add(3, base.Add(30*time.Minute), 404) // skipped
	add(4, base.Add(40*time.Minute), 500)
	add(5, base.Add(59*time.Minute+59*time.Second), 200)
	add(6, base.Add(61*time.Minute), 200) // the next hour

	now := base.Add(50 * time.Minute)
	keys := &fakeKeys{}
	x := newExporter(cfg, es, keys, discard())
	x.now = func() time.Time { return now }
	require.NoError(t, x.loadState())
	require.True(t, x.st.Cursor.Equal(base), "starts at the beginning of the current hour")

	caught, err := x.round(context.Background())
	require.NoError(t, err)
	require.True(t, caught)
	// Up to now - 2m: docs 1, 2, 4; the 09 file is still temporary.
	tmp09 := filepath.Join(cfg.OutputDir, "AGENT_INFER_2026111009.jsonl"+tempSuffix)
	final09 := filepath.Join(cfg.OutputDir, "AGENT_INFER_2026111009.jsonl")
	require.Len(t, readLines(t, tmp09), 3)
	_, err = os.Stat(final09)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Equal(t, 1, keys.calls, "keys are looked up once and cached")

	// Restart (a new process): the position is read back, nothing repeats.
	require.NoError(t, x.files.close())
	now = base.Add(63*time.Minute + 30*time.Second)
	y := newExporter(cfg, es, keys, discard())
	y.now = func() time.Time { return now }
	require.NoError(t, y.loadState())
	_, err = y.round(context.Background())
	require.NoError(t, err)
	// The hour ended (09:00 + safety passed): renamed, whole, in order.
	lines := readLines(t, final09)
	require.Equal(t, []string{hexN(1) + "-202611", hexN(2) + "-202611", hexN(4) + "-202611", hexN(5) + "-202611"}, idsOf(t, lines))
	_, err = os.Stat(tmp09)
	require.ErrorIs(t, err, os.ErrNotExist)
	// Doc 6 (09:01 Beijing) is in the 10 file, still temporary.
	require.Len(t, readLines(t, filepath.Join(cfg.OutputDir, "AGENT_INFER_2026111010.jsonl"+tempSuffix)), 1)
	require.NoError(t, y.files.close())
}

func TestExporterCatchesUpAfterAnOutage(t *testing.T) {
	cfg := testConfig(t)
	cfg.StartFrom = "2026-11-10T00:00:00Z"
	base := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	es := &fakeES{}
	for i := 0; i < 30; i++ {
		es.docs = append(es.docs, streamDoc(uuidN(i), base.Add(time.Duration(i)*10*time.Minute), 200))
	}
	now := base.Add(5 * time.Hour)
	x := newExporter(cfg, es, &fakeKeys{}, discard())
	x.now = func() time.Time { return now }
	x.sleep = func(context.Context, time.Duration) bool { return true }
	require.NoError(t, x.loadState())
	rounds := 0
	for {
		caught, err := x.round(context.Background())
		require.NoError(t, err)
		rounds++
		if caught {
			break
		}
	}
	require.Equal(t, 5, rounds, "one hour per round while catching up")
	total := 0
	// 30 docs over 08:00..12:50 Beijing. The files of 08..11 are final; the
	// hour 12 (file 13) is still temporary: now is 13:00, its last two minutes
	// are inside the safety window.
	for h := 9; h <= 12; h++ {
		lines := readLines(t, filepath.Join(cfg.OutputDir, fmt.Sprintf("AGENT_INFER_20261110%02d.jsonl", h)))
		require.Len(t, lines, 6)
		total += len(lines)
	}
	tmp13 := filepath.Join(cfg.OutputDir, "AGENT_INFER_2026111013.jsonl"+tempSuffix)
	total += len(readLines(t, tmp13))
	require.Equal(t, 30, total)

	// Once 13:02 has passed the hour is finalized.
	require.NoError(t, x.files.flush())
	now = base.Add(5*time.Hour + 3*time.Minute)
	_, err := x.round(context.Background())
	require.NoError(t, err)
	require.Len(t, readLines(t, filepath.Join(cfg.OutputDir, "AGENT_INFER_2026111013.jsonl")), 6)
	_, err = os.Stat(tmp13)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestExporterFailureKeepsThePosition(t *testing.T) {
	cfg := testConfig(t)
	base := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	es := &fakeES{fail: true}
	es.docs = append(es.docs, streamDoc(uuidN(1), base.Add(time.Minute), 200))
	now := base.Add(10 * time.Minute)
	x := newExporter(cfg, es, &fakeKeys{}, discard())
	x.now = func() time.Time { return now }
	require.NoError(t, x.loadState())
	_, err := x.round(context.Background())
	require.Error(t, err)
	require.True(t, x.st.Cursor.Equal(base))
	es.fail = false
	_, err = x.round(context.Background())
	require.NoError(t, err)
	require.Len(t, readLines(t, filepath.Join(cfg.OutputDir, "AGENT_INFER_2026111009.jsonl"+tempSuffix)), 1)
	require.NoError(t, x.files.close())
}

func TestPageQuery(t *testing.T) {
	from := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	q := pageQuery(from, from.Add(time.Hour), []json.RawMessage{json.RawMessage(`1`), json.RawMessage(`"x"`)}, 20, []int{401, 404})
	raw, err := json.Marshal(q)
	require.NoError(t, err)
	s := string(raw)
	require.Contains(t, s, `"gte":"2026-11-10T00:00:00.000Z"`)
	require.Contains(t, s, `"lt":"2026-11-10T01:00:00.000Z"`)
	require.Contains(t, s, `"must_not":[{"terms":{"status_code":[401,404]}}]`)
	require.Contains(t, s, `"search_after":[1,"x"]`)
	require.Contains(t, s, `{"client_request_id":{"order":"asc"}}`)
}
