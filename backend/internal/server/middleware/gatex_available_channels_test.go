package middleware

// Tests of GatexAvailableChannels, the 可用渠道 page's view of a channel bound
// to the public group (GateX-owned file). Security re-review S-a.

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func channelNames(chs []service.AvailableChannel) map[string][]string {
	out := map[string][]string{}
	for _, ch := range chs {
		names := []string{}
		for _, m := range ch.SupportedModels {
			names = append(names, m.Name)
		}
		out[ch.Name] = names
	}
	return out
}

func supported(names ...string) []service.SupportedModel {
	out := make([]service.SupportedModel, 0, len(names))
	for _, n := range names {
		p := 0.01
		out = append(out, service.SupportedModel{Name: n, Platform: "openai", Pricing: &service.ChannelModelPricing{PerRequestPrice: &p}})
	}
	return out
}

func TestGatexAvailableChannelsShowsOnlyTheCallersProjection(t *testing.T) {
	// The public channel prices every published name: the open code and its
	// alias, and a granted code and its alias.
	channels := func() []service.AvailableChannel {
		return []service.AvailableChannel{
			{ID: 1, Name: "gatex-public", Groups: []service.AvailableGroupRef{{ID: 7, Name: "renamed-public"}},
				SupportedModels: supported("Glm5.3-Chat", "glm-5.3", "glm5-legacy", "secret-qwen")},
			{ID: 2, Name: "other", Groups: []service.AvailableGroupRef{{ID: 3, Name: "team-own"}}, SupportedModels: supported("secret-qwen", "x")},
		}
	}
	src := &fakeGrantSource{group: 7, known: true, ready: true, users: map[int64][]string{}}
	src.set(0, "glm-5.3", "glm5-legacy")
	src.set(1, "glm-5.3", "glm5-legacy")                               // a member without the grant
	src.set(2, "glm-5.3", "glm5-legacy", "secret-qwen", "Glm5.3-Chat") // the holder
	installGrantSource(t, src)

	in := channels()
	require.Equal(t, map[string][]string{"gatex-public": {"glm-5.3", "glm5-legacy"}, "other": {"secret-qwen", "x"}},
		channelNames(GatexAvailableChannels(in, 1)), "no granted name or price for a member without the grant; other channels untouched")
	require.Equal(t, channels(), in, "the input is not modified")
	got := GatexAvailableChannels(channels(), 2)
	require.Equal(t, []string{"Glm5.3-Chat", "glm-5.3", "glm5-legacy", "secret-qwen"}, channelNames(got)["gatex-public"])
	require.NotNil(t, got[0].SupportedModels[0].Pricing, "the prices of what is kept stay")

	// Nothing of the public channel: no user (the page needs one), a user with
	// nothing, a snapshot not loaded, an unknown group id, no source. Bound to
	// the public group by name too.
	require.NotContains(t, channelNames(GatexAvailableChannels(channels(), 0)), "gatex-public")
	require.NotContains(t, channelNames(GatexAvailableChannels(channels(), 99)), "gatex-public")
	src.mu.Lock()
	src.ready = false
	src.mu.Unlock()
	require.NotContains(t, channelNames(GatexAvailableChannels(channels(), 2)), "gatex-public")
	src.mu.Lock()
	src.ready, src.known = true, false
	src.mu.Unlock()
	named := []service.AvailableChannel{{ID: 9, Name: "c", Groups: []service.AvailableGroupRef{{ID: 9, Name: GatexPublicGroupName}}, SupportedModels: supported("glm-5.3")}}
	require.Empty(t, GatexAvailableChannels(named, 2))
	SetGatexModelGrantSource(nil)
	require.Empty(t, GatexAvailableChannels(named, 2))
	require.Equal(t, channelNames(channels()), channelNames(GatexAvailableChannels(channels(), 2)), "without a source only the name identifies the public group")
}
