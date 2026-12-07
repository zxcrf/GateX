//go:build unit

package guard_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// The Service wraps a concrete *Store, so anything that reaches the database
// needs the integration harness. These tests cover the two things that do not:
// the pure checksum and the branches that must fail before a query is built.

func sampleRules() []guard.Rule {
	return []guard.Rule{
		{
			ID:              7,
			RuleType:        guard.RuleTypeKeyword,
			Category:        "sensitive",
			Name:            "internal codename",
			Pattern:         "project falcon",
			MatchMode:       guard.MatchModeAuto,
			Action:          guard.ActionBlock,
			MaskStyle:       guard.MaskStyleReplace,
			MaskReplacement: "***",
			DataLevel:       5,
			Priority:        10,
			Enabled:         true,
			Source:          guard.RuleSourceManual,
			Remark:          "seeded",
			Version:         3,
			CreatedAt:       time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
			UpdatedAt:       time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC),
		},
		{
			ID:           9,
			RuleType:     guard.RuleTypeRegex,
			Category:     "identifier",
			Name:         "employee id",
			Pattern:      `EMP-\d{6}`,
			AnchorPrefix: "EMP-",
			MatchMode:    guard.MatchModeSubstring,
			Action:       guard.ActionMask,
			MaskStyle:    guard.MaskStyleKeepLast4,
			DataLevel:    4,
			Priority:     20,
			Enabled:      true,
			Source:       guard.RuleSourceImport,
			Version:      1,
		},
	}
}

// TestComputeRulesChecksumGoldenVector pins the exact bytes the checksum is
// computed over. It is the only cross-instance alignment credential, so a field
// reorder or a separator change must fail here rather than silently make two
// instances disagree about the same rule set.
func TestComputeRulesChecksumGoldenVector(t *testing.T) {
	require.Equal(t,
		"2be1a66c7c1fb792673a403674c88344edb511a6a85bfcc05e778ac0ea57d6f5",
		guard.ComputeRulesChecksum(sampleRules()))
}

func TestComputeRulesChecksumIsStable(t *testing.T) {
	rules := sampleRules()

	first := guard.ComputeRulesChecksum(rules)
	second := guard.ComputeRulesChecksum(rules)

	require.Equal(t, first, second)
	require.Len(t, first, 64, "the digest is lowercase hex sha256")
	require.Regexp(t, `^[0-9a-f]{64}$`, first)
}

func TestComputeRulesChecksumIgnoresAuditColumns(t *testing.T) {
	base := guard.ComputeRulesChecksum(sampleRules())

	edited := sampleRules()
	edited[0].Name = "renamed"
	edited[0].Remark = "a different note"
	edited[0].Version = 99
	edited[0].UpdatedAt = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	edited[0].CreatedAt = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	createdBy, updatedBy := int64(42), int64(43)
	edited[0].CreatedBy = &createdBy
	edited[0].UpdatedBy = &updatedBy
	// Enabled is not hashed either: a snapshot is built from the enabled rules
	// only, so the flag is a constant of the set it describes.
	edited[0].Enabled = false

	require.Equal(t, base, guard.ComputeRulesChecksum(edited),
		"renaming a rule or bumping its lock must not look like a new rule set")
}

func TestComputeRulesChecksumCoversDetectionColumns(t *testing.T) {
	base := guard.ComputeRulesChecksum(sampleRules())

	cases := map[string]func(rules []guard.Rule){
		"action":   func(rules []guard.Rule) { rules[0].Action = guard.ActionWarn },
		"priority": func(rules []guard.Rule) { rules[0].Priority = 11 },
		"pattern":  func(rules []guard.Rule) { rules[0].Pattern = "project osprey" },
		"data level": func(rules []guard.Rule) {
			rules[0].DataLevel = 6
		},
		"mask style": func(rules []guard.Rule) { rules[0].MaskStyle = guard.MaskStyleKeep34 },
		"id":         func(rules []guard.Rule) { rules[0].ID = 8 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rules := sampleRules()
			mutate(rules)
			require.NotEqual(t, base, guard.ComputeRulesChecksum(rules))
		})
	}
}

