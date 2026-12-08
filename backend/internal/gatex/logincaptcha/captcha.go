// Package logincaptcha is GateX's built-in login CAPTCHA: a single-use
// arithmetic question rendered into a PNG.
//
// Properties (the reason for each is the attack it closes):
//   - Generated and checked on the server. The question exists only inside the
//     image; the response carries an opaque id, the PNG and the lifetime, never
//     the question text or the answer.
//   - Only a keyed digest of the answer is stored (HMAC-SHA256 over id and
//     answer, key derived from the JWT secret), under a key with a short TTL.
//   - Single use: Verify removes the entry with GETDEL before comparing, so an
//     answer is spent by the first attempt, right or wrong, and a replay or a
//     second guess at the same id always fails.
//   - Creation is rate limited per trusted client IP (fixed windows in Redis),
//     so the number of live entries is bounded by limit x TTL and one client
//     cannot buy unlimited guesses at the login.
//   - Fail closed: any Redis error is ErrUnavailable; nothing is let through.
//
// The image is not a strong barrier against automated recognition (a plain
// bitmap font with noise lines, like AIStack's). The real defences are the
// single use, the creation limit and the login throttle (authsvc).
package logincaptcha

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// DefaultExpire is the lifetime of a challenge.
	DefaultExpire = 2 * time.Minute
	// MinExpire and MaxExpire bound a configured lifetime: shorter is unusable
	// (a person cannot solve it), longer lets spent-nothing entries pile up.
	MinExpire = 30 * time.Second
	MaxExpire = 10 * time.Minute

	// PerMinute and PerHour bound the challenges one client IP may create.
	PerMinute = 30
	PerHour   = 300

	keyPrefix = "gatex:captcha:"
	// maxAnswerLen bounds what is hashed (the HTTP layer also caps the field).
	maxAnswerLen = 16
)

var (
	// ErrRequired: the id or the answer is missing.
	ErrRequired = errors.New("logincaptcha: id and answer are required")
	// ErrInvalid: unknown, spent or expired id, or a wrong answer.
	ErrInvalid = errors.New("logincaptcha: invalid or expired")
	// ErrUnavailable: the store failed; nothing may be let through.
	ErrUnavailable = errors.New("logincaptcha: unavailable")
)

// RateLimitedError is returned by Create when the client IP is over its limit.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("logincaptcha: rate limited, retry after %s", e.RetryAfter.Round(time.Second))
}

// Challenge is what a client gets: an opaque id, a PNG data URL and the lifetime.
type Challenge struct {
	ID        string
	Image     string
	ExpiresIn time.Duration
}

// Service creates and verifies challenges.
type Service struct {
	rdb    redis.Cmdable
	key    []byte
	expire time.Duration
	gen    func() (question, answer string, err error)
}

// New builds a service. secret is the process secret (the JWT secret) the HMAC
// key is derived from; it must not be empty. expire 0 selects DefaultExpire;
// any other value must lie in [MinExpire, MaxExpire].
func New(rdb redis.Cmdable, secret string, expire time.Duration) (*Service, error) {
	if rdb == nil {
		return nil, errors.New("logincaptcha: redis is required")
	}
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("logincaptcha: a non-empty secret is required")
	}
	if expire == 0 {
		expire = DefaultExpire
	}
	if expire < MinExpire || expire > MaxExpire {
		return nil, fmt.Errorf("logincaptcha: expire %s is outside %s..%s", expire, MinExpire, MaxExpire)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("gatex-login-captcha-v1"))
	return &Service{rdb: rdb, key: mac.Sum(nil), expire: expire, gen: arithmetic}, nil
}

// Expire is the lifetime of a challenge.
func (s *Service) Expire() time.Duration { return s.expire }

// takeScript is the per-IP admission of one challenge, atomically: both fixed
// windows (minute KEYS[1], hour KEYS[2]) are looked at first; a request over
// either limit is refused WITHOUT counting, so refused requests never use up
// the hourly window, and only issued challenges are counted. The window starts
// at the first counted challenge and is never extended. Returns {0, 0} when
// admitted, else {window index (1 minute, 2 hour), remaining lifetime in ms}.
var takeScript = redis.NewScript(`
local m = tonumber(redis.call('GET', KEYS[1]) or '0')
if m >= tonumber(ARGV[3]) then return {1, redis.call('PTTL', KEYS[1])} end
local h = tonumber(redis.call('GET', KEYS[2]) or '0')
if h >= tonumber(ARGV[4]) then return {2, redis.call('PTTL', KEYS[2])} end
if redis.call('INCR', KEYS[1]) == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
if redis.call('INCR', KEYS[2]) == 1 then redis.call('PEXPIRE', KEYS[2], ARGV[2]) end
return {0, 0}
`)

