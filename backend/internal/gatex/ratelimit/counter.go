package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Kinds of subject. The member subject is keyed by the upstream user id (one
// member row), so a person in two teams has two independent counters.
const (
	subjectMember = "member"
	subjectKey    = "api_key"
)

// Kinds of rule in a verdict.
const (
	KindRequest = "request"
	KindToken   = "token"
)

type subject struct {
	kind  string
	id    int64
	rules Rules
}

// ttlBuffer keeps a counter a little past its window, so a clock difference
// between instances never resurrects a fresh counter inside a live window.
const ttlBuffer = 120

// counterKey names one fixed window of one subject.
func counterKey(kind string, id int64, rule string, window int, idx int64) string {
	k := "u"
	if kind == subjectKey {
		k = "k"
	}
	return fmt.Sprintf("gatex:rl:%s:%d:%s:%d:%d", k, id, rule, window, idx)
}

// admitScript checks every window of every subject and, only when none is
// exceeded, counts the request in each request window.
//
// KEYS: the request window keys, then the token window keys.
// ARGV: n_request, n_token, then (limit, remaining) per key in KEYS order.
// A request window is exceeded when one more request would pass its limit; a
// token window when it is already at or past its limit (tokens are counted
// after the request, so the request that crosses the line was let through).
// Returns {0} or {kind, retry_after, key_index}: kind 1 = request, 2 = token;
// the key is the exceeded window that ends last (retry_after seconds from now).
var admitScript = redis.NewScript(fmt.Sprintf(`
local nreq = tonumber(ARGV[1])
local ntok = tonumber(ARGV[2])
local kind, retry, at = 0, 0, 0
for i = 1, nreq + ntok do
  local used = tonumber(redis.call('GET', KEYS[i]) or '0')
  local limit = tonumber(ARGV[1 + i * 2])
  local remaining = tonumber(ARGV[2 + i * 2])
  local over
  if i <= nreq then over = used + 1 > limit else over = used >= limit end
  if over and remaining > retry then
    retry = remaining
    at = i
    if i <= nreq then kind = 1 else kind = 2 end
  end
end
if kind ~= 0 then return {kind, retry, at} end
for i = 1, nreq do
  if redis.call('INCR', KEYS[i]) == 1 then
    redis.call('EXPIRE', KEYS[i], tonumber(ARGV[2 + i * 2]) + %d)
  end
end
return {0}
`, ttlBuffer))

// addTokensScript adds ARGV[1] tokens to every key; ARGV[1+i] is the
// remaining seconds of KEYS[i].
var addTokensScript = redis.NewScript(fmt.Sprintf(`
local n = tonumber(ARGV[1])
for i = 1, #KEYS do
  if redis.call('INCRBY', KEYS[i], n) == n then
    redis.call('EXPIRE', KEYS[i], tonumber(ARGV[1 + i]) + %d)
  end
end
return #KEYS
`, ttlBuffer))

// Verdict is the outcome of an admission. Kind is empty when admitted.
type Verdict struct {
	Kind       string // KindRequest or KindToken
	Subject    string // "member" or "api_key"
	SubjectID  int64
	Rule       Rule
	RetryAfter int // seconds until the exceeded window ends
}

// counter keeps the windows in Redis. Windows are aligned to the Unix epoch on
// the local clock: instances only need NTP-level agreement.
type counter struct {
	rdb *redis.Client
	now func() time.Time
}

type keyRef struct {
	subj subject
	rule Rule
}

func (c *counter) admit(ctx context.Context, subjects []subject) (Verdict, error) {
	now := c.now().Unix()
	var reqKeys, tokKeys []string
	var reqArgs, tokArgs []any
	var refs, tokRefs []keyRef
	for _, s := range subjects {
		for _, r := range s.rules.Request {
			idx, rem := bucket(now, r.WindowSeconds)
			reqKeys = append(reqKeys, counterKey(s.kind, s.id, "r", r.WindowSeconds, idx))
			reqArgs = append(reqArgs, r.Limit, rem)
			refs = append(refs, keyRef{s, r})
		}
		for _, r := range s.rules.Token {
			idx, rem := bucket(now, r.WindowSeconds)
			tokKeys = append(tokKeys, counterKey(s.kind, s.id, "t", r.WindowSeconds, idx))
			tokArgs = append(tokArgs, r.Limit, rem)
			tokRefs = append(tokRefs, keyRef{s, r})
		}
	}
	if len(reqKeys)+len(tokKeys) == 0 {
		return Verdict{}, nil
	}
	keys := append(reqKeys, tokKeys...)
	args := append([]any{len(reqKeys), len(tokKeys)}, append(reqArgs, tokArgs...)...)
	refs = append(refs, tokRefs...)
	vals, err := admitScript.Run(ctx, c.rdb, keys, args...).Int64Slice()
	if err != nil {
		return Verdict{}, err
	}
	if len(vals) < 3 || vals[0] == 0 {
		return Verdict{}, nil
	}
	i := int(vals[2]) - 1
	if i < 0 || i >= len(refs) {
		return Verdict{}, fmt.Errorf("ratelimit: admit script returned key index %d of %d", vals[2], len(refs))
	}
	v := Verdict{Kind: KindRequest, Subject: refs[i].subj.kind, SubjectID: refs[i].subj.id, Rule: refs[i].rule, RetryAfter: int(vals[1])}
	if vals[0] == 2 {
		v.Kind = KindToken
	}
	return v, nil
}

func (c *counter) addTokens(ctx context.Context, subjects []subject, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	now := c.now().Unix()
	var keys []string
	args := []any{tokens}
	for _, s := range subjects {
		for _, r := range s.rules.Token {
			idx, rem := bucket(now, r.WindowSeconds)
			keys = append(keys, counterKey(s.kind, s.id, "t", r.WindowSeconds, idx))
			args = append(args, rem)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return addTokensScript.Run(ctx, c.rdb, keys, args...).Err()
}

// RuleUsage is a rule with the usage of its running window.
type RuleUsage struct {
	Rule
	Used    int64     `json:"used"`
	ResetAt time.Time `json:"reset_at"`
}

// usage reads the running windows of one subject (admin views; not hot path).
func (c *counter) usage(ctx context.Context, s subject) (req, tok []RuleUsage, err error) {
	now := c.now().Unix()
	var keys []string
	add := func(rules []Rule, kind string) []RuleUsage {
		out := make([]RuleUsage, 0, len(rules))
		for _, r := range rules {
			idx, _ := bucket(now, r.WindowSeconds)
			keys = append(keys, counterKey(s.kind, s.id, kind, r.WindowSeconds, idx))
			out = append(out, RuleUsage{Rule: r, ResetAt: time.Unix((idx+1)*int64(r.WindowSeconds), 0).UTC()})
		}
		return out
	}
	req = add(s.rules.Request, "r")
	tok = add(s.rules.Token, "t")
	if len(keys) == 0 {
		return req, tok, nil
	}
	if c.rdb == nil {
		return req, tok, errors.New("ratelimit: redis unavailable")
	}
	vals, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return req, tok, err
	}
	for i, v := range vals {
		n := counterValue(v)
		if i < len(req) {
			req[i].Used = n
		} else {
			tok[i-len(req)].Used = n
		}
	}
	return req, tok, nil
}

func counterValue(v any) int64 {
	s, ok := v.(string)
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
