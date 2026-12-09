//go:build unit

package catalog

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestParsePricesReadsTimePricing(t *testing.T) {
	p, err := ParsePrices([]byte(`{"input_price":2e-6,"time_pricing":{"timezone":" Asia/Shanghai ","weekdays_only":true,
		"periods":[{"start_time":"14:00","end_time":"18:00","multiplier":2},{"start_time":"09:00","end_time":"12:00","multiplier":2}]}}`))
	require.NoError(t, err)
	require.Equal(t, DeepSeekPeak(), p.TimePricing, "trimmed, periods sorted by start")
	require.NoError(t, validPrices(BillingToken, p))

	// No periods = none; null = none.
	for _, raw := range []string{`{"time_pricing":{"timezone":"UTC","periods":[]}}`, `{"time_pricing":null}`} {
		p, err = ParsePrices([]byte(raw))
		require.NoError(t, err, raw)
		require.Nil(t, p.TimePricing, raw)
	}
	// Unknown keys and wrong shapes are refused by name.
	for _, raw := range []string{
		`{"time_pricing":{"timezone":"UTC","periods":[],"peak":2}}`,
		`{"time_pricing":{"timezone":"UTC","periods":[{"start_time":"09:00","end_time":"12:00","multiplier":2,"x":1}]}}`,
		`{"time_pricing":[]}`,
		`{"time_pricing":{"timezone":"UTC","periods":[{"start_time":9}]}}`,
	} {
		_, err := ParsePrices([]byte(raw))
		var ie *InputError
		require.True(t, errors.As(err, &ie), raw)
		require.Equal(t, "prices.time_pricing", ie.Field, raw)
	}
}

