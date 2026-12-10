package service

import "sync/atomic"

// gatexSharedSession: people sign in with the cookie shared with AIStack, and
// upstream's own tokens open nothing (server/middleware/gatex_shared_session.go).
var gatexSharedSession atomic.Bool

// SetGatexSharedSession makes upstream's refresh tokens end too. Renewing them
// would keep a browser that signed in before the switch on tokens that are
// refused everywhere, instead of sending it to the sign-in page.
func SetGatexSharedSession(on bool) { gatexSharedSession.Store(on) }
