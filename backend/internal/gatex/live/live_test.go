//go:build unit

package live

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

type frameLog struct{ out, term int }

func (f *frameLog) onFrame(output, terminal bool) {
	if output {
		f.out++
	}
	if terminal {
		f.term++
	}
}

func TestClassifyFrame(t *testing.T) {
	cases := []struct {
		name, event, payload string
		output, terminal     bool
	}{
		{"chat role only", "", `{"choices":[{"delta":{"role":"assistant","content":""}}]}`, false, false},
		{"chat content", "", `{"choices":[{"delta":{"content":"hi"}}]}`, true, false},
		{"chat reasoning", "", `{"choices":[{"delta":{"reasoning_content":"…"}}]}`, true, false},
		{"chat tool call", "", `{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`, true, false},
		{"chat finish", "", `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, false, true},
		{"chat usage only", "", `{"choices":[],"usage":{"prompt_tokens":3}}`, false, false},
		{"done", "", `[DONE]`, false, true},
		{"anthropic delta", "", `{"type":"content_block_delta","delta":{"text":"x"}}`, true, false},
		{"anthropic ping", "", `{"type":"ping"}`, false, false},
		{"anthropic stop", "", `{"type":"message_stop"}`, false, true},
		{"responses delta by event", "response.output_text.delta", `{"delta":"x"}`, true, false},
		{"responses created", "", `{"type":"response.created"}`, false, false},
		{"responses completed", "", `{"type":"response.completed"}`, false, true},
		{"error event", "error", `{"message":"boom"}`, false, true},
		{"gemini text", "", `{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, true, false},
		{"gemini finish", "", `{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}`, false, true},
		{"not json", "", `hello`, false, false},
	}
	for _, c := range cases {
		out, term := classifyFrame(c.event, []byte(c.payload))
		require.Equal(t, c.output, out, c.name)
		require.Equal(t, c.terminal, term, c.name)
	}
}

func TestFeedSplitsLinesAcrossWrites(t *testing.T) {
	var o frameObserver
	var log frameLog
	stream := ": keep-alive\r\n\r\n" +
		"data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\r\n\r\n" +
		"event: response.output_text.delta\ndata: {\"delta\":\"x\"}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n" +
		"data: [DONE]\n\n"
	// Every split point: the result must not depend on how the bytes were written.
	for cut := 0; cut <= len(stream); cut++ {
		o, log = frameObserver{}, frameLog{}
		feed(&o, []byte(stream[:cut]), &log)
		feed(&o, stream[cut:], &log)
		require.Equal(t, frameLog{out: 2, term: 1}, log, "cut %d", cut)
	}
	// An oversized line counts as output and does not grow the buffer.
	o, log = frameObserver{}, frameLog{}
	feed(&o, "data: "+strings.Repeat("x", maxLineBytes+10), &log)
	require.Empty(t, o.line)
	feed(&o, "\n\n", &log)
	require.Equal(t, frameLog{out: 1}, log)
}

// serve runs one request through a chain tapped by tr; handler gets the context.
func serve(tr *Tracker, req *http.Request, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	r := gin.New()
	r.Use(tr.Tap(func(c *gin.Context) { c.Next() }))
	r.Any("/*path", handler)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestTapFollowsTheStream(t *testing.T) {
	tr := NewTracker()
	snap := func() Request {
		s := tr.Snapshot()
		require.Len(t, s, 1)
		return s[0]
	}
	var states []Request
	w := serve(tr, httptest.NewRequest("POST", "/v1/chat/completions", nil), func(c *gin.Context) {
		service.NoteGatexLiveRequest(c, "deepseek-v4", true)
		states = append(states, snap()) // queued
		service.NoteGatexLiveAccount(c, 9)
		states = append(states, snap()) // waiting
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")
		c.Writer.Flush()
		states = append(states, snap()) // first byte, still no output
		for i := 0; i < 12; i++ {
			_, _ = c.Writer.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"t\"}}]}\n\n"))
		}
		states = append(states, snap()) // streaming
		_, _ = c.Writer.WriteString("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		states = append(states, snap()) // finishing
	})
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "[DONE]")
	require.Zero(t, tr.Len())

	now := time.Now().UnixMilli()
	q, wt, fb, st, fin := states[0], states[1], states[2], states[3], states[4]
	require.Equal(t, "deepseek-v4", q.Model)
	require.True(t, q.Stream)
	require.Equal(t, PhaseQueued, PhaseOf(q, now))
	require.EqualValues(t, 9, wt.AccountID)
	require.Equal(t, PhaseWaiting, PhaseOf(wt, now))
	require.NotZero(t, fb.FirstByteMs)
	require.Zero(t, fb.FirstOutMs, "a role frame is no output")
	require.Equal(t, PhaseWaiting, PhaseOf(fb, now))
	require.NotZero(t, st.FirstOutMs)
	require.EqualValues(t, 12, st.OutputFrames)
	require.Equal(t, PhaseStreaming, PhaseOf(st, now))
	require.True(t, fin.Terminal)
	require.Equal(t, PhaseFinishing, PhaseOf(fin, now))
	require.False(t, fin.ClientGone)
}

