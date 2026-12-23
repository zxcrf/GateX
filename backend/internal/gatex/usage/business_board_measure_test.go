//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestMeasureBusinessBoard times the three board reads over 1,000,000 usage_logs
// rows (100 days, 20 members of 3 departments with their sub-teams, five
// models, every request carrying the four token kinds) at 30 and 93 days, and
// prints how long each read takes. Each read must end within
// DashboardQueryTimeout. GATEX_MEASURE=1 runs it.
func TestMeasureBusinessBoard(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	teams := []*domain.Team{e.team(root.ID, "alpha"), e.team(root.ID, "beta"), e.team(root.ID, "gamma")}
	for _, tm := range teams {
		e.team(tm.ID, tm.Code+"-child")
	}
	natives := make([]int64, 0, 20)
	for i := 0; i < 20; i++ {
		m := e.first(teams[i%len(teams)].ID, fmt.Sprintf("measure%d@x.co", i))
		natives = append(natives, m.NativeUserID)
	}
	_, err := e.db.Exec(`INSERT INTO api_keys (user_id, key, name) SELECT nid, 'sk-measure-'||nid, 'k' FROM unnest($1::bigint[]) AS nid`, pq.Array(natives))
	require.NoError(t, err)
	const rows = 1_000_000
	now := time.Now().UTC().Truncate(time.Minute)
	start := now.AddDate(0, 0, -100)
	t0 := time.Now()
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
  actual_cost, total_cost, duration_ms, created_at)
SELECT k.user_id, k.id, $3, (ARRAY['model-a','model-b','model-c','model-d','model-e'])[1 + (g % 5)],
  1000 + g % 500, 200 + g % 50, 100 + g % 20, 5000 + g % 1000, 0.01, 0.01, 1200 + g % 3000,
  $1::timestamptz + ((g * $2::double precision) * interval '1 second')
FROM generate_series(1, $4::int) g
JOIN (SELECT id, user_id, row_number() OVER (ORDER BY id) AS rn FROM api_keys WHERE key LIKE 'sk-measure-%') k
  ON k.rn = 1 + (g % 20)`, start, now.Sub(start).Seconds()/rows, e.acct, rows)
	require.NoError(t, err)
	t.Logf("seeded %d usage rows (20 members, 3 departments, 5 models) in %s", rows, time.Since(t0).Round(time.Millisecond))

	loc := time.UTC
	for _, days := range []int{30, 93} {
		start := now.AddDate(0, 0, -days)
		w := usage.BusinessWindow{
			Period: usage.PivotPeriodCustom, Start: start, End: now, EffectiveEnd: now,
			PrevStart: start.AddDate(0, 0, -days), PrevEnd: start, PrevEffectiveEnd: start,
			ElapsedDays: days, Loc: loc,
		}
		sc := usage.BusinessScope{Platform: true}
		for name, call := range map[string]func() error{
			"summary":  func() error { _, err := e.svc.BusinessSummary(ctx, sc, w); return err },
			"activity": func() error { _, err := e.svc.BusinessActivity(ctx, sc, w); return err },
			"rankings": func() error { _, err := e.svc.BusinessRankings(ctx, sc, w, usage.BusinessRankingsQuery{}); return err },
		} {
			began := time.Now()
			require.NoError(t, call(), name)
			spent := time.Since(began)
			t.Logf("%dd %-8s %s", days, name, spent.Round(time.Millisecond))
			require.Less(t, spent, usage.DashboardQueryTimeout, "%dd %s", days, name)
		}
	}
}
