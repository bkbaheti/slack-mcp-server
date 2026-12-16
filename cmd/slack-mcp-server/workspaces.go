package main

import (
	"os"
	"sync"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/korotovsky/slack-mcp-server/pkg/server"
	"go.uber.org/zap"
)

// warmupMode says how a workspace's cache warm-up treats failures.
type warmupMode struct {
	// exitOnError stops the process when a cache cannot be filled. Only the
	// single-workspace setup does this: with many workspaces one failing
	// workspace must not stop the others.
	exitOnError bool
	// demoAllowed lets the "demo" tokens in the environment skip the warm-up.
	demoAllowed bool
}

// startSingleWorkspace is the setup from the SLACK_MCP_*_TOKEN env vars. It
// fails fast on any error.
func startSingleWorkspace(transport string, noCache bool, enabledTools []string, logger *zap.Logger) (s *server.MCPServer, ready func() bool, waitReady func()) {
	p := provider.New(transport, logger)
	s = server.NewMCPServer(p, logger, enabledTools)

	if noCache {
		p.SkipCache()
		logger.Info("Cache loading disabled via --no-cache flag",
			zap.String("context", "console"),
		)
	} else {
		go func() {
			var once sync.Once

			mode := warmupMode{exitOnError: true, demoAllowed: true}
			newUsersWatcher(p, &once, logger, mode)()
			newChannelsWatcher(p, &once, logger, mode)()
		}()
	}

	ready = func() bool {
		ok, _ := p.IsReady()
		return ok
	}
	waitReady = func() {
		for !ready() {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return s, ready, waitReady
}

// startMultiWorkspace builds one provider per workspace in the file, starts
// every cache warm-up independently and concurrently, and returns one server
// for all of them. A workspace that fails to start is reported and marked
// unavailable; the others keep running. A bad config file stops startup.
func startMultiWorkspace(path, transport string, noCache bool, enabledTools []string, logger *zap.Logger) (s *server.MCPServer, ready func() bool, waitReady func()) {
	cfg, err := provider.LoadWorkspacesFile(path)
	if err != nil {
		logger.Fatal("Invalid workspaces file",
			zap.String("context", "console"),
			zap.Error(err),
		)
	}

	for _, env := range []string{"SLACK_MCP_USERS_CACHE", "SLACK_MCP_CHANNELS_CACHE"} {
		if os.Getenv(env) != "" {
			logger.Warn(env+" is ignored when "+provider.WorkspacesFileEnv+" is set; every workspace caches under its own team ID",
				zap.String("context", "console"),
			)
		}
	}

	// Authenticate every workspace concurrently: one slow or failing
	// workspace must not delay or stop the others.
	workspaces := make([]server.Workspace, len(cfg.Workspaces))
	var wg sync.WaitGroup
	for i, w := range cfg.Workspaces {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wsLogger := logger.With(zap.String("workspace", w.Name))
			p, err := provider.NewFromTokens(transport, w.Tokens, provider.Options{IgnoreCachePathEnv: true}, wsLogger)
			if err != nil {
				wsLogger.Error("Workspace is unavailable, the other workspaces keep running",
					zap.String("context", "console"),
					zap.Error(err),
				)
				workspaces[i] = server.Workspace{Name: w.Name, Err: err}
				return
			}
			workspaces[i] = server.Workspace{Name: w.Name, Provider: p}
		}()
	}
	wg.Wait()

	s = server.NewMultiWorkspaceMCPServer(transport, workspaces, cfg.DefaultWorkspace, logger, enabledTools)

	var started []*provider.ApiProvider
	warmups := sync.WaitGroup{}
	for _, w := range workspaces {
		if w.Provider == nil {
			continue
		}
		started = append(started, w.Provider)

		if noCache {
			w.Provider.SkipCache()
			continue
		}

		warmups.Add(1)
		go func() {
			defer warmups.Done()
			wsLogger := logger.With(zap.String("workspace", w.Name))
			var once sync.Once

			mode := warmupMode{}
			newUsersWatcher(w.Provider, &once, wsLogger, mode)()
			newChannelsWatcher(w.Provider, &once, wsLogger, mode)()
		}()
	}
	if noCache {
		logger.Info("Cache loading disabled via --no-cache flag",
			zap.String("context", "console"),
		)
	}

	ready = func() bool {
		for _, p := range started {
			if ok, _ := p.IsReady(); !ok {
				return false
			}
		}
		return true
	}
	// Each warm-up ends when its caches are filled or it failed, so a workspace
	// that cannot warm up does not hold stdio start forever.
	waitReady = warmups.Wait
	return s, ready, waitReady
}
