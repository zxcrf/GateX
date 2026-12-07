//go:build unit

package migrations

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// readGuardAttachmentDefaultMigration loads the attachment-default migration.
func readGuardAttachmentDefaultMigration(t *testing.T) string {
	t.Helper()

	content, err := FS.ReadFile("gatex_0019_guard_attachment_default.sql")
	require.NoError(t, err)

	return string(content)
}

// attachmentConfig is the shape of gatex_guard_policy.attachment_config.
type attachmentConfig struct {
	MIMEPrefixes []string `json:"mime_prefixes"`
	Extensions   []string `json:"extensions"`
	Action       string   `json:"action"`
	DataLevel    int      `json:"data_level"`
}

// jsonLiterals returns every single-quoted JSON object literal in sql, in the
// order they appear. The migration writes the same config three times (the new
// default, the new value, and the old value it matches on), so a test that only
// looked at the first one would miss a typo in the other two.
func jsonLiterals(t *testing.T, sql string) []string {
	t.Helper()

	var out []string
	rest := sql
	for {
		open := strings.Index(rest, "'{")
		if open < 0 {
			return out
		}
		rest = rest[open+1:]
		end := strings.Index(rest, "}'::jsonb")
		require.GreaterOrEqual(t, end, 0, "an unterminated JSON literal")
		out = append(out, rest[:end+1])
		rest = rest[end+1:]
	}
}

// TestMigration0019AttachmentDefaultIsMultimodalOnly pins the shape of the
// seeded attachment config. The other migration tests only match substrings, so
// a DEFAULT that is not valid JSON would pass them and fail at apply time; this
// one parses every literal.
//
// The default lists only what the model protocols accept as a binary
// passthrough — images, native PDF and audio. Office and spreadsheet formats
// are converted to text by the agent before it sends, so they arrive as prompt
// text and are the text rules' business, not the attachment matcher's.
func TestMigration0019AttachmentDefaultIsMultimodalOnly(t *testing.T) {
	sql := readGuardAttachmentDefaultMigration(t)
	literals := jsonLiterals(t, sql)
	require.Len(t, literals, 3, "the new default, the new value and the old value it matches on")

	want := attachmentConfig{
		MIMEPrefixes: []string{"image/", "application/pdf", "audio/"},
		Extensions:   []string{".pdf", ".png", ".jpg", ".jpeg", ".webp", ".wav", ".mp3"},
		Action:       "hard_filter",
		DataLevel:    5,
	}

	// The first two literals are the new config; the third is the old one the
	// UPDATE matches on, which must still describe what gatex_0017 inserted.
	for i, literal := range literals[:2] {
		var got attachmentConfig
		require.NoError(t, json.Unmarshal([]byte(literal), &got), "literal %d must be valid JSON", i)
		require.Equal(t, want, got, "literal %d", i)
	}

	var old attachmentConfig
	require.NoError(t, json.Unmarshal([]byte(literals[2]), &old))
	require.Equal(t, []string{".pdf", ".xlsx", ".xls", ".docx", ".csv", ".png", ".jpg", ".jpeg"}, old.Extensions,
		"the UPDATE must match the value gatex_0017 actually inserted, or it silently does nothing")
	require.Contains(t, old.MIMEPrefixes, "application/vnd.ms-excel")
	require.Contains(t, old.MIMEPrefixes, "application/vnd.openxmlformats-officedocument")

	// Office and spreadsheet formats must not come back: they are text by the
	// time the gateway sees them.
	for _, banned := range []string{"docx", "xlsx", ".xls", "csv", "vnd.ms-excel", "vnd.openxmlformats"} {
		require.NotContains(t, strings.ToLower(literals[0]), banned,
			"the new default must not list %q", banned)
	}
}

// TestMigration0019OnlyRewritesTheUntouchedRow: the UPDATE is guarded by the
// old value, so an administrator who already configured attachments keeps their
// config across a re-run.
func TestMigration0019OnlyRewritesTheUntouchedRow(t *testing.T) {
	sql := readGuardAttachmentDefaultMigration(t)

	require.Contains(t, sql, "ALTER TABLE gatex_guard_policy")
	require.Contains(t, sql, "ALTER COLUMN attachment_config SET DEFAULT")
	require.Contains(t, sql, "UPDATE gatex_guard_policy")
	require.Contains(t, sql, "WHERE id = 1")
	require.Contains(t, sql, "AND attachment_config = '{",
		"the UPDATE must be guarded by the previous value")
}

// TestMigration0019IsSafeForTheRunner: a plain transactional migration, no
// CONCURRENTLY, no transaction control of its own.
func TestMigration0019IsSafeForTheRunner(t *testing.T) {
	sql := readGuardAttachmentDefaultMigration(t)

	require.NotContains(t, strings.ToUpper(sql), "CONCURRENTLY")
	require.NotContains(t, strings.ToUpper(sql), "BEGIN")
	require.NotContains(t, strings.ToUpper(sql), "COMMIT")
	// It only touches the guard's own table.
	require.NotContains(t, sql, "REFERENCES")
}
