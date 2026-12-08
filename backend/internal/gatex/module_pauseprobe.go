package gatex

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/gatex/pauseprobe"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// probeEnabled: the pause probe runs when all its collaborators are wired.
func (d ModuleDeps) probeEnabled() bool {
	return d.ProbeTester != nil && d.ProbeClearer != nil && d.ProbeAccounts != nil && d.DB != nil && d.Redis != nil
}

// startPauseProbe starts the pause probe (pauseprobe) on this replica: it tells
// the 429 fallback's pauses apart from upstream rate-limit windows from here on,
// and every ScanInterval probes the accounts whose transient pause is due. It
// belongs to the gateway and runs even when the team endpoints are unavailable.
func (m *Module) startPauseProbe() {
	if m.probeStore == nil {
		return
	}
	service.SetGatexFallback429Note(m.probeStore.NoteFallback429)
	w := pauseprobe.New(pauseprobe.Deps{Source: pauseprobe.SQLSource{DB: m.deps.DB}, Accounts: m.deps.ProbeAccounts,
		Tester: m.deps.ProbeTester, Clearer: m.deps.ProbeClearer, Store: m.probeStore, Log: m.log})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx)
	}()
	m.probeStop = func(stop context.Context) {
		cancel()
		select {
		case <-done:
		case <-stop.Done():
			m.log.Warn("gatex: the pause probe did not stop in time")
		}
		service.SetGatexFallback429Note(nil)
	}
}

func (m *Module) stopPauseProbe(ctx context.Context) {
	if m.probeStop != nil {
		m.probeStop(ctx)
	}
}
