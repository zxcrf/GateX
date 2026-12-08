//go:build gatexscan

package catalog

// A read-only scan of a real catalog for the variant conflicts the aliases
// slice tightened (correctness re-review N1): two served models whose names
// (codes and aliases) are candidate forms of each other conflict unless both
// are open, and the first reconciliation of this build drops the granted side
// of every such pair, both sides when both are granted. Run it against the
// database a deployment is about to upgrade, before deploying:
//
//	cd backend
//	GATEX_SCAN_DATABASE_URL='postgres://USER:PASSWORD@HOST:PORT/DBNAME?sslmode=disable' \
//	  go test -tags gatexscan -count=1 -run TestScanVariantConflicts -v ./internal/gatex/catalog/
//
// The database name must be in the DSN. Everything runs in one READ ONLY
// transaction (SELECT only; it works before migration gatex_0024 too, without
// aliases then). PASS: nothing would be dropped. FAIL: every conflicting pair
// and the models the reconciliation would take off the gateway are printed.

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
	// The postgres driver is registered by the package's own lib/pq import.
)

func TestScanVariantConflicts(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("GATEX_SCAN_DATABASE_URL"))
	if dsn == "" {
		t.Fatal("set GATEX_SCAN_DATABASE_URL to the catalog database (postgres://USER:PASSWORD@HOST:PORT/DBNAME?sslmode=disable)")
	}
	if u, err := url.Parse(dsn); err != nil || strings.Trim(u.Path, "/") == "" {
		t.Fatal("GATEX_SCAN_DATABASE_URL must be a postgres:// URL that names the database")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var dbname string
	if err := tx.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbname); err != nil {
		t.Fatal(err)
	}

	// The models a reconciliation serves (loadTarget): published ones not
	// being delisted, and pending publications.
	rows, err := tx.QueryContext(ctx, `SELECT id, code, access FROM gatex_models
WHERE (status = 'published' AND published_version_id IS NOT NULL AND pending_action IS DISTINCT FROM 'delist')
   OR (pending_action = 'publish' AND pending_version_id IS NOT NULL)
ORDER BY code`)
	if err != nil {
		t.Fatal(err)
	}
	var target Target
	var ids []int64
	for rows.Next() {
		var m TargetModel
		if err := rows.Scan(&m.ModelID, &m.Code, &m.Access); err != nil {
			t.Fatal(err)
		}
		target.Models = append(target.Models, m)
		ids = append(ids, m.ModelID)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		t.Fatal(err)
	}
	var aliasTable sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('gatex_model_aliases')::text`).Scan(&aliasTable); err != nil {
		t.Fatal(err)
	}
	aliasCount := 0
	if aliasTable.Valid {
		aliases, err := aliasNames(ctx, tx, ids)
		if err != nil {
			t.Fatal(err)
		}
		for i := range target.Models {
			target.Models[i].Aliases = aliases[target.Models[i].ModelID]
			aliasCount += len(target.Models[i].Aliases)
		}
	}
	t.Logf("database %s: %d served models, %d aliases (alias table present: %v)", dbname, len(target.Models), aliasCount, aliasTable.Valid)
	for _, m := range target.Models {
		t.Logf("  %-40s %-8s aliases %v", m.Code, m.Access, m.Aliases)
	}

	pairs, dropped := scanConflicts(target)
	if len(pairs) == 0 && len(dropped) == 0 {
		t.Logf("no conflicting pair: the first reconciliation drops nothing")
		return
	}
	for _, p := range pairs {
		t.Errorf("CONFLICT %s", p)
	}
	for _, d := range dropped {
		t.Errorf("WOULD BE DROPPED %s", d)
	}
}

// scanConflicts lists every conflicting pair of names (the rule of
// dropConflicts, pair by pair) and what dropConflicts takes out.
func scanConflicts(target Target) (pairs, dropped []string) {
	label := func(m TargetModel, name string) string {
		if name == m.Code {
			return fmt.Sprintf("%s (code, %s)", name, m.Access)
		}
		return fmt.Sprintf("%s (alias of %s, %s)", name, m.Code, m.Access)
	}
	for i, a := range target.Models {
		for _, b := range target.Models[i+1:] {
			if a.Access == AccessAll && b.Access == AccessAll {
				continue
			}
			for _, an := range a.Names() {
				for _, bn := range b.Names() {
					if candidateForms(an, bn) {
						pairs = append(pairs, label(a, an)+"  <->  "+label(b, bn))
					}
				}
			}
		}
	}
	_, bad := dropConflicts(target)
	for _, m := range target.Models {
		if e := bad[m.ModelID]; e != nil {
			dropped = append(dropped, fmt.Sprintf("%s (id %d): %s", m.Code, m.ModelID, PublicMessage(e)))
		}
	}
	sort.Strings(dropped)
	return pairs, dropped
}

// The scan's own check, without a database: it reports a pair and the drops.
func TestScanConflictsReportsAPair(t *testing.T) {
	pairs, dropped := scanConflicts(Target{Models: []TargetModel{
		{ModelID: 1, Code: "deepseek-v4.1-flash-1017", Access: AccessAll},
		{ModelID: 2, Code: "glm-5.3", Access: AccessGranted},
		{ModelID: 3, Code: "glm-5.3-pro", Access: AccessGranted, Aliases: []string{"GLM-5.3-thinking"}},
		{ModelID: 4, Code: "qwen3", Access: AccessAll},
		{ModelID: 5, Code: "qwen3-thinking", Access: AccessAll},
	}})
	want := []string{"glm-5.3 (code, granted)  <->  GLM-5.3-thinking (alias of glm-5.3-pro, granted)"}
	if fmt.Sprint(pairs) != fmt.Sprint(want) {
		t.Fatalf("pairs %q, want %q", pairs, want)
	}
	if len(dropped) != 2 || !strings.HasPrefix(dropped[0], "glm-5.3 (id 2): ") || !strings.HasPrefix(dropped[1], "glm-5.3-pro (id 3): ") {
		t.Fatalf("dropped %q", dropped)
	}
}
