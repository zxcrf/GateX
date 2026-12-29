//go:build integration

package logsink

// End to end against a real Elasticsearch and PostgreSQL: the gateway's
// request log (reqlog, its real tap and writer) records requests, the exporter
// reads them back and writes the hourly file.
//
//	LOGSINK_IT_ES_URL=http://127.0.0.1:19200 \
//	LOGSINK_IT_PG_DSN='host=127.0.0.1 port=15433 user=gatex password=... dbname=gatex_logsink_it sslmode=disable' \
//	go test -tags=integration ./internal/gatex/logsink/ -run TestE2E -v
//
// The database must be a scratch one: its name must contain "logsink_it".

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const itKey = "sk-logsink-it-0123456789abcdef"

func TestE2EGatewayToHourlyFile(t *testing.T) {
	esURL, dsn := os.Getenv("LOGSINK_IT_ES_URL"), os.Getenv("LOGSINK_IT_PG_DSN")
	if esURL == "" || dsn == "" {
		t.Skip("LOGSINK_IT_ES_URL / LOGSINK_IT_PG_DSN not set")
	}
	require.Contains(t, dsn, "logsink_it", "refusing a database that is not a scratch one")
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	// The keys and groups the exporter looks up.
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS api_keys (id bigint PRIMARY KEY, key text NOT NULL, name text NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS groups (id bigint PRIMARY KEY, name text NOT NULL)`,
		`INSERT INTO api_keys VALUES (901, '` + itKey + `', 'coclaw-it') ON CONFLICT (id) DO UPDATE SET key = EXCLUDED.key, name = EXCLUDED.name`,
		`INSERT INTO groups VALUES (77, 'ai-route-qwen36-27b.internal') ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name`,
	} {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	// The gateway side: the real request log in front of a fake upstream.
	pattern := fmt.Sprintf("logsink-it-%d-{yyyy.mm}", time.Now().UnixNano())
	rlCfg := reqlog.DefaultConfig()
	rlCfg.Enabled = true
	rlCfg.ES.URL = esURL
	zero := 0
	rlCfg.ES.NumberOfReplicas = &zero
	rlCfg.IndexPattern = pattern
	rlCfg.CaptureErrors = true
	rlCfg.FlushInterval = 50 * time.Millisecond
	rl, err := reqlog.New(rlCfg, nil)
	require.NoError(t, err)
	rl.Start()

	gid := int64(77)
	key := &service.APIKey{ID: 901, UserID: 5, GroupID: &gid, Key: itKey, Name: "coclaw-it"}
	r := gin.New()
	r.Use(servermiddleware.RequestBodyLimit(8 << 20))
	r.Use(rl.Tap(servermiddleware.ClientRequestID()))
	r.Use(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), key)
		c.Next()
	})
	r.Use(servermiddleware.RejectConflictingRequestFields())
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = c.ShouldBindJSON(&req)
		if !req.Stream {
			c.Data(http.StatusOK, "application/json", []byte(`{"id":"chatcmpl-ns","object":"chat.completion","model":"qwen36-27b","choices":[{"index":0,"message":{"role":"assistant","content":"plain answer"}}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`))
			return
		}
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		time.Sleep(30 * time.Millisecond) // the first token takes a while
		for _, ev := range []string{
			`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"qwen36-27b","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`,
			`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"qwen36-27b","choices":[{"index":0,"delta":{"content":"streamed"}}]}`,
			`{"id":"chatcmpl-s","object":"chat.completion.chunk","model":"qwen36-27b","choices":[],"usage":{"prompt_tokens":81945,"completion_tokens":354,"total_tokens":82299}}`,
		} {
			_, _ = c.Writer.WriteString("data: " + ev + "\n\n")
			c.Writer.Flush()
		}
		_, _ = c.Writer.WriteString("data: [DONE]\n\n")
		c.Writer.Flush()
	})
	r.NoRoute(func(c *gin.Context) { c.JSON(http.StatusNotFound, gin.H{"error": "no route"}) })
	gw := httptest.NewServer(r)
	defer gw.Close()

	started := time.Now()
	post := func(path, body string) {
		req, err := http.NewRequest(http.MethodPost, gw.URL+path, bytes.NewReader([]byte(body)))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+itKey)
		req.Header.Set("User-Agent", "OpenAI/JS 6.26.0")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	post("/v1/chat/completions", `{"model":"qwen36-27b","stream":true,"messages":[{"role":"user","content":"stream please"}]}`)
	post("/v1/chat/completions", `{"model":"qwen36-27b","messages":[{"role":"user","content":"plain please"}]}`)
	post("/v1/unknown", `{"model":"qwen36-27b"}`) // 404: not exported

	stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	rl.Stop(stopCtx)
	cancel()
	prefix := strings.TrimSuffix(pattern, "{yyyy.mm}")
	refresh, err := http.Post(esURL+"/"+prefix+"*/_refresh", "application/json", nil)
	require.NoError(t, err)
	refresh.Body.Close()

	// The export side, configured as in Kubernetes: the gateway's settings.
	out := t.TempDir()
	cfg := Config{
		ES:                rlCfg,
		OutputDir:         out,
		FilePrefix:        DefaultFilePrefix,
		Location:          shanghaiLoc(t),
		HourOffset:        time.Hour,
		SafetyWindow:      0,
		PollInterval:      time.Second,
		PageSize:          1, // several pages
		StateFile:         filepath.Join(out, stateFileName),
		StartFrom:         started.Add(-time.Minute).UTC().Format(time.RFC3339),
		SkipStatus:        []int{401, 404},
		IndexPrefix:       DefaultIndexPrefix,
		RouteNameTemplate: DefaultRouteNameTemplate,
		RawCredentials:    true,
		Wrap:              true,
	}
	require.NoError(t, cfg.ES.ValidateForRead())
	x, err := New(cfg, db, nil)
	require.NoError(t, err)
	// Pretend two hours have passed so the hour is complete and renamed.
	later := time.Now().Add(2 * time.Hour)
	x.now = func() time.Time { return later }
	require.NoError(t, x.loadState())
	for {
		caught, err := x.round(ctx)
		require.NoError(t, err)
		if caught {
			break
		}
	}
	require.NoError(t, x.files.close())

	h := newHourFiles(&cfg)
	name := h.nameOf(h.hourOf(time.Now()))
	path := filepath.Join(out, name)
	raw, err := os.ReadFile(path)
	require.NoError(t, err, "the hour's file is final: %s", name)
	t.Logf("file %s, %d bytes", name, len(raw))
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	require.Len(t, lines, 2, "the stream and the plain request; the 404 is not exported")

	byStream := map[bool]map[string]any{}
	for _, l := range lines {
		require.Equal(t, []string{"_index", "_id", "_score", "_source"}, orderedKeys(t, []byte(l)))
		var w struct {
			Index  string          `json:"_index"`
			ID     string          `json:"_id"`
			Source json.RawMessage `json:"_source"`
		}
		require.NoError(t, json.Unmarshal([]byte(l), &w))
		require.Equal(t, siteSourceKeys, orderedKeys(t, w.Source))
		require.Equal(t, "ai_model_log_"+time.Now().In(shanghaiLoc(t)).Format("200601"), w.Index)
		var src map[string]any
		require.NoError(t, json.Unmarshal(w.Source, &src))
		require.Equal(t, w.ID, src["uuid"])
		byStream[src["stream"].(bool)] = src
	}

	s := byStream[true]
	require.NotNil(t, s)
	require.Equal(t, itKey, s["apiKey"])
	require.Equal(t, "200", s["responseStatus"])
	require.Equal(t, "81945", s["promptTokens"])
	require.Equal(t, "354", s["completionTokens"])
	require.Equal(t, "82299", s["totalTokens"])
	require.Equal(t, "streamed", s["responseContext"])
	require.Equal(t, "ai-route-qwen36-27b.internal", s["routeName"])
	require.GreaterOrEqual(t, s["tokenDelay"].(float64), float64(25), "the first token came after ~30 ms")
	require.Len(t, s["responseBody"].([]any), 4)
	hdr := s["requestHeader"].(map[string]any)
	require.Equal(t, "Bearer "+itKey, hdr["authorization"])
	require.Equal(t, strings.TrimPrefix(gw.URL, "http://"), hdr[":authority"])
	require.Equal(t, "coclaw-it", hdr["x-mse-consumer"])
	require.Equal(t, "OpenAI/JS 6.26.0", hdr["user-agent"])
	body, err := base64.StdEncoding.DecodeString(s["requestBody"].(string))
	require.NoError(t, err)
	require.Contains(t, string(body), "stream please")

	p := byStream[false]
	require.NotNil(t, p)
	require.Equal(t, "15", p["totalTokens"])
	require.Equal(t, "plain answer", p["responseContext"])
	require.Equal(t, "chatcmpl-ns", p["modelMessageId"])

	// A second run exports nothing more.
	y, err := New(cfg, db, nil)
	require.NoError(t, err)
	y.now = x.now
	require.NoError(t, y.loadState())
	_, err = y.round(ctx)
	require.NoError(t, err)
	require.NoError(t, y.files.close())
	again, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, raw, again)
	entries, err := os.ReadDir(out)
	require.NoError(t, err)
	for _, e := range entries {
		require.False(t, strings.HasSuffix(e.Name(), ".jsonl"+tempSuffix), "no temporary file left: %s", e.Name())
	}
}

func shanghaiLoc(t *testing.T) *time.Location {
	l, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	return l
}
