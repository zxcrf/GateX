//go:build integration

// The slicers of the operations report over HTTP (#200): a model or a task
// category narrows the scan whatever the row hierarchy is, so a slice reads its
// own totals/active_users/token_share, an ancestor drill intersects with it
// instead of unioning, the export carries the same slice and states it in
// METRICS.md, and the faceted candidates come from the summaries alone.
package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// newBizSlicerEnv seeds a second model and its task labels on top of the shared
// two-hour environment, then re-derives the summaries of the same range (the
// rollup is a differential upsert, so this only adds the new rows).
func newBizSlicerEnv(t *testing.T) *bizHTTPEnv {
	t.Helper()
	e := newBizHTTPEnv(t)
	ctx := context.Background()

	var native, account, key int64
	require.NoError(t, e.db.QueryRow(`SELECT id FROM gatex_gateway_users WHERE email = 'ann-native@x.co'`).Scan(&native))
	require.NoError(t, e.db.QueryRow(`SELECT id FROM accounts WHERE name = 'acc'`).Scan(&account))
	require.NoError(t, e.db.QueryRow(`SELECT id FROM api_keys WHERE user_id = $1`, native).Scan(&key))
	for _, row := range []struct {
		requestID string
		macro     string
		in, out   int
	}{
		{"client:b1", "software", 7, 2},
		{"client:b2", "writing", 5, 1},
	} {
		at := e.from.Add(30 * time.Minute)
		_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  actual_cost, total_cost, duration_ms, first_token_ms, stream, created_at, request_id)
VALUES ($1,$2,$3,'m-b',$4,$5,0.5,0.5,600,100,true,$6,$7)`, native, key, account, row.in, row.out, at, row.requestID)
		require.NoError(t, err)
		_, err = e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro)
VALUES ($1,$2,200,$3,$4)`, row.requestID, key, at, row.macro)
		require.NoError(t, err)
	}

	engine := rollup.New(e.db.DB, rollup.Options{Now: time.Now})
	_, err := engine.RebuildHours(ctx, e.from, e.to)
	require.NoError(t, err)
	return e
}

// mountFacets rebuilds the API with a fresh cache and mounts the facets routes
// next to the platform ones, injecting the caller the real /team group resolves.
func (e *bizHTTPEnv) mountFacets(actor teamsvc.Actor) {
	e.api = &API{d: Deps{Usage: e.svc}}
	e.router = gin.New()
	g := e.router.Group("/x")
	g.GET("/summary", e.api.businessSummary)
	g.GET("/pivot", e.api.businessPivot)
	g.GET("/pivot/export", e.api.businessPivotExport)
	g.GET("/facets", e.api.businessFacets)
	scope := func(c *gin.Context) {
		c.Set(string(keyScope), Scope{Actor: actor, Platform: true})
		c.Next()
	}
	g.GET("/team/:id/facets", scope, e.api.teamBusinessFacets)
}

// rootTeam reads the id and path of the single root team of the environment.
func (e *bizHTTPEnv) rootTeam(t *testing.T) (int64, string) {
	t.Helper()
	var id int64
	var path string
	require.NoError(t, e.db.QueryRow(`SELECT id, path FROM gatex_teams WHERE parent_id IS NULL`).Scan(&id, &path))
	return id, path
}

// asRoot mounts the routes for a caller whose scope is the root team.
func (e *bizHTTPEnv) asRoot(t *testing.T) {
	t.Helper()
	_, path := e.rootTeam(t)
	e.mountFacets(teamsvc.PlatformActor(path, 0))
}

func TestBusinessSlicerNarrowsWithoutBeingADim(t *testing.T) {
	e := newBizSlicerEnv(t)
	e.asRoot(t)

	// dims=user holds no model: the slice still narrows the scan.
	pivot := decodeSuccess(t, e.get(t, "/x/pivot", e.windowQuery()+"&dims=user&models=m-b"))
	require.EqualValues(t, 2, requests(t, pivot), "the slice's own requests, not the window's 5")
	totals := pivot["totals"].(map[string]any)
	require.EqualValues(t, 1, totals["active_users"])

	items := pivot["items"].([]any)
	require.Len(t, items, 1, "one account holds the whole slice")
	require.Equal(t, float64(1), items[0].(map[string]any)["token_share"],
		"token_share is recomputed from the slice only")

	// The unsliced level still answers the whole window.
	whole := decodeSuccess(t, e.get(t, "/x/pivot", e.windowQuery()+"&dims=user"))
	require.EqualValues(t, 5, requests(t, whole))
}

