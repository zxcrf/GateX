package store

import "context"

// SettingValue reads one value of upstream's settings table (key -> value),
// for a GateX switch upstream does not parse (平台托管模式, #59). found is false
// when the key has no row. Writes go through upstream's setting service, which
// refreshes its caches (syssettings).
func (s *Store) SettingValue(ctx context.Context, key string) (string, bool, error) {
	vs, err := queryAll(ctx, s.ex(ctx), func(r scanner) (string, error) {
		var v string
		return v, r.Scan(&v)
	}, `SELECT value FROM settings WHERE key = $1`, key)
	if err != nil {
		return "", false, err
	}
	if len(vs) == 0 {
		return "", false, nil
	}
	return vs[0], true, nil
}
