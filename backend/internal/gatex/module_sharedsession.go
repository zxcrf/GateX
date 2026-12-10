package gatex

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// memberResolver lets upstream's JWT middleware accept the sign-in shared with
// AIStack (nil when that is off).
func memberResolver(auth *authsvc.Service, m *sharedsession.Manager) servermiddleware.GatexMemberResolver {
	if m == nil {
		return nil
	}
	return func(c *gin.Context, memberID int64) (*service.User, error) {
		user, err := auth.SharedMember(c.Request.Context(), m.Access(c.Request), memberID)
		for _, refusal := range []error{authsvc.ErrSessionInvalid, authsvc.ErrMemberNotFound, authsvc.ErrPasswordChangeRequired, authsvc.ErrBackendMode} {
			if errors.Is(err, refusal) {
				return nil, servermiddleware.ErrGatexMemberRefused
			}
		}
		return user, err
	}
}
