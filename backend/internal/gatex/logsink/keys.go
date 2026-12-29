package logsink

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/lib/pq"
)

// keyLookup resolves the API keys and groups of a page of documents.
type keyLookup interface {
	lookup(ctx context.Context, keyIDs, groupIDs []int64) (keys map[int64]keyRow, groups map[int64]string, err error)
}

type keyRow struct {
	Key  string
	Name string
}

// pgKeys reads api_keys and groups (soft-deleted rows included: a request of a
// key deleted since is still exported with it).
type pgKeys struct{ db *sql.DB }

func (p pgKeys) lookup(ctx context.Context, keyIDs, groupIDs []int64) (map[int64]keyRow, map[int64]string, error) {
	keys := make(map[int64]keyRow, len(keyIDs))
	groups := make(map[int64]string, len(groupIDs))
	if len(keyIDs) > 0 {
		rows, err := p.db.QueryContext(ctx, `SELECT id, key, name FROM api_keys WHERE id = ANY($1)`, pq.Array(keyIDs))
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id int64
			var r keyRow
			if err := rows.Scan(&id, &r.Key, &r.Name); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			keys[id] = r
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	if len(groupIDs) > 0 {
		rows, err := p.db.QueryContext(ctx, `SELECT id, name FROM groups WHERE id = ANY($1)`, pq.Array(groupIDs))
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id int64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			groups[id] = name
		}
		if err := rows.Close(); err != nil {
			return nil, nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return keys, groups, nil
}

// keyCache keeps what was looked up for ttl: keys and group names rarely
// change, and a page of an agent session repeats the same key.
type keyCache struct {
	src keyLookup
	ttl time.Duration
	now func() time.Time

	mu     sync.Mutex
	keys   map[int64]cached[keyRow]
	groups map[int64]cached[string]
}

type cached[T any] struct {
	v  T
	at time.Time
}

func newKeyCache(src keyLookup, ttl time.Duration) *keyCache {
	return &keyCache{src: src, ttl: ttl, now: time.Now, keys: map[int64]cached[keyRow]{}, groups: map[int64]cached[string]{}}
}

// resolve returns the key information of every document of the page.
func (c *keyCache) resolve(ctx context.Context, hits []hit) (map[string]keyInfo, error) {
	now := c.now()
	c.mu.Lock()
	var missKeys, missGroups []int64
	seenK, seenG := map[int64]bool{}, map[int64]bool{}
	for i := range hits {
		d := &hits[i].Source
		if id := d.APIKeyID; id > 0 && !seenK[id] {
			seenK[id] = true
			if v, ok := c.keys[id]; !ok || now.Sub(v.at) > c.ttl {
				missKeys = append(missKeys, id)
			}
		}
		if d.GroupID != nil && *d.GroupID > 0 && !seenG[*d.GroupID] {
			id := *d.GroupID
			seenG[id] = true
			if v, ok := c.groups[id]; !ok || now.Sub(v.at) > c.ttl {
				missGroups = append(missGroups, id)
			}
		}
	}
	c.mu.Unlock()
	if len(missKeys) > 0 || len(missGroups) > 0 {
		keys, groups, err := c.src.lookup(ctx, missKeys, missGroups)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		for _, id := range missKeys {
			// A key that no longer exists is remembered as empty too.
			c.keys[id] = cached[keyRow]{v: keys[id], at: now}
		}
		for _, id := range missGroups {
			c.groups[id] = cached[string]{v: groups[id], at: now}
		}
		c.mu.Unlock()
	}
	out := make(map[string]keyInfo, len(hits))
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range hits {
		d := &hits[i].Source
		k := c.keys[d.APIKeyID].v
		info := keyInfo{Key: k.Key, Name: k.Name}
		if d.GroupID != nil {
			info.GroupName = c.groups[*d.GroupID].v
		}
		out[hits[i].ID] = info
	}
	return out, nil
}
