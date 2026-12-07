//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// gatexComplianceCtx builds the request context the schedulers see: a nil req
// means "no compliance requirement", the common path.
func gatexComplianceCtx(req *GatexComplianceRequirement) context.Context {
	ctx := context.Background()
	if req == nil {
		return ctx
	}
	return WithGatexComplianceRequirement(ctx, *req)
}

func gatexComplianceAccount(extra map[string]any) *Account {
	return &Account{ID: 1, Name: "acc", Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Extra: extra}
}

// TestGatexComplianceVetoReason pins the routing decision: which accounts a
// graded request may be routed to, and the reason string the caller logs.
func TestGatexComplianceVetoReason(t *testing.T) {
	level4 := &GatexComplianceRequirement{DataLevel: 4}
	internal := &GatexComplianceRequirement{RequireInternal: true}
	level1 := &GatexComplianceRequirement{DataLevel: 1}

	tests := []struct {
		name       string
		req        *GatexComplianceRequirement
		account    *Account
		wantVeto   bool
		wantReason string
	}{
		{
			name:    "no requirement never vetoes",
			req:     nil,
			account: gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: 1}),
		},
		{
			name:    "no requirement tolerates a nil account",
			req:     nil,
			account: nil,
		},
		{
			name:    "level 4 served by max level 5",
			req:     level4,
			account: gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: 5}),
		},
		{
			name:       "level 4 vetoed by max level 3",
			req:        level4,
			account:    gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: 3}),
			wantVeto:   true,
			wantReason: "guard_data_level",
		},
		{
			name:       "level 4 vetoed when the key is absent (default 1)",
			req:        level4,
			account:    gatexComplianceAccount(map[string]any{}),
			wantVeto:   true,
			wantReason: "guard_data_level",
		},
		{
			name:       "level 4 vetoed by a string value (falls back to 1)",
			req:        level4,
			account:    gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: "5"}),
			wantVeto:   true,
			wantReason: "guard_data_level",
		},
		{
			name:    "level 4 served by a JSONB float64 whole number",
			req:     level4,
			account: gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: float64(4)}),
		},
		{
			name:       "level 4 vetoed by a non-integral float64",
			req:        level4,
			account:    gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: 4.5}),
			wantVeto:   true,
			wantReason: "guard_data_level",
		},
		{
			name:    "internal request served by an internal account",
			req:     internal,
			account: gatexComplianceAccount(map[string]any{GatexExtraKeyGuardIsInternal: true}),
		},
		{
			name:       "internal request vetoed by a non-internal account",
			req:        internal,
			account:    gatexComplianceAccount(map[string]any{GatexExtraKeyGuardIsInternal: false}),
			wantVeto:   true,
			wantReason: "guard_internal_required",
		},
		{
			name:       "internal request vetoed when the key is absent",
			req:        internal,
			account:    gatexComplianceAccount(map[string]any{}),
			wantVeto:   true,
			wantReason: "guard_internal_required",
		},
		{
			name:       "internal request vetoed by a string value",
			req:        internal,
			account:    gatexComplianceAccount(map[string]any{GatexExtraKeyGuardIsInternal: "true"}),
			wantVeto:   true,
			wantReason: "guard_internal_required",
		},
		{
			name:    "level 1 does not filter",
			req:     level1,
			account: gatexComplianceAccount(map[string]any{GatexExtraKeyGuardMaxDataLevel: 1}),
		},
		{
			name:       "a requirement with a nil account is vetoed",
			req:        level4,
			account:    nil,
			wantVeto:   true,
			wantReason: "guard_account_missing",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vetoed, reason := gatexComplianceVetoReason(gatexComplianceCtx(tt.req), tt.account)
			require.Equal(t, tt.wantVeto, vetoed)
			require.Equal(t, tt.wantReason, reason)
		})
	}
}

// TestGatexComplianceFilterAccounts pins the scheduler-side filter: the common
// path returns the input slice itself (zero allocation), the filtered path keeps
// the surviving accounts in order.
func TestGatexComplianceFilterAccounts(t *testing.T) {
	t.Run("no requirement returns the same slice", func(t *testing.T) {
		accounts := []Account{
			{ID: 1, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 1}},
			{ID: 2, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 7}},
		}
		got := filterAccountsByGatexCompliance(gatexComplianceCtx(nil), accounts)
		require.Len(t, got, 2)
		require.Same(t, &accounts[0], &got[0], "the no-requirement path must not copy the slice")
	})

	t.Run("data level keeps the accounts that can serve it, in order", func(t *testing.T) {
		accounts := []Account{
			{ID: 1, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 5}},
			{ID: 2, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 3}},
			{ID: 3, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 4}},
			{ID: 4, Extra: map[string]any{}},
			{ID: 5, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 7}},
		}
		got := filterAccountsByGatexCompliance(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 4}), accounts)
		require.Equal(t, []int64{1, 3, 5}, gatexComplianceAccountIDs(got))
	})

	t.Run("internal requirement keeps only internal accounts", func(t *testing.T) {
		accounts := []Account{
			{ID: 1, Extra: map[string]any{GatexExtraKeyGuardIsInternal: true}},
			{ID: 2, Extra: map[string]any{GatexExtraKeyGuardIsInternal: false}},
			{ID: 3, Extra: map[string]any{}},
			{ID: 4, Extra: map[string]any{GatexExtraKeyGuardIsInternal: true}},
		}
		got := filterAccountsByGatexCompliance(gatexComplianceCtx(&GatexComplianceRequirement{RequireInternal: true}), accounts)
		require.Equal(t, []int64{1, 4}, gatexComplianceAccountIDs(got))
	})

	t.Run("everything filtered yields an empty slice", func(t *testing.T) {
		accounts := []Account{
			{ID: 1, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 1}},
			{ID: 2, Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 2}},
		}
		got := filterAccountsByGatexCompliance(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 7}), accounts)
		require.NotNil(t, got)
		require.Len(t, got, 0)
	})

	t.Run("an empty input does not panic", func(t *testing.T) {
		require.Len(t, filterAccountsByGatexCompliance(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 7}), nil), 0)
		require.Len(t, filterAccountsByGatexCompliance(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 7}), []Account{}), 0)
	})
}

