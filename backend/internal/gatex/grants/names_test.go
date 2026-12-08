package grants

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// The gateway middleware recognises the public group by this name too (a stale
// id never unprojects it): the two constants must stay one.
func TestPublicGroupNameIsTheCatalogs(t *testing.T) {
	require.Equal(t, catalog.PublicGroupName, middleware.GatexPublicGroupName)
	require.Equal(t, catalog.SubscriptionGroupName, middleware.GatexSubscriptionGroupName)
}

// The service is the middleware's source, the subscription group's too.
var (
	_ middleware.GatexModelGrantSource        = (*Service)(nil)
	_ middleware.GatexSubscriptionGroupSource = (*Service)(nil)
)
