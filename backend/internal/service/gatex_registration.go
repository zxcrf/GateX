package service

import "sync/atomic"

// gatexRegistrationClosed: people are created by an administrator, in a team.
// An account made by upstream's own registration belongs to no person and no
// team, so it is refused whatever the settings say (a fresh database has
// registration_enabled on).
var gatexRegistrationClosed atomic.Bool

// SetGatexRegistrationClosed closes every upstream registration path.
func SetGatexRegistrationClosed(closed bool) { gatexRegistrationClosed.Store(closed) }
