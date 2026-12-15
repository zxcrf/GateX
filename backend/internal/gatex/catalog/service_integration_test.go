//go:build integration

package catalog_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

// fakeAccounts stands in for upstream's admin service.
type fakeAccounts struct {
	mu    sync.Mutex
	byID  map[int64]*service.Account
	reads int
}

func (f *fakeAccounts) put(a service.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byID[a.ID] = &a
}

func (f *fakeAccounts) drop(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.byID, id)
}

func (f *fakeAccounts) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	var out []*service.Account
	for _, id := range ids {
		if a := f.byID[id]; a != nil {
			out = append(out, copyAccount(a))
		}
	}
	return out, nil
}

func (f *fakeAccounts) ListAccountsForSchedulerScoreFilter(_ context.Context, platform, accountType, _, _ string, groupID int64, _ string) ([]service.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []service.Account
	for _, a := range f.byID {
		inGroup := groupID == 0
		for _, g := range a.GroupIDs {
			inGroup = inGroup || g == groupID
		}
		if inGroup && (platform == "" || a.Platform == platform) && (accountType == "" || a.Type == accountType) {
			out = append(out, *copyAccount(a))
		}
	}
	return out, nil
}

type env struct {
	t   *testing.T
	db  *sql.DB
	acc *fakeAccounts
	up  *fakeUpstream
	svc *catalog.Service
	ctx context.Context
}

func newEnv(t *testing.T) *env {
	db := testharness.New(t)
	acc := &fakeAccounts{byID: map[int64]*service.Account{}}
	parent := int64(1)
	acc.put(service.Account{ID: 1, Name: "openai-main", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-4o": "gpt-4o-2024-08-06", "gpt-5": "gpt-5", "gpt-*": "gpt-5"}}})
	acc.put(service.Account{ID: 2, Name: "openai-backup", Platform: "openai", Type: "apikey", Status: "error", Schedulable: true})
	acc.put(service.Account{ID: 3, Name: "anthropic-pool", Platform: "anthropic", Type: "apikey", Status: "active", Schedulable: true})
	acc.put(service.Account{ID: 4, Name: "claude-oauth", Platform: "anthropic", Type: "oauth", Status: "active", Schedulable: true})
	acc.put(service.Account{ID: 5, Name: "openai-shadow", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true, ParentAccountID: &parent})
	acc.put(service.Account{ID: 6, Name: "openai-paused", Platform: "openai", Type: "apikey", Status: "active", Schedulable: false})
	// Every account GateX knows came in through 模型供应商 (a gatex_providers
	// row), except 12: created behind GateX's back, never a source.
	acc.put(service.Account{ID: 12, Name: "openai-outside", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5": "gpt-5"}}})
	for id := int64(1); id <= 6; id++ {
		_, err := db.DB.Exec(`INSERT INTO gatex_providers (account_id, kind, vendor, vendor_name) VALUES ($1, 'vendor', 'test', 'test')`, id)
		require.NoError(t, err)
	}
	up := newFakeUpstream(acc)
	svc, err := catalog.New(db.DB, acc, up, nil)
	require.NoError(t, err)
	return &env{t: t, db: db.DB, acc: acc, up: up, svc: svc, ctx: context.Background()}
}

// serve makes the provider account's mapping send code to upstream (what the
// provider page does when a model is added), unless the code is mapped already.
func (e *env) serve(accountID int64, code, upstream string) {
	e.t.Helper()
	e.acc.mu.Lock()
	defer e.acc.mu.Unlock()
	a := e.acc.byID[accountID]
	if a == nil {
		return
	}
	if a.Credentials == nil {
		a.Credentials = map[string]any{}
	}
	mm, _ := a.Credentials["model_mapping"].(map[string]any)
	if mm == nil {
		mm = map[string]any{}
		a.Credentials["model_mapping"] = mm
	}
	if _, ok := mm[code]; !ok {
		mm[code] = upstream
	}
}

func f(v float64) *float64 { return &v }

var baseVersion = catalog.VersionInput{DisplayName: "GPT-4o", Vendor: "OpenAI", ContextWindow: 128000,
	Prices: catalog.Prices{InputPrice: f(2.5e-6), OutputPrice: f(10e-6), CacheReadPrice: f(1.25e-6), CacheWritePrice: f(3e-6)}}

// create adds an openai draft whose sources the provider accounts serve.
func (e *env) create(code string, srcs ...catalog.SourceInput) *catalog.Detail {
	e.t.Helper()
	for _, s := range srcs {
		e.serve(s.AccountID, code, s.UpstreamModel)
	}
	d, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: code, Platform: "openai", Version: baseVersion, Sources: srcs})
	require.NoError(e.t, err)
	return d
}

// publish simulates slice S2: the draft becomes the frozen published version.
func (e *env) publish(id int64) {
	e.t.Helper()
	_, err := e.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = (SELECT draft_version_id FROM gatex_models WHERE id = $1)`, id)
	require.NoError(e.t, err)
	_, err = e.db.Exec(`UPDATE gatex_models SET published_version_id = draft_version_id, status = 'published', row_version = row_version + 1, updated_at = NOW() WHERE id = $1`, id)
	require.NoError(e.t, err)
}

func (e *env) get(id int64) *catalog.Detail {
	e.t.Helper()
	d, err := e.svc.Get(e.ctx, id)
	require.NoError(e.t, err)
	return d
}

func (e *env) versions(id int64) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_model_versions WHERE model_id = $1`, id).Scan(&n))
	return n
}

