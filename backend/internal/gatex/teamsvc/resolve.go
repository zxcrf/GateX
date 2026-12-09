package teamsvc

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// MaxResolveIDs bounds one ResolveNativeUsers call.
const MaxResolveIDs = 200

// ResolvedNativeUsers is the answer of ResolveNativeUsers.
type ResolvedNativeUsers struct {
	// Resolved are the upstream rows that are GateX member rows, by upstream id.
	Resolved []store.ResolvedNativeUser
	// Unknown are the asked ids that are not member rows (upstream users GateX
	// does not manage, and ids that do not exist), in the order first asked.
	Unknown []int64
}

// ResolveNativeUsers tells the platform admin which person and team stand
// behind upstream user ids, so that upstream's own platform-wide views (usage,
// dashboard) can show them instead of the synthetic email of a member row.
//
// Platform only: the ids are not scoped, and the answer names people and teams
// anywhere in the tree. Removed members, deleted people and deleted teams are
// resolved and flagged, since their usage is still listed. The platform
// admin's own upstream row is a member row of the root team and resolves like
// any other. Duplicates are answered once. More than MaxResolveIDs ids is
// ErrInvalidInput.
func (s *Service) ResolveNativeUsers(ctx context.Context, a Actor, ids []int64) (*ResolvedNativeUsers, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	if len(ids) > MaxResolveIDs {
		return nil, fmt.Errorf("%w: at most %d ids per call", ErrInvalidInput, MaxResolveIDs)
	}
	seen := make(map[int64]bool, len(ids))
	uniq := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	rows, err := s.st.ResolveNativeUsers(ctx, uniq)
	if err != nil {
		return nil, err
	}
	out := &ResolvedNativeUsers{Resolved: rows, Unknown: []int64{}}
	if out.Resolved == nil {
		out.Resolved = []store.ResolvedNativeUser{}
	}
	found := make(map[int64]bool, len(rows))
	for _, r := range rows {
		found[r.NativeUserID] = true
	}
	for _, id := range uniq {
		if !found[id] {
			out.Unknown = append(out.Unknown, id)
		}
	}
	return out, nil
}

// MaxNativeUserSearch bounds the answer of SearchNativeUsers, and
// MaxNativeUserQuery the length of its query (characters).
const (
	MaxNativeUserSearch = 30
	MaxNativeUserQuery  = 100
)

// SearchNativeUsers finds the upstream users a platform-wide filter (调用明细,
// 错误请求) can narrow to by what the platform admin knows of a person: the
// e-mail or the display name, or the upstream address and username for users
// GateX does not manage. Each membership is its own upstream user, so a person
// in two teams is found twice, each with its team.
//
// Platform only, like ResolveNativeUsers. Surrounding spaces are ignored; an
// empty query finds nothing; a query longer than MaxNativeUserQuery characters
// is ErrInvalidInput.
func (s *Service) SearchNativeUsers(ctx context.Context, a Actor, q string) ([]store.NativeUserMatch, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) > MaxNativeUserQuery {
		return nil, fmt.Errorf("%w: the query is longer than %d characters", ErrInvalidInput, MaxNativeUserQuery)
	}
	rows, err := s.st.SearchNativeUsers(ctx, q, MaxNativeUserSearch)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []store.NativeUserMatch{}
	}
	return rows, nil
}
