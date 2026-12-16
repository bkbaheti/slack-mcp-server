package main

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/korotovsky/slack-mcp-server/pkg/server"
	"go.uber.org/zap"
)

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

			newUsersWatcher(p, &once, logger)()
			newChannelsWatcher(p, &once, logger)()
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

// startMultiWorkspace serves every workspace in the file from one server. The
// server starts at once with the tools and the workspace list taken from the
// config; each workspace is started, retried and warmed up on its own in the
// background (see supervisor). A bad config file stops startup.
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
	if noCache {
		logger.Info("Cache loading disabled via --no-cache flag",
			zap.String("context", "console"),
		)
	}

	workspaces := make([]server.Workspace, len(cfg.Workspaces))
	for i, w := range cfg.Workspaces {
		workspaces[i] = server.Workspace{Name: w.Name, Tokens: w.Tokens}
	}
	s = server.NewMultiWorkspaceMCPServer(transport, workspaces, cfg.DefaultWorkspace, logger, enabledTools)

	sv := &supervisor{
		sink:   s,
		policy: defaultRetryPolicy,
		logger: logger,
		sleep:  sleepContext,
		build: func(w provider.WorkspaceConfig, wsLogger *zap.Logger) (*provider.ApiProvider, error) {
			return provider.NewFromTokens(transport, w.Tokens, provider.Options{IgnoreCachePathEnv: true}, wsLogger)
		},
		warm: warmWorkspace,
	}

	// Each workspace counts as settled once it is ready or has failed at least
	// once, so stdio start never waits for a workspace that keeps retrying.
	var settled sync.WaitGroup
	for _, w := range cfg.Workspaces {
		settled.Add(1)
		go sv.run(context.Background(), w, noCache, settled.Done)
	}

	return s, s.WorkspacesReady, settled.Wait
}
