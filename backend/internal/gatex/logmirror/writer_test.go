//go:build unit

package logmirror

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Ported from AIStack repository/es_body_log_mirror_test.go and
// body_log_mirror_reloadable_test.go.

type capturedBulk struct {
	mu       sync.Mutex
	bodies   [][]byte
	auth     []string
	ctype    []string
	paths    []string
	response string
	status   int
}

func (c *capturedBulk) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.bodies = append(c.bodies, body)
	c.auth = append(c.auth, r.Header.Get("Authorization"))
	c.ctype = append(c.ctype, r.Header.Get("Content-Type"))
	c.paths = append(c.paths, r.URL.Path)
	status, response := c.status, c.response
	c.mu.Unlock()
	if status == 0 {
		status = http.StatusOK
	}
	if response == "" {
		response = `{"errors":false,"items":[]}`
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, response)
}

func (c *capturedBulk) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

func testWriterSettings(url string) writerSettings {
	return writerSettings{
		urls: []string{url}, authorization: (&Config{Username: "elastic", Password: "secret"}).authorization(), indexPrefix: "ai_model_log_",
		loc: loadLocation("Asia/Shanghai"), queueSize: 16, batchSize: 2, flushInterval: 50 * time.Millisecond, timeout: 2 * time.Second,
	}
}

func testEntry(id string) *Entry {
	return &Entry{
		RequestStartedAt: time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC), // already December in UTC+8
		ClientRequestID:  id,
		Method:           "POST",
		Path:             "/v1/chat/completions",
		StatusCode:       200,
		RequestBody:      []byte(`{"messages":[]}`),
		ResponseBody:     []byte(`{"choices":[{"message":{"content":"ok"}}]}`),
	}
}