func TestAliasesCountUnderTheirStandardModel(t *testing.T) {
	tr := NewTracker()
	tr.SetCanonical(func(m string) string {
		if m == "GLM-5.3" || m == "glm5" {
			return "glm-5.3"
		}
		return m
	})
	public := &service.Group{ID: 7, Name: "gatex-public"}
	other := &service.Group{ID: 3, Name: "team-own"}
	inGroup := func(g *service.Group) func(*gin.Context) {
		return func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 1, GroupID: &g.ID, Group: g})
		}
	}
	routed := func(name, upstream string) func(*gin.Context) {
		return func(c *gin.Context) {
			c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), service.CompositeRouteDecision{
				Matched: true, Source: service.CompositeRouteSourceExplicit, PublicModel: name, UpstreamModel: upstream, TargetPlatform: "openai"}))
		}
	}
	done := []func(){
		holdWith(t, tr, "GLM-5.3", inGroup(public)), holdWith(t, tr, "glm5", inGroup(public)),
		holdWith(t, tr, "glm-5.3", inGroup(public)), holdWith(t, tr, "deepseek-v4", inGroup(public)),
		// Another group serves a model of its own under the same name.
		holdWith(t, tr, "glm5", inGroup(other)),
		// The routing result comes first: the route that served this request
		// sent kimi-k2 on (the mapping has changed since, or never had it).
		holdWith(t, tr, "Kimi-Old", inGroup(public), routed("Kimi-Old", "kimi-k2")),
		// Not on another group, even with a route of its own.
		holdWith(t, tr, "Team-Name", inGroup(other), routed("Team-Name", "team-model")),
	}
	snap := tr.Snapshot()
	s := Summarize(snap, time.Now())
	models := map[string]int64{}
	for _, m := range s.Models {
		models[m.Model] = m.Counts.InFlight
	}
	require.Equal(t, map[string]int64{"glm-5.3": 3, "deepseek-v4": 1, "glm5": 1, "kimi-k2": 1, "Team-Name": 1}, models,
		"no alias row on the public group: its requests count under the standard model")
	// The public group's row of a standard model counts the calls made with
	// its aliases (the 并发/排队 card's filter); the other group's glm5 is not one.
	requested := func(f Filter) []string {
		out := []string{}
		for _, r := range Select(snap, f) {
			out = append(out, r.Model+"@"+strconv.FormatInt(r.GroupID, 10))
		}
		sort.Strings(out)
		return out
	}
	require.Equal(t, []string{"glm-5.3@7", "glm-5.3@7", "glm-5.3@7"}, requested(Filter{Model: "glm-5.3", GroupID: 7}))
	require.Equal(t, []string{"glm5@3"}, requested(Filter{Model: "glm5", GroupID: 3}))
	require.Equal(t, []string{"kimi-k2@7"}, requested(Filter{Model: "kimi-k2", GroupID: 7}))
	for _, d := range done {
		d()
	}
	// A key whose group is known by id only: the public group's id (from the
	// grants source) is enough; another id is not.
	servermiddleware.SetGatexModelGrantSource(publicGroupSource{id: 7})
	defer servermiddleware.SetGatexModelGrantSource(nil)
	byID := func(id int64) func(*gin.Context) {
		return func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 2, GroupID: &id})
		}
	}
	release := []func(){holdWith(t, tr, "GLM-5.3", byID(7)), holdWith(t, tr, "glm5", byID(3))}
	got := map[int64]string{}
	for _, r := range tr.Snapshot() {
		got[r.GroupID] = r.Model
	}
	require.Equal(t, map[int64]string{7: "glm-5.3", 3: "glm5"}, got)
	for _, d := range release {
		d()
	}

	tr.SetCanonical(nil)
	defer holdWith(t, tr, "GLM-5.3", inGroup(public))()
	require.Equal(t, "GLM-5.3", tr.Snapshot()[0].Model)
}

