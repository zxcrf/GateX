package handler

// GateX: the public group's route check on a composite Responses WebSocket
// session (gatex_ws_route.go): the first frame's route, and the session's
// route on every later turn against the caller's names of that moment.

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestGatexWSPublicGroupRoute(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeDedicated} {
		t.Run(mode+"/served", func(t *testing.T) {
			installWSGrants(t, &wsGrantSource{group: 4201, codes: []string{"public-alias", "gpt-5.4"}})
			got := runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:  `{"type":"response.create","model":"public-alias","input":"hi"}`,
				secondPayload: `{"type":"response.create","input":"again"}`,
				group:         compositeWSGroup("public-alias"), ingressMode: mode,
				compositeResolver: compositeWSResolver(service.PlatformOpenAI, service.CompositeRouteEndpointAny, "gpt-5.4"),
			})
			require.Len(t, got.upstreamPayloads, 2)
			for _, p := range got.upstreamPayloads {
				require.Equal(t, "gpt-5.4", gjson.GetBytes(p, "model").String())
			}
		})
		t.Run(mode+"/first frame: the route names a model the caller does not hold", func(t *testing.T) {
			// The alias is one of the caller's names, its route still points at
			// a model that is not (moved, the route not rewritten yet).
			installWSGrants(t, &wsGrantSource{group: 4201, codes: []string{"public-alias"}})
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload: `{"type":"response.create","model":"public-alias"}`, group: compositeWSGroup("public-alias"), ingressMode: mode,
				compositeResolver:       compositeWSResolver(service.PlatformOpenAI, service.CompositeRouteEndpointAny, "gpt-5.4"),
				firstFrameCloseExpected: true, closeReason: `Model "public-alias" is not available for this group`,
			})
		})
		t.Run(mode+"/first frame: no explicit route", func(t *testing.T) {
			installWSGrants(t, &wsGrantSource{group: 4201, codes: []string{"gpt-5.4"}})
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload: `{"type":"response.create","model":"gpt-5.4-high"}`, group: compositeWSGroup("gpt-5.4"), ingressMode: mode,
				compositeResolver:       compositeWSResolver(service.PlatformOpenAI, service.CompositeRouteEndpointAny, "gpt-5.4"),
				firstFrameCloseExpected: true, closeReason: `Model "gpt-5.4-high" is not available for this group`,
			})
		})
		t.Run(mode+"/a later turn after the model was taken away", func(t *testing.T) {
			src := &wsGrantSource{group: 4201, codes: []string{"public-alias", "gpt-5.4"}}
			installWSGrants(t, src)
			runOpenAIResponsesWebSocketUsageLogCase(t, openAIResponsesWSUsageLogCase{
				firstPayload:  `{"type":"response.create","model":"public-alias","stream":false}`,
				secondPayload: `{"type":"response.create","model":"public-alias","stream":false}`,
				group:         compositeWSGroup("public-alias"), ingressMode: mode,
				compositeResolver: compositeWSResolver(service.PlatformOpenAI, service.CompositeRouteEndpointAny, "gpt-5.4"),
				afterFirstUpstreamRequest: func(*service.ChannelService) error {
					src.set("public-alias") // the alias stays a name of the caller's, its model does not
					return nil
				},
				secondTurnCloseExpected: true, closeReason: `Model "public-alias" is not available for this group`,
			})
		})
	}
}