func newTestWriter(t *testing.T, cfg writerSettings) *esWriter {
	t.Helper()
	w, err := newESWriter(cfg, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWriterWritesBulkInHigressFormat(t *testing.T) {
	captured := &capturedBulk{}
	server := httptest.NewServer(http.HandlerFunc(captured.handler))
	defer server.Close()

	w := newTestWriter(t, testWriterSettings(server.URL+"/"))
	w.submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555")})
	w.submit(queued{entry: testEntry("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")})
	w.submit(queued{entry: &Entry{ClientRequestID: "ws-snapshot"}}) // no start time: skipped
	w.stopWithin(0)

	captured.mu.Lock()
	defer captured.mu.Unlock()
	if len(captured.bodies) != 1 {
		t.Fatalf("bulk calls = %d", len(captured.bodies))
	}
	if captured.paths[0] != "/_bulk" || captured.ctype[0] != "application/x-ndjson" || captured.auth[0] == "" {
		t.Fatalf("path=%q ctype=%q auth=%q", captured.paths[0], captured.ctype[0], captured.auth[0])
	}
	scanner := bufio.NewScanner(bytes.NewReader(captured.bodies[0]))
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if len(lines) != 4 {
		t.Fatalf("ndjson lines = %d: %s", len(lines), captured.bodies[0])
	}
	var action map[string]map[string]string
	if err := json.Unmarshal([]byte(lines[0]), &action); err != nil {
		t.Fatal(err)
	}
	if action["index"]["_index"] != "ai_model_log_202612" || action["index"]["_id"] != "11111111222233334444555555555555-202612" {
		t.Fatalf("action = %v", action)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["uuid"] != "11111111222233334444555555555555-202612" || doc["responseContext"] != "ok" || doc["responseStatus"] != "200" {
		t.Fatalf("doc = %v", doc)
	}
}

func TestWriterCountsItemFailures(t *testing.T) {
	captured := &capturedBulk{response: `{"errors":true,"items":[{"index":{"status":400,"error":{"type":"mapper_parsing_exception"}}},{"index":{"status":201}}]}`}
	server := httptest.NewServer(http.HandlerFunc(captured.handler))
	defer server.Close()

	cfg := testWriterSettings(server.URL)
	cfg.batchSize = 2
	w := newTestWriter(t, cfg)
	w.submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555")})
	w.submit(queued{entry: testEntry("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")})
	w.stopWithin(0)
	if w.stats.failures.Load() != 1 {
		t.Fatalf("failures = %d, want only the failed item", w.stats.failures.Load())
	}
}

func TestWriterFailsOverOnServerError(t *testing.T) {
	bad := &capturedBulk{status: http.StatusServiceUnavailable, response: "down"}
	good := &capturedBulk{}
	badServer := httptest.NewServer(http.HandlerFunc(bad.handler))
	defer badServer.Close()
	goodServer := httptest.NewServer(http.HandlerFunc(good.handler))
	defer goodServer.Close()

	cfg := testWriterSettings(badServer.URL)
	cfg.urls = []string{badServer.URL, goodServer.URL}
	cfg.batchSize = 1
	w := newTestWriter(t, cfg)
	w.submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555")})
	w.stopWithin(0)
	if w.stats.failures.Load() != 0 || good.calls() != 1 {
		t.Fatalf("failures=%d good calls=%d", w.stats.failures.Load(), good.calls())
	}
}

// An Elasticsearch error answer may echo document content: the warning names
// only the status.
func TestWriterFailureLogHasNoBodyOrCredentials(t *testing.T) {
	bad := &capturedBulk{status: http.StatusBadRequest, response: `{"error":"CANARY-BODY sk-secret"}`}
	server := httptest.NewServer(http.HandlerFunc(bad.handler))
	defer server.Close()
	var logs bytes.Buffer
	cfg := testWriterSettings(server.URL)
	cfg.batchSize = 1
	w, err := newESWriter(cfg, nil, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	e := testEntry("11111111-2222-3333-4444-555555555555")
	e.RequestBody = []byte(`{"messages":"CANARY-BODY"}`)
	w.submit(queued{entry: e})
	w.stopWithin(0)
	out := logs.String()
	if w.stats.failures.Load() != 1 || !strings.Contains(out, "answered 400") {
		t.Fatalf("failures=%d logs=%s", w.stats.failures.Load(), out)
	}
	for _, leak := range []string{"CANARY", "secret", "elastic:", "ZWxhc3RpYzpzZWNyZXQ", server.URL} {
		if strings.Contains(out, leak) {
			t.Fatalf("log leaks %q: %s", leak, out)
		}
	}
}

func TestWriterQueueFullDropsAndReleases(t *testing.T) {
	block := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(block)

	var released int64
	var mu sync.Mutex
	cfg := testWriterSettings(server.URL)
	cfg.queueSize, cfg.batchSize = 1, 1
	w, err := newESWriter(cfg, func(n int64) { mu.Lock(); released += n; mu.Unlock() }, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		w.submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555"), cost: 10})
	}
	if w.stats.dropped.Load() == 0 {
		t.Fatal("a full queue must drop")
	}
	w.stopWithin(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if released != 200 {
		t.Fatalf("released = %d, want every entry's budget back", released)
	}
}

func TestWriterStopWithinAbortsHungES(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	cfg := testWriterSettings(server.URL)
	cfg.batchSize = 1
	cfg.timeout = 30 * time.Second
	w := newTestWriter(t, cfg)
	for i := 0; i < 5; i++ {
		w.submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555")})
	}
	start := time.Now()
	w.stopWithin(100 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stopWithin blocked for %s", elapsed)
	}
	if w.stats.dropped.Load()+w.stats.failures.Load() == 0 {
		t.Fatal("aborted entries must be counted")
	}
}

// --- reloadable mirror

type memoryStore struct {
	mu     sync.Mutex
	value  *string
	getErr error
	// afterRead, when set, runs after Get has read the value and before it
	// returns (a slow database read).
	afterRead func()
}

func (s *memoryStore) setGetErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getErr = err
}

func (s *memoryStore) Get(context.Context) (string, bool, error) {
	s.mu.Lock()
	err, value, hook := s.getErr, s.value, s.afterRead
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err != nil {
		return "", false, err
	}
	if value == nil {
		return "", false, nil
	}
	return *value, true, nil
}

func (s *memoryStore) Set(_ context.Context, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = &v
	return nil
}

func (s *memoryStore) Delete(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = nil
	return nil
}

func disabledBase() Config {
	c := DefaultConfig()
	c.QueueSize, c.BatchSize, c.FlushInterval, c.Timeout = 16, 1, 20*time.Millisecond, 2*time.Second
	return c
}

func runtimeFor(url string) Runtime {
	return Runtime{Enabled: true, URLs: []string{url}, IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai", RouteNameTemplate: "ai-route-{group}.internal"}
}

func newTestMirror(t *testing.T, base Config, store Store, poll time.Duration) *Mirror {
	t.Helper()
	m := New(base, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.SetPollInterval(poll)
	m.Start(context.Background())
	t.Cleanup(func() { m.Stop(context.Background()) })
	return m
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func TestMirrorUpdateAndResetHotSwap(t *testing.T) {
	captured := &capturedBulk{}
	server := httptest.NewServer(http.HandlerFunc(captured.handler))
	defer server.Close()

	store := &memoryStore{}
	m := newTestMirror(t, disabledBase(), store, 0)
	if m.Active() {
		t.Fatal("disabled deployment config must not be active")
	}

	view, err := m.Update(context.Background(), runtimeFor(server.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	if !m.Active() || view.Source != SourceRuntime || view.URLs[0] != server.URL || !view.Status.Active {
		t.Fatalf("view after update = %+v", view)
	}
	m.current.Load().submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555")})
	waitFor(t, func() bool { return captured.calls() == 1 })

	view, err = m.Reset(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Active() || view.Source != SourceDeployment || view.Enabled {
		t.Fatalf("view after reset = %+v", view)
	}
	if _, ok, _ := store.Get(context.Background()); ok {
		t.Fatal("reset must delete the runtime setting")
	}
}

func TestMirrorPollPicksUpOtherInstanceChange(t *testing.T) {
	captured := &capturedBulk{}
	server := httptest.NewServer(http.HandlerFunc(captured.handler))
	defer server.Close()

	store := &memoryStore{}
	m := newTestMirror(t, disabledBase(), store, 20*time.Millisecond)

	payload, _ := json.Marshal(runtimeFor(server.URL))
	_ = store.Set(context.Background(), string(payload))
	waitFor(t, m.Active)

	// An invalid value keeps the running output, it does not fall back.
	_ = store.Set(context.Background(), `{"enabled":true,"urls":["ftp://x"]}`)
	time.Sleep(80 * time.Millisecond)
	if !m.Active() {
		t.Fatal("invalid runtime setting must keep the running mirror")
	}
	// Another instance resets: this one follows.
	_ = store.Delete(context.Background())
	waitFor(t, func() bool { return !m.Active() })
}

// The setting cannot be read at startup: the output stays off (an admin may
// have switched off what the deployment enables) until a poll reads it.
func TestMirrorStartWithUnreadableStoreStartsOff(t *testing.T) {
	captured := &capturedBulk{}
	server := httptest.NewServer(http.HandlerFunc(captured.handler))
	defer server.Close()
	base := disabledBase()
	base.Enabled, base.URLs = true, []string{server.URL}

	// The admin switched it off; the database is down at startup.
	off, _ := json.Marshal(Runtime{IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai"})
	store := &memoryStore{getErr: io.ErrUnexpectedEOF}
	_ = store.Set(context.Background(), string(off))
	m := newTestMirror(t, base, store, 20*time.Millisecond)
	if m.Active() {
		t.Fatal("an unreadable setting must not let the deployment configuration switch the output on")
	}
	store.setGetErr(nil)
	time.Sleep(100 * time.Millisecond)
	if v, _ := m.View(context.Background()); m.Active() || v.Source != SourceRuntime {
		t.Fatalf("the admin's off applies once read: active=%v source=%s", m.Active(), v.Source)
	}

	// No runtime setting at all: the deployment configuration once readable.
	store2 := &memoryStore{getErr: io.ErrUnexpectedEOF}
	m2 := newTestMirror(t, base, store2, 20*time.Millisecond)
	if m2.Active() {
		t.Fatal("off while unreadable")
	}
	store2.setGetErr(nil)
	waitFor(t, m2.Active)
}

// A poll that read the row before a PUT must not apply the old value after it.
func TestMirrorStaleReloadDoesNotUndoUpdate(t *testing.T) {
	captured := &capturedBulk{}
	server := httptest.NewServer(http.HandlerFunc(captured.handler))
	defer server.Close()
	store := &memoryStore{}
	m := newTestMirror(t, disabledBase(), store, 0)
	off, _ := json.Marshal(Runtime{IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai"})
	_ = store.Set(context.Background(), string(off))

	inRead, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	store.mu.Lock()
	store.afterRead = func() {
		once.Do(func() {
			close(inRead)
			<-release
		})
	}
	store.mu.Unlock()
	reloaded := make(chan struct{})
	go func() {
		defer close(reloaded)
		_ = m.reload(context.Background()) // reads "off", then stalls
	}()
	<-inRead
	updated := make(chan error, 1)
	go func() {
		_, err := m.Update(context.Background(), runtimeFor(server.URL))
		updated <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-reloaded
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	if !m.Active() {
		t.Fatal("the stale reload undid the update")
	}
	// The same for a reset.
	store.mu.Lock()
	inRead, release, once = make(chan struct{}), make(chan struct{}), sync.Once{}
	store.mu.Unlock()
	on, _ := json.Marshal(runtimeFor(server.URL))
	_ = store.Set(context.Background(), string(on)+" ") // a different raw value, so the reload applies it
	reloaded = make(chan struct{})
	go func() {
		defer close(reloaded)
		_ = m.reload(context.Background())
	}()
	<-inRead
	reset := make(chan error, 1)
	go func() {
		_, err := m.Reset(context.Background())
		reset <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-reloaded
	if err := <-reset; err != nil {
		t.Fatal(err)
	}
	if m.Active() {
		t.Fatal("the stale reload undid the reset")
	}
}

// The drops and failures of a replaced writer stay in the status.
func TestMirrorCountersSurviveSwap(t *testing.T) {
	bad := &capturedBulk{status: http.StatusBadRequest}
	badServer := httptest.NewServer(http.HandlerFunc(bad.handler))
	defer badServer.Close()
	good := &capturedBulk{}
	goodServer := httptest.NewServer(http.HandlerFunc(good.handler))
	defer goodServer.Close()

	m := newTestMirror(t, disabledBase(), &memoryStore{}, 0)
	if _, err := m.Update(context.Background(), runtimeFor(badServer.URL)); err != nil {
		t.Fatal(err)
	}
	m.current.Load().submit(queued{entry: testEntry("11111111-2222-3333-4444-555555555555")})
	waitFor(t, func() bool { v, _ := m.View(context.Background()); return v.Status.Failures == 1 })
	m.stats.dropped.Add(2) // e.g. budget drops
	if _, err := m.Update(context.Background(), runtimeFor(goodServer.URL)); err != nil {
		t.Fatal(err)
	}
	v, _ := m.View(context.Background())
	if v.Status.Failures != 1 || v.Status.Dropped != 2 || !v.Status.Active || v.Status.URLs[0] != goodServer.URL {
		t.Fatalf("status after swap = %+v", v.Status)
	}
}

// One rule for the credentials: a blank username with a password is Basic
// auth, locks the URLs, and is sent only to deployment URLs.
func TestDeploymentCredentialsRule(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Host] = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = io.WriteString(w, `{"version":{"number":"8.0.0"}}`)
	})
	dep := httptest.NewServer(h)
	defer dep.Close()
	other := httptest.NewServer(h)
	defer other.Close()

	base := disabledBase()
	base.URLs, base.Username, base.Password = []string{dep.URL}, "   ", "pw"
	m := newTestMirror(t, base, &memoryStore{}, 0)
	v, _ := m.View(context.Background())
	if !v.Deployment.URLsLocked || v.Deployment.AuthMode != "basic" {
		t.Fatalf("deployment = %+v", v.Deployment)
	}
	if _, err := m.Update(context.Background(), runtimeFor(other.URL)); err == nil {
		t.Fatal("a password alone locks the urls")
	}
	if _, err := m.Test(context.Background(), []string{dep.URL, other.URL}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen[strings.TrimPrefix(dep.URL, "http://")] != "Basic OnB3" || seen[strings.TrimPrefix(other.URL, "http://")] != "" {
		t.Fatalf("authorization seen = %v", seen)
	}

	// The username is trimmed at load.
	c := LoadConfig(nil)
	c.Username = " u "
	if err := c.validate(); err != nil || c.Username != "u" {
		t.Fatalf("username = %q %v", c.Username, err)
	}
	if (&Config{APIKey: " k ", Username: "u"}).authorization() != "ApiKey k" || (&Config{}).authorization() != "" {
		t.Fatal("api key wins; nothing configured sends nothing")
	}
}

func TestMirrorLocksURLsWhenDeploymentHasCredentials(t *testing.T) {
	base := disabledBase()
	base.URLs = []string{"http://es-a:9200"}
	base.Username, base.Password = "elastic", "secret"
	m := newTestMirror(t, base, &memoryStore{}, 0)

	_, err := m.Update(context.Background(), runtimeFor("http://evil:9200"))
	var ie *InvalidError
	if err == nil || !errors.As(err, &ie) || ie.Code != "URLS_LOCKED" {
		t.Fatalf("changing urls must be rejected when deployment credentials exist: %v", err)
	}
	view, err := m.Update(context.Background(), runtimeFor("http://es-a:9200/"))
	if err != nil {
		t.Fatal(err)
	}
	if !view.Deployment.URLsLocked || view.Deployment.AuthMode != "basic" {
		t.Fatalf("deployment info = %+v", view.Deployment)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "elastic") {
		t.Fatalf("view leaks credentials: %s", raw)
	}
}

func TestMirrorViewJSONShape(t *testing.T) {
	m := newTestMirror(t, disabledBase(), &memoryStore{}, 0)
	v, err := m.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(v)
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"source", "enabled", "urls", "index_prefix", "timezone", "route_name_template", "deployment", "status"} {
		if _, ok := got[k]; !ok {
			t.Fatalf("missing %s in %s", k, raw)
		}
	}
	if len(got) != 8 {
		t.Fatalf("unexpected keys: %s", raw)
	}
	dep := got["deployment"].(map[string]any)
	st := got["status"].(map[string]any)
	if len(dep) != 4 || dep["auth_mode"] != "none" || len(st) != 4 || st["urls"] == nil {
		t.Fatalf("deployment=%v status=%v", dep, st)
	}
	if got["source"] != SourceDeployment || got["index_prefix"] != "ai_model_log_" || got["timezone"] != "Asia/Shanghai" || got["route_name_template"] != "{group}" {
		t.Fatalf("defaults = %s", raw)
	}
}

func TestMirrorTestConnection(t *testing.T) {
	var authSeen []string
	var mu sync.Mutex
	es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = io.WriteString(w, `{"version":{"number":"8.15.3"}}`)
	}))
	defer es.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, es.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	notES := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html>SECRET PAGE</html>`)
	}))
	defer notES.Close()

	base := disabledBase()
	base.URLs = []string{es.URL}
	base.APIKey = "ak"
	m := newTestMirror(t, base, nil, 0)

	results, err := m.Test(context.Background(), []string{es.URL, redirect.URL, notES.URL, "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if !results[0].OK || results[0].Version != "8.15.3" {
		t.Fatalf("es result = %+v", results[0])
	}
	if results[1].OK || results[1].Error != "http_307" {
		t.Fatalf("redirect must not be followed: %+v", results[1])
	}
	if results[2].OK || results[2].Error != "invalid_response" {
		t.Fatalf("not es = %+v", results[2])
	}
	if results[3].OK || results[3].Error != "unreachable" {
		t.Fatalf("closed port = %+v", results[3])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(authSeen) != 1 || authSeen[0] != "ApiKey ak" {
		t.Fatalf("credentials must only go to deployment urls: %v", authSeen)
	}
	if _, err := m.Test(context.Background(), []string{"file:///etc/passwd"}); err == nil {
		t.Fatal("non-http url must be rejected")
	}
	// No url given: the deployment urls.
	results, err = m.Test(context.Background(), nil)
	if err != nil || len(results) != 1 || results[0].URL != es.URL {
		t.Fatalf("default urls = %+v %v", results, err)
	}
}

func TestMirrorUpdateWithoutStore(t *testing.T) {
	m := newTestMirror(t, disabledBase(), nil, 0)
	if _, err := m.Update(context.Background(), runtimeFor("http://es:9200")); err != ErrStoreUnavailable {
		t.Fatalf("err = %v", err)
	}
}
