package handler

// GateX member model grants on an OpenAI Responses WebSocket session: every
// later turn re-projects the allowlist from the current snapshot (the marked
// hook line), so a revoke closes the session on its next turn.

import (
	"slices"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type wsGrantSource struct {
	mu    sync.Mutex
	group int64
	codes []string
	// keys: key id -> its model scope (the codes are narrowed to it).
	keys map[int64][]string
}

func (s *wsGrantSource) PublicGroup() (int64, string, bool) { return s.group, "gatex-public", true }

func (s *wsGrantSource) Allowlist(int64) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.codes, true
}

func (s *wsGrantSource) KeyAllowlist(_, keyID int64) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	scope, ok := s.keys[keyID]
	if !ok {
		return s.codes, true
	}
	out := []string{}
	for _, c := range s.codes {
		if slices.Contains(scope, c) {
			out = append(out, c)
		}
	}
	return out, true
}

func (s *wsGrantSource) scope(keyID int64, codes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[int64][]string{}
	}
	s.keys[keyID] = codes
}

func (s *wsGrantSource) PublicNames() ([]string, bool) { return s.Allowlist(0) }

func (s *wsGrantSource) set(codes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codes = codes
}

func installWSGrants(t *testing.T, src *wsGrantSource) {
	t.Helper()
	middleware.SetGatexModelGrantSource(src)
	t.Cleanup(func() { middleware.SetGatexModelGrantSource(nil) })
}

func TestGatexWSRevokeClosesTheNextTurn(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		t.Run(mode, func(t *testing.T) {
			src := &wsGrantSource{group: 4201, codes: []string{"gpt-5.4"}}
			installWSGrants(t, src)
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:  `{"type":"response.create","model":"gpt-5.4","stream":false}`,
				secondPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
				group:         wsAllowlistGroup(true, "gpt-5.4"),
				ingressMode:   mode,
				afterFirstUpstreamRequest: func(*service.ChannelService) error {
					src.set() // the grant is revoked while the session is open
					return nil
				},
				secondTurnCloseExpected: true,
			})
		})
	}
}

// Key 级模型限定 (#58): the session's key (1801 in the harness) is limited to
// another model while the session is open; the next turn is refused. A scope
// on some other key changes nothing.
func TestGatexWSKeyModelScopeClosesTheNextTurn(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		t.Run(mode, func(t *testing.T) {
			src := &wsGrantSource{group: 4201, codes: []string{"gpt-5.4", "gpt-5.5"}}
			installWSGrants(t, src)
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:  `{"type":"response.create","model":"gpt-5.4","stream":false}`,
				secondPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
				group:         wsAllowlistGroup(true, "gpt-5.4"),
				ingressMode:   mode,
				afterFirstUpstreamRequest: func(*service.ChannelService) error {
					src.scope(1801, "gpt-5.5")
					return nil
				},
				secondTurnCloseExpected: true,
			})
		})
	}
	t.Run("another key", func(t *testing.T) {
		src := &wsGrantSource{group: 4201, codes: []string{"gpt-5.4"}}
		installWSGrants(t, src)
		got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
			firstPayload:  `{"type":"response.create","model":"gpt-5.4","stream":false}`,
			secondPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
			group:         wsAllowlistGroup(true, "gpt-5.4"),
			afterFirstUpstreamRequest: func(*service.ChannelService) error {
				src.scope(1802, "gpt-5.5")
				return nil
			},
		})
		if len(got.clientEvents) != 2 {
			t.Fatalf("expected two completed events, got %d", len(got.clientEvents))
		}
	})
}

func TestGatexWSGrantKeepsTheSessionOpen(t *testing.T) {
	src := &wsGrantSource{group: 4201, codes: []string{"gpt-5.4"}}
	installWSGrants(t, src)
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:  `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		secondPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		group:         wsAllowlistGroup(true, "gpt-5.4"),
	})
	if len(got.clientEvents) != 2 {
		t.Fatalf("expected two completed events, got %d", len(got.clientEvents))
	}
}

func TestGatexWSOtherGroupUnaffected(t *testing.T) {
	src := &wsGrantSource{group: 99} // the session's group (4201) is not the public one
	installWSGrants(t, src)
	got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
		firstPayload:  `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		secondPayload: `{"type":"response.create","model":"gpt-5.4","stream":false}`,
		group:         wsAllowlistGroup(true, "gpt-5.4"),
	})
	if len(got.clientEvents) != 2 {
		t.Fatalf("expected two completed events, got %d", len(got.clientEvents))
	}
}

func TestGatexWSCaseMismatchClosesSession(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		t.Run("subsequent_turn_"+mode, func(t *testing.T) {
			src := &wsGrantSource{group: 4201, codes: []string{"gpt-5.4"}}
			installWSGrants(t, src)
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:            `{"type":"response.create","model":"gpt-5.4","stream":false}`,
				secondPayload:           `{"type":"response.create","model":"GPT-5.4","stream":false}`,
				group:                   wsAllowlistGroup(true, "gpt-5.4"),
				ingressMode:             mode,
				secondTurnCloseExpected: true,
			})
		})
	}

	t.Run("candidate_helper_exact_case_for_public_group", func(t *testing.T) {
		src := &wsGrantSource{group: 4201, codes: []string{"gpt-5.4"}}
		installWSGrants(t, src)

		pubGroup := wsAllowlistGroup(true, "gpt-5.4")
		if got := blockedModelAllowlistCandidate(pubGroup, []string{"GPT-5.4"}); got != "GPT-5.4" {
			t.Fatalf("expected public group to reject GPT-5.4, got %q", got)
		}
		if got := blockedModelAllowlistCandidate(pubGroup, []string{"gpt-5.4"}); got != "" {
			t.Fatalf("expected public group to allow exact gpt-5.4, got %q", got)
		}

		otherGroup := &service.Group{
			ID:             99,
			Name:           "non-public",
			ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"gpt-5.4"}},
		}
		if got := blockedModelAllowlistCandidate(otherGroup, []string{"GPT-5.4"}); got != "" {
			t.Fatalf("expected non-public group to keep case-insensitive match, got %q", got)
		}
	})
}
