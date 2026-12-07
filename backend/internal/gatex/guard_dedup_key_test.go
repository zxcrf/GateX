//go:build unit

package gatex

// Internal tests for the audit dedup key. They live in package gatex because
// dedupKeyOf and dedupFieldHash are unexported: the gateway is the only place
// that knows the endpoint, the model and the key the request arrived on.
//
// Two properties are pinned here. Determinism: two gateways that evaluate the
// same request must produce the same key without talking to each other, and any
// fact that changes the verdict must change the key — otherwise a rule update
// would keep inflating a row that describes the old rule set. And the opposite:
// the facts that are deliberately left out of the key, so that a later change
// cannot add them by accident and split every row.

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// dedupInput is one hit request: the key it arrived on, the verdict, the scanned
// fields, and the three request facts the key binds.
type dedupInput struct {
	apiKeyID int64
	agg      guard.EvalResult
	fields   []guard.FieldHit
	endpoint string
	model    string
	protocol string
}

func (in dedupInput) key() string {
	return dedupKeyOf(in.apiKeyID, in.agg, in.fields, in.endpoint, in.model, in.protocol)
}

// dedupFixture is one hit request with every field set to a non-zero value, so a
// test that changes one of them is changing something the key actually sees.
func dedupFixture() dedupInput {
	return dedupInput{
		apiKeyID: 42,
		agg: guard.EvalResult{
			FinalAction:     guard.ActionMask,
			DataLevel:       3,
			HitCount:        2,
			SnapshotVersion: 5,
			PolicyVersion:   9,
		},
		fields: []guard.FieldHit{
			{Path: "messages.0.content", Role: "system", Text: "standing instruction"},
			{Path: "messages.1.content", Role: "user", Text: "我的手机号是13800138000",
				Hits: []guard.MatchHit{{RuleID: 7}, {RuleID: 9}}},
		},
		endpoint: "/v1/chat/completions",
		model:    "gpt-4o",
		protocol: "openai_chat",
	}
}

// TestDedupKeyOfIsDeterministic: the same request produces the same key every
// time, and every fact that decides the verdict changes it.
func TestDedupKeyOfIsDeterministic(t *testing.T) {
	base := dedupFixture()
	key := base.key()
	require.NotEmpty(t, key)
	require.Equal(t, key, base.key(), "the key must not depend on anything but its inputs")

	for _, tc := range []struct {
		name string
		in   dedupInput
	}{
		{"api_key_id", func() dedupInput { in := base; in.apiKeyID++; return in }()},
		{"snapshot_version", func() dedupInput { in := base; in.agg.SnapshotVersion++; return in }()},
		{"policy_version", func() dedupInput { in := base; in.agg.PolicyVersion++; return in }()},
		{"final_action", func() dedupInput { in := base; in.agg.FinalAction = guard.ActionBlock; return in }()},
		{"data_level", func() dedupInput { in := base; in.agg.DataLevel++; return in }()},
		{"endpoint", func() dedupInput { in := base; in.endpoint = "/v1/messages"; return in }()},
		{"model", func() dedupInput { in := base; in.model = "gpt-4o-mini"; return in }()},
		{"protocol", func() dedupInput { in := base; in.protocol = "anthropic_messages"; return in }()},
		// The same prompt with a PDF attached and without one can produce the same
		// action and the same data level, so the attachment flag is the only thing
		// that tells the two apart. Folding them would keep the first row's
		// attachment_hit and silently swallow the multimodal hit of the second.
		{"attachment_hit", func() dedupInput { in := base; in.agg.AttachmentHit = true; return in }()},
		{"field text", func() dedupInput {
			in := base
			in.fields = withText(base.fields, "我的手机号是13900139000")
			return in
		}()},
		{"rule set", func() dedupInput { in := base; in.fields = withRules(base.fields, 7); return in }()},
	} {
		require.NotEqual(t, key, tc.in.key(), "%s must change the key", tc.name)
	}
}

// TestDedupKeyOfIsStableAcrossCalls: the key is a pure function of the request,
// so two instances that evaluate the same request group it together without
// talking to each other. The three request facts the console shows are the ones
// that must never collapse: two endpoints, two models or two protocols are two
// groups.
func TestDedupKeyOfIsStableAcrossCalls(t *testing.T) {
	base := dedupFixture()
	key := base.key()
	for i := 0; i < 100; i++ {
		require.Equal(t, key, base.key(), "call %d must produce the same key", i)
	}

	// A fresh fixture, not a mutated one: the key must not depend on the identity
	// of the slices it was handed.
	require.Equal(t, key, dedupFixture().key())

	require.NotEqual(t, key, func() string { in := base; in.endpoint = "/v1/messages"; return in.key() }())
	require.NotEqual(t, key, func() string { in := base; in.model = "gpt-4o-mini"; return in.key() }())
	require.NotEqual(t, key, func() string { in := base; in.protocol = "anthropic_messages"; return in.key() }())
}