func TestComputeRulesChecksumOfEmptySet(t *testing.T) {
	// sha256 of the empty stream: the value a publication of zero rules records.
	const emptyDigest = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

	require.Equal(t, emptyDigest, guard.ComputeRulesChecksum(nil))
	require.Equal(t, emptyDigest, guard.ComputeRulesChecksum([]guard.Rule{}))
}

func TestComputeRulesChecksumSeparatesFields(t *testing.T) {
	// Without the field separator ("ab"+"c") and ("a"+"bc") would collide.
	left := []guard.Rule{{ID: 1, RuleType: guard.RuleTypeKeyword, Category: "ab", Pattern: "c"}}
	right := []guard.Rule{{ID: 1, RuleType: guard.RuleTypeKeyword, Category: "a", Pattern: "bc"}}

	require.NotEqual(t, guard.ComputeRulesChecksum(left), guard.ComputeRulesChecksum(right))
}

func TestServiceWithoutPortsReportsUnavailable(t *testing.T) {
	svc := guard.NewService(nil, nil, nil)

	_, err := svc.GetAccountCompliance(t.Context(), 1)
	require.ErrorIs(t, err, guard.ErrAccountStoreUnavailable)

	_, err = svc.UpdateAccountCompliance(t.Context(), 1, 3, true)
	require.ErrorIs(t, err, guard.ErrAccountStoreUnavailable)

	_, err = svc.UpsertKeyPolicy(t.Context(), 1, guard.KeyPolicy{APIKeyID: 5, DefaultDataLevel: 2})
	require.ErrorIs(t, err, guard.ErrAccountStoreUnavailable)
}

func TestBatchImportRulesRejectsBadSize(t *testing.T) {
	svc := guard.NewService(nil, nil, nil)

	// Both checks run before the first query, so a nil store is safe here.
	_, err := svc.BatchImportRules(t.Context(), 1, nil)
	require.ErrorIs(t, err, guard.ErrBatchTooLarge)

	_, err = svc.BatchImportRules(t.Context(), 1, []guard.RuleInput{})
	require.ErrorIs(t, err, guard.ErrBatchTooLarge)

	_, err = svc.BatchImportRules(t.Context(), 1, make([]guard.RuleInput, guard.MaxBatchImport+1))
	require.ErrorIs(t, err, guard.ErrBatchTooLarge)
}

func TestListEventsRejectsBadRange(t *testing.T) {
	svc := guard.NewService(nil, nil, nil)
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	// The window is validated before the query, so a nil store is safe here.
	tooLong := from.Add((guard.MaxEventRangeDays + 1) * 24 * time.Hour)
	_, _, err := svc.ListEvents(t.Context(), guard.EventFilter{From: &from, To: &tooLong}, guard.Page{})
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	backwards := from.Add(-time.Hour)
	_, _, err = svc.ListEvents(t.Context(), guard.EventFilter{From: &from, To: &backwards}, guard.Page{})
	require.ErrorIs(t, err, guard.ErrInvalidInput)

	same := from
	_, _, err = svc.ListEvents(t.Context(), guard.EventFilter{From: &from, To: &same}, guard.Page{})
	require.ErrorIs(t, err, guard.ErrInvalidInput)
}

// The user-id set is bounded before the query, so a nil store is safe here. The
// bound is the derived one: the handler caps the user_ids parameter at
// MaxEventUserIDs and refuses a person_id above MaxEventUserIDsDerived.
func TestListEventsRejectsTooManyUserIDs(t *testing.T) {
	svc := guard.NewService(nil, nil, nil)

	_, _, err := svc.ListEvents(t.Context(), guard.EventFilter{UserIDs: make([]int64, guard.MaxEventUserIDsDerived+1)}, guard.Page{})
	require.ErrorIs(t, err, guard.ErrInvalidInput)
	require.Contains(t, err.Error(), "user_ids")
}
