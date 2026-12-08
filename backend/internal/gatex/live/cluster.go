package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Every instance publishes its in-flight requests to Redis every
// PublishInterval under its own key (expiring after InstanceTTL), and lists
// itself in a sorted set scored by the time of its last publication. A reader
// merges its own fresh snapshot with the published ones of the instances seen
// within InstanceTTL. A dead instance drops out within InstanceTTL; a reader
// that cannot reach Redis answers with its own requests and says so.

const (
	// PublishInterval is how often an instance publishes its snapshot.
	PublishInterval = 2 * time.Second
	// InstanceTTL is how long a publication counts (and lives in Redis).
	InstanceTTL = 10 * time.Second
	// MaxPublished caps one instance's publication; the oldest requests are kept.
	MaxPublished = 20000

	instancesKey      = "gatex:live:instances"
	instanceKeyPrefix = "gatex:live:i:"
	redisTimeout      = 2 * time.Second
)

// Scopes of a collection.
const (
	// ScopeCluster: every instance that published within InstanceTTL.
	ScopeCluster = "cluster"
	// ScopeLocal: only the instance that answered (no Redis, or Redis failed).
	ScopeLocal = "local"
)

type publication struct {
	AtMs     int64     `json:"at"`
	Total    int       `json:"n"`
	Requests []Request `json:"r"`
}

// Cluster publishes this instance's tracker and collects every instance's.
type Cluster struct {
	t        *Tracker
	rdb      *redis.Client
	instance string
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	lastWarn time.Time
}

// NewCluster returns the publisher/collector of t. rdb nil keeps it local.
func NewCluster(t *Tracker, rdb *redis.Client, log *slog.Logger) *Cluster {
	if log == nil {
		log = slog.Default()
	}
	host, _ := os.Hostname()
	host = strings.TrimSpace(host)
	if host == "" {
		host = "gatex"
	}
	return &Cluster{t: t, rdb: rdb, instance: host + "-" + uuid.NewString()[:8], log: log, now: time.Now}
}

// Instance is this instance's id.
func (c *Cluster) Instance() string { return c.instance }

// Start begins publishing (a no-op without Redis or when already started).
func (c *Cluster) Start() {
	if c == nil || c.rdb == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel, c.done = cancel, make(chan struct{})
	go c.loop(ctx, c.done)
}

func (c *Cluster) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	tick := time.NewTicker(PublishInterval)
	defer tick.Stop()
	for {
		c.publishOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Stop ends publishing and withdraws this instance's publication (bounded by ctx).
func (c *Cluster) Stop(ctx context.Context) {
	if c == nil || c.rdb == nil {
		return
	}
	c.mu.Lock()
	cancel, done := c.cancel, c.done
	c.cancel, c.done = nil, nil
	c.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-ctx.Done():
	}
	rctx, rcancel := context.WithTimeout(ctx, redisTimeout)
	defer rcancel()
	pipe := c.rdb.Pipeline()
	pipe.Del(rctx, instanceKeyPrefix+c.instance)
	pipe.ZRem(rctx, instancesKey, c.instance)
	_, _ = pipe.Exec(rctx)
}

func (c *Cluster) publishOnce(ctx context.Context) {
	if err := c.publish(ctx); err != nil && ctx.Err() == nil {
		c.mu.Lock()
		warn := c.now().Sub(c.lastWarn) >= time.Minute
		if warn {
			c.lastWarn = c.now()
		}
		c.mu.Unlock()
		if warn {
			c.log.Warn("gatex live: publishing the in-flight requests failed; other instances do not see this one's", "error", err)
		}
	}
}

func (c *Cluster) publish(ctx context.Context) error {
	reqs := c.t.Snapshot()
	sort.Slice(reqs, func(i, j int) bool { return reqs[i].StartMs < reqs[j].StartMs })
	pub := publication{AtMs: c.now().UnixMilli(), Total: len(reqs), Requests: reqs}
	if len(pub.Requests) > MaxPublished {
		pub.Requests = pub.Requests[:MaxPublished]
	}
	body, err := json.Marshal(pub)
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	now := c.now()
	pipe := c.rdb.Pipeline()
	pipe.Set(rctx, instanceKeyPrefix+c.instance, body, InstanceTTL)
	pipe.ZAdd(rctx, instancesKey, redis.Z{Score: float64(now.UnixMilli()), Member: c.instance})
	pipe.ZRemRangeByScore(rctx, instancesKey, "-inf", strconv.FormatInt(now.Add(-5*InstanceTTL).UnixMilli(), 10))
	pipe.Expire(rctx, instancesKey, 5*InstanceTTL)
	_, err = pipe.Exec(rctx)
	return err
}

// Collected is the merged in-flight requests of the deployment.
type Collected struct {
	At        time.Time
	Scope     string
	Instances int
	// Unpublished counts requests other instances had beyond MaxPublished.
	Unpublished int
	// Warning explains a local-only answer when Redis was configured.
	Warning  string
	Requests []Request
}

// Collect returns this instance's requests (fresh) and every other instance's
// last publication.
func (c *Cluster) Collect(ctx context.Context) *Collected {
	now := c.now()
	own := c.t.Snapshot()
	for i := range own {
		own[i].Instance = c.instance
	}
	out := &Collected{At: now, Scope: ScopeLocal, Instances: 1, Requests: own}
	if c.rdb == nil {
		return out
	}
	others, unpublished, err := c.readOthers(ctx, now)
	if err != nil {
		out.Warning = fmt.Sprintf("other instances unavailable: %v", err)
		return out
	}
	out.Scope = ScopeCluster
	out.Instances += len(others)
	out.Unpublished = unpublished
	for id, reqs := range others {
		for _, r := range reqs {
			r.Instance = id
			out.Requests = append(out.Requests, r)
		}
	}
	return out
}

func (c *Cluster) readOthers(ctx context.Context, now time.Time) (map[string][]Request, int, error) {
	rctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	ids, err := c.rdb.ZRangeArgs(rctx, redis.ZRangeArgs{
		Key: instancesKey, ByScore: true,
		Start: strconv.FormatInt(now.Add(-InstanceTTL).UnixMilli(), 10), Stop: "+inf",
	}).Result()
	if err != nil {
		return nil, 0, err
	}
	keys := make([]string, 0, len(ids))
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == c.instance {
			continue
		}
		keys = append(keys, instanceKeyPrefix+id)
		names = append(names, id)
	}
	out := map[string][]Request{}
	if len(keys) == 0 {
		return out, 0, nil
	}
	vals, err := c.rdb.MGet(rctx, keys...).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, 0, err
	}
	unpublished := 0
	for i, v := range vals {
		s, ok := v.(string)
		if !ok {
			continue // expired between the two reads
		}
		var pub publication
		if json.Unmarshal([]byte(s), &pub) != nil {
			continue
		}
		if now.Sub(time.UnixMilli(pub.AtMs)) > InstanceTTL {
			continue
		}
		out[names[i]] = pub.Requests
		if pub.Total > len(pub.Requests) {
			unpublished += pub.Total - len(pub.Requests)
		}
	}
	return out, unpublished, nil
}
