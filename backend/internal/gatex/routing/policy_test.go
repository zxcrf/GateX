//go:build unit

package routing

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCreate(t *testing.T) {
	in := CreateInput{
		Code:          " My_Policy-1 ",
		Name:          "  Low Latency  ",
		Description:   "  fast route ",
		SelectionMode: "",
		StrategyParams: StrategyParams{
			TieEpsilonRatio:         0.2,
			WeightAffinityTolerance: 5,
			StaleProbeSec:           120,
		},
	}
	require.NoError(t, ValidateCreate(&in))
	require.Equal(t, "my_policy-1", in.Code)
	require.Equal(t, "Low Latency", in.Name)
	require.Equal(t, "fast route", in.Description)
	require.Equal(t, ModeDefault, in.SelectionMode)

	disabled := false
	err := ValidateCreate(&CreateInput{
		Code:      "def-bad",
		Name:      "Def",
		Enabled:   &disabled,
		IsDefault: true,
	})
	require.ErrorIs(t, err, ErrDefaultCannotDisable)

	err = ValidateCreate(&CreateInput{
		Code:          "1bad",
		Name:          "Bad",
		SelectionMode: ModeTTFT,
	})
	require.ErrorIs(t, err, ErrInvalidInput)

	err = ValidateCreate(&CreateInput{
		Code:          "ok_code",
		Name:          "BadMode",
		SelectionMode: "score_topk",
	})
	require.ErrorIs(t, err, ErrInvalidInput)

	err = ValidateCreate(&CreateInput{
		Code:           "ok_code",
		Name:           "BadRatio",
		StrategyParams: StrategyParams{TieEpsilonRatio: 1.0},
	})
	require.ErrorIs(t, err, ErrInvalidInput)

	require.Equal(t, VIPActionPreferOnly, (StrategyParams{}).Normalized().VIPFastTierAction)
	require.NoError(t, (StrategyParams{VIPFastTierAction: VIPActionPreferOnly}).Validate())
	require.NoError(t, (StrategyParams{VIPFastTierAction: VIPActionHardFilter}).Validate())
	require.ErrorIs(t, (StrategyParams{VIPFastTierAction: "invalid_action"}).Validate(), ErrInvalidInput)
}

func TestValidateUpdate(t *testing.T) {
	c := "Updated_Code"
	in := UpdateInput{
		Code:          &c,
		Name:          "Updated",
		SelectionMode: ModeWeight,
	}
	require.NoError(t, ValidateUpdate(&in))
	require.Equal(t, "updated_code", *in.Code)

	badCode := "x"
	require.ErrorIs(t, ValidateUpdate(&UpdateInput{
		Code:          &badCode,
		Name:          "Updated",
		SelectionMode: ModeWeight,
	}), ErrInvalidInput)
}

func TestSnapshotResolvePolicy(t *testing.T) {
	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 10
	snap.Policies[10] = &Policy{ID: 10, Code: "def", SelectionMode: ModeDefault, Enabled: true, IsDefault: true}
	snap.Policies[11] = &Policy{ID: 11, Code: "fast", SelectionMode: ModeTTFT, Enabled: true}
	snap.Policies[12] = &Policy{ID: 12, Code: "off", SelectionMode: ModeTPOT, Enabled: false}

	require.Equal(t, int64(11), snap.ResolvePolicy(11).ID)
	require.Equal(t, int64(10), snap.ResolvePolicy(12).ID, "disabled override falls back to default")
	require.Equal(t, int64(10), snap.ResolvePolicy(999).ID)

	var nilSnap *Snapshot
	require.Equal(t, ModeDefault, nilSnap.ResolvePolicy(0).SelectionMode)
}
