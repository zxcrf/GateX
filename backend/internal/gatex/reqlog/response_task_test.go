//go:build unit

package reqlog

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

// Both taps label the task of a call from the body the chain already read,
// after the answer went out; without a tagger the record has no label.
func TestTapsLabelTheTask(t *testing.T) {
	jsonOK := answer("application/json", 200, `{"id":"msg-1","type":"message"}`)
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"the build fails with panic: nil map"}]}`)
	header := map[string]string{"Content-Type": "application/json", "User-Agent": "claude-cli/2.1.0 (external, cli)"}
	tagger := tasktag.New(tasktag.DefaultConfig(), nil)

	t.Run("response tap", func(t *testing.T) {
		sink := &fakeSink{}
		tap := NewResponseTap(sink)
		tap.SetTagger(tagger)
		rep := call(t, newResponseGateway(t, tap, jsonOK), http.MethodPost, "/v1/messages", header, body)
		require.Equal(t, http.StatusOK, rep.status)
		rec := sink.wait(t, 1)[0]
		require.Equal(t, "software:debugging", rec.Task.Tag())
		require.Equal(t, tasktag.SourceRule, rec.Task.Source)
	})
	t.Run("request log tap", func(t *testing.T) {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{noStart: true})
		sink := &fakeSink{}
		s.SetResponseSink(sink)
		s.SetTagger(tagger)
		s.Start()
		call(t, newGateway(t, s, jsonOK), http.MethodPost, "/v1/embeddings", header, []byte(`{"model":"e","input":"x"}`))
		require.Equal(t, "retrieval:embedding", sink.wait(t, 1)[0].Task.Tag())
	})
	t.Run("no tagger", func(t *testing.T) {
		sink := &fakeSink{}
		call(t, newResponseGateway(t, NewResponseTap(sink), func(c *gin.Context) { jsonOK(c) }), http.MethodPost, "/v1/messages", header, body)
		require.Equal(t, tasktag.Label{}, sink.wait(t, 1)[0].Task)
	})
}