// TestDedupKeyOfIgnoresOrder: the engine walks the fields in request order and
// reports the hits in match order, so the same set of hits must fold into the
// same row whatever order it arrives in.
func TestDedupKeyOfIgnoresOrder(t *testing.T) {
	base := dedupFixture()
	key := base.key()

	reversed := base
	reversed.fields = []guard.FieldHit{base.fields[1], base.fields[0]}
	require.Equal(t, key, reversed.key(), "the field order must not matter")

	swapped := base
	swapped.fields = []guard.FieldHit{base.fields[0], {Path: base.fields[1].Path,
		Role: base.fields[1].Role, Text: base.fields[1].Text,
		Hits: []guard.MatchHit{{RuleID: 9}, {RuleID: 7}}}}
	require.Equal(t, key, swapped.key(), "the hit order must not matter")

	// A repeated rule id is the same rule set, not a different one.
	duplicated := base
	duplicated.fields = []guard.FieldHit{base.fields[0], {Path: base.fields[1].Path,
		Role: base.fields[1].Role, Text: base.fields[1].Text,
		Hits: []guard.MatchHit{{RuleID: 7}, {RuleID: 9}, {RuleID: 7}}}}
	require.Equal(t, key, duplicated.key(), "a duplicated rule id must not change the key")
}

// TestDedupKeyOfIgnoresTheHitCount: HitCount is len(hits), and the hits are
// decided by the field texts and the rule set, both of which are already in the
// payload. Putting the count in the key would split a row for a difference the
// key can already derive, so it is deliberately left out.
func TestDedupKeyOfIgnoresTheHitCount(t *testing.T) {
	base := dedupFixture()
	key := base.key()

	for _, n := range []int{0, 1, 2, 5, 200} {
		in := base
		in.agg.HitCount = n
		require.Equal(t, key, in.key(), "hit_count %d must not change the key", n)
	}
}

// TestDedupKeyOfCleanEventIsEmpty: a clean pass is never folded, and an empty key
// is what keeps it out of the partial unique index.
func TestDedupKeyOfCleanEventIsEmpty(t *testing.T) {
	base := dedupFixture()
	clean := base
	clean.agg = guard.EvalResult{FinalAction: guard.ActionAllow, DataLevel: 1}

	require.Empty(t, clean.key())
	clean.fields = nil
	require.Empty(t, clean.key())

	// An attachment hit is a hit even with no text rule behind it.
	attachment := clean
	attachment.agg.AttachmentHit = true
	require.NotEmpty(t, attachment.key())

	// A whitelist hit keeps ActionAllow but counts a hit, so it is folded too.
	whitelisted := clean
	whitelisted.agg.HitCount = 1
	require.NotEmpty(t, whitelisted.key())
}

// TestDedupFieldHashIsDomainSeparated: a bare sha256 of a short value such as a
// phone number is brute-forceable from the table, so the digest is prefixed.
func TestDedupFieldHashIsDomainSeparated(t *testing.T) {
	const text = "13800138000"
	sum := dedupFieldHash(text)
	bare := sha256.Sum256([]byte(text))

	require.NotEqual(t, hex.EncodeToString(bare[:]), hex.EncodeToString(sum[:]),
		"the digest must not be a bare sha256 of the text")
	require.Equal(t, sha256.Sum256([]byte(dedupFieldHashPrefix+text)), sum)
	require.Equal(t, sum, dedupFieldHash(text), "the digest is stable")
	require.NotEqual(t, sum, dedupFieldHash(text+"0"))
}

func withText(fields []guard.FieldHit, text string) []guard.FieldHit {
	out := make([]guard.FieldHit, len(fields))
	copy(out, fields)
	out[1].Text = text
	return out
}

func withRules(fields []guard.FieldHit, ids ...int64) []guard.FieldHit {
	out := make([]guard.FieldHit, len(fields))
	copy(out, fields)
	hits := make([]guard.MatchHit, 0, len(ids))
	for _, id := range ids {
		hits = append(hits, guard.MatchHit{RuleID: id})
	}
	out[1].Hits = hits
	return out
}
