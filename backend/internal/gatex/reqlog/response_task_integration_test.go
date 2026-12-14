//go:build integration

package reqlog

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

// The task label travels with the response record into gatex_response_ids; a
// record without one stores NULLs.
func TestResponseStoreWritesTaskLabel(t *testing.T) {
	db := testharness.New(t)
	st := NewResponseStore(db.DB, nil)
	st.flushEvery = 10 * time.Millisecond
	st.Start()
	st.Record(ResponseRecord{RequestID: "client:tagged", APIKeyID: 1, StatusCode: 200, At: time.Now(),
		Task: tasktag.Label{Macro: tasktag.MacroSoftware, Sub: tasktag.SubDebugging, Source: tasktag.SourceRule},
		App:  tasktag.Attribution{Title: "工单助手", Referer: "https://tickets.example.com"}})
	st.Record(ResponseRecord{RequestID: "client:plain", APIKeyID: 1, StatusCode: 200, At: time.Now()})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st.Stop(ctx)

	var macro, tag, source sql.NullString
	var version sql.NullInt64
	require.NoError(t, db.QueryRow(`SELECT task_macro, task_tag, task_source, task_version FROM gatex_response_ids WHERE request_id = 'client:tagged'`).
		Scan(&macro, &tag, &source, &version))
	require.Equal(t, "software", macro.String)
	require.Equal(t, "software:debugging", tag.String)
	require.Equal(t, "rule", source.String)
	require.EqualValues(t, tasktag.Version, version.Int64)

	require.NoError(t, db.QueryRow(`SELECT task_macro, task_tag, task_source, task_version FROM gatex_response_ids WHERE request_id = 'client:plain'`).
		Scan(&macro, &tag, &source, &version))
	require.False(t, macro.Valid || tag.Valid || source.Valid || version.Valid, "no label: NULLs")

	var title, referer sql.NullString
	require.NoError(t, db.QueryRow(`SELECT app_title, app_referer FROM gatex_response_ids WHERE request_id = 'client:tagged'`).Scan(&title, &referer))
	require.Equal(t, "工单助手", title.String)
	require.Equal(t, "https://tickets.example.com", referer.String)
	require.NoError(t, db.QueryRow(`SELECT app_title, app_referer FROM gatex_response_ids WHERE request_id = 'client:plain'`).Scan(&title, &referer))
	require.False(t, title.Valid || referer.Valid, "nothing declared: NULLs")
	require.Zero(t, st.Stats().Dropped)
}