func src(acc int64, model string) catalog.SourceInput {
	return catalog.SourceInput{AccountID: acc, UpstreamModel: model, Enabled: true}
}

// same is an update that sends the draft back as it is.
func same(d *catalog.Detail) catalog.UpdateInput {
	v := d.Draft
	srcs := make([]catalog.SourceInput, 0, len(v.Sources))
	for _, s := range v.Sources {
		srcs = append(srcs, catalog.SourceInput{AccountID: s.AccountID, UpstreamModel: s.UpstreamModel, Enabled: s.Enabled})
	}
	return catalog.UpdateInput{RowVersion: d.RowVersion, Code: d.Code, Platform: d.Platform, Sources: &srcs,
		Version: catalog.VersionInput{DisplayName: v.DisplayName, Vendor: v.Vendor, ModelType: v.ModelType, ContextWindow: v.ContextWindow,
			Description: v.Description, BillingMode: v.BillingMode, Prices: v.Prices}}
}

func TestCreateAndGet(t *testing.T) {
	e := newEnv(t)
	d := e.create("  GPT-4o ", src(1, "gpt-4o-2024-08-06"), src(2, "gpt-4o"))
	require.Equal(t, "gpt-4o", d.Code)
	require.Equal(t, catalog.StatusDraft, d.Status)
	require.Equal(t, catalog.AccessAll, d.Access)
	require.EqualValues(t, 1, d.RowVersion)
	require.Nil(t, d.Published)
	require.NotNil(t, d.Draft)
	require.Equal(t, 1, d.Draft.No)
	require.Equal(t, "chat", d.Draft.ModelType)
	require.Equal(t, catalog.BillingToken, d.Draft.BillingMode)
	require.InDelta(t, 2.5e-6, *d.Draft.Prices.InputPrice, 1e-15)
	require.InDelta(t, 1.25e-6, *d.Draft.Prices.CacheReadPrice, 1e-15)
	require.Nil(t, d.Draft.Prices.PerRequestPrice)
	require.Len(t, d.Draft.Sources, 2)
	require.Equal(t, "openai-main", d.Draft.Sources[0].AccountName)
	require.Equal(t, catalog.HealthHealthy, d.Draft.Sources[0].Health)
	require.Equal(t, catalog.HealthError, d.Draft.Sources[1].Health)

	// The stored prices are the upstream channel keys and units.
	var raw string
	require.NoError(t, e.db.QueryRow(`SELECT prices::text FROM gatex_model_versions WHERE id = $1`, d.Draft.ID).Scan(&raw))
	require.JSONEq(t, `{"input_price":0.0000025,"output_price":0.00001,"cache_read_price":0.00000125,"cache_write_price":0.000003}`, raw)

	_, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "gpt-4o", Platform: "openai"})
	require.ErrorIs(t, err, catalog.ErrCodeTaken)

	_, err = e.svc.Get(e.ctx, 999999)
	require.ErrorIs(t, err, catalog.ErrModelNotFound)

	// A price with every significant digit a float64 has survives the round trip.
	p := 1.2345678901234567e-7
	d2, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "precise", Platform: "openai", Version: catalog.VersionInput{Prices: catalog.Prices{InputPrice: &p}}})
	require.NoError(t, err)
	require.Equal(t, p, *d2.Draft.Prices.InputPrice)

	// A video model is billed per request.
	d3, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "sora-2", Platform: "openai", Version: catalog.VersionInput{ModelType: "video",
		BillingMode: catalog.BillingVideo, Prices: catalog.Prices{PerRequestPrice: f(0.5)}}})
	require.NoError(t, err)
	require.Equal(t, catalog.BillingVideo, d3.Draft.BillingMode)
}