// publicGroupSource names the public group's id; it grants nothing.
type publicGroupSource struct{ id int64 }

func (s publicGroupSource) PublicGroup() (int64, string, bool)         { return s.id, "", true }
func (s publicGroupSource) Allowlist(int64) ([]string, bool)           { return nil, false }
func (s publicGroupSource) KeyAllowlist(int64, int64) ([]string, bool) { return nil, false }
func (s publicGroupSource) PublicNames() ([]string, bool)              { return nil, false }

// holdWith is hold with the request context prepared by each of with.
func holdWith(t *testing.T, tr *Tracker, model string, with ...func(*gin.Context)) func() {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	for _, w := range with {
		w(c)
	}
	e := tr.add(c)
	e.NoteRequest(c, model, true)
	return func() { tr.remove(e) }
}

// The group of the caller's API key goes with the request, to the other
// instances too: the in-flight requests of one group can be told apart from
// another group's requests of the same model.
func TestTheKeysGroupGoesWithTheRequest(t *testing.T) {
	gid := int64(41)
	grouped := &service.APIKey{ID: 7, Name: "k", UserID: 3, GroupID: &gid}
	tr := NewTracker()
	noted := func(key *service.APIKey) (got Request) {
		serve(tr, httptest.NewRequest("POST", "/v1/chat/completions", nil), func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), key)
			service.NoteGatexLiveRequest(c, "glm-5.3", true)
			got = tr.Snapshot()[0]
		})
		return got
	}
	got := noted(grouped)
	require.EqualValues(t, []int64{41, 7, 3}, []int64{got.GroupID, got.APIKeyID, got.UserID})
	require.Zero(t, noted(&service.APIKey{ID: 8, UserID: 3}).GroupID, "a key without a group")

	mr := miniredis.RunT(t)
	ctx := context.Background()
	a, _ := newTestCluster(t, mr)
	b, tb := newTestCluster(t, mr)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set(string(servermiddleware.ContextKeyAPIKey), grouped)
	e := tb.add(c)
	defer tb.remove(e)
	e.NoteRequest(c, "glm-5.3", true)
	require.NoError(t, b.publish(ctx))
	var groups []int64
	for _, r := range a.Collect(ctx).Requests {
		groups = append(groups, r.GroupID)
	}
	require.Equal(t, []int64{41}, groups)
}

func TestSelectByModelAndGroup(t *testing.T) {
	reqs := []Request{
		{ID: 1, Model: "glm-5.3", GroupID: 41},
		{ID: 2, Model: "glm-5.3", GroupID: 2}, // the same model through another group
		{ID: 3, Model: "gpt-5", GroupID: 41},
		{ID: 4, Model: "glm-5.3"}, // no group known
	}
	ids := func(f Filter) []uint64 {
		out := []uint64{}
		for _, r := range Select(reqs, f) {
			out = append(out, r.ID)
		}
		return out
	}
	require.Equal(t, []uint64{1, 2, 3, 4}, ids(Filter{}))
	require.Equal(t, []uint64{1, 2, 4}, ids(Filter{Model: "glm-5.3"}))
	require.Equal(t, []uint64{1, 3}, ids(Filter{GroupID: 41}))
	require.Equal(t, []uint64{1}, ids(Filter{Model: "glm-5.3", GroupID: 41}))
}

func TestTapIgnoresNonStreamBodiesAndWebSockets(t *testing.T) {
	tr := NewTracker()
	var got Request
	serve(tr, httptest.NewRequest("POST", "/v1/chat/completions", nil), func(c *gin.Context) {
		c.JSON(200, gin.H{"choices": []any{map[string]any{"message": map[string]any{"content": "hi"}, "finish_reason": "stop"}}})
		got = tr.Snapshot()[0]
	})
	require.NotZero(t, got.FirstByteMs)
	require.Zero(t, got.OutputFrames, "a JSON body is not parsed")
	require.False(t, got.Terminal)

	req := httptest.NewRequest("GET", "/v1/responses", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	var n int
	serve(tr, req, func(c *gin.Context) {
		n = tr.Len()
		_, has := c.Get(service.GatexLiveEntryKey)
		require.False(t, has)
		c.Status(204)
	})
	require.Zero(t, n, "a WebSocket session is not a tracked request")
}

func TestTapSeesTheClientLeave(t *testing.T) {
	tr := NewTracker()
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil).WithContext(ctx)
	var got Request
	serve(tr, req, func(c *gin.Context) {
		cancel()
		got = tr.Snapshot()[0]
	})
	require.True(t, got.ClientGone)
}

