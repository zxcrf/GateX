package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
)

type gatexReasoningIntentKey struct{}

// GatexSupportsReasoningMapping reports whether accounts on platform may store
// and apply per-upstream-model reasoning parameter mappings.
func GatexSupportsReasoningMapping(platform string) bool {
	switch platform {
	case PlatformOpenAI, PlatformAnthropic, PlatformKimi, PlatformZhipu, PlatformDeepseek, PlatformMiniMax:
		return true
	default:
		return false
	}
}

// GatexReasoningIntentFromContext reads the caller's explicit reasoning intent
// captured at ingress.
func GatexReasoningIntentFromContext(c *gin.Context) reasoning.Intent {
	if c == nil || c.Request == nil {
		return reasoning.Intent{}
	}
	if intent, ok := c.Request.Context().Value(gatexReasoningIntentKey{}).(reasoning.Intent); ok {
		return intent
	}
	return reasoning.Intent{}
}

func setGatexReasoningIntent(c *gin.Context, intent reasoning.Intent) {
	if c == nil || c.Request == nil {
		return
	}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), gatexReasoningIntentKey{}, intent))
}

// GatexNormalizeAndCaptureOpenAIReasoning runs Layer 1 alias normalization on
// an OpenAI-protocol request body (Chat Completions or Responses) and captures
// the caller's explicit reasoning intent before any group policy or fallback
// removes reasoning.effort: "none".
func GatexNormalizeAndCaptureOpenAIReasoning(c *gin.Context, body []byte) ([]byte, bool) {
	next, changed := reasoning.NormalizeOpenAIBody(body)
	setGatexReasoningIntent(c, reasoning.Parse(next, "openai"))
	return next, changed
}

// GatexCaptureMessagesReasoningIntent records explicit reasoning intent from an
// Anthropic Messages request body.
func GatexCaptureMessagesReasoningIntent(c *gin.Context, body []byte) {
	setGatexReasoningIntent(c, reasoning.Parse(body, "messages"))
}

// GatexUpdateReasoningIntentAfterPolicy updates the captured intent after a
// group reasoning-effort policy rewrites the request body. It never promotes
// an omitted or bridge-synthesized effort to explicit caller intent.
func GatexUpdateReasoningIntentAfterPolicy(c *gin.Context, body []byte, protocol string) {
	existing := GatexReasoningIntentFromContext(c)
	if !existing.Explicit {
		return
	}
	if next := reasoning.Parse(body, protocol); next.Explicit {
		setGatexReasoningIntent(c, next)
	}
}

func writeGatexReasoningMappingError(c *gin.Context, message string) {
	if c == nil || c.Writer == nil || IsResponseCommitted(c) {
		return
	}
	isMessages := c.Request != nil && c.Request.URL != nil && strings.HasPrefix(c.Request.URL.Path, "/v1/messages")
	MarkResponseCommitted(c)
	if isMessages {
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", message)
	} else if c.Writer.Written() && strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
		if _, err := fmt.Fprint(c.Writer, buildChatStreamErrorSSE("reasoning_mapping_invalid", message)); err == nil {
			c.Writer.Flush()
		}
	} else {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"type":    "invalid_request_error",
				"code":    "reasoning_mapping_invalid",
				"message": message,
			},
		})
	}
	c.Abort()
}

// gatexApplyReasoningMapping applies Layer 2 per-account, per-upstream-model
// reasoning parameter mapping right before the outbound HTTP request is built.
func gatexApplyReasoningMapping(c *gin.Context, account *Account, body []byte) ([]byte, error) {
	if c == nil || account == nil || account.Type != AccountTypeAPIKey || len(account.Extra) == 0 {
		return body, nil
	}
	if _, ok := account.Extra[reasoning.ExtraKey]; !ok {
		return body, nil
	}
	if !GatexSupportsReasoningMapping(account.Platform) {
		return body, nil
	}
	if account.Platform == PlatformOpenAI && account.IsCustomPassthroughAccount() {
		return body, nil
	}
	intent := GatexReasoningIntentFromContext(c)
	if !intent.Explicit {
		return body, nil
	}
	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if model == "" {
		return body, nil
	}
	cfg, found, err := reasoning.Read(account.Extra, model)
	if err != nil {
		msg := fmt.Sprintf("invalid reasoning mapping for model %q: %v", model, err)
		writeGatexReasoningMappingError(c, msg)
		return nil, err
	}
	if !found {
		return body, nil
	}
	out, _, err := reasoning.Apply(body, intent, cfg)
	if err != nil {
		msg := fmt.Sprintf("failed to apply reasoning mapping for model %q: %v", model, err)
		writeGatexReasoningMappingError(c, msg)
		return nil, err
	}
	return out, nil
}