func TestCreateRejectsBadInput(t *testing.T) {
	e := newEnv(t)
	cases := map[error]catalog.SourceInput{
		catalog.ErrAccountNotFound:    src(404, "x"),
		catalog.ErrAccountUnsupported: src(5, "x"),  // shadow
		catalog.ErrPlatformMismatch:   src(3, "x"),  // anthropic account on an openai model
		catalog.ErrAccountNotProvider: src(12, "x"), // no gatex_providers row
	}
	for want, s := range cases {
		_, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "m1", Platform: "openai", Sources: []catalog.SourceInput{s}})
		require.ErrorIs(t, err, want)
		var se *catalog.SourceError
		require.ErrorAs(t, err, &se, "the error names the source")
		require.Equal(t, s.AccountID, se.AccountID)
	}
	_, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "m2", Platform: "anthropic", Sources: []catalog.SourceInput{src(4, "x")}})
	require.ErrorIs(t, err, catalog.ErrAccountUnsupported) // OAuth
	_, err = e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "m3", Platform: "openai", Sources: []catalog.SourceInput{src(1, "a"), src(1, "b")}})
	require.ErrorIs(t, err, catalog.ErrSourceExists)
	for _, bad := range []catalog.CreateInput{
		{Code: "m4", Platform: "composite"},
		{Code: "m5", Platform: "bogus"},
		{Code: "deepseek:v3", Platform: "deepseek"},
		{Code: "google/gemini-2.5-pro", Platform: "gemini"},
	} {
		_, err = e.svc.Create(e.ctx, 7, bad)
		require.ErrorIs(t, err, catalog.ErrInvalidInput, bad.Code)
	}
	// The database refuses them too.
	_, err = e.db.Exec(`INSERT INTO gatex_models (code, platform) VALUES ('a:b', 'openai')`)
	requirePQ(t, err, "23514")
	_, err = e.db.Exec(`INSERT INTO gatex_models (code, platform) VALUES ('a/b', 'gemini')`)
	requirePQ(t, err, "23514")

	// Nothing half-written.
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_models`).Scan(&n))
	require.Zero(t, n)

	// A vendor-style code is fine off gemini.
	_, err = e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "qwen/qwen3-coder", Platform: "openai"})
	require.NoError(t, err)
}

func TestUpdateDraftInPlaceAndStale(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o", src(1, "gpt-4o"))
	vid := d.Draft.ID

	up, err := e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: d.RowVersion, Code: "gpt-4o-mini", Platform: "openai",
		Version: catalog.VersionInput{DisplayName: "GPT-4o mini", BillingMode: catalog.BillingPerRequest, Prices: catalog.Prices{PerRequestPrice: f(0.01)}}})
	require.NoError(t, err)
	require.Equal(t, "gpt-4o-mini", up.Code)
	require.EqualValues(t, 2, up.RowVersion)
	require.Equal(t, vid, up.Draft.ID, "an unpublished draft is edited in place")
	require.Equal(t, catalog.BillingPerRequest, up.Draft.BillingMode)
	require.Len(t, up.Draft.Sources, 1, "absent sources are kept")

	// The old row version loses.
	_, err = e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: d.RowVersion, Code: "gpt-4o-mini", Platform: "openai"})
	require.ErrorIs(t, err, catalog.ErrStale)

	// Replacing the sources; an empty array clears them.
	up, err = e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: up.RowVersion, Code: "gpt-4o-mini", Platform: "openai",
		Sources: &[]catalog.SourceInput{src(2, "gpt-4o-mini"), src(6, "gpt-4o-mini")}})
	require.NoError(t, err)
	require.Len(t, up.Draft.Sources, 2)
	require.Equal(t, catalog.HealthUnschedulable, up.Draft.Sources[1].Health)
	up, err = e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: up.RowVersion, Code: "gpt-4o-mini", Platform: "openai", Sources: &[]catalog.SourceInput{}})
	require.NoError(t, err)
	require.Empty(t, up.Draft.Sources)

	// Changing the platform re-checks the kept sources.
	up, err = e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: up.RowVersion, Code: "gpt-4o-mini", Platform: "openai", Sources: &[]catalog.SourceInput{src(1, "x")}})
	require.NoError(t, err)
	_, err = e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: up.RowVersion, Code: "gpt-4o-mini", Platform: "anthropic"})
	require.ErrorIs(t, err, catalog.ErrPlatformMismatch)
}

func TestUpdateReadsAccountsBeforeTheLock(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o")
	// A transaction holds the model row: the update waits for it, but has read
	// its accounts already.
	tx, err := e.db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`SELECT id FROM gatex_models WHERE id = $1 FOR UPDATE`, d.ID)
	require.NoError(t, err)
	e.acc.mu.Lock()
	before := e.acc.reads
	e.acc.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		in := same(d)
		*in.Sources = append(*in.Sources, src(1, "gpt-4o"))
		_, err := e.svc.Update(e.ctx, 8, d.ID, in)
		done <- err
	}()
	require.Eventually(t, func() bool {
		e.acc.mu.Lock()
		defer e.acc.mu.Unlock()
		return e.acc.reads > before
	}, 5*time.Second, 10*time.Millisecond, "accounts are read without waiting for the lock")
	select {
	case err := <-done:
		t.Fatalf("the update did not wait for the lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	require.NoError(t, tx.Rollback())
	require.NoError(t, <-done)
}

func TestNoOpSaveWritesNothing(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o", src(1, "gpt-4o"), src(2, "gpt-4o"))

	// A draft saved unchanged: no new row version.
	up, err := e.svc.Update(e.ctx, 8, d.ID, same(d))
	require.NoError(t, err)
	require.Equal(t, d.RowVersion, up.RowVersion)
	// Source order does not count as a change.
	in := same(d)
	(*in.Sources)[0], (*in.Sources)[1] = (*in.Sources)[1], (*in.Sources)[0]
	up, err = e.svc.Update(e.ctx, 8, d.ID, in)
	require.NoError(t, err)
	require.Equal(t, d.RowVersion, up.RowVersion)

	// Published: saving it unchanged creates no draft and no 待发布.
	e.publish(d.ID)
	d = e.get(d.ID)
	up, err = e.svc.Update(e.ctx, 8, d.ID, same(d))
	require.NoError(t, err)
	require.Equal(t, d.RowVersion, up.RowVersion)
	require.Equal(t, d.Published.ID, up.Draft.ID)
	require.False(t, catalog.PendingDraft(&up.Model))
	require.Equal(t, 1, e.versions(d.ID))

	// An edit makes a draft; editing it back to the published content drops it.
	in = same(d)
	in.Version.DisplayName = "GPT-4o (beta)"
	up, err = e.svc.Update(e.ctx, 8, d.ID, in)
	require.NoError(t, err)
	require.True(t, catalog.PendingDraft(&up.Model))
	require.Equal(t, 2, e.versions(d.ID))
	back := same(d)
	back.RowVersion = up.RowVersion
	up, err = e.svc.Update(e.ctx, 8, d.ID, back)
	require.NoError(t, err)
	require.False(t, catalog.PendingDraft(&up.Model), "back to the published content: nothing pending")
	require.Equal(t, 1, e.versions(d.ID))
	items, _, err := e.svc.List(e.ctx, catalog.ListFilter{}, catalog.Page{Limit: 10})
	require.NoError(t, err)
	require.False(t, items[0].PendingDraft)

	// The same through the source calls: add, then remove again.
	up, err = e.svc.AddSource(e.ctx, 8, d.ID, up.RowVersion, src(6, "gpt-4o"))
	require.NoError(t, err)
	require.True(t, catalog.PendingDraft(&up.Model))
	up, err = e.svc.RemoveSource(e.ctx, 8, d.ID, up.RowVersion, 6)
	require.NoError(t, err)
	require.False(t, catalog.PendingDraft(&up.Model))
	require.Equal(t, 1, e.versions(d.ID))
}

func TestAccessIsTheModelsAndImmediate(t *testing.T) {
	e := newEnv(t)
	// A granted model is served like any other now, so its source must be what
	// the provider account's mapping sends the code to.
	d := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.publish(d.ID)
	d = e.get(d.ID)

	up, err := e.svc.SetAccess(e.ctx, 8, d.ID, d.RowVersion, catalog.AccessGranted)
	require.NoError(t, err)
	require.Equal(t, catalog.AccessGranted, up.Access)
	require.Equal(t, d.RowVersion+1, up.RowVersion)
	require.False(t, catalog.PendingDraft(&up.Model), "no draft for an access change")
	require.Equal(t, 1, e.versions(d.ID))
	require.Equal(t, d.Published.ID, up.Published.ID)

	// The same value again writes nothing; a stale or unknown value is refused.
	again, err := e.svc.SetAccess(e.ctx, 8, d.ID, up.RowVersion, catalog.AccessGranted)
	require.NoError(t, err)
	require.Equal(t, up.RowVersion, again.RowVersion)
	_, err = e.svc.SetAccess(e.ctx, 8, d.ID, d.RowVersion, catalog.AccessAll)
	require.ErrorIs(t, err, catalog.ErrStale)
	_, err = e.svc.SetAccess(e.ctx, 8, d.ID, up.RowVersion, "some")
	require.ErrorIs(t, err, catalog.ErrInvalidInput)

	// A draft edit does not touch access.
	in := same(up)
	in.Version.Vendor = "OpenAI Inc."
	up, err = e.svc.Update(e.ctx, 8, d.ID, in)
	require.NoError(t, err)
	require.Equal(t, catalog.AccessGranted, up.Access)
}

func TestVanishedAccountDoesNotBlockEdits(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o", src(1, "gpt-4o"), src(2, "gpt-4o"))
	e.acc.drop(2)
	d = e.get(d.ID)
	require.Equal(t, catalog.HealthMissing, d.Draft.Sources[1].Health)
	require.Empty(t, d.Draft.Sources[1].AccountName)
	up, err := e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: d.RowVersion, Code: "gpt-4o", Platform: "openai",
		Version: catalog.VersionInput{DisplayName: "renamed"}})
	require.NoError(t, err)
	require.Equal(t, "renamed", up.Draft.DisplayName)
	// Sending the list back unchanged is fine too; adding the vanished account anew is not.
	in := same(up)
	in.Version.Vendor = "x"
	up, err = e.svc.Update(e.ctx, 8, d.ID, in)
	require.NoError(t, err)
	up, err = e.svc.RemoveSource(e.ctx, 8, d.ID, up.RowVersion, 2)
	require.NoError(t, err)
	_, err = e.svc.AddSource(e.ctx, 8, d.ID, up.RowVersion, src(2, "gpt-4o"))
	require.ErrorIs(t, err, catalog.ErrAccountNotFound)
}

func TestAddRemoveSource(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-5")
	d, err := e.svc.AddSource(e.ctx, 8, d.ID, d.RowVersion, src(1, "gpt-5"))
	require.NoError(t, err)
	require.Len(t, d.Draft.Sources, 1)
	_, err = e.svc.AddSource(e.ctx, 8, d.ID, d.RowVersion, src(1, "gpt-5"))
	require.ErrorIs(t, err, catalog.ErrSourceExists)
	var se *catalog.SourceError
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 1, se.AccountID)
	_, err = e.svc.AddSource(e.ctx, 8, d.ID, d.RowVersion-1, src(2, "gpt-5"))
	require.ErrorIs(t, err, catalog.ErrStale)
	_, err = e.svc.AddSource(e.ctx, 8, d.ID, d.RowVersion, src(3, "gpt-5"))
	require.ErrorIs(t, err, catalog.ErrPlatformMismatch)
	_, err = e.svc.RemoveSource(e.ctx, 8, d.ID, d.RowVersion, 2)
	require.ErrorIs(t, err, catalog.ErrSourceNotFound)
	d, err = e.svc.RemoveSource(e.ctx, 8, d.ID, d.RowVersion, 1)
	require.NoError(t, err)
	require.Empty(t, d.Draft.Sources)
	_, err = e.svc.AddSource(e.ctx, 8, 999999, 1, src(1, "x"))
	require.ErrorIs(t, err, catalog.ErrModelNotFound)
}

func TestCopyOnWriteAfterPublication(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.publish(d.ID)
	d = e.get(d.ID)
	pub := d.Published
	require.NotNil(t, pub)
	require.Same(t, d.Draft, d.Published, "draft and published are one version right after publication")

	// The frozen snapshot rejects writes at the database.
	_, err := e.db.Exec(`UPDATE gatex_model_versions SET display_name = 'x' WHERE id = $1`, pub.ID)
	requirePQ(t, err, "23001")
	_, err = e.db.Exec(`DELETE FROM gatex_model_sources WHERE version_id = $1`, pub.ID)
	requirePQ(t, err, "23001")
	_, err = e.db.Exec(`INSERT INTO gatex_model_sources (version_id, account_id, upstream_model) VALUES ($1, 2, 'x')`, pub.ID)
	requirePQ(t, err, "23001")
	_, err = e.db.Exec(`DELETE FROM gatex_models WHERE id = $1`, d.ID)
	requirePQ(t, err, "23001")

	// An edit starts version 2 as a copy (sources included); version 1 stays.
	d, err = e.svc.AddSource(e.ctx, 8, d.ID, d.RowVersion, src(2, "gpt-4o"))
	require.NoError(t, err)
	require.NotEqual(t, pub.ID, d.Draft.ID)
	require.Equal(t, 2, d.Draft.No)
	require.Len(t, d.Draft.Sources, 2)
	require.Len(t, d.Published.Sources, 1)
	require.Equal(t, pub.ID, d.Published.ID)

	// A second edit stays on version 2.
	in := same(d)
	in.Version.DisplayName = "GPT-4o (new)"
	d2, err := e.svc.Update(e.ctx, 8, d.ID, in)
	require.NoError(t, err)
	require.Equal(t, d.Draft.ID, d2.Draft.ID)
	require.Equal(t, "GPT-4o", d2.Published.DisplayName)

	// The code and platform are fixed now.
	in = same(d2)
	in.Code = "gpt-4o-2"
	_, err = e.svc.Update(e.ctx, 8, d.ID, in)
	require.ErrorIs(t, err, catalog.ErrCodeLocked)
	_, err = e.db.Exec(`UPDATE gatex_models SET code = 'gpt-4o-3' WHERE id = $1`, d.ID)
	requirePQ(t, err, "23001")

	// A list row shows the published version and flags the pending draft.
	items, total, err := e.svc.List(e.ctx, catalog.ListFilter{}, catalog.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.True(t, items[0].PendingDraft)
	require.Equal(t, pub.ID, items[0].Version.ID)
}

func TestPublishedPointerMustBeFrozen(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o")
	// Pointing published_version_id at an unfrozen draft is refused.
	_, err := e.db.Exec(`UPDATE gatex_models SET published_version_id = draft_version_id, status = 'published' WHERE id = $1`, d.ID)
	requirePQ(t, err, "23001")
	var pe *pq.Error
	require.ErrorAs(t, err, &pe)
	require.Equal(t, "gatex_models_published_unfrozen", pe.Constraint)

	// Frozen first, then the pointer: accepted.
	e.publish(d.ID)
	d = e.get(d.ID)
	require.NotNil(t, d.Published)

	// Moving the pointer to a newer, unfrozen draft is refused as well.
	in := same(d)
	in.Version.DisplayName = "v2"
	d, err = e.svc.Update(e.ctx, 8, d.ID, in)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE gatex_models SET published_version_id = draft_version_id WHERE id = $1`, d.ID)
	requirePQ(t, err, "23001")
	// Other updates of the row are not affected by the check.
	_, err = e.db.Exec(`UPDATE gatex_models SET status = 'delisted' WHERE id = $1`, d.ID)
	require.NoError(t, err)
}

