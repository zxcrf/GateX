package pauseprobe

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis keys. Every replica runs the worker; these make them one.
const (
	keyPrefix = "gatex:pauseprobe:"
	// fallback429Key + id:resetMs: the 429 fallback wrote this reset.
	fallback429Key = keyPrefix + "fb429:"
	// seenKey + id:kind:scope:untilMs: when a pause that does not say when it
	// began was first seen (by any replica).
	seenKey = keyPrefix + "seen:"
	// statusKey + id: the account's probe status (Status, JSON).
	statusKey = keyPrefix + "status:"
	// lockKey + id: held while one replica probes the account.
	lockKey = keyPrefix + "lock:"

	// fallbackMarkerGrace keeps a fallback note past its reset.
	fallbackMarkerGrace = time.Hour
	// seenGrace keeps a first-seen time past the pause's end.
	seenGrace = 10 * time.Minute
	// statusTTL: a probe status is kept a day after its last change.
	statusTTL    = 24 * time.Hour
	redisTimeout = 2 * time.Second
)

// Status is an account's probe status, as the provider list shows it.
type Status struct {
	// LastAt is when the last probe ended (nil: never probed).
	LastAt *time.Time `json:"last_at,omitempty"`
	// LastOK says whether it succeeded; LastReason why it failed (short).
	LastOK     bool   `json:"last_ok"`
	LastReason string `json:"last_reason,omitempty"`
	// LastModel is the model it asked for.
	LastModel string `json:"last_model,omitempty"`
	// Cleared are the kinds of pause the last probe ended.
	Cleared []Kind `json:"cleared,omitempty"`
	// NextAt is when the next probe is due (nil: none planned).
	NextAt *time.Time `json:"next_at,omitempty"`
	// Until is when the probeable pauses end on their own (nil: none known).
	Until *time.Time `json:"until,omitempty"`
}

// staleAfter: a planned probe this far in the past did not happen (the
// account left the scan: resumed, paused by hand, put in error).
const staleAfter = ProbeTimeout + 2*ScanInterval

// View is the status as the provider list shows it at now: a next probe that
// no longer comes (its pause ended, or it is overdue) is dropped.
func (st Status) View(now time.Time) Status {
	if st.NextAt != nil && ((st.Until != nil && !now.Before(*st.Until)) || now.After(st.NextAt.Add(staleAfter))) {
		st.NextAt = nil
	}
	return st
}

// Store keeps the worker's shared state in Redis.
type Store struct{ rdb *redis.Client }

// NewStore returns a store over rdb.
func NewStore(rdb *redis.Client) *Store { return &Store{rdb: rdb} }

func idKey(prefix string, id int64) string { return prefix + strconv.FormatInt(id, 10) }

// NoteFallback429 records that the 429 fallback set account id's reset to
// resetAt (service.SetGatexFallback429Note).
func (s *Store) NoteFallback429(ctx context.Context, id int64, resetAt time.Time) {
	if s == nil || s.rdb == nil {
		return
	}
	ttl := time.Until(resetAt) + fallbackMarkerGrace
	if ttl <= 0 {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), redisTimeout)
	defer cancel()
	_ = s.rdb.Set(rctx, idKey(fallback429Key, id)+":"+strconv.FormatInt(resetAt.UnixMilli(), 10), "1", ttl).Err()
}

// IsFallback429 reports whether the 429 fallback wrote reset resetAt on
// account id. The row keeps the reset to the microsecond, rounded: the note's
// millisecond or the one before it.
func (s *Store) IsFallback429(ctx context.Context, id int64, resetAt time.Time) (bool, error) {
	ms := resetAt.UnixMilli()
	base := idKey(fallback429Key, id) + ":"
	n, err := s.rdb.Exists(ctx, base+strconv.FormatInt(ms, 10), base+strconv.FormatInt(ms-1, 10)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// FirstSeen returns when pause p of account id was first seen, recording now
// when it is new. A pause is new when its until differs (another pause).
func (s *Store) FirstSeen(ctx context.Context, id int64, p Pause, now time.Time) (time.Time, error) {
	key := idKey(seenKey, id) + ":" + string(p.Kind) + ":" + p.Scope + ":" + strconv.FormatInt(p.Until.UnixMilli(), 10)
	ttl := p.Until.Sub(now) + seenGrace
	if ttl < seenGrace {
		ttl = seenGrace
	}
	if _, err := s.rdb.SetNX(ctx, key, strconv.FormatInt(now.UnixMilli(), 10), ttl).Result(); err != nil {
		return time.Time{}, err
	}
	raw, err := s.rdb.Get(ctx, key).Result()
	if err != nil {
		return time.Time{}, err
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(ms), nil
}

// Status reads account id's probe status (zero when there is none).
func (s *Store) Status(ctx context.Context, id int64) (Status, error) {
	var st Status
	raw, err := s.rdb.Get(ctx, idKey(statusKey, id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return Status{}, nil // unreadable: as if none
	}
	return st, nil
}

// Statuses reads the probe status of several accounts (those without one are
// absent).
func (s *Store) Statuses(ctx context.Context, ids []int64) (map[int64]Status, error) {
	out := map[int64]Status{}
	if s == nil || s.rdb == nil || len(ids) == 0 {
		return out, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = idKey(statusKey, id)
	}
	vals, err := s.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return out, err
	}
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok {
			continue
		}
		var st Status
		if json.Unmarshal([]byte(raw), &st) == nil {
			out[ids[i]] = st
		}
	}
	return out, nil
}

// SetStatus writes account id's probe status.
func (s *Store) SetStatus(ctx context.Context, id int64, st Status) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, idKey(statusKey, id), raw, statusTTL).Err()
}

// Lock takes account id's probe lock for ttl; ok false when another replica
// holds it. Unlock with the returned token.
func (s *Store) Lock(ctx context.Context, id int64, ttl time.Duration) (token string, ok bool, err error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", false, err
	}
	token = hex.EncodeToString(b)
	ok, err = s.rdb.SetNX(ctx, idKey(lockKey, id), token, ttl).Result()
	return token, ok, err
}

var unlockScript = redis.NewScript(`if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) end return 0`)

// Unlock releases account id's lock if token still holds it.
func (s *Store) Unlock(ctx context.Context, id int64, token string) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), redisTimeout)
	defer cancel()
	_ = unlockScript.Run(rctx, s.rdb, []string{idKey(lockKey, id)}, token).Err()
}
