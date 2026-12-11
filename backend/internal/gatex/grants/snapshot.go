package grants

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// snapshot is the in-process view the gateway reads: for every upstream user
// behind an effective member row, the codes it may call through the public
// group. Immutable once built; a reload swaps in a new one.
type snapshot struct {
	// public: the published codes open to everybody, sorted, then their
	// aliases (a code comes before its case variants: upstream's listing keeps
	// the first of two).
	public []string
	// active: upstream users behind an effective member row (member, person,
	// team and every ancestor active, upstream row active). Anybody else gets
	// nothing.
	active map[int64]struct{}
	// own: users holding grants: public plus their granted published codes,
	// each followed by its aliases.
	own map[int64][]string
	// aliases: every alias as the last reconciliation applied it -> the code
	// its route rewrites a call to (gatex_public_gateway.applied_summary).
	aliases map[string]string
	// keys: the model scopes of live keys (gatex_key_model_scopes, #58).
	keys     map[int64]keyScope
	loadedAt time.Time
}

// keyScope is one key's model scope: the codes it is limited to, and its
// owner's allowlist narrowed to them (computed at load).
type keyScope struct {
	user  int64
	codes map[string]struct{}
	allow []string
}

// allowlist returns the codes of one user (shared, read-only).
func (s *snapshot) allowlist(userID int64) []string {
	if _, ok := s.active[userID]; !ok {
		return []string{}
	}
	if codes, ok := s.own[userID]; ok {
		return codes
	}
	return s.public
}

// keyAllowlist returns what one key of userID may call (shared, read-only):
// the user's allowlist, narrowed to the key's scope when it has one. A key
// presented with another user than its owner is narrowed all the same.
func (s *snapshot) keyAllowlist(userID, keyID int64) []string {
	ks, ok := s.keys[keyID]
	if !ok {
		return s.allowlist(userID)
	}
	if ks.user == userID {
		return ks.allow
	}
	return s.narrow(s.allowlist(userID), ks.codes)
}

// narrow keeps the names of names that are one of codes or an alias of one.
func (s *snapshot) narrow(names []string, codes map[string]struct{}) []string {
	out := make([]string, 0, len(codes))
	for _, n := range names {
		if _, ok := codes[n]; ok {
			out = append(out, n)
		} else if code, alias := s.aliases[n]; alias {
			if _, ok := codes[code]; ok {
				out = append(out, n)
			}
		}
	}
	return slices.Clip(out)
}

