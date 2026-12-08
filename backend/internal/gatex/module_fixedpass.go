package gatex

import (
	"github.com/Wei-Shaw/sub2api/internal/gatex/fixedpass"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// startFixedPassthrough installs the system account the fixed-path passthrough
// records keyless calls on (gatex/fixedpass). It is created on the first such
// call, not here: the public group exists only once a model is published.
func (m *Module) startFixedPassthrough() {
	if m.deps.Users == nil || m.deps.Admin == nil || m.Grants == nil {
		return
	}
	servermiddleware.SetGatexFixedPassthroughAccount(fixedpass.New(m.deps.Users, m.deps.Admin, func() (int64, bool) {
		id, _, known := m.Grants.PublicGroup()
		return id, known
	}))
}
