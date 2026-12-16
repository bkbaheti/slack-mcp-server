package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type sinkCall struct {
	kind     string // activate, error, warm
	err      error
	retrying bool
}

type fakeSink struct {
	mu          sync.Mutex
	calls       []sinkCall
	activateErr error
	active      func() bool // nil: always active
}

func (f *fakeSink) record(c sinkCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

func (f *fakeSink) ActivateWorkspace(name string, p *provider.ApiProvider) error {
	f.record(sinkCall{kind: "activate", err: f.activateErr})
	return f.activateErr
}

func (f *fakeSink) SetWorkspaceError(name string, err error, retrying bool) {
	f.record(sinkCall{kind: "error", err: err, retrying: retrying})
}

func (f *fakeSink) SetWarmupError(name string, err error, retrying bool) {
	f.record(sinkCall{kind: "warm", err: err, retrying: retrying})
}

func (f *fakeSink) WorkspaceActive(name string) bool {
	if f.active != nil {
		return f.active()
	}
	return true
}

func (f *fakeSink) kinds() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.kind)
	}
	return out
}

type harness struct {
	sv     *supervisor
	sink   *fakeSink
	sleeps []time.Duration
	builds int
	warms  int

	settledSoFar int
}

// newHarness scripts build and warm: each call pops the next result; the last
// result repeats.
func newHarness(buildResults, warmResults []error) *harness {
	h := &harness{sink: &fakeSink{}}
	pop := func(results []error, n int) error {
		if len(results) == 0 {
			return nil
		}
		if n >= len(results) {
			n = len(results) - 1
		}
		return results[n]
	}
	h.sv = &supervisor{
		sink:   h.sink,
		policy: defaultRetryPolicy,
		logger: zap.NewNop(),
		build: func(w provider.WorkspaceConfig, _ *zap.Logger) (*provider.ApiProvider, error) {
			err := pop(buildResults, h.builds)
			h.builds++
			if err != nil {
				return nil, err
			}
			return provider.NewWithClient("stdio", nil, zap.NewNop()), nil
		},
		warm: func(ctx context.Context, p *provider.ApiProvider) error {
			err := pop(warmResults, h.warms)
			h.warms++
			return err
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			h.sleeps = append(h.sleeps, d)
			return nil
		},
	}
	return h
}

func (h *harness) run(skipCache bool) (settledCalls int) {
	h.sv.run(context.Background(), provider.WorkspaceConfig{Name: "hw"}, skipCache, func() { settledCalls++ })
	return settledCalls
}

var errNetwork = errors.New("dial tcp: lookup slack.com: no such host")

func TestUnitRetryPolicyDelays(t *testing.T) {
	p := defaultRetryPolicy
	var got []time.Duration
	for i := 0; i < 10; i++ {
		got = append(got, p.delay(i))
	}
	assert.Equal(t, []time.Duration{
		2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second,
		64 * time.Second, 128 * time.Second, 256 * time.Second, 5 * time.Minute, 5 * time.Minute,
	}, got)
	assert.Equal(t, 5*time.Minute, p.delay(10000), "no overflow")
}

func TestUnitSupervisorTransientStartFailureRetriesThenBecomesReady(t *testing.T) {
	h := newHarness([]error{errNetwork, errNetwork, errNetwork, nil}, nil)
	settled := h.run(false)

	assert.Equal(t, 4, h.builds)
	assert.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}, h.sleeps)
	assert.Equal(t, []string{"error", "error", "error", "activate", "warm"}, h.sink.kinds())
	for _, c := range h.sink.calls[:3] {
		assert.True(t, c.retrying, "marked as retrying")
		assert.ErrorIs(t, c.err, errNetwork)
	}
	assert.Equal(t, 1, settled, "settled exactly once")
}

func TestUnitSupervisorPermanentErrorIsNotRetried(t *testing.T) {
	h := newHarness([]error{slack.SlackErrorResponse{Err: "invalid_auth"}}, nil)
	settled := h.run(false)

	assert.Equal(t, 1, h.builds)
	assert.Empty(t, h.sleeps, "no retry")
	require.Equal(t, []string{"error"}, h.sink.kinds())
	assert.False(t, h.sink.calls[0].retrying)
	assert.Equal(t, 1, settled)
	assert.Equal(t, 0, h.warms)
}

