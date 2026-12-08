package service

import "github.com/gin-gonic/gin"

// The GateX live request tracker (internal/gatex/live) puts an
// entry on the gin context of every gateway request before the chain runs. The
// handlers' ops setters (handler/ops_error_logger.go setOpsRequestContext and
// setOpsSelectedAccount) tell it the requested model and the upstream account
// as soon as they are known, so a request that is still waiting (for a slot,
// for an account, for its first token) is attributed while it waits instead of
// only once it has finished.

// GatexLiveEntryKey is the gin key of the live entry.
const GatexLiveEntryKey = "gatex_live_entry"

// GatexLiveEntry is what the live tracker exposes to the gateway. Both methods
// are called from the request's own goroutine.
type GatexLiveEntry interface {
	NoteRequest(c *gin.Context, model string, stream bool)
	NoteAccount(accountID int64)
}

func gatexLiveEntry(c *gin.Context) GatexLiveEntry {
	if c == nil {
		return nil
	}
	v, ok := c.Get(GatexLiveEntryKey)
	if !ok {
		return nil
	}
	e, _ := v.(GatexLiveEntry)
	return e
}

// NoteGatexLiveRequest records the requested model of a gateway request.
func NoteGatexLiveRequest(c *gin.Context, model string, stream bool) {
	if e := gatexLiveEntry(c); e != nil {
		e.NoteRequest(c, model, stream)
	}
}

// NoteGatexLiveAccount records the upstream account a gateway request was sent
// to (again on every failover switch).
func NoteGatexLiveAccount(c *gin.Context, accountID int64) {
	if e := gatexLiveEntry(c); e != nil && accountID > 0 {
		e.NoteAccount(accountID)
	}
}
