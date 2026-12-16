package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// workspaceArg is the name of the optional tool argument that picks a workspace.
const workspaceArg = "workspace"

// channelArg is the tool argument the router reads to find the workspace.
const channelArg = "channel_id"

// wsEntry is one configured workspace as the router sees it.
type wsEntry struct {
	name string
	// err is set when the workspace failed to start. It is never routed to.
	err error

	// channels returns the workspace's channel cache. It must not block: a
	// cache that is not ready yet is just empty.
	channels func() *provider.ChannelsCache

	// tools holds this workspace's handler for each tool it supports.
	tools map[string]server.ToolHandlerFunc
}

func (e *wsEntry) unavailableError() error {
	return fmt.Errorf("workspace %s is unavailable: %v", e.name, e.err)
}

// router picks the workspace for a tool call. The rules, in order:
//
//  1. An explicit workspace argument wins. An unknown name is an error.
//  2. A channel_id that exists in exactly one workspace picks that one. A
//     channel in several workspaces is an error.
//  3. Read tools use the default workspace, if one is configured.
//  4. Otherwise the call fails and asks for the workspace.
//
// Write tools skip rule 3: they never use the default workspace.
type router struct {
	entries     []*wsEntry
	defaultName string
}

func (r *router) names() []string {
	names := make([]string, len(r.entries))
	for i, e := range r.entries {
		names[i] = e.name
	}
	return names
}

func (r *router) byName(name string) *wsEntry {
	for _, e := range r.entries {
		if e.name == name {
			return e
		}
	}
	return nil
}

// resolve returns the workspace a call to tool with args must go to.
func (r *router) resolve(tool string, args map[string]any) (*wsEntry, error) {
	chosen, err := r.choose(tool, args)
	if err != nil {
		return nil, err
	}
	if chosen.err != nil {
		return nil, chosen.unavailableError()
	}
	return chosen, nil
}

func (r *router) choose(tool string, args map[string]any) (*wsEntry, error) {
	// Rule 1: explicit workspace.
	if raw, ok := args[workspaceArg]; ok && raw != nil {
		name, isString := raw.(string)
		if !isString {
			return nil, fmt.Errorf("%s must be a string, one of: %s", workspaceArg, strings.Join(r.names(), ", "))
		}
		if name != "" {
			if e := r.byName(name); e != nil {
				return e, nil
			}
			return nil, fmt.Errorf("unknown workspace %q (valid: %s)", name, strings.Join(r.names(), ", "))
		}
	}

	// Rule 2: the channel.
	if channel, _ := args[channelArg].(string); channel != "" {
		matches := r.workspacesWithChannel(strings.TrimSpace(channel))
		switch len(matches) {
		case 0:
		case 1:
			return matches[0], nil
		default:
			names := make([]string, len(matches))
			for i, m := range matches {
				names[i] = m.name
			}
			return nil, fmt.Errorf("channel %s exists in %s; pass %s", channel, joinWithAnd(names), workspaceArg)
		}
	}

	// Rule 3: the default, for read tools only.
	if r.defaultName != "" && !IsWriteTool(tool) {
		if e := r.byName(r.defaultName); e != nil {
			return e, nil
		}
	}

	// Rule 4.
	return nil, fmt.Errorf("pass %s (one of: %s)", workspaceArg, strings.Join(r.names(), ", "))
}

// workspacesWithChannel returns the workspaces whose channel cache knows the
// channel, by ID (C, D or G prefix) or by name (#general, @user). A workspace
// that failed to start or whose cache is not ready has nothing to match.
func (r *router) workspacesWithChannel(channel string) []*wsEntry {
	var byID bool
	switch {
	case strings.HasPrefix(channel, "#"), strings.HasPrefix(channel, "@"):
		byID = false
	case strings.HasPrefix(channel, "C"), strings.HasPrefix(channel, "D"), strings.HasPrefix(channel, "G"):
		byID = true
	default:
		return nil
	}

	var matches []*wsEntry
	for _, e := range r.entries {
		if e.err != nil || e.channels == nil {
			continue
		}
		cache := e.channels()
		if cache == nil {
			continue
		}
		var found bool
		if byID {
			_, found = cache.Channels[channel]
		} else {
			_, found = cache.ChannelsInv[channel]
		}
		if found {
			matches = append(matches, e)
		}
	}
	return matches
}

// route returns the handler registered for a tool in multi-workspace mode.
func (r *router) route(tool string) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		e, err := r.resolve(tool, req.GetArguments())
		if err != nil {
			return nil, err
		}
		h := e.tools[tool]
		if h == nil {
			return nil, fmt.Errorf("tool %s is not available for workspace %s (its token type does not support it)", tool, e.name)
		}
		return h(ctx, req)
	}
}

func joinWithAnd(names []string) string {
	if len(names) <= 1 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