// Create makes one challenge for the (already normalised, trusted) client IP.
func (s *Service) Create(ctx context.Context, clientIP string) (*Challenge, error) {
	return s.create(ctx, clientIP, s.gen)
}

func (s *Service) create(ctx context.Context, clientIP string, gen func() (string, string, error)) (*Challenge, error) {
	ipKey := s.digest(clientIP)
	res, err := takeScript.Run(ctx, s.rdb, []string{keyPrefix + "ip:m:" + ipKey, keyPrefix + "ip:h:" + ipKey},
		time.Minute.Milliseconds(), time.Hour.Milliseconds(), PerMinute, PerHour).Int64Slice()
	if err != nil || len(res) != 2 {
		return nil, fmt.Errorf("%w: rate limit: %v", ErrUnavailable, err)
	}
	if res[0] != 0 {
		wait := time.Duration(res[1]) * time.Millisecond
		if wait <= 0 {
			wait = time.Minute
			if res[0] == 2 {
				wait = time.Hour
			}
		}
		return nil, &RateLimitedError{RetryAfter: wait}
	}
	question, answer, err := gen()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	png, err := render(question)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	id := hex.EncodeToString(raw)
	if err := s.rdb.Set(ctx, keyPrefix+id, s.answerDigest(id, answer), s.expire).Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return &Challenge{ID: id, Image: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), ExpiresIn: s.expire}, nil
}

// Verify spends the challenge id and reports whether answer was right. The
// entry is removed whatever the outcome.
func (s *Service) Verify(ctx context.Context, id, answer string) error {
	id, answer = strings.TrimSpace(id), strings.TrimSpace(answer)
	if id == "" || answer == "" {
		return ErrRequired
	}
	// An id that cannot be ours is refused without touching the store.
	if !validID(id) {
		return ErrInvalid
	}
	stored, err := s.rdb.GetDel(ctx, keyPrefix+id).Result()
	if errors.Is(err, redis.Nil) {
		return ErrInvalid
	}
	if err != nil {
		return fmt.Errorf("%w: verify: %v", ErrUnavailable, err)
	}
	// The challenge is spent from here on, whatever the answer looks like.
	canon, ok := canonicalAnswer(answer)
	if !ok || !hmac.Equal([]byte(stored), []byte(s.answerDigest(id, canon))) {
		return ErrInvalid
	}
	return nil
}

// validID: what Create issues, 24 random bytes as 48 lowercase hex characters.
func validID(id string) bool {
	if len(id) != 48 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// canonicalAnswer reads an answer as an integer written with ASCII digits only
// (leading zeros allowed, so "07" is 7; signs, spaces, full-width digits and
// anything else are refused) and returns its canonical decimal text.
func canonicalAnswer(a string) (string, bool) {
	if len(a) == 0 || len(a) > maxAnswerLen {
		return "", false
	}
	for i := 0; i < len(a); i++ {
		if a[i] < '0' || a[i] > '9' {
			return "", false
		}
	}
	n, err := strconv.ParseInt(a, 10, 64)
	if err != nil {
		return "", false
	}
	return strconv.FormatInt(n, 10), true
}

func (s *Service) answerDigest(id, answer string) string {
	return s.digest(id + ":" + answer)
}

func (s *Service) digest(v string) string {
	mac := hmac.New(sha256.New, s.key)
	_, _ = mac.Write([]byte(v))
	return hex.EncodeToString(mac.Sum(nil))
}

// arithmetic is "a + b = ?" (1..49 each) or "a x b = ?" (2..9 each).
func arithmetic() (question, answer string, err error) {
	n := func(lo, hi int64) (int64, error) {
		v, err := rand.Int(rand.Reader, big.NewInt(hi-lo))
		if err != nil {
			return 0, err
		}
		return lo + v.Int64(), nil
	}
	op, err := n(0, 2)
	if err != nil {
		return "", "", err
	}
	if op == 1 {
		a, err := n(2, 10)
		if err != nil {
			return "", "", err
		}
		b, err := n(2, 10)
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("%d x %d = ?", a, b), strconv.FormatInt(a*b, 10), nil
	}
	a, err := n(1, 50)
	if err != nil {
		return "", "", err
	}
	b, err := n(1, 50)
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%d + %d = ?", a, b), strconv.FormatInt(a+b, 10), nil
}
