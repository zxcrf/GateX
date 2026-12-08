//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// 峰谷定价 over HTTP against upstream's real channel service: the catalog
// API stores a model's time pricing with its prices, and publication writes
// it into the public channel's price entry, which upstream accepts (its own
// time pricing check runs on the update) and bills by.
func TestCatalogTimePricingReachesTheChannel(t *testing.T) {
	g := newGrantsEnv(t)
	peak := map[string]any{"timezone": "Asia/Shanghai", "weekdays_only": true, "periods": []map[string]any{
		{"start_time": "14:00", "end_time": "18:00", "multiplier": 2}, {"start_time": "09:00", "end_time": "12:00", "multiplier": 2}}}
	id := g.publishPriced("peak-model", "token", map[string]any{"input_price": 1e-6, "output_price": 2e-6,
		"cache_write_price": 1e-6, "cache_read_price": 1e-7, "time_pricing": peak})

	r := g.call("GET", fmt.Sprintf("/admin/catalog/models/%d", id), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var d struct {
		Published struct {
			Prices struct {
				TimePricing json.RawMessage `json:"time_pricing"`
			} `json:"prices"`
		} `json:"published"`
	}
	r.into(t, &d)
	require.JSONEq(t, `{"timezone":"Asia/Shanghai","weekdays_only":true,"periods":[
		{"start_time":"09:00","end_time":"12:00","multiplier":2},{"start_time":"14:00","end_time":"18:00","multiplier":2}]}`,
		string(d.Published.Prices.TimePricing), "periods sorted by start")

	var raw []byte
	require.NoError(t, g.db.QueryRow(`SELECT time_pricing FROM channel_model_pricing
WHERE channel_id = (SELECT channel_id FROM gatex_public_gateway WHERE id = 1) AND models @> '["peak-model"]'::jsonb`).Scan(&raw))
	require.JSONEq(t, string(d.Published.Prices.TimePricing), string(raw))
	mode, _, input := g.channelPrice("peak-model")
	require.Equal(t, "token", mode)
	require.InDelta(t, 1e-6, *input, 1e-15, "the off-peak price")

	// Refused by field: per-request billing with periods, overlapping periods.
	for _, c := range []struct {
		mode   string
		prices map[string]any
	}{
		{"per_request", map[string]any{"per_request_price": 0.1, "time_pricing": peak}},
		{"token", map[string]any{"input_price": 1e-6, "time_pricing": map[string]any{"timezone": "Asia/Shanghai",
			"periods": []map[string]any{{"start_time": "09:00", "end_time": "12:00", "multiplier": 2}, {"start_time": "11:00", "end_time": "13:00", "multiplier": 2}}}}},
	} {
		r = g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "peak-bad", "platform": "openai", "billing_mode": c.mode, "prices": c.prices})
		require.Equal(t, 400, r.Status, r.raw)
		require.Contains(t, r.raw, "prices.time_pricing", r.raw)
	}
}