func TestValidTimePricing(t *testing.T) {
	tp := func(tz string, periods ...TimePricingPeriod) Prices {
		return Prices{InputPrice: f(1e-6), TimePricing: &TimePricing{Timezone: tz, Periods: periods}}
	}
	per := func(s, e string, m float64) TimePricingPeriod {
		return TimePricingPeriod{StartTime: s, EndTime: e, Multiplier: m}
	}
	require.NoError(t, validPrices(BillingToken, Prices{TimePricing: DeepSeekPeak()}))
	require.NoError(t, validPrices(BillingToken, tp("UTC", per("00:00", "08:00", 0.5), per("22:00", "00:00", 1.25))), "end 00:00 = midnight")

	cases := []struct {
		mode  string
		p     Prices
		field string
	}{
		{BillingPerRequest, Prices{PerRequestPrice: f(1), TimePricing: DeepSeekPeak()}, "prices.time_pricing"},
		{BillingToken, tp("", per("09:00", "12:00", 2)), "prices.time_pricing.timezone"},
		{BillingToken, tp("Local", per("09:00", "12:00", 2)), "prices.time_pricing.timezone"},
		{BillingToken, tp("Mars/Olympus", per("09:00", "12:00", 2)), "prices.time_pricing.timezone"},
		{BillingToken, tp("UTC", per("9:00", "12:00", 2)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("09:00:00", "12:00", 2)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("12:00", "09:00", 2)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("09:00", "09:00", 2)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("09:00", "12:00", 2), per("11:00", "13:00", 2)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("09:00", "12:00", 0)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("09:00", "12:00", 1.005)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("09:00", "12:00", 11)), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC"), "prices.time_pricing.periods"},
		{BillingToken, tp("UTC", per("00:00", "01:00", 2), per("01:00", "02:00", 2), per("02:00", "03:00", 2), per("03:00", "04:00", 2),
			per("04:00", "05:00", 2), per("05:00", "06:00", 2), per("06:00", "07:00", 2), per("07:00", "08:00", 2), per("08:00", "09:00", 2)),
			"prices.time_pricing.periods"},
	}
	for i, c := range cases {
		err := validPrices(c.mode, c.p)
		var ie *InputError
		require.True(t, errors.As(err, &ie), "case %d", i)
		require.Equal(t, c.field, ie.Field, "case %d", i)
	}
}

// The catalog's DeepSeek preset bills like upstream's official peak rule.
func TestDeepSeekPeakMatchesUpstreamRule(t *testing.T) {
	ch := DeepSeekPeak().channel()
	require.NoError(t, service.GatexValidateTimePricing(ch))
	// Monday 2026-12-07 and the weekend after, every quarter hour.
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	for at := start; at.Before(start.Add(7 * 24 * time.Hour)); at = at.Add(15 * time.Minute) {
		beijing := at.In(time.FixedZone("CST", 8*3600))
		want := 1.0
		if wd := beijing.Weekday(); wd != time.Saturday && wd != time.Sunday {
			if h := at.UTC().Hour(); (h >= 1 && h < 4) || (h >= 6 && h < 10) {
				want = 2
			}
		}
		require.Equal(t, want, ch.MultiplierAt(at), at.String())
	}
	require.Equal(t, 2.0, DeepSeekPeak().PeakMultiplier())
	require.Equal(t, 1.0, (*TimePricing)(nil).PeakMultiplier())
	require.Equal(t, 1.0, (&TimePricing{Periods: []TimePricingPeriod{{Multiplier: 0.5}}}).PeakMultiplier())
}

func TestTimePricingEqualAndRoundTrip(t *testing.T) {
	a := Prices{InputPrice: f(1e-6), TimePricing: DeepSeekPeak()}
	b := Prices{InputPrice: f(1e-6), TimePricing: DeepSeekPeak()}
	require.True(t, a.Equal(b))
	b.TimePricing.WeekdaysOnly = false
	require.False(t, a.Equal(b))
	require.False(t, a.Equal(Prices{InputPrice: f(1e-6)}))
	require.True(t, a.TimePricing.Equal(timePricingOf(a.TimePricing.channel())))
	require.Nil(t, timePricingOf(&service.ChannelTimePricing{Timezone: "UTC"}))

	// What the channel holds is read back equal: no drift after publication.
	list := pricingList(map[string]PricingSummary{"deepseek-v4": {Platform: "deepseek", BillingMode: BillingToken, Prices: a}})
	require.Len(t, list, 1)
	require.Equal(t, "Asia/Shanghai", list[0].TimePricing.Timezone)
	require.Empty(t, pricingDiff(list, map[string]PricingSummary{"deepseek-v4": {Platform: "deepseek", BillingMode: BillingToken, Prices: a}}))
	require.Equal(t, []string{"deepseek-v4"}, pricingDiff(list, map[string]PricingSummary{"deepseek-v4": {Platform: "deepseek", BillingMode: BillingToken,
		Prices: Prices{InputPrice: f(1e-6)}}}))
}

func TestHigherPriceWithTimePricing(t *testing.T) {
	tok := func(in float64, tp *TimePricing) PricingSummary {
		return PricingSummary{Platform: "deepseek", BillingMode: BillingToken, Prices: Prices{InputPrice: f(in), OutputPrice: f(in * 2), TimePricing: tp}}
	}
	// Same periods: kept, each price the larger.
	h, ok := higherPrice(tok(1e-6, DeepSeekPeak()), tok(3e-6, DeepSeekPeak()))
	require.True(t, ok)
	require.Equal(t, tok(3e-6, DeepSeekPeak()), h)
	// Different periods: each side at its peak, no periods: never below either.
	h, ok = higherPrice(tok(2e-6, DeepSeekPeak()), tok(3e-6, nil))
	require.True(t, ok)
	require.Nil(t, h.Prices.TimePricing)
	require.Equal(t, 4e-6, *h.Prices.InputPrice, "2e-6 at 2x beats 3e-6")
	require.Equal(t, 8e-6, *h.Prices.OutputPrice)
	h, _ = higherPrice(tok(1e-6, DeepSeekPeak()), tok(3e-6, nil))
	require.Equal(t, 3e-6, *h.Prices.InputPrice)
}