func TestBusinessSlicerIntersectsWithAnAncestorDrill(t *testing.T) {
	e := newBizSlicerEnv(t)
	e.asRoot(t)
	deptID, _ := e.rootTeam(t)
	drill := "&dims=dept,model&level=1&dept_id=" + strconv.FormatInt(deptID, 10)

	// The drilled department holds both models: 5 requests in all.
	both := decodeSuccess(t, e.get(t, "/x/pivot", e.windowQuery()+drill))
	require.EqualValues(t, 5, requests(t, both))
	require.Len(t, both["items"].([]any), 2)

	// Adding the model slicer intersects (3 of m-a, 2 of m-b), never unions.
	sliced := decodeSuccess(t, e.get(t, "/x/pivot", e.windowQuery()+drill+"&models=m-b"))
	require.EqualValues(t, 2, requests(t, sliced), "the intersection of the drill and the slice")
	items := sliced["items"].([]any)
	require.Len(t, items, 1)
	require.Equal(t, "m-b", items[0].(map[string]any)["model"])
}

func TestBusinessSlicerExportCarriesTheSlice(t *testing.T) {
	e := newBizSlicerEnv(t)
	e.asRoot(t)

	rec := e.get(t, "/x/pivot/export", e.windowQuery()+"&dims=model&models=m-b&task_categories=writing")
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
	// The header plus exactly the sliced row: the 'writing' row of m-b.
	require.Len(t, records, 2)
	require.Equal(t, "model", records[0][0])
	require.Equal(t, "m-b", records[1][0])
	require.Equal(t, "1", records[1][1], "requests of the single sliced row")

	manifest := string(files["METRICS.md"])
	require.Contains(t, manifest, "- slicers: models=`m-b`; task_categories=`writing`")
}

func TestBusinessFacetsComeFromTheSummaries(t *testing.T) {
	e := newBizSlicerEnv(t)
	e.asRoot(t)

	facets := decodeSuccess(t, e.get(t, "/x/facets", e.windowQuery()))
	require.Equal(t, []any{"m-a", "m-b"}, facets["models"])
	require.Equal(t, []any{"software", "unlabelled", "writing"}, facets["task_categories"])

	teamID, _ := e.rootTeam(t)
	team := decodeSuccess(t, e.get(t, "/x/team/"+strconv.FormatInt(teamID, 10)+"/facets", e.windowQuery()))
	require.Equal(t, facets["models"], team["models"])
	require.Equal(t, facets["task_categories"], team["task_categories"])

	// The truth table goes away: the candidates are unchanged, because the read
	// never touched usage_logs.
	_, err := e.db.Exec(`DELETE FROM usage_logs`)
	require.NoError(t, err)
	e.asRoot(t) // a fresh cache, like the rollup-only test
	again := decodeSuccess(t, e.get(t, "/x/facets", e.windowQuery()))
	require.Equal(t, facets["models"], again["models"])
	require.Equal(t, facets["task_categories"], again["task_categories"])
}

func TestBusinessFacetsOutOfScopeIsNotFound(t *testing.T) {
	e := newBizSlicerEnv(t)
	teamID, _ := e.rootTeam(t)
	path := "/x/team/" + strconv.FormatInt(teamID, 10) + "/facets"

	// A caller scoped to another branch never reads this team's candidates.
	e.mountFacets(teamsvc.PlatformActor("/999999/", 0))
	require.Equal(t, http.StatusNotFound, e.get(t, path, e.windowQuery()).Code)

	// The same route answers inside the actor's path.
	e.asRoot(t)
	require.Equal(t, http.StatusOK, e.get(t, path, e.windowQuery()).Code)
}
