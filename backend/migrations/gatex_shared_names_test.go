package migrations

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The tables GateX had renamed when upstream's newest migration was this one (gatex_0032_gateway_tables.sql).
const lastUpstreamBeforeRename = 252

var (
	upstreamNumber = regexp.MustCompile(`^(\d+)`)
	gatexNumber    = regexp.MustCompile(`^gatex_(\d+)`)
	sqlComment     = regexp.MustCompile(`--[^\n]*`)
	oldTableName   = regexp.MustCompile(`(?i)\b(from|join|into|update|table|exists|only|references|on|using)\s+(public\.)?"?(users|audit_logs)\b`)
)

// In a database shared with AIStack, "users" and "audit_logs" are AIStack's. A migration merged from upstream after
// the rename would alter those: it has to be added as gatex_NNNN_*.sql, with the new names.
func TestMigrationsAfterTheRenameUseTheNewNames(t *testing.T) {
	files, err := fs.Glob(FS, "*.sql")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, name := range files {
		if m := upstreamNumber.FindStringSubmatch(name); m != nil {
			n, err := strconv.Atoi(m[1])
			require.NoError(t, err)
			// Older upstream migrations run before the rename on a new database and are already applied on others.
			if n <= lastUpstreamBeforeRename {
				continue
			}
		} else if m := gatexNumber.FindStringSubmatch(name); m != nil {
			n, err := strconv.Atoi(m[1])
			require.NoError(t, err)
			// 0033 and 0034 are the ones that move GateX into AIStack's tables.
			if n <= 34 {
				continue
			}
		}
		body, err := fs.ReadFile(FS, name)
		require.NoError(t, err)
		sql := sqlComment.ReplaceAllString(string(body), "")
		require.Empty(t, strings.Join(oldTableName.FindAllString(sql, -1), "; "),
			"%s names a table that belongs to AIStack in a shared database", name)
	}
}
