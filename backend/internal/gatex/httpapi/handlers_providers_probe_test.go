//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/pauseprobe"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type fakeProbes struct {
	sts map[int64]pauseprobe.Status
	err error
}

func (f fakeProbes) Statuses(context.Context, []int64) (map[int64]pauseprobe.Status, error) {
	return f.sts, f.err
}

func probeProviders(ids ...int64) ([]*providers.Provider, []providerDTO) {
	ps := make([]*providers.Provider, len(ids))
	out := make([]providerDTO, len(ids))
	for i, id := range ids {
		ps[i] = &providers.Provider{Account: &service.Account{ID: id}}
	}
	return ps, out
}

func TestProviderProbeField(t *testing.T) {
	now := time.Now()
	last, next, until := now.Add(-10*time.Second), now.Add(20*time.Second), now.Add(5*time.Minute)
	stale, ended := now.Add(-time.Hour), now.Add(-time.Second)
	a := &API{d: Deps{PauseProbes: fakeProbes{sts: map[int64]pauseprobe.Status{
		1: {LastAt: &last, LastOK: false, LastReason: "API returned 529", LastModel: "m", NextAt: &next, Until: &until},
		2: {NextAt: &stale, Until: &until},                             // overdue: dropped, nothing left
		3: {LastAt: &last, LastOK: true, NextAt: &next, Until: &ended}, // its pause ended: no next
	}}}}
	ps, out := probeProviders(1, 2, 3, 4)
	a.withProbes(context.Background(), ps, out)

	p := out[0].Provider.Probe
	if p == nil || p.LastAt == nil || p.LastOK || p.LastReason != "API returned 529" || p.NextAt == nil || !p.NextAt.Equal(next) {
		t.Fatalf("account 1 probe = %+v", p)
	}
	if out[1].Provider.Probe != nil {
		t.Fatalf("account 2: an overdue plan alone must read as null, got %+v", out[1].Provider.Probe)
	}
	if p := out[2].Provider.Probe; p == nil || !p.LastOK || p.NextAt != nil {
		t.Fatalf("account 3 probe = %+v", p)
	}
	if out[3].Provider.Probe != nil {
		t.Fatal("account 4 was never probed")
	}

	raw, err := json.Marshal(out[3].Provider)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if v, ok := m["probe"]; !ok || v != nil {
		t.Fatalf("probe is %v (present %v), want an explicit null", v, ok)
	}
}

func TestProviderProbeFieldWithoutTheProbe(t *testing.T) {
	ps, out := probeProviders(1)
	(&API{}).withProbes(context.Background(), ps, out)
	(&API{d: Deps{PauseProbes: fakeProbes{err: errors.New("redis down")}}}).withProbes(context.Background(), ps, out)
	if out[0].Provider.Probe != nil {
		t.Fatal("no probe, or Redis trouble, must leave the field null")
	}
}