// TestFreezeBlocksAConcurrentSourceInsert: a source insert that runs while a
// freeze of its version is in flight waits for it and is then refused (the
// trigger reads the version FOR SHARE). Best effort: it shows the insert
// waits; without the lock it would go through at once.
func TestFreezeBlocksAConcurrentSourceInsert(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o")
	vid := d.Draft.ID

	freeze, err := e.db.Begin()
	require.NoError(t, err)
	_, err = freeze.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = $1`, vid)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := e.db.Exec(`INSERT INTO gatex_model_sources (version_id, account_id, upstream_model) VALUES ($1, 1, 'gpt-4o')`, vid)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the insert did not wait for the freeze: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, freeze.Commit())
	select {
	case err := <-done:
		requirePQ(t, err, "23001")
	case <-time.After(5 * time.Second):
		t.Fatal("the insert is still waiting after the freeze committed")
	}
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_model_sources WHERE version_id = $1`, vid).Scan(&n))
	require.Zero(t, n)

	// A frozen version cannot be unfrozen either.
	_, err = e.db.Exec(`UPDATE gatex_model_versions SET frozen_at = NULL WHERE id = $1`, vid)
	requirePQ(t, err, "23001")
}

func TestStatusAndDelete(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o")
	_, err := e.svc.Delist(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrInvalidTransition, "a draft cannot be delisted")
	_, err = e.svc.Publish(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrNotPublishable, "no source")

	// A never-published draft is deleted for good.
	require.ErrorIs(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion+1), catalog.ErrStale)
	require.NoError(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion))
	_, err = e.svc.Get(e.ctx, d.ID)
	require.ErrorIs(t, err, catalog.ErrModelNotFound)
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_model_versions`).Scan(&n))
	require.Zero(t, n)
	// ... and its code is free again.
	d = e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))

	// A publication that never completed blocks the delete until it is cancelled.
	e.up.failNext("CreateGroup", 1, errors.New("boom"))
	d, err = e.svc.Publish(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.Equal(t, catalog.PendingPublish, d.PendingAction)
	require.ErrorIs(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion), catalog.ErrNotDeletable)

	d, err = e.svc.Publish(e.ctx, 8, d.ID, d.RowVersion)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusPublished, d.Status)
	require.ErrorIs(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion), catalog.ErrNotDeletable)
	d, err = e.svc.Delist(e.ctx, 8, d.ID, d.RowVersion)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusDelisted, d.Status)
	_, err = e.svc.Delist(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrInvalidTransition)
	// Relisting is publishing again (the same frozen version: no new one).
	n0 := e.versions(d.ID)
	d, err = e.svc.Publish(e.ctx, 8, d.ID, d.RowVersion)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusPublished, d.Status)
	require.Equal(t, n0, e.versions(d.ID))

	var by sql.NullInt64
	require.NoError(t, e.db.QueryRow(`SELECT updated_by_member_id FROM gatex_models WHERE id = $1`, d.ID).Scan(&by))
	require.EqualValues(t, 8, by.Int64)
}

func TestListFilters(t *testing.T) {
	e := newEnv(t)
	a := e.create("gpt-4o", src(1, "gpt-4o"))
	e.create("gpt-5")
	_, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "claude-sonnet-5-5", Platform: "anthropic",
		Version: catalog.VersionInput{DisplayName: "Claude Sonnet", Vendor: "Anthropic"}, Sources: []catalog.SourceInput{src(3, "claude-sonnet-5-5")}})
	require.NoError(t, err)
	e.publish(a.ID)

	count := func(f catalog.ListFilter) int {
		items, total, err := e.svc.List(e.ctx, f, catalog.Page{Limit: 2})
		require.NoError(t, err)
		require.LessOrEqual(t, len(items), 2)
		return total
	}
	require.Equal(t, 3, count(catalog.ListFilter{}))
	require.Equal(t, 2, count(catalog.ListFilter{Platform: "openai"}))
	require.Equal(t, 1, count(catalog.ListFilter{Status: catalog.StatusPublished}))
	require.Equal(t, 2, count(catalog.ListFilter{Status: catalog.StatusDraft}))
	require.Equal(t, 1, count(catalog.ListFilter{Search: "sonnet"}))
	require.Equal(t, 1, count(catalog.ListFilter{Search: "ANTHROPIC"}))
	require.Equal(t, 0, count(catalog.ListFilter{Search: "%"}))
	_, _, err = e.svc.List(e.ctx, catalog.ListFilter{Status: "gone"}, catalog.Page{})
	require.ErrorIs(t, err, catalog.ErrInvalidInput)
	_, _, err = e.svc.List(e.ctx, catalog.ListFilter{Platform: "bogus"}, catalog.Page{})
	require.ErrorIs(t, err, catalog.ErrInvalidInput)

	items, _, err := e.svc.List(e.ctx, catalog.ListFilter{}, catalog.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, "gpt-4o", items[0].Code, "newest change first")
	require.Len(t, items[0].Version.Sources, 1)
	require.Equal(t, catalog.HealthHealthy, items[0].Version.Sources[0].Health)
}

func TestSearchEscapesLikeMetacharacters(t *testing.T) {
	e := newEnv(t)
	for code, name := range map[string]string{"a_b": "plain", "axb": "plain", "fast": "100% fast", "slow": "1000 slow", "back": `C:\x`} {
		_, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: code, Platform: "openai", Version: catalog.VersionInput{DisplayName: name}})
		require.NoError(t, err)
	}
	codes := func(search string) []string {
		items, _, err := e.svc.List(e.ctx, catalog.ListFilter{Search: search}, catalog.Page{Limit: 20})
		require.NoError(t, err)
		out := []string{}
		for _, it := range items {
			out = append(out, it.Code)
		}
		return out
	}
	// '_' and '%' are literal, not wildcards.
	require.Equal(t, []string{"a_b"}, codes("a_b"))
	require.Equal(t, []string{"fast"}, codes("100%"))
	require.Empty(t, codes("_x_"))
	require.Equal(t, []string{"back"}, codes(`:\`))
}

func TestCandidates(t *testing.T) {
	e := newEnv(t)
	cs, err := e.svc.Candidates(e.ctx, "openai")
	require.NoError(t, err)
	names := []string{}
	for _, c := range cs {
		names = append(names, c.Name)
	}
	// Provider API key accounts of the platform (openai-outside has no provider
	// row), shadows left out, sorted by name.
	require.Equal(t, []string{"openai-backup", "openai-main", "openai-paused"}, names)
	require.Equal(t, []catalog.CandidateModel{{Name: "gpt-4o", Upstream: "gpt-4o-2024-08-06"}, {Name: "gpt-5", Upstream: "gpt-5"}}, cs[1].Models)
	require.Equal(t, catalog.HealthError, cs[0].Health)

	cs, err = e.svc.Candidates(e.ctx, "anthropic")
	require.NoError(t, err)
	require.Len(t, cs, 1) // OAuth left out
	// One platform at a time.
	_, err = e.svc.Candidates(e.ctx, "")
	require.ErrorIs(t, err, catalog.ErrInvalidInput)
	_, err = e.svc.Candidates(e.ctx, "Bad")
	require.ErrorIs(t, err, catalog.ErrInvalidInput)
}

func TestConcurrentWritersOneWins(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.svc.Update(e.ctx, 8, d.ID, catalog.UpdateInput{RowVersion: d.RowVersion, Code: "gpt-4o", Platform: "openai",
				Version: catalog.VersionInput{DisplayName: "writer"}})
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else {
			require.ErrorIs(t, err, catalog.ErrStale)
		}
	}
	require.Equal(t, 1, ok)
	require.EqualValues(t, 2, e.get(d.ID).RowVersion)
}

func requirePQ(t *testing.T, err error, code string) {
	t.Helper()
	var pe *pq.Error
	require.ErrorAs(t, err, &pe)
	require.Equal(t, code, string(pe.Code), pe.Message)
}

// member adds an active member (in the root team) and returns its id.
func (e *env) member(email string) int64 {
	e.t.Helper()
	var team int64
	err := e.db.QueryRow(`SELECT id FROM gatex_teams WHERE kind = 'root'`).Scan(&team)
	if errors.Is(err, sql.ErrNoRows) {
		err = e.db.QueryRow(`INSERT INTO gatex_teams (id, code, name, kind, path, depth) VALUES (900, 'root', 'Root', 'root', '/900/', 0) RETURNING id`).Scan(&team)
	}
	require.NoError(e.t, err)
	// A person must belong to a live team when the transaction commits.
	tx, err := e.db.Begin()
	require.NoError(e.t, err)
	defer func() { _ = tx.Rollback() }()
	var native, person, id int64
	require.NoError(e.t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ($1, 'x') RETURNING id`, email).Scan(&native))
	require.NoError(e.t, tx.QueryRow(`INSERT INTO gatex_users (email, password_hash) VALUES ($1, 'x') RETURNING id`, email).Scan(&person))
	require.NoError(e.t, tx.QueryRow(`INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id) VALUES ($1, $2, 'team_member', $3) RETURNING id`,
		person, team, native).Scan(&id))
	require.NoError(e.t, tx.Commit())
	return id
}

