//go:build integration

package gatex_test

// Module-level wiring of the platform job queue: enabled here, disabled by
// default for every unrelated integration suite (Options.Jobs zero value).

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
)

func TestModuleStartsAndDrainsJobs(t *testing.T) {
	e := newEnv(t, envOpts{opt: gatex.Options{Jobs: jobs.Options{
		Enabled:            true,
		WorkerEnabled:      true,
		PollOnly:           true,
		DispatcherInterval: 100 * time.Millisecond,
		FetchPollInterval:  100 * time.Millisecond,
		CompletedRetention: time.Hour,
		DiscardedRetention: time.Hour,
		CancelledRetention: time.Hour,
	}}})
	require.NotNil(t, e.module.Jobs)
	require.True(t, e.module.Jobs.Enabled())
	require.True(t, e.module.Jobs.Started())

	stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	e.module.Stop(stopCtx)
	require.False(t, e.module.Jobs.Started())
}

func TestModuleLeavesJobsDisabledByDefault(t *testing.T) {
	e := newEnv(t, envOpts{})
	require.NotNil(t, e.module.Jobs)
	require.False(t, e.module.Jobs.Enabled(), "unrelated integration suites must not start River")
	require.False(t, e.module.Jobs.Started())
}