func TestTapIsSafeUnderConcurrentSnapshots(t *testing.T) {
	tr := NewTracker()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = tr.Snapshot()
			}
		}
	}()
	var reqs sync.WaitGroup
	for i := 0; i < 8; i++ {
		reqs.Add(1)
		go func() {
			defer reqs.Done()
			serve(tr, httptest.NewRequest("POST", "/x", nil), func(c *gin.Context) {
				c.Header("Content-Type", "text/event-stream")
				for j := 0; j < 50; j++ {
					_, _ = c.Writer.WriteString("data: {\"choices\":[{\"delta\":{\"content\":\"t\"}}]}\n\n")
				}
			})
		}()
	}
	reqs.Wait()
	close(stop)
	wg.Wait()
	require.Zero(t, tr.Len())
}

func TestSummarize(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	reqs := []Request{
		{ID: 1, Model: "m", StartMs: ms(40 * time.Minute)},                             // queued 40m
		{ID: 2, Model: "m", AccountID: 1, Stream: true, StartMs: ms(10 * time.Minute)}, // waiting 10m
		{ID: 3, Model: "m", AccountID: 1, Stream: true, StartMs: ms(2 * time.Minute), FirstOutMs: ms(time.Minute), // stalled
			LastOutMs: ms(90 * time.Second), OutputFrames: 20},
		{ID: 4, Model: "m", AccountID: 2, Stream: true, StartMs: ms(30 * time.Second), FirstOutMs: ms(28 * time.Second),
			LastOutMs: ms(time.Second), OutputFrames: 5, ClientGone: true}, // streaming
		{ID: 5, Model: "n", AccountID: 2, StartMs: ms(time.Second), Terminal: true}, // finishing
	}
	s := Summarize(reqs, now)
	c := s.Totals
	require.EqualValues(t, 5, c.InFlight)
	require.EqualValues(t, 3, c.Stream)
	require.EqualValues(t, []int64{1, 1, 1, 1, 1}, []int64{c.Queued, c.Waiting, c.Streaming, c.Stalled, c.Finishing})
	require.EqualValues(t, 3, c.Silent, "queued 40m, waiting 10m, stalled")
	require.EqualValues(t, 1, c.ClientGone)
	require.EqualValues(t, []int64{3, 2, 1}, []int64{c.Over1m, c.Over5m, c.Over30m})
	require.InDelta(t, float64((40 * time.Minute).Milliseconds()), *c.AgeMax, 1e-9)
	require.InDelta(t, float64((40 * time.Minute).Milliseconds()), *c.OldestWithoutOutput, 1e-9)

	require.Len(t, s.Models, 2)
	require.Equal(t, "m", s.Models[0].Model)
	require.EqualValues(t, 4, s.Models[0].Counts.InFlight)
	require.Len(t, s.Models[0].Accounts, 3)
	require.EqualValues(t, 1, s.Models[0].Accounts[0].AccountID, "most in flight first")
	require.EqualValues(t, 2, s.Models[0].Accounts[0].Counts.InFlight)

	require.Len(t, s.Oldest, 5)
	require.Equal(t, ms(40*time.Minute), s.Oldest[0].StartedAt)
	require.Equal(t, PhaseQueued, s.Oldest[0].Phase)
	require.Nil(t, s.Oldest[0].TTFTMs)
	require.Equal(t, PhaseStalled, s.Oldest[2].Phase)
	require.EqualValues(t, time.Minute.Milliseconds(), *s.Oldest[2].TTFTMs)
	require.EqualValues(t, (90 * time.Second).Milliseconds(), *s.Oldest[2].SinceOutMs)

	in := InflightSamples(reqs, now)
	require.Len(t, in.Duration, 5)
	// Streams: 2 has no output (TTFT ≥ its age), 3 and 4 have a first token.
	require.Equal(t, 1, in.TTFTCensored)
	require.ElementsMatch(t, []float64{float64((10 * time.Minute).Milliseconds()), float64(time.Minute.Milliseconds()),
		float64((2 * time.Second).Milliseconds())}, in.TTFT)
	// TPOT only for 3 (20 frames ≥ 10): a minute since its first output over 20 frames.
	require.Equal(t, []float64{float64(time.Minute.Milliseconds()) / 20}, in.TPOT)

	empty := Summarize(nil, now)
	require.Zero(t, empty.Totals.InFlight)
	require.Nil(t, empty.Totals.AgeP99)
	require.NotNil(t, empty.Models)
	require.NotNil(t, empty.Oldest)
}

