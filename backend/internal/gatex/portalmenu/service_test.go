//go:build unit

package portalmenu

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

type fakeRepo struct {
	items   []Item
	created Item
	updated Item
	deleted int64
}

func (f *fakeRepo) ListPortalMenus(context.Context) ([]Item, error) { return f.items, nil }
func (f *fakeRepo) GetPortalMenu(_ context.Context, id int64) (Item, error) {
	for _, item := range f.items {
		if item.ID == id {
			return item, nil
		}
	}
	return Item{}, domain.ErrNotFound
}
func (f *fakeRepo) CreatePortalMenu(_ context.Context, item Item) (Item, error) {
	item.ID = 10
	f.created = item
	f.items = append(f.items, item)
	return item, nil
}
func (f *fakeRepo) UpdatePortalMenu(_ context.Context, id int64, item Item) (Item, error) {
	item.ID = id
	f.updated = item
	for i := range f.items {
		if f.items[i].ID == id {
			f.items[i] = item
		}
	}
	return item, nil
}
func (f *fakeRepo) DeletePortalMenu(_ context.Context, id int64) error {
	f.deleted = id
	return nil
}
func (f *fakeRepo) WithTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func strptr(s string) *string { return &s }
func idptr(id int64) *int64   { return &id }

func validPage() Item {
	return Item{ParentID: idptr(1), Key: "page-1", Labels: map[string]string{"zh-CN": "页面"}, Icon: "pageIcon",
		App: "gatex", Path: strptr("/dashboard"), Roles: []string{RolePlatformAdmin}, Enabled: true}
}

func TestCreateValidatesMenuItem(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Item)
	}{
		{"Chinese label required", func(i *Item) { i.Labels["zh-CN"] = " " }},
		{"icon required", func(i *Item) { i.Icon = " \t" }},
		{"invalid key", func(i *Item) { i.Key = "Bad_Key" }},
		{"invalid role", func(i *Item) { i.Roles = []string{"root"} }},
		{"enabled needs a role", func(i *Item) { i.Roles = []string{} }},
		{"invalid path for role", func(i *Item) { i.PathFor = map[string]string{"root": "/dashboard"} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeRepo{items: []Item{{ID: 1}}}
			item := validPage()
			tc.edit(&item)
			_, err := New(repo).Create(context.Background(), item)
			require.ErrorIs(t, err, ErrInvalidInput)
		})
	}
}

func TestPathsAreApplicationAbsolute(t *testing.T) {
	for _, path := range []string{"", "dashboard", " https://evil.example/x", "https://evil.example/x", "//evil.example/x", "/app/gatex/dashboard"} {
		t.Run(path, func(t *testing.T) {
			repo := &fakeRepo{items: []Item{{ID: 1}}}
			item := validPage()
			item.Path = &path
			_, err := New(repo).Create(context.Background(), item)
			require.ErrorIs(t, err, ErrInvalidInput)
		})
	}

	for _, field := range []string{"path_for", "active_for"} {
		repo := &fakeRepo{items: []Item{{ID: 1}}}
		item := validPage()
		if field == "path_for" {
			item.PathFor = map[string]string{RolePlatformAdmin: "//evil.example/x"}
		} else {
			item.ActiveFor = []string{"https://evil.example/x"}
		}
		_, err := New(repo).Create(context.Background(), item)
		require.ErrorIs(t, err, ErrInvalidInput)
	}
}

func TestCreateRequiresARootGroupParent(t *testing.T) {
	repo := &fakeRepo{items: []Item{{ID: 1, ParentID: idptr(2)}, {ID: 2}}}
	_, err := New(repo).Create(context.Background(), validPage())
	require.ErrorIs(t, err, ErrInvalidInput)
	require.Zero(t, repo.created.Key)
}

func TestUpdateCannotTurnANonemptyGroupIntoAChild(t *testing.T) {
	repo := &fakeRepo{items: []Item{{ID: 1}, {ID: 2}, {ID: 3, ParentID: idptr(1)}}}
	item := validPage()
	item.ParentID = idptr(2)
	_, err := New(repo).Update(context.Background(), 1, item)
	require.ErrorIs(t, err, ErrInvalidInput)
	require.Zero(t, repo.updated.Key)
}

func TestDeleteRejectsNonEmptyGroup(t *testing.T) {
	repo := &fakeRepo{items: []Item{{ID: 1}, {ID: 2, ParentID: idptr(1)}}}
	err := New(repo).Delete(context.Background(), 1)
	require.ErrorIs(t, err, ErrHasChildren)
	require.Zero(t, repo.deleted)

	require.NoError(t, New(repo).Delete(context.Background(), 2))
	require.Equal(t, int64(2), repo.deleted)
}

func TestCreateAndFullUpdateReturnStoredItem(t *testing.T) {
	repo := &fakeRepo{items: []Item{{ID: 1}}}
	svc := New(repo)
	created, err := svc.Create(context.Background(), validPage())
	require.NoError(t, err)
	require.Equal(t, int64(10), created.ID)

	item := validPage()
	item.Labels = map[string]string{"zh-CN": "新页面", "en": "New page"}
	item.Enabled = false
	item.Roles = []string{}
	updated, err := svc.Update(context.Background(), 10, item)
	require.NoError(t, err)
	require.Equal(t, item.Labels, updated.Labels)
	require.False(t, updated.Enabled)
	require.Empty(t, updated.Roles)
}

func TestListBuildsTheCompleteSortedTree(t *testing.T) {
	repo := &fakeRepo{items: []Item{
		{ID: 3, Key: "second", ParentID: idptr(1), SortOrder: 2},
		{ID: 2, Key: "first", ParentID: idptr(1), SortOrder: 1},
		{ID: 1, Key: "root"},
	}}
	items, err := New(repo).List(context.Background())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, []string{"first", "second"}, []string{items[0].Children[0].Key, items[0].Children[1].Key})
	require.NotNil(t, items[0].Children)
	require.NotNil(t, items[0].Children[0].Children)
}

func TestDeleteMissingIsNotFound(t *testing.T) {
	err := New(&fakeRepo{}).Delete(context.Background(), 99)
	require.True(t, errors.Is(err, domain.ErrNotFound))
}
