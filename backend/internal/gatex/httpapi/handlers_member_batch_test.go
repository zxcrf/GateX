//go:build unit

package httpapi

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBatchRequestValidation(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
		fn   func() bool
	}{
		{"batch move ok", true, func() bool {
			return bindsAs[batchMoveReq](t, `{"member_ids":[1,2],"target_team_id":3,"role_policy":"keep"}`)
		}},
		{"batch move empty ids", false, func() bool {
			return bindsAs[batchMoveReq](t, `{"member_ids":[],"target_team_id":3}`)
		}},
		{"batch move bad policy", false, func() bool {
			return bindsAs[batchMoveReq](t, `{"member_ids":[1],"target_team_id":3,"role_policy":"platform_admin"}`)
		}},
		{"single move ok", true, func() bool {
			return bindsAs[singleMoveReq](t, `{"target_team_id":3,"role_policy":"team_admin"}`)
		}},
		{"single move missing target", false, func() bool {
			return bindsAs[singleMoveReq](t, `{"role_policy":"keep"}`)
		}},
		{"batch balance ok", true, func() bool {
			return bindsAs[batchBalanceReq](t, `{"member_ids":[1,2],"amount":100,"notes":"Q1 budget"}`)
		}},
		{"batch balance notes required", false, func() bool {
			return bindsAs[batchBalanceReq](t, `{"member_ids":[1],"amount":100}`)
		}},
		{"batch balance negative amount", false, func() bool {
			return bindsAs[batchBalanceReq](t, `{"member_ids":[1],"amount":-1,"notes":"x"}`)
		}},
		{"batch limits ok", true, func() bool {
			return bindsAs[batchLimitsReq](t, `{"member_ids":[1],"concurrency":20,"rpm_limit":0}`)
		}},
		{"batch limits zero concurrency", false, func() bool {
			return bindsAs[batchLimitsReq](t, `{"member_ids":[1],"concurrency":0}`)
		}},
		{"batch status ok", true, func() bool {
			return bindsAs[batchStatusReq](t, `{"member_ids":[1,2],"status":"disabled"}`)
		}},
		{"batch status removed forbidden", false, func() bool {
			return bindsAs[batchStatusReq](t, `{"member_ids":[1],"status":"removed"}`)
		}},
		{"active keys ok", true, func() bool {
			return bindsAs[activeKeysReq](t, `{"member_ids":[1,2]}`)
		}},
		{"active keys zero id", false, func() bool {
			return bindsAs[activeKeysReq](t, `{"member_ids":[0]}`)
		}},
	}
	for _, tc := range cases {
		require.Equal(t, tc.ok, tc.fn(), tc.name)
	}
}