func gatexComplianceAccountIDs(accounts []Account) []int64 {
	out := make([]int64, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, a.ID)
	}
	return out
}

// TestGatexComplianceExtraInt pins the JSONB-tolerant int reader: a value
// written by another process arrives as float64 or json.Number, and anything
// unusable falls back instead of being read as 0.
func TestGatexComplianceExtraInt(t *testing.T) {
	const key = GatexExtraKeyGuardMaxDataLevel
	tests := []struct {
		name  string
		extra map[string]any
		want  int
	}{
		{name: "int", extra: map[string]any{key: 5}, want: 5},
		{name: "int32", extra: map[string]any{key: int32(5)}, want: 5},
		{name: "int64", extra: map[string]any{key: int64(5)}, want: 5},
		{name: "float64 whole number", extra: map[string]any{key: float64(5)}, want: 5},
		{name: "float64 fraction falls back", extra: map[string]any{key: 5.5}, want: 1},
		{name: "json.Number integer", extra: map[string]any{key: json.Number("5")}, want: 5},
		{name: "json.Number fraction falls back", extra: map[string]any{key: json.Number("5.5")}, want: 1},
		{name: "json.Number garbage falls back", extra: map[string]any{key: json.Number("abc")}, want: 1},
		{name: "string falls back", extra: map[string]any{key: "5"}, want: 1},
		{name: "bool falls back", extra: map[string]any{key: true}, want: 1},
		{name: "nil value falls back", extra: map[string]any{key: nil}, want: 1},
		{name: "missing key falls back", extra: map[string]any{}, want: 1},
		{name: "nil map falls back", extra: nil, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, gatexExtraInt(tt.extra, key, 1))
		})
	}
	// The fallback is the caller's, not a hardcoded zero.
	require.Equal(t, 42, gatexExtraInt(map[string]any{}, key, 42))
	require.Equal(t, 42, gatexExtraInt(map[string]any{key: "5"}, key, 42))
}

// TestGatexComplianceExtraBool pins the strict bool reader: only a real bool
// counts, so a string "true" cannot widen routing to internal accounts.
func TestGatexComplianceExtraBool(t *testing.T) {
	const key = GatexExtraKeyGuardIsInternal
	tests := []struct {
		name  string
		extra map[string]any
		want  bool
	}{
		{name: "true", extra: map[string]any{key: true}, want: true},
		{name: "false", extra: map[string]any{key: false}, want: false},
		{name: "string true falls back", extra: map[string]any{key: "true"}, want: false},
		{name: "int falls back", extra: map[string]any{key: 1}, want: false},
		{name: "missing key falls back", extra: map[string]any{}, want: false},
		{name: "nil map falls back", extra: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, gatexExtraBool(tt.extra, key, false))
		})
	}
	require.True(t, gatexExtraBool(map[string]any{}, key, true), "the fallback is the caller's")
	require.False(t, gatexExtraBool(map[string]any{key: false}, key, true), "a present value wins over the fallback")
}

// TestGatexComplianceRequirementContextRoundTrip pins the context carrier the
// schedulers read.
func TestGatexComplianceRequirementContextRoundTrip(t *testing.T) {
	want := GatexComplianceRequirement{DataLevel: 4, RequireInternal: true}
	got, ok := GatexComplianceRequirementFromContext(WithGatexComplianceRequirement(context.Background(), want))
	require.True(t, ok)
	require.Equal(t, want, got)

	zero, ok := GatexComplianceRequirementFromContext(context.Background())
	require.False(t, ok, "a bare context carries no requirement")
	require.Equal(t, GatexComplianceRequirement{}, zero)

	// A zero requirement is still a requirement: it is present, and it vetoes nothing.
	got, ok = GatexComplianceRequirementFromContext(WithGatexComplianceRequirement(context.Background(), GatexComplianceRequirement{}))
	require.True(t, ok)
	require.Equal(t, GatexComplianceRequirement{}, got)
}

// TestGatexComplianceVetoedErrorIs pins that callers can recognise the veto
// through a wrapped error, which is how the schedulers return it.
func TestGatexComplianceVetoedErrorIs(t *testing.T) {
	wrapped := fmt.Errorf("wrap: %w", ErrGatexComplianceVetoed)
	require.True(t, errors.Is(wrapped, ErrGatexComplianceVetoed))
	require.True(t, errors.Is(ErrGatexComplianceVetoed, ErrGatexComplianceVetoed))
	require.False(t, errors.Is(errors.New("other"), ErrGatexComplianceVetoed))
	require.NotEmpty(t, ErrGatexComplianceVetoed.Error())
}
