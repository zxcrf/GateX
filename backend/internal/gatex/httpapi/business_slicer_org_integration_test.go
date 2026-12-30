//go:build integration

// The organisation and identity slicers of the operations report over HTTP
// (#201): a department pick resolves to the team's current members (SCD Type 1),
// the account and key picks are the ids themselves ("none" for the rows without
// a key), the pickers union inside themselves and intersect with each other, a
// team caller's picks outside its path match nothing at all, the export carries
// the same slice, and the facets name keys by their mask only.
package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// bizOrgEnv is a two-branch tree with one listed account per branch, one account
// with usage but no member row (the "unowned" bucket), one upstream admin with
// usage, and one key per account plus a keyless row.
type bizOrgEnv struct {
	db     *testharness.DB
	st     *store.Store
	svc    *usage.Service
	from   time.Time
	to     time.Time
	router *gin.Engine

	rootID   int64
	rootPath string
	aID      int64
	bID      int64
	aPath    string

	alice, bob, carol, admin int64 // native (gateway) user ids
	aliceMember, bobMember   *domain.Member
	keyA, keyB, keyAdmin     int64
}

func newBizOrgEnv(t *testing.T) *bizOrgEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := testharness.New(t)
	st := store.New(db.DB)
	ctx := context.Background()

	root, err := st.CreateRootTeam(ctx, "Root")
	require.NoError(t, err)
	a, err := st.CreateChildTeam(ctx, root.ID, "aic", "AI Core")
	require.NoError(t, err)
	b, err := st.CreateChildTeam(ctx, root.ID, "biz", "Business")
	require.NoError(t, err)

	var acc int64
	require.NoError(t, db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acc','anthropic','oauth') RETURNING id`).Scan(&acc))

	e := &bizOrgEnv{db: db, st: st, rootID: root.ID, rootPath: root.Path, aID: a.ID, bID: b.ID, aPath: a.Path}

	// member creates one native gateway user, its member row, and its key.
	member := func(email string, teamID int64, key string) (int64, *domain.Member, int64) {
		return e.addMember(t, email, teamID, key)
	}
	e.alice, e.aliceMember, e.keyA = member("alice@x.co", a.ID, "sk-alice-abcdefghijklmnopqrstuvwxyz")
	e.bob, e.bobMember, e.keyB = member("bob@x.co", b.ID, "sk-bob-abcdefghijklmnopqrstuvwxyz")

	// carol holds usage but no member row: the "unowned" bucket of both branches.
	require.NoError(t, db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('carol@x.co','h') RETURNING id`).Scan(&e.carol))
	// The upstream administrator: a member of branch A, invisible to a team caller.
	require.NoError(t, db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('root@x.co','h','admin') RETURNING id`).Scan(&e.admin))
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-admin-abcdefghijklmnopqrstuvwxyz','admin') RETURNING id`, e.admin).Scan(&e.keyAdmin))
	adminUser := &domain.User{Email: "root@x.co", PasswordHash: "h"}
	require.NoError(t, st.WithTx(ctx, func(ctx context.Context) error {
		if err := st.CreateUser(ctx, adminUser); err != nil {
			return err
		}
		return st.CreateMember(ctx, &domain.Member{TeamID: a.ID, GatexUserID: adminUser.ID, NativeUserID: e.admin, Role: domain.RoleTeamAdmin})
	}))

	// The rollup reads NULL api_key_id as the 0 bucket: allow it for the keyless row.
	_, err = db.Exec(`ALTER TABLE usage_logs ALTER COLUMN api_key_id DROP NOT NULL`)
	require.NoError(t, err)

	now := time.Now()
	h0 := now.UTC().Truncate(time.Hour).Add(-3 * time.Hour)
	at := h0.Add(10 * time.Minute)
	rows := []struct {
		user  int64
		key   *int64
		model string
	}{
		{e.alice, &e.keyA, "m-a"},
		{e.alice, &e.keyA, "m-b"},
		{e.bob, &e.keyB, "m-b"},
		{e.bob, &e.keyB, "m-b"},
		{e.carol, nil, "m-a"},
		{e.admin, &e.keyAdmin, "m-a"},
	}
	for _, r := range rows {
		_, err := db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  actual_cost, total_cost, duration_ms, first_token_ms, stream, created_at)
