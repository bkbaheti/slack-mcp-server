package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"go.uber.org/zap"
)

// workspaceSink receives what happens to each workspace. The MCP server
// implements it.
type workspaceSink interface {
	ActivateWorkspace(name string, p *provider.ApiProvider) error
	SetWorkspaceError(name string, err error, retrying bool)
	SetWarmupError(name string, err error, retrying bool)
	// WorkspaceActive is false once the workspace was deactivated (duplicate team).
	WorkspaceActive(name string) bool
}

// retryPolicy is an exponential backoff: base, 2*base, 4*base ... up to max.
type retryPolicy struct {
	base, max time.Duration
}

var defaultRetryPolicy = retryPolicy{base: 2 * time.Second, max: 5 * time.Minute}

// delay returns the wait before retry number attempt (0 is the first retry).
func (p retryPolicy) delay(attempt int) time.Duration {
	d := p.base
	for i := 0; i < attempt && d < p.max; i++ {
		d *= 2
	}
	if d > p.max {
		d = p.max
	}
	return d
}

// supervisor starts one workspace and keeps trying until it is up: a
// launchd service can start before the network does, and a workspace that is
// down at start must come up later without a restart.
type supervisor struct {
	sink   workspaceSink
	policy retryPolicy
	logger *zap.Logger

	// The pieces below are injected so tests need neither Slack nor real waits.
	build func(w provider.WorkspaceConfig, logger *zap.Logger) (*provider.ApiProvider, error)
	warm  func(ctx context.Context, p *provider.ApiProvider) error
	sleep func(ctx context.Context, d time.Duration) error
}

// run starts and warms up one workspace. settled is called once: when the
// workspace is ready, or has failed at least once (whichever comes first), or
// when run returns. run returns when the workspace is warm, when it failed for
// good, or when ctx ends.
func (sv *supervisor) run(ctx context.Context, w provider.WorkspaceConfig, skipCache bool, settled func()) {
	var once sync.Once
	settle := func() { once.Do(settled) }
	defer settle()

	logger := sv.logger.With(zap.String("workspace", w.Name))

	p := sv.start(ctx, w, logger, settle)
	if p == nil {
		return
	}
	if skipCache {
		p.SkipCache()
		return
	}
	sv.warmUp(ctx, w.Name, p, logger, settle)
}

// start builds the provider, retrying while the error may go away.
func (sv *supervisor) start(ctx context.Context, w provider.WorkspaceConfig, logger *zap.Logger, settle func()) *provider.ApiProvider {
	for attempt := 0; ; attempt++ {
		p, err := sv.build(w, logger)
		if err == nil {
			if err := sv.sink.ActivateWorkspace(w.Name, p); err != nil {
				logger.Error("Workspace is unavailable",
					zap.String("context", "console"),
					zap.Error(err),
				)
				return nil
			}
			return p
		}

		transient := !provider.IsPermanentStartError(err)
		sv.sink.SetWorkspaceError(w.Name, err, transient)
		settle()

		if !transient {
			logger.Error("Workspace is unavailable and will not be retried, the other workspaces keep running",
				zap.String("context", "console"),
				zap.Error(err),
			)
			return nil
		}

		delay := sv.policy.delay(attempt)
		logger.Warn("Workspace did not start, retrying in the background",
			zap.String("context", "console"),
			zap.Duration("retry_in", delay),
			zap.Error(err),
		)
		if sv.sleep(ctx, delay) != nil {
			return nil
		}
	}
}

// warmUp fills the caches, retrying on failure, and keeps the workspace's
// warm-up error current for workspaces_list and for routed calls.
func (sv *supervisor) warmUp(ctx context.Context, name string, p *provider.ApiProvider, logger *zap.Logger, settle func()) {
	for attempt := 0; ; attempt++ {
		if !sv.sink.WorkspaceActive(name) {
			logger.Info("Workspace was deactivated, stopping its warm-up",
				zap.String("context", "console"),
			)
			return
		}

		err := sv.warm(ctx, p)
		transient := err == nil || !provider.IsPermanentStartError(err)
		sv.sink.SetWarmupError(name, err, transient)
		settle()
		if err == nil {
			logger.Info("Workspace is fully ready",
				zap.String("context", "console"),
			)
			return
		}
		if !transient {
			logger.Error("Cache warm-up failed and will not be retried, the other workspaces keep running",
				zap.String("context", "console"),
				zap.Error(err),
			)
			return
		}

		delay := sv.policy.delay(attempt)
		logger.Warn("Cache warm-up failed, retrying in the background",
			zap.String("context", "console"),
			zap.Duration("retry_in", delay),
			zap.Error(err),
		)
		if sv.sleep(ctx, delay) != nil {
			return
		}
	}
}

// warmWorkspace fills the users and channels caches. Both are attempted, so
// one failing does not hide the other.
func warmWorkspace(ctx context.Context, p *provider.ApiProvider) error {
	return errors.Join(p.RefreshUsers(ctx), p.RefreshChannels(ctx))
}

// sleepContext waits for d, or returns the context's error if it ends first.
func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