func TestPercentile(t *testing.T) {
	require.True(t, math.IsNaN(Percentile(nil, 0.5)))
	require.Equal(t, 7.0, Percentile([]float64{7}, 0.99))
	v := []float64{100, 200, 300, 60000}
	require.InDelta(t, 250, Percentile(v, 0.5), 1e-9)
	require.InDelta(t, 58209, Percentile(v, 0.99), 1e-9)
}

func newTestCluster(t *testing.T, mr *miniredis.Miniredis) (*Cluster, *Tracker) {
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	tr := NewTracker()
	return NewCluster(tr, rdb, nil), tr
}

// hold puts one request in flight on tr until the returned func is called.
func hold(t *testing.T, tr *Tracker, model string) func() {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	e := tr.add(c)
	e.NoteRequest(c, model, true)
	return func() { tr.remove(e) }
}

func TestClusterMergesInstances(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	a, ta := newTestCluster(t, mr)
	b, tb := newTestCluster(t, mr)
	require.NotEqual(t, a.Instance(), b.Instance())
	defer hold(t, ta, "m-a")()
	releaseB := hold(t, tb, "m-b")
	hold(t, tb, "m-b")

	// Before b publishes, a only knows its own.
	got := a.Collect(ctx)
	require.Equal(t, ScopeCluster, got.Scope)
	require.Equal(t, 1, got.Instances)
	require.Len(t, got.Requests, 1)

	require.NoError(t, b.publish(ctx))
	got = a.Collect(ctx)
	require.Equal(t, 2, got.Instances)
	require.Len(t, got.Requests, 3)
	by := map[string]int{}
	for _, r := range got.Requests {
		by[r.Instance+"/"+r.Model]++
	}
	require.Equal(t, map[string]int{a.Instance() + "/m-a": 1, b.Instance() + "/m-b": 2}, by)

	// A finished request disappears with b's next publication.
	releaseB()
	require.NoError(t, b.publish(ctx))
	require.Len(t, a.Collect(ctx).Requests, 2)

	// A publication older than InstanceTTL no longer counts.
	a.now = func() time.Time { return time.Now().Add(InstanceTTL + time.Second) }
	got = a.Collect(ctx)
	require.Equal(t, 1, got.Instances)

	// Stop withdraws the publication at once.
	a.now = time.Now
	b.Start()
	b.Stop(ctx)
	require.False(t, mr.Exists(instanceKeyPrefix+b.Instance()))
	require.Equal(t, 1, a.Collect(ctx).Instances)
}

func TestClusterWithoutRedis(t *testing.T) {
	ctx := context.Background()
	tr := NewTracker()
	local := NewCluster(tr, nil, nil)
	local.Start()
	defer local.Stop(ctx)
	defer hold(t, tr, "m")()
	got := local.Collect(ctx)
	require.Equal(t, ScopeLocal, got.Scope)
	require.Empty(t, got.Warning)
	require.Len(t, got.Requests, 1)

	mr := miniredis.RunT(t)
	c, tr2 := newTestCluster(t, mr)
	defer hold(t, tr2, "m")()
	mr.Close()
	got = c.Collect(ctx)
	require.Equal(t, ScopeLocal, got.Scope)
	require.NotEmpty(t, got.Warning, "a reader that cannot reach Redis says so")
	require.Len(t, got.Requests, 1)
}

func TestClusterCapsThePublication(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	a, _ := newTestCluster(t, mr)
	b, tb := newTestCluster(t, mr)
	for i := 0; i < MaxPublished+3; i++ {
		defer hold(t, tb, "m")()
	}
	require.NoError(t, b.publish(ctx))
	got := a.Collect(ctx)
	require.Len(t, got.Requests, MaxPublished)
	require.Equal(t, 3, got.Unpublished)
}