func TestUnitSupervisorSettlesOnFirstFailureWhileStillRetrying(t *testing.T) {
	// stdio waits for settled: it must fire after the first failed attempt,
	// not after the workspace finally comes up.
	var settledAtSecondBuild int
	var calls int
	h := newHarness([]error{errNetwork, nil}, nil)
	origBuild := h.sv.build
	h.sv.build = func(w provider.WorkspaceConfig, l *zap.Logger) (*provider.ApiProvider, error) {
		calls++
		if calls == 2 {
			settledAtSecondBuild = h.settledSoFar
		}
		return origBuild(w, l)
	}
	h.sv.run(context.Background(), provider.WorkspaceConfig{Name: "hw"}, true, func() { h.settledSoFar++ })
	assert.Equal(t, 1, settledAtSecondBuild, "already settled before the retry")
	assert.Equal(t, 1, h.settledSoFar)
}

func TestUnitSupervisorWarmupRetriesAndClearsTheError(t *testing.T) {
	errRate := slack.SlackErrorResponse{Err: "ratelimited"}
	h := newHarness(nil, []error{errRate, errRate, nil})
	settled := h.run(false)

	assert.Equal(t, 3, h.warms)
	assert.Equal(t, []time.Duration{2 * time.Second, 4 * time.Second}, h.sleeps, "same backoff policy")
	require.Equal(t, []string{"activate", "warm", "warm", "warm"}, h.sink.kinds())
	assert.Equal(t, error(errRate), h.sink.calls[1].err)
	assert.Equal(t, error(errRate), h.sink.calls[2].err)
	assert.NoError(t, h.sink.calls[3].err, "a later success clears the error")
	assert.Equal(t, 1, settled)
}

func TestUnitSupervisorNoCacheSkipsWarmup(t *testing.T) {
	h := newHarness(nil, []error{errors.New("must not be called")})
	h.run(true)
	assert.Equal(t, 0, h.warms)
	assert.Equal(t, []string{"activate"}, h.sink.kinds())
}

func TestUnitSupervisorDuplicateTeamStopsWithoutWarmup(t *testing.T) {
	h := newHarness(nil, nil)
	h.sink.activateErr = errors.New("duplicate of pro (same team)")
	settled := h.run(false)
	assert.Equal(t, 0, h.warms)
	assert.Empty(t, h.sleeps)
	assert.Equal(t, 1, settled)
}

func TestUnitSupervisorStopsWhenContextEnds(t *testing.T) {
	h := newHarness([]error{errNetwork}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	h.sv.sleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return ctx.Err()
	}
	h.sv.run(ctx, provider.WorkspaceConfig{Name: "hw"}, false, func() {})
	assert.Equal(t, 1, h.builds, "no further attempt after cancel")
}

func TestUnitDropWorkspacesListTool(t *testing.T) {
	in := []string{"channels_list", "workspaces_list", "users_search"}
	assert.Equal(t, []string{"channels_list", "users_search"}, dropWorkspacesListTool(in, true, zap.NewNop()))
	assert.Equal(t, []string{"channels_list", "users_search"}, dropWorkspacesListTool(in, false, zap.NewNop()))
	assert.Empty(t, dropWorkspacesListTool(nil, true, zap.NewNop()))
}

func TestUnitSupervisorPermanentWarmupErrorIsNotRetried(t *testing.T) {
	h := newHarness(nil, []error{slack.SlackErrorResponse{Err: "invalid_auth"}})
	settled := h.run(false)

	assert.Equal(t, 1, h.warms)
	assert.Empty(t, h.sleeps, "no retry")
	require.Equal(t, []string{"activate", "warm"}, h.sink.kinds())
	assert.False(t, h.sink.calls[1].retrying, "final error")
	assert.Equal(t, 1, settled)

	// A transient warm-up error is marked as retried.
	h = newHarness(nil, []error{errNetwork, nil})
	h.run(false)
	assert.True(t, h.sink.calls[1].retrying)
}

func TestUnitSupervisorStopsWarmupOnceDeactivated(t *testing.T) {
	h := newHarness(nil, []error{errNetwork})
	// Active for the first attempt, deactivated (duplicate team) afterwards.
	checks := 0
	h.sink.active = func() bool { checks++; return checks == 1 }
	settled := h.run(false)

	assert.Equal(t, 1, h.warms, "no attempt after deactivation")
	assert.Equal(t, 1, settled)

	// Deactivated before the first attempt: nothing runs at all.
	h = newHarness(nil, nil)
	h.sink.active = func() bool { return false }
	h.run(false)
	assert.Equal(t, 0, h.warms)
}