// loadKeyScopes reads the scopes of live keys and narrows each to its owner's
// allowlist (after the allowlists are built).
func (s *snapshot) loadKeyScopes(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT s.key_id, k.user_id, s.models FROM gatex_key_model_scopes s
JOIN api_keys k ON k.id = s.key_id AND k.deleted_at IS NULL`)
	if err != nil {
		return fmt.Errorf("gatex grants: key scopes: %w", err)
	}
	for rows.Next() {
		var keyID, userID int64
		var models []string
		if err := rows.Scan(&keyID, &userID, pq.Array(&models)); err != nil {
			_ = rows.Close()
			return err
		}
		codes := make(map[string]struct{}, len(models))
		for _, m := range models {
			codes[m] = struct{}{}
		}
		s.keys[keyID] = keyScope{user: userID, codes: codes, allow: s.narrow(s.allowlist(userID), codes)}
	}
	return closeRows(rows)
}

// loadSnapshot reads one consistent view (a read-only repeatable-read
// transaction).
func loadSnapshot(ctx context.Context, db *sql.DB) (*snapshot, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("gatex grants: snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	snap := &snapshot{public: []string{}, active: map[int64]struct{}{}, own: map[int64][]string{}, aliases: map[string]string{}, keys: map[int64]keyScope{}}
	// The aliases as the last reconciliation applied them (alias -> code):
	// what their routes rewrite a call to. Written by the same run that writes
	// the routes, after them; a change of it is logged (gatex_0024).
	var applied []byte
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(applied_summary->'aliases', '{}'::jsonb) FROM gatex_public_gateway WHERE id = 1`).Scan(&applied); err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("gatex grants: applied aliases: %w", err)
	}
	if len(applied) > 0 {
		if err := json.Unmarshal(applied, &snap.aliases); err != nil {
			return nil, fmt.Errorf("gatex grants: applied aliases: %w", err)
		}
	}
	// Aliases (映射) are served with their model and need its access: a
	// granted model's aliases go with its grants. An alias is handed out only
	// while its applied route names the model it points at now: one moved to
	// another model (or deleted and created again elsewhere) is nobody's until
	// the reconciliation has rewritten its route, so a call through it can
	// never reach the old model under the new model's access.
	byCode := map[string][]string{}
	rows, err := tx.QueryContext(ctx, `SELECT a.alias, m.code FROM gatex_model_aliases a
JOIN gatex_models m ON m.id = a.model_id WHERE m.status = 'published' ORDER BY lower(a.alias)`)
	if err != nil {
		return nil, fmt.Errorf("gatex grants: aliases: %w", err)
	}
	for rows.Next() {
		var alias, code string
		if err := rows.Scan(&alias, &code); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if snap.aliases[alias] == code {
			byCode[code] = append(byCode[code], alias)
		}
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT code FROM gatex_models WHERE status = 'published' AND access = 'all' ORDER BY code`)
	if err != nil {
		return nil, fmt.Errorf("gatex grants: public codes: %w", err)
	}
	var publicAliases []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			_ = rows.Close()
			return nil, err
		}
		snap.public = append(snap.public, code)
		publicAliases = append(publicAliases, byCode[code]...)
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	snap.public = append(snap.public, publicAliases...)
	rows, err = tx.QueryContext(ctx, `SELECT m.native_user_id FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id
WHERE `+store.EffectiveMemberCond)
	if err != nil {
		return nil, fmt.Errorf("gatex grants: active members: %w", err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		snap.active[id] = struct{}{}
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT m.native_user_id, gm.code FROM gatex_model_grants g
JOIN gatex_models gm ON gm.id = g.model_id AND gm.status = 'published' AND gm.access = 'granted'
JOIN gatex_members m ON m.id = g.member_id
ORDER BY m.native_user_id, gm.code`)
	if err != nil {
		return nil, fmt.Errorf("gatex grants: grants: %w", err)
	}
	for rows.Next() {
		var id int64
		var code string
		if err := rows.Scan(&id, &code); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if _, ok := snap.active[id]; !ok {
			continue
		}
		codes, ok := snap.own[id]
		if !ok {
			codes = append(make([]string, 0, len(snap.public)+1), snap.public...)
		}
		snap.own[id] = append(append(codes, code), byCode[code]...)
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	// The slices are handed out shared: clipped, an append by a reader copies.
	snap.public = slices.Clip(snap.public)
	for id, codes := range snap.own {
		snap.own[id] = slices.Clip(codes)
	}
	if err := snap.loadKeyScopes(ctx, tx); err != nil {
		return nil, err
	}
	return snap, tx.Commit()
}

// loadPublicGroups reads the public group id and the subscription group id
// (0 while none exists).
func loadPublicGroups(ctx context.Context, db *sql.DB) (int64, int64, error) {
	var id, sub sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT group_id, sub_group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&id, &sub)
	switch {
	case err == sql.ErrNoRows:
		return 0, 0, nil
	case err != nil:
		return 0, 0, fmt.Errorf("gatex grants: public group: %w", err)
	}
	return id.Int64, sub.Int64, nil
}

// fingerprint summarises what the snapshot is built from: the number and the
// highest id of the rows of gatex_grant_changes, an append-only log that
// statement triggers (migration gatex_0013) write whenever a column the
// snapshot reads changes (grants, members, teams, GateX and upstream users'
// status, models' access/status/code, the public group id, the keys' model
// scopes of gatex_0031). A key deleted upstream leaves its scope in the
// snapshot until the next refresh, which is harmless: a deleted key does not
// authenticate, and a key never changes owner. It reads no hot
// column (balances, login times), and a deletion or a transaction that began
// before an already visible change still moves it: the count grows when the
// transaction commits, whatever its ids. Another instance's writes change it,
// so every instance notices them on its next poll without a broadcast.
func fingerprint(ctx context.Context, db *sql.DB) (string, error) {
	var fp string
	err := db.QueryRowContext(ctx, `SELECT concat_ws('|',
  (SELECT count(*) || ':' || COALESCE(max(id), 0) FROM gatex_grant_changes),
  (SELECT COALESCE(group_id::text, '') || '/' || COALESCE(sub_group_id::text, '') FROM gatex_public_gateway WHERE id = 1))`).Scan(&fp)
	if err != nil {
		return "", fmt.Errorf("gatex grants: fingerprint: %w", err)
	}
	return fp, nil
}

func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}
