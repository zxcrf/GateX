//go:build uaaudit

package tasktag

// An audit of the client catalog against a User-Agent export, not a unit test:
//
//	psql -At -F $'\t' -c "select count(*), count(distinct user_id), coalesce(user_agent,'')
//	  from usage_logs where created_at > now()-interval '7 days' group by 3 order by 1 desc" > ua.tsv
//	GATEX_UA_TSV=ua.tsv go test -tags=uaaudit -run TestUAAudit -v ./internal/gatex/tasktag/
//
// It prints, by requests, how much traffic the catalog vouches for, how much
// it only translates (sampled), and the User-Agents it does not know.

import (
	"bufio"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestUAAudit(t *testing.T) {
	path := os.Getenv("GATEX_UA_TSV")
	if path == "" {
		t.Skip("GATEX_UA_TSV not set")
	}
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var total, verified, sampled, unknown int64
	byName := map[string]int64{}
	var unknownUAs []string
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		cols := strings.SplitN(sc.Text(), "\t", 3)
		if len(cols) != 3 {
			continue
		}
		n, _ := strconv.ParseInt(cols[0], 10, 64)
		total += n
		info, ok := LookupClient(cols[2])
		switch {
		case !ok:
			unknown += n
			unknownUAs = append(unknownUAs, cols[0]+"\t"+cols[2])
		case info.Verified:
			verified += n
			byName["✓ "+info.Name] += n
		default:
			sampled += n
			byName["? "+info.Name] += n
		}
	}
	pct := func(n int64) string { return strconv.FormatFloat(100*float64(n)/float64(total), 'f', 1, 64) + "%" }
	t.Logf("requests %d: verified %s, translated but sampled %s, unknown (sampled) %s", total, pct(verified), pct(sampled), pct(unknown))
	names := make([]string, 0, len(byName))
	for k := range byName {
		names = append(names, k)
	}
	sort.Slice(names, func(i, j int) bool { return byName[names[i]] > byName[names[j]] })
	for _, k := range names {
		t.Logf("%10d %6s  %s", byName[k], pct(byName[k]), k)
	}
	for _, u := range unknownUAs {
		t.Logf("unknown: %s", u)
	}
}
