// Package portalmenu manages the Portal's two-level menu tree.
package portalmenu

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	RolePlatformAdmin = "platform_admin"
	RoleTeamAdmin     = "team_admin"
	RoleTeamMember    = "team_member"
)

var (
	ErrInvalidInput = errors.New("portalmenu: invalid input")
	ErrHasChildren  = errors.New("portalmenu: menu group has children")
)

// Item is a stored menu row. ParentID and Path are nil for a root group.
type Item struct {
	ID          int64             `json:"id"`
	ParentID    *int64            `json:"parent_id"`
	Key         string            `json:"key"`
	Labels      map[string]string `json:"labels"`
	Icon        string            `json:"icon"`
	Description string            `json:"description"`
	App         string            `json:"app"`
	Path        *string           `json:"path"`
	Roles       []string          `json:"roles"`
	PathFor     map[string]string `json:"path_for"`
	ActiveFor   []string          `json:"active_for"`
	Capability  string            `json:"capability"`
	SortOrder   int               `json:"sort_order"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Children    []Item            `json:"children"`
}

// Repository is implemented by the hand-written GateX SQL store.
type Repository interface {
	ListPortalMenus(context.Context) ([]Item, error)
	GetPortalMenu(context.Context, int64) (Item, error)
	CreatePortalMenu(context.Context, Item) (Item, error)
	UpdatePortalMenu(context.Context, int64, Item) (Item, error)
	DeletePortalMenu(context.Context, int64) error
	WithTx(context.Context, func(context.Context) error) error
}

type Service struct{ repo Repository }

func New(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) List(ctx context.Context) ([]Item, error) {
	rows, err := s.repo.ListPortalMenus(ctx)
	if err != nil {
		return nil, err
	}
	less := func(items []Item, i, j int) bool {
		return items[i].SortOrder < items[j].SortOrder ||
			(items[i].SortOrder == items[j].SortOrder && items[i].ID < items[j].ID)
	}
	roots := make([]Item, 0)
	children := make([]Item, 0, len(rows))
	for _, item := range rows {
		if item.ParentID == nil {
			item.Children = []Item{}
			roots = append(roots, item)
		} else {
			children = append(children, item)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return less(roots, i, j) })
	sort.Slice(children, func(i, j int) bool { return less(children, i, j) })
	indices := make(map[int64]int, len(roots))
	for i := range roots {
		indices[roots[i].ID] = i
	}
	for _, child := range children {
		child.Children = []Item{}
		if i, ok := indices[*child.ParentID]; ok {
			roots[i].Children = append(roots[i].Children, child)
		}
	}
	return roots, nil
}

func (s *Service) Create(ctx context.Context, item Item) (Item, error) {
	var out Item
	err := s.repo.WithTx(ctx, func(ctx context.Context) error {
		if err := s.validate(ctx, 0, item); err != nil {
			return err
		}
		var err error
		out, err = s.repo.CreatePortalMenu(ctx, item)
		return err
	})
	return out, err
}

func (s *Service) Update(ctx context.Context, id int64, item Item) (Item, error) {
	var out Item
	err := s.repo.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.repo.GetPortalMenu(ctx, id); err != nil {
			return err
		}
		if err := s.validate(ctx, id, item); err != nil {
			return err
		}
		var err error
		out, err = s.repo.UpdatePortalMenu(ctx, id, item)
		return err
	})
	return out, err
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.repo.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.repo.GetPortalMenu(ctx, id); err != nil {
			return err
		}
		items, err := s.repo.ListPortalMenus(ctx)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.ParentID != nil && *item.ParentID == id {
				return ErrHasChildren
			}
		}
		return s.repo.DeletePortalMenu(ctx, id)
	})
}

var keyPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func validRole(role string) bool {
	return role == RolePlatformAdmin || role == RoleTeamAdmin || role == RoleTeamMember
}

func validPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.TrimSpace(path) != path {
		return false
	}
	for _, prefix := range []string{"/app/gatex", "/app/aistack"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return false
		}
	}
	return true
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, args...))
}

func (s *Service) validate(ctx context.Context, id int64, item Item) error {
	if !keyPattern.MatchString(item.Key) {
		return invalid("key must contain lowercase letters, digits and hyphens")
	}
	if strings.TrimSpace(item.Labels["zh-CN"]) == "" {
		return invalid("labels.zh-CN is required")
	}
	if strings.TrimSpace(item.Icon) == "" {
		return invalid("icon is required")
	}
	for _, role := range item.Roles {
		if !validRole(role) {
			return invalid("unknown role %q", role)
		}
	}
	if item.Enabled && len(item.Roles) == 0 {
		return invalid("an enabled menu item needs at least one role")
	}
	for role, path := range item.PathFor {
		if !validRole(role) || !validPath(path) {
			return invalid("invalid path_for entry")
		}
	}
	for _, path := range item.ActiveFor {
		if !validPath(path) {
			return invalid("invalid active_for path")
		}
	}
	if item.ParentID == nil {
		if item.App != "" || item.Path != nil {
			return invalid("a root group has no app or path")
		}
		return nil
	}
	if id != 0 && *item.ParentID == id {
		return invalid("a menu item cannot be its own parent")
	}
	if item.App != "gatex" && item.App != "aistack" {
		return invalid("app must be gatex or aistack")
	}
	if item.Path == nil || !validPath(*item.Path) {
		return invalid("a page needs an application-absolute path")
	}
	parent, err := s.repo.GetPortalMenu(ctx, *item.ParentID)
	if err != nil {
		return err
	}
	if parent.ParentID != nil {
		return invalid("menu pages can only be children of a root group")
	}
	items, err := s.repo.ListPortalMenus(ctx)
	if err != nil {
		return err
	}
	for _, child := range items {
		if child.ParentID != nil && *child.ParentID == id {
			return invalid("a group with children cannot become a page")
		}
	}
	return nil
}