VALUES ($1,$2,$3,$4,10,1,0.5,0.5,600,100,true,$5)`, r.user, r.key, acc, r.model, at)
		require.NoError(t, err)
	}

	engine := rollup.New(db.DB, rollup.Options{Now: time.Now})
	_, err = engine.RebuildHours(ctx, h0, h0.Add(2*time.Hour))
	require.NoError(t, err)

	e.svc = usage.New(st, nil)
	e.svc.SetUsageRollupEnabled(true)
	e.from, e.to = h0, h0.Add(2*time.Hour)
	e.mount(Scope{})
	return e
}

// addMember creates one native gateway user, its member row and its key.
func (e *bizOrgEnv) addMember(t *testing.T, email string, teamID int64, key string) (int64, *domain.Member, int64) {
	t.Helper()
	ctx := context.Background()
	u := &domain.User{Email: email, PasswordHash: "h"}
	var native, keyID int64
	var m *domain.Member
	require.NoError(t, e.st.WithTx(ctx, func(ctx context.Context) error {
		if err := e.st.CreateUser(ctx, u); err != nil {
			return err
		}
		if err := e.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ($1,'h') RETURNING id`, email).Scan(&native); err != nil {
			return err
		}
		m = &domain.Member{TeamID: teamID, GatexUserID: u.ID, NativeUserID: native, Role: domain.RoleTeamMember}
		if err := e.st.CreateMember(ctx, m); err != nil {
			return err
		}
		return e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,$3) RETURNING id`, native, key, email).Scan(&keyID)
	}))
	return native, m, keyID
}

// mount rebuilds the API over the same service and routes the two scopes: the
// platform one and the team one, which reads the caller from sc.
func (e *bizOrgEnv) mount(sc Scope) {
	e.router = gin.New()
	a := mountAPI(e.svc)
	g := e.router.Group("/x")
	g.GET("/pivot", a.businessPivot)
	g.GET("/pivot/export", a.businessPivotExport)
	g.GET("/facets", a.businessFacets)

	ctx := func(c *gin.Context) {
		c.Set(string(keyScope), sc)
		c.Next()
	}
	tm := e.router.Group("/x/team", ctx)
	tm.GET("/:id/pivot", a.teamBusinessPivot)
	tm.GET("/:id/pivot/export", a.teamBusinessPivotExport)
	tm.GET("/:id/facets", a.teamBusinessFacets)
}

// mountAPI is one API instance, and so one cache, per mount.
func mountAPI(svc *usage.Service) *API { return &API{d: Deps{Usage: svc}} }

func (e *bizOrgEnv) asPlatform(t *testing.T) {
	t.Helper()
	e.mount(Scope{})
}

// asTeamAdmin mounts the team routes for an admin of branch A.
func (e *bizOrgEnv) asTeamAdmin(t *testing.T) {
	t.Helper()
	d := &domain.MemberDetail{
		Member: domain.Member{ID: e.aliceMember.ID, NativeUserID: e.alice, Role: domain.RoleTeamAdmin, TeamID: e.aID},
		Team:   domain.Team{ID: e.aID, Code: "aic", Path: e.aPath, Status: domain.StatusActive},
	}
	actor, err := teamsvc.NewMemberActor(d, domain.RoleTeamAdmin)
	require.NoError(t, err)
	e.mount(Scope{Actor: actor, Detail: d})
}

func (e *bizOrgEnv) query(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("period=custom&timezone=Asia%%2FShanghai&start_time=%s&end_time=%s",
		e.from.Format(time.RFC3339), e.to.Format(time.RFC3339))
}

// get answers one route and returns the recorder.
func (e *bizOrgEnv) get(t *testing.T, path, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path+"?"+query, nil)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *bizOrgEnv) teamPath() string { return "/x/team/" + strconv.FormatInt(e.aID, 10) }

// orgRequests is the requests of one pivot over the given slicers.
func (e *bizOrgEnv) orgRequests(t *testing.T, path, slicers string) int64 {
	t.Helper()
	return requests(t, decodeSuccess(t, e.get(t, path+"/pivot", e.query(t)+"&dims=user"+slicers)))
}

func TestBusinessOrgSlicerPicks(t *testing.T) {
	e := newBizOrgEnv(t)
	e.asPlatform(t)

	whole := e.orgRequests(t, "/x", "")
	require.EqualValues(t, 6, whole, "the window holds all six rows, admin included on the platform view")

	// A department pick resolves to its current members: alice and the admin.
	require.EqualValues(t, 3, e.orgRequests(t, "/x", "&dept_ids="+strconv.FormatInt(e.aID, 10)))
	require.EqualValues(t, 2, e.orgRequests(t, "/x", "&dept_ids="+strconv.FormatInt(e.bID, 10)))
	// Two picks union: both branches.
	require.EqualValues(t, 5, e.orgRequests(t, "/x",
		"&dept_ids="+strconv.FormatInt(e.aID, 10)+","+strconv.FormatInt(e.bID, 10)))
	// "self" is the view root's own members (none in the root team) and
	// "fallback" the usage no member row owns.
	require.EqualValues(t, 0, e.orgRequests(t, "/x", "&dept_ids=self"))
	require.EqualValues(t, 1, e.orgRequests(t, "/x", "&dept_ids=fallback"))

	// A picker intersects with another: alice is in A, bob is not.
	alice := strconv.FormatInt(e.alice, 10)
	bob := strconv.FormatInt(e.bob, 10)
	require.EqualValues(t, 2, e.orgRequests(t, "/x", "&user_ids="+alice))
	require.EqualValues(t, 0, e.orgRequests(t, "/x",
		"&dept_ids="+strconv.FormatInt(e.aID, 10)+"&user_ids="+bob))
	require.EqualValues(t, 2, e.orgRequests(t, "/x",
		"&dept_ids="+strconv.FormatInt(e.aID, 10)+"&user_ids="+alice))

	// The key picker is the id itself, "none" the rows without a key.
	require.EqualValues(t, 2, e.orgRequests(t, "/x", "&api_key_ids="+strconv.FormatInt(e.keyB, 10)))
	require.EqualValues(t, 1, e.orgRequests(t, "/x", "&api_key_ids=none"))
	require.EqualValues(t, 3, e.orgRequests(t, "/x",
		"&api_key_ids="+strconv.FormatInt(e.keyA, 10)+",none"))
}

// The department pick follows the current membership: after bob moves from B to
// A, his usage answers under A and no longer under B, with no rebuild of the
// summaries (the rollup holds usage, never membership).
func TestBusinessOrgSlicerFollowsMembershipMove(t *testing.T) {
	e := newBizOrgEnv(t)
	e.asPlatform(t)

	a := strconv.FormatInt(e.aID, 10)
	require.EqualValues(t, 3, e.orgRequests(t, "/x", "&dept_ids="+a), "A holds alice and the admin")
	b := strconv.FormatInt(e.bID, 10)
	require.EqualValues(t, 2, e.orgRequests(t, "/x", "&dept_ids="+b))

	require.NoError(t, e.st.MoveMember(context.Background(), store.MoveMemberParams{
		MemberID:           e.bobMember.ID,
		NativeUserID:       e.bob,
		FromTeamID:         e.bID,
		ToTeamID:           e.aID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamMember,
		ExpectUpdatedAt:    e.bobMember.UpdatedAt,
		NextRole:           domain.RoleTeamMember,
		NextSyntheticEmail: "aic-bob@x.co",
	}))
	e.asPlatform(t) // a fresh cache, like every scope change

	require.EqualValues(t, 5, e.orgRequests(t, "/x", "&dept_ids="+a), "A now holds alice, bob and the admin")
	require.EqualValues(t, 0, e.orgRequests(t, "/x", "&dept_ids="+b), "B holds nobody any more")
}

// A team caller's picks outside its path match nothing, exactly like an id no
// account holds: the answer never states whether the row exists.
func TestBusinessOrgSlicerTeamScopeFailClosed(t *testing.T) {
	e := newBizOrgEnv(t)
	e.asTeamAdmin(t)
	path := e.teamPath()

	// Inside the path: the branch's listed member (the admin's usage is hidden).
	require.EqualValues(t, 2, e.orgRequests(t, path, ""))
	require.EqualValues(t, 0, e.orgRequests(t, path, "&dept_ids="+strconv.FormatInt(e.bID, 10)),
		"a sibling branch is outside the caller's path")
	require.EqualValues(t, 0, e.orgRequests(t, path, "&user_ids="+strconv.FormatInt(e.bob, 10)))
	require.EqualValues(t, 0, e.orgRequests(t, path, "&api_key_ids="+strconv.FormatInt(e.keyB, 10)))

	// The upstream administrator is invisible, and indistinguishable from an
	// account that does not exist.
	hidden := e.get(t, path+"/pivot", e.query(t)+"&dims=user&user_ids="+strconv.FormatInt(e.admin, 10))
	missing := e.get(t, path+"/pivot", e.query(t)+"&dims=user&user_ids=99999999")
	require.Equal(t, http.StatusOK, hidden.Code)
	require.Equal(t, missing.Body.String(), hidden.Body.String())
	require.Zero(t, requests(t, decodeSuccess(t, hidden)))

	// The facets offer only what the caller may select.
	facets := decodeSuccess(t, e.get(t, path+"/facets", e.query(t)))
	users := facetValues(facets["users"])
	require.Equal(t, []string{strconv.FormatInt(e.alice, 10)}, users, "no sibling account, no admin")
	require.Equal(t, []string{"self"}, facetValues(facets["depts"]), "the branch's own members")
	require.Equal(t, []string{strconv.FormatInt(e.keyA, 10)}, facetValues(facets["api_keys"]))
}

// facetValues is the value column of one facet list.
func facetValues(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.(map[string]any)["value"].(string))
	}
	return out
}

// The export carries the same slice as the pivot: same rows, same request total.
func TestBusinessOrgSlicerExportMatchesPivot(t *testing.T) {
	e := newBizOrgEnv(t)
	e.asPlatform(t)

	slicers := "&dept_ids=" + strconv.FormatInt(e.aID, 10) + "&api_key_ids=" + strconv.FormatInt(e.keyA, 10)
	pivotReqs := e.orgRequests(t, "/x", slicers)

	rec := e.get(t, "/x/pivot/export", e.query(t)+"&dims=user,model"+slicers)
	require.Equal(t, http.StatusOK, rec.Code)
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	require.NoError(t, err)
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		body, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		files[f.Name] = body
	}
	var csvName string
	for name := range files {
		if name != "METRICS.md" {
			csvName = name
		}
	}
	require.NotEmpty(t, csvName)
	records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(files[csvName], []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	require.NoError(t, err)

	// The header plus exactly the branch's key rows: alice's two models.
	require.Len(t, records, 3)
	reqCol := -1
	for i, name := range records[0] {
		if name == "requests" {
			reqCol = i
			break
		}
	}
	require.GreaterOrEqual(t, reqCol, 0)
	var total int64
	for _, row := range records[1:] {
		n, err := strconv.ParseInt(row[reqCol], 10, 64)
		require.NoError(t, err)
		total += n
	}
	require.Equal(t, pivotReqs, total, "the export and the pivot carry the same slice")

	manifest := string(files["METRICS.md"])
	require.Contains(t, manifest, "dept_ids=`"+strconv.FormatInt(e.aID, 10)+"`")
	require.Contains(t, manifest, "api_key_ids=`"+strconv.FormatInt(e.keyA, 10)+"`")
}

// The facets name the window's departments, accounts and keys; a key is only
// ever its mask, and the read never touches usage_logs.
func TestBusinessOrgFacetsMaskedAndRollupOnly(t *testing.T) {
	e := newBizOrgEnv(t)
	e.asPlatform(t)

	facets := decodeSuccess(t, e.get(t, "/x/facets", e.query(t)))
	require.ElementsMatch(t, []string{strconv.FormatInt(e.aID, 10), strconv.FormatInt(e.bID, 10), "fallback"},
		facetValues(facets["depts"]))
	require.ElementsMatch(t, []string{
		strconv.FormatInt(e.alice, 10), strconv.FormatInt(e.bob, 10),
		strconv.FormatInt(e.carol, 10), strconv.FormatInt(e.admin, 10),
	}, facetValues(facets["users"]))
	require.ElementsMatch(t, []string{
		strconv.FormatInt(e.keyA, 10), strconv.FormatInt(e.keyB, 10),
		strconv.FormatInt(e.keyAdmin, 10), "none",
	}, facetValues(facets["api_keys"]))

	// The mask, never the plaintext: sk-a****wxyz.
	raw := e.get(t, "/x/facets", e.query(t)).Body.String()
	require.NotContains(t, raw, "sk-alice-abcdefghijklmnopqrstuvwxyz")
	require.Contains(t, raw, "sk-a****wxyz")

	// The truth table goes away: the same candidates answer from the summaries.
	_, err := e.db.Exec(`DELETE FROM usage_logs`)
	require.NoError(t, err)
	e.asPlatform(t)
	again := decodeSuccess(t, e.get(t, "/x/facets", e.query(t)))
	require.Equal(t, facets["users"], again["users"])
	require.Equal(t, facets["api_keys"], again["api_keys"])
	require.Equal(t, facets["depts"], again["depts"])
}

// A member of a grandchild team is offered under the direct child team the
// board shows it beneath: the facet value is that department's id, and picking
// it carries every account of the parent's subtree (#201).
func TestBusinessOrgFacetDeptOfGrandchildMember(t *testing.T) {
	e := newBizOrgEnv(t)
	ctx := context.Background()

	grand, err := e.st.CreateChildTeam(ctx, e.aID, "a1", "AI Platform")
	require.NoError(t, err)
	gina, _, keyG := e.addMember(t, "gina@x.co", grand.ID, "sk-gina-abcdefghijklmnopqrstuvwxyz")

	var acc int64
	require.NoError(t, e.db.QueryRow(`SELECT id FROM accounts LIMIT 1`).Scan(&acc))
	_, err = e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  actual_cost, total_cost, duration_ms, first_token_ms, stream, created_at)
VALUES ($1,$2,$3,'m-a',10,1,0.5,0.5,600,100,true,$4)`, gina, keyG, acc, e.from.Add(20*time.Minute))
	require.NoError(t, err)
	engine := rollup.New(e.db.DB, rollup.Options{Now: time.Now})
	_, err = engine.RebuildHours(ctx, e.from, e.to)
	require.NoError(t, err)

	e.asPlatform(t)
	facets := decodeSuccess(t, e.get(t, "/x/facets", e.query(t)))
	var value string
	for _, it := range facets["depts"].([]any) {
		o := it.(map[string]any)
		if o["label"] == "AI Core" {
			value = o["value"].(string)
		}
	}
	require.Equal(t, strconv.FormatInt(e.aID, 10), value,
		"a grandchild member is offered under the direct child team, never its own id")
	require.NotEqual(t, strconv.FormatInt(grand.ID, 10), value)
	// Picking it carries the whole parent subtree: alice, the admin and gina.
	require.EqualValues(t, 4, e.orgRequests(t, "/x", "&dept_ids="+value))
}

// The export path reads the tree for a dept slicer even when dept is not a row
// key, so the labels stay the team names.
func TestBusinessOrgSlicerDeptWithoutDeptDim(t *testing.T) {
	e := newBizOrgEnv(t)
	e.asPlatform(t)

	pivot := decodeSuccess(t, e.get(t, "/x/pivot", e.query(t)+
		"&dims=user&dept_ids="+strconv.FormatInt(e.bID, 10)))
	require.EqualValues(t, 2, requests(t, pivot))
	items := pivot["items"].([]any)
	require.Len(t, items, 1)
	require.Equal(t, "bob@x.co", items[0].(map[string]any)["email"])
	require.True(t, strings.HasSuffix(e.aPath, "/"), "the branch path is a tree path")
}
