//go:build unit

package store

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMemberMoveUsesNoExplicitRowLocks(t *testing.T) {
	body, err := os.ReadFile("member_move.go")
	require.NoError(t, err)
	forbidden := regexp.MustCompile(`(?i)\bFOR\s+(UPDATE|SHARE|NO\s+KEY\s+UPDATE|KEY\s+SHARE)\b`)
	// Strip single-line comments so prose explaining the rule never triggers.
	comment := regexp.MustCompile(`//[^\n]*`)
	cleaned := comment.ReplaceAllString(string(body), "")
	require.Empty(t, forbidden.FindAllString(cleaned, -1),
		"store/member_move.go must not contain explicit row-lock clauses")
}