func (e *env) rows(query string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.db.QueryRow(query, args...).Scan(&n))
	return n
}

// A delisted model is deleted for good: every version (the frozen ones too),
// their sources, its aliases and the member grants it kept. Its code and alias
// names are free again, and nothing upstream changes (the delist already took
// it out). A served model, or one whose delist has not reached the gateway yet
// (下架未完成), is not deleted, by the service or by the database.
func TestDeleteDelisted(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	d = e.publishOK(d.ID)
	pub := d.Published.ID
	// A draft on top of the frozen published version.
	d, err := e.svc.AddSource(e.ctx, 8, d.ID, d.RowVersion, src(2, "gpt-4o"))
	require.NoError(t, err)
	require.NotEqual(t, pub, d.Draft.ID)
	_, err = e.svc.CreateAliases(e.ctx, 8, d.ID, []string{"GPT-4o-Legacy"})
	require.NoError(t, err)
	_, err = e.db.Exec(`INSERT INTO gatex_model_grants (model_id, member_id) VALUES ($1, $2)`, d.ID, e.member("grantee@example.com"))
	require.NoError(t, err)
	d = e.get(d.ID)
	require.Equal(t, 1, d.GrantCount)
	require.ErrorIs(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion), catalog.ErrNotDeletable, "a published model is delisted first")

	// 下架未完成: the delist is recorded but did not reach the gateway.
	e.up.failNext("UpdateGroup", 1, errors.New("down"))
	d, err = e.svc.Delist(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.Equal(t, catalog.PendingDelist, d.PendingAction)
	require.ErrorIs(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion), catalog.ErrNotDeletable)
	_, err = e.db.Exec(`DELETE FROM gatex_models WHERE id = $1`, d.ID)
	requirePQ(t, err, "23001")
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	d = e.get(d.ID)
	require.Equal(t, catalog.StatusDelisted, d.Status)
	require.Empty(t, d.PendingAction)

	// A frozen version still never goes on its own.
	_, err = e.db.Exec(`DELETE FROM gatex_model_versions WHERE id = $1`, pub)
	requirePQ(t, err, "23001")

	gw := e.gateway()
	writes := e.up.writes.Load()
	require.ErrorIs(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion+1), catalog.ErrStale)
	require.NoError(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion))
	_, err = e.svc.Get(e.ctx, d.ID)
	require.ErrorIs(t, err, catalog.ErrModelNotFound)
	require.Zero(t, e.versions(d.ID))
	require.Zero(t, e.rows(`SELECT COUNT(*) FROM gatex_model_sources`))
	require.Zero(t, e.rows(`SELECT COUNT(*) FROM gatex_model_aliases WHERE model_id = $1`, d.ID))
	require.Zero(t, e.rows(`SELECT COUNT(*) FROM gatex_model_grants WHERE model_id = $1`, d.ID))
	require.Equal(t, gw.DesiredRev, e.gateway().DesiredRev, "no reconciliation is due")
	require.Equal(t, writes, e.up.writes.Load(), "nothing is written upstream")

	// The code and the alias name are free again; the new model starts empty.
	d = e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	_, err = e.svc.CreateAliases(e.ctx, 8, d.ID, []string{"GPT-4o-Legacy"})
	require.NoError(t, err)
	d = e.get(d.ID)
	require.Zero(t, d.GrantCount)
	require.Equal(t, 1, e.versions(d.ID))
}

// A draft whose first publication was cancelled holds a frozen version but was
// never published: it is deleted like any draft.
func TestDeleteDraftAfterCancelledPublication(t *testing.T) {
	e := newEnv(t)
	d := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.up.failNext("CreateGroup", 1, errors.New("boom"))
	d, err := e.svc.Publish(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	d, err = e.svc.Delist(e.ctx, 8, d.ID, d.RowVersion)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusDraft, d.Status)
	require.Empty(t, d.PendingAction)
	require.NotNil(t, d.Draft.FrozenAt)
	require.NoError(t, e.svc.Delete(e.ctx, d.ID, d.RowVersion))
	require.Zero(t, e.versions(d.ID))
}
