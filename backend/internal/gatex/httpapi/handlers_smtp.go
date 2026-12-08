package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/syssettings"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// AuditActionSMTPUpdate is the audit action of PUT /admin/smtp.
const AuditActionSMTPUpdate = "gatex.smtp.update"

// ReasonSMTPInvalid: a mail server field is out of range; data.field names it.
const ReasonSMTPInvalid = "GATEX_SMTP_INVALID"

// SMTPSettings reads and writes the mail server upstream sends its e-mails
// through (*syssettings.Service). Testing it (a connection, a test e-mail) is
// upstream's POST /admin/settings/test-smtp and /send-test-email, which fall
// back to the stored values for what they are not given.
type SMTPSettings interface {
	GetSMTP(ctx context.Context) (syssettings.SMTP, error)
	SetSMTP(ctx context.Context, u syssettings.SMTPUpdate) (syssettings.SMTP, error)
}

// smtpRequest is the body of PUT /admin/smtp. Every field but the password is
// required (the page sends the whole form); password absent keeps the stored
// one, "" clears it.
type smtpRequest struct {
	Host     *string `json:"host"`
	Port     *int    `json:"port"`
	Username *string `json:"username"`
	From     *string `json:"from"`
	FromName *string `json:"from_name"`
	UseTLS   *bool   `json:"use_tls"`
	Password *string `json:"password"`
}

// getSMTP serves GET /admin/smtp: the mail server, never its password.
func (a *API) getSMTP(c *gin.Context) {
	v, err := a.d.SMTP.GetSMTP(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, v)
}

// putSMTP serves PUT /admin/smtp. The audit row comes from upstream's audit
// middleware on the /admin group, whose body redaction drops the password.
func (a *API) putSMTP(c *gin.Context) {
	var req smtpRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Host == nil || req.Port == nil || req.Username == nil || req.From == nil || req.FromName == nil || req.UseTLS == nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "host, port, username, from, from_name and use_tls are required")
		return
	}
	middleware.SetAuditAction(c, AuditActionSMTPUpdate)
	v, err := a.d.SMTP.SetSMTP(c.Request.Context(), syssettings.SMTPUpdate{
		Host: *req.Host, Port: *req.Port, Username: *req.Username, From: *req.From, FromName: *req.FromName,
		UseTLS: *req.UseTLS, Password: req.Password,
	})
	var fe *syssettings.SMTPFieldError
	if errors.As(err, &fe) {
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{Code: http.StatusBadRequest, Message: fe.Error(),
			Reason: ReasonSMTPInvalid, Data: gin.H{"field": fe.Field}})
		return
	}
	if err != nil {
		fail(c, err, nil)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: smtp settings updated", "audit", true, "action", AuditActionSMTPUpdate,
		"actor_user_id", subject.UserID, "host", v.Host, "port", v.Port, "password_changed", req.Password != nil,
		"request_id", requestID(c))
	response.Success(c, v)
}
