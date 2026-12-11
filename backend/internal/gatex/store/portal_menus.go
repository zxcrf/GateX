package store

import (
	"context"
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
)

const portalMenuCols = `id, parent_id, key, labels, icon, description, app, path, roles, path_for, active_for,
	capability, sort_order, enabled, created_at, updated_at`

func scanPortalMenu(r scanner) (portalmenu.Item, error) {
	var item portalmenu.Item
	var labels, roles, pathFor, activeFor []byte
	err := r.Scan(&item.ID, &item.ParentID, &item.Key, &labels, &item.Icon, &item.Description, &item.App, &item.Path,
		&roles, &pathFor, &activeFor, &item.Capability, &item.SortOrder, &item.Enabled, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return item, err
	}
	if err = json.Unmarshal(labels, &item.Labels); err != nil {
		return item, err
	}
	if err = json.Unmarshal(roles, &item.Roles); err != nil {
		return item, err
	}
	if err = json.Unmarshal(pathFor, &item.PathFor); err != nil {
		return item, err
	}
	if err = json.Unmarshal(activeFor, &item.ActiveFor); err != nil {
		return item, err
	}
	return item, nil
}

func portalMenuJSON(v any, empty string) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if string(raw) == "null" {
		return []byte(empty), nil
	}
	return raw, nil
}

func portalMenuArgs(item portalmenu.Item) ([]any, error) {
	labels, err := portalMenuJSON(item.Labels, `{}`)
	if err != nil {
		return nil, err
	}
	roles, err := portalMenuJSON(item.Roles, `[]`)
	if err != nil {
		return nil, err
	}
	pathFor, err := portalMenuJSON(item.PathFor, `{}`)
	if err != nil {
		return nil, err
	}
	activeFor, err := portalMenuJSON(item.ActiveFor, `[]`)
	if err != nil {
		return nil, err
	}
	return []any{item.ParentID, item.Key, labels, item.Icon, item.Description, item.App, item.Path, roles, pathFor, activeFor,
		item.Capability, item.SortOrder, item.Enabled}, nil
}

func (s *Store) ListPortalMenus(ctx context.Context) ([]portalmenu.Item, error) {
	return queryAll(ctx, s.ex(ctx), scanPortalMenu, `SELECT `+portalMenuCols+`
		FROM portal_menu_items ORDER BY parent_id NULLS FIRST, sort_order, id`)
}

// GetPortalMenu locks the row so a mutation and its parent/child checks are atomic.
func (s *Store) GetPortalMenu(ctx context.Context, id int64) (portalmenu.Item, error) {
	return queryOne(ctx, s.ex(ctx), scanPortalMenu, `SELECT `+portalMenuCols+` FROM portal_menu_items WHERE id = $1 FOR UPDATE`, id)
}

func (s *Store) CreatePortalMenu(ctx context.Context, item portalmenu.Item) (portalmenu.Item, error) {
	args, err := portalMenuArgs(item)
	if err != nil {
		return portalmenu.Item{}, err
	}
	return queryOne(ctx, s.ex(ctx), scanPortalMenu, `INSERT INTO portal_menu_items
		(parent_id, key, labels, icon, description, app, path, roles, path_for, active_for, capability, sort_order, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING `+portalMenuCols, args...)
}

func (s *Store) UpdatePortalMenu(ctx context.Context, id int64, item portalmenu.Item) (portalmenu.Item, error) {
	args, err := portalMenuArgs(item)
	if err != nil {
		return portalmenu.Item{}, err
	}
	args = append(args, id)
	return queryOne(ctx, s.ex(ctx), scanPortalMenu, `UPDATE portal_menu_items SET
		parent_id=$1, key=$2, labels=$3, icon=$4, description=$5, app=$6, path=$7, roles=$8, path_for=$9,
		active_for=$10, capability=$11, sort_order=$12, enabled=$13, updated_at=NOW()
		WHERE id=$14 RETURNING `+portalMenuCols, args...)
}

func (s *Store) DeletePortalMenu(ctx context.Context, id int64) error {
	return execOne(ctx, s.ex(ctx), `DELETE FROM portal_menu_items WHERE id = $1`, id)
}
