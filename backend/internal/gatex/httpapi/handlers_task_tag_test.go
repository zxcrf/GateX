//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

type memTaskTagStore struct {
	mu  sync.Mutex
	raw string
	ok  bool
}

func (m *memTaskTagStore) Get(context.Context) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.raw, m.ok, nil
}

func (m *memTaskTagStore) Set(_ context.Context, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw, m.ok = v, true
	return nil
}

func (m *memTaskTagStore) Delete(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw, m.ok = "", false
	return nil
}

func taskTagRouter(s *tasktag.Settings) (*gin.Engine, *string) {
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{TaskTag: s}}
	r := gin.New()
	var action string
	r.Use(func(c *gin.Context) {
		c.Next()
		if v, ok := c.Get("audit_action"); ok {
			action, _ = v.(string)
		}
	})
	r.GET("/task-tag", a.getTaskTag)
	r.PUT("/task-tag", a.putTaskTag)
	r.DELETE("/task-tag", a.deleteTaskTag)
	return r, &action
}

// The settings endpoints show every value with its source, save the runtime
// settings, refuse an invalid one by its field, and never show or take the
// classifier's key.
func TestTaskTagSettingsEndpoints(t *testing.T) {
	cfg := tasktag.DefaultConfig()
	cfg.LLM = tasktag.LLMConfig{BaseURL: "https://llm.internal/v1", Model: "small", APIKey: "sk-deploy-secret", Timeout: cfg.LLM.Timeout}
	store := &memTaskTagStore{}
	s := tasktag.NewSettings(cfg, store, nil)
	r, action := taskTagRouter(s)

	code, env := serveJSON(t, r, "GET", "/task-tag", "")
	require.Equal(t, 200, code)
	require.NotContains(t, string(env.Data), "sk-deploy-secret")
	var v struct {
		Items map[string]struct {
			Value  any    `json:"value"`
			Source string `json:"source"`
		} `json:"items"`
		LLMAPIKeySet  bool   `json:"llm_api_key_set"`
		LLMSource     string `json:"llm_source"`
		BaseURLLocked bool   `json:"base_url_locked"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &v))
	require.Equal(t, "default", v.Items["sample_rate"].Source)
	require.Equal(t, 0.0025, v.Items["sample_rate"].Value)
	require.True(t, v.LLMAPIKeySet)
	require.True(t, v.BaseURLLocked)
	require.Equal(t, "deployment_config", v.LLMSource)

	code, env = serveJSON(t, r, "PUT", "/task-tag", `{"sample_rate":0.01,"title_headers":["X-My-App"]}`)
	require.Equal(t, 200, code, string(env.Data))
	require.Equal(t, AuditActionTaskTagUpdate, *action)
	require.NoError(t, json.Unmarshal(env.Data, &v))
	require.Equal(t, "runtime_setting", v.Items["sample_rate"].Source)
	require.Equal(t, 0.01, s.Current().Sample.Rate)
	require.JSONEq(t, `{"sample_rate":0.01,"title_headers":["X-My-App"]}`, store.raw)

	for body, field := range map[string]string{
		`{"sample_rate":1.5}`:                         "sample_rate",
		`{"title_headers":["bad header"]}`:            "title_headers",
		`{"llm_base_url":"https://elsewhere.com/v1"}`: "llm_base_url",
	} {
		code, env = serveJSON(t, r, "PUT", "/task-tag", body)
		require.Equal(t, 400, code, body)
		require.True(t, strings.HasPrefix(env.Message, field+":"), env.Message)
	}
	// There is no key field.
	code, _ = serveJSON(t, r, "PUT", "/task-tag", `{"llm_api_key":"sk-new"}`)
	require.Equal(t, 400, code)
	require.NotContains(t, store.raw, "sk-new")
	require.Equal(t, 0.01, s.Current().Sample.Rate, "refused updates change nothing")

	code, _ = serveJSON(t, r, "DELETE", "/task-tag", "")
	require.Equal(t, 200, code)
	require.Equal(t, AuditActionTaskTagReset, *action)
	require.Equal(t, tasktag.DefaultSampleRate, s.Current().Sample.Rate)
	require.False(t, store.ok)
}
