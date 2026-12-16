package server

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// workspaceArg is the name of the optional tool argument that picks a workspace.
const workspaceArg = "workspace"

// channelArg is the tool argument the router reads to find the workspace.
const channelArg = "channel_id"

// wsEntry is one configured workspace as the router sees it. A workspace is
// configured before it is started: it becomes active when its provider is
// built (possibly after retries), so every field below is guarded by mu.
type wsEntry struct {
	name string
	// index is the position in the config file.
	index int
	// kind is the token type from the config, known before the workspace starts.
	kind tokenKind

	mu     sync.RWMutex
	active bool
	// err says why the workspace is not active; retrying says a background
	// retry is under way. warmErr is the last cache warm-up failure.
	err      error
	retrying bool
	warmErr  error
	// warmRetrying: the warm-up is retried; false means the error is final.
	warmRetrying bool

	// channels returns the workspace's channel cache. It must not block: a
	// cache that is not ready yet is just empty. ready reports whether the
	// caches are loaded; nil means ready.
	channels func() *provider.ChannelsCache
	// users returns the workspace's users cache, with the same rules.
	users func() *provider.UsersCache
	ready func() bool

	handlers *handlerSet
	prov     *provider.ApiProvider
	// pickers is every tool this workspace's token type supports; tools holds
	// them bound to the handlers once the workspace is active.
	pickers map[string]handlerPicker
	tools   map[string]server.ToolHandlerFunc

	team, teamID, user, userID string
}

func newEntry(name string, index int, kind tokenKind) *wsEntry {
	return &wsEntry{
		name:    name,
		index:   index,
		kind:    kind,
		pickers: map[string]handlerPicker{},
		tools:   map[string]server.ToolHandlerFunc{},
	}
}

// status is "ready", "starting" or "error: <reason>".
func (e *wsEntry) status() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.statusLocked()
}

func (e *wsEntry) statusLocked() string {
	switch {
	case !e.active && e.err != nil:
		return "error: " + e.errTextLocked()
	case !e.active:
		return "starting"
	case e.readyLocked():
		return "ready"
	case e.warmErr != nil:
		return "error: cache warm-up failed: " + e.warmErr.Error() + e.warmSuffixLocked()
	default:
		return "starting"
	}
}

func (e *wsEntry) errTextLocked() string {
	if e.retrying {
		return e.err.Error() + " (retrying in the background)"
	}
	return e.err.Error()
}

func (e *wsEntry) warmSuffixLocked() string {
	if e.warmRetrying {
		return " (retrying in the background)"
	}
	return ""
}

func (e *wsEntry) readyLocked() bool { return e.ready == nil || e.ready() }

// unavailableError returns nil when calls may be routed to the workspace.
func (e *wsEntry) unavailableError() error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	switch {
	case !e.active && e.err != nil:
		return fmt.Errorf("workspace %s is unavailable: %s", e.name, e.errTextLocked())
	case !e.active:
		return fmt.Errorf("workspace %s is unavailable: still starting", e.name)
	case e.warmErr != nil && !e.readyLocked():
		return fmt.Errorf("workspace %s is unavailable: cache warm-up failed: %v%s", e.name, e.warmErr, e.warmSuffixLocked())
	}
	return nil
}

func (e *wsEntry) isReady() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.active && e.readyLocked()
}

// hasChannel reports whether the workspace's channel cache knows the channel.
// An inactive workspace, or one with an empty cache, has nothing to match.
func (e *wsEntry) hasChannel(channel string, byID bool) bool {
	e.mu.RLock()
	channels, active := e.channels, e.active
	e.mu.RUnlock()
	if !active || channels == nil {
		return false
	}
	cache := channels()
	if cache == nil {
		return false
	}
	var found bool
	if byID {
		_, found = cache.Channels[channel]
	} else {
		_, found = cache.ChannelsInv[channel]
	}
	return found
}

// hasUser reports whether the workspace's users cache knows the user, by ID
// (U..., W...) or by handle (without the @).
func (e *wsEntry) hasUser(user string, byID bool) bool {
	e.mu.RLock()
	users, active := e.users, e.active
	e.mu.RUnlock()
	if !active || users == nil {
		return false
	}
	cache := users()
	if cache == nil {
		return false
	}
	var found bool
	if byID {
		_, found = cache.Users[user]
	} else {
		_, found = cache.UsersInv[user]
	}
	return found
}

// handler returns the workspace's handler for a tool, or nil.
func (e *wsEntry) handler(tool string) server.ToolHandlerFunc {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if !e.active {
		return nil
	}
	return e.tools[tool]
}

// addPicker records that the workspace supports the tool.
func (e *wsEntry) addPicker(tool string, pick handlerPicker) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pickers[tool] = pick
	if e.handlers != nil {
		e.tools[tool] = pick(e.handlers)
	}
}

// router picks the workspace for a tool call. The rules, in order:
//
//  1. An explicit workspace argument wins. An unknown name is an error.
//  2. A channel_id that exists in exactly one workspace picks that one. A
//     channel in several workspaces is an error. A user (a U... ID, or an
//     @handle that no workspace has as a DM or channel) is looked up in the
//     users caches the same way.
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
	if err := chosen.unavailableError(); err != nil {
		return nil, err
	}
	return chosen, nil
}

func (r *router) choose(tool string, args map[string]any) (*wsEntry, error) {
	write := IsWriteTool(tool)
	channel, _ := args[channelArg].(string)
	channel = strings.TrimSpace(channel)

	// Rule 1: explicit workspace.
	if raw, ok := args[workspaceArg]; ok && raw != nil {
		name, isString := raw.(string)
		if !isString {
			return nil, fmt.Errorf("%s must be a string, one of: %s", workspaceArg, strings.Join(r.names(), ", "))
		}
		if name != "" {
			e := r.byName(name)
			if e == nil {
				return nil, fmt.Errorf("unknown workspace %q (valid: %s)", name, strings.Join(r.names(), ", "))
			}
			if write {
				if err := r.checkChannelBelongsTo(tool, e, channel); err != nil {
					return nil, err
				}
			}
			return e, nil
		}
	}

	// Rule 2: the channel.
	kind := channelKind(channel)
	if kind == channelByUser && !startTools[tool] {
		kind = channelUnknown
	}
	if kind != channelUnknown {
		if write {
			// A workspace that is not loaded could hold the channel too, so a
			// write must not be placed by looking at the others only.
			if e := r.firstNotReady(); e != nil {
				return nil, fmt.Errorf("workspace %s is not ready (%s); pass %s explicitly", e.name, e.status(), workspaceArg)
			}
		}
		matches := r.workspacesWithChannel(channel, kind == channelByID)
		switch len(matches) {
		case 0:
		case 1:
			if startTools[tool] && kind == channelByName {
				if err := r.checkHandleCollision(matches[0], channel); err != nil {
					return nil, err
				}
			}
			return matches[0], nil
		default:
			names := make([]string, len(matches))
			for i, m := range matches {
				names[i] = m.name
			}
			return nil, fmt.Errorf("channel %s exists in %s; pass %s", channel, joinWithAnd(names), workspaceArg)
		}
		// Not a known channel or DM: it may name a person to start a DM with.
		if user, byID, ok := userForm(channel, kind); ok && startTools[tool] {
			matches := r.workspacesWithUser(user, byID)
			switch len(matches) {
			case 0:
			case 1:
				return matches[0], nil
			default:
				names := make([]string, len(matches))
				for i, m := range matches {
					names[i] = m.name
				}
				return nil, fmt.Errorf("user %s exists in %s; pass %s", channel, joinWithAnd(names), workspaceArg)
			}
		}
	}

	// Rule 3: the default, for read tools only.
	if r.defaultName != "" && !write {
		if e := r.byName(r.defaultName); e != nil {
			return e, nil
		}
	}

	// Rule 4.
	return nil, fmt.Errorf("pass %s (one of: %s)", workspaceArg, strings.Join(r.names(), ", "))
}

type channelForm int

const (
	channelUnknown channelForm = iota
	channelByID
	channelByName
	channelByUser
)

// startTools are the tools that can start a DM with a person, so only they
// may name one in channel_id. Every other tool routes as it did before.
var startTools = map[string]bool{
	ToolConversationsAddMessage: true,
	ToolFilesUpload:             true,
	ToolDraftsCreate:            true,
}

// userForm says whether a channel argument can name a person: a user ID, or
// an @handle. It returns the key for the users cache and whether it is an ID.
func userForm(channel string, kind channelForm) (user string, byID, ok bool) {
	switch {
	case kind == channelByUser:
		return channel, true, true
	case kind == channelByName && strings.HasPrefix(channel, "@"):
		return strings.TrimPrefix(channel, "@"), false, true
	}
	return "", false, false
}

// channelKind says whether a channel argument is an ID (C, D or G prefix), a
// name (#general, @user), a user ID (U or W prefix) or none of them, in which
// case nothing can be inferred.
func channelKind(channel string) channelForm {
	switch {
	case provider.UserIDRe.MatchString(channel):
		return channelByUser
	case strings.HasPrefix(channel, "#"), strings.HasPrefix(channel, "@"):
		return channelByName
	case strings.HasPrefix(channel, "C"), strings.HasPrefix(channel, "D"), strings.HasPrefix(channel, "G"):
		return channelByID
	}
	return channelUnknown
}

// firstNotReady returns the first configured workspace that is starting or in
// error, or nil when every workspace is ready.
func (r *router) firstNotReady() *wsEntry {
	for _, e := range r.entries {
		if !e.isReady() {
			return e
		}
	}
	return nil
}

// checkChannelBelongsTo is the guard for a write with an explicit workspace:
// a channel ID that is not in the chosen workspace but is in another ready
// one is most likely a mix-up, so the write is refused.
func (r *router) checkChannelBelongsTo(tool string, chosen *wsEntry, channel string) error {
	if channelKind(channel) == channelByUser {
		if !startTools[tool] {
			return nil
		}
		return r.checkUserBelongsTo(chosen, channel)
	}
	if channelKind(channel) != channelByID || chosen.hasChannel(channel, true) {
		return nil
	}
	var others []string
	for _, e := range r.entries {
		if e != chosen && e.isReady() && e.hasChannel(channel, true) {
			others = append(others, e.name)
		}
	}
	if len(others) == 0 {
		return nil
	}
	return fmt.Errorf("channel %s belongs to workspace %s, not %s; pass the matching %s", channel, joinWithAnd(others), chosen.name, workspaceArg)
}

// checkHandleCollision refuses to guess when @handle is a DM in one workspace
// and a person without a DM in another ready one: the caller may mean either.
func (r *router) checkHandleCollision(dmIn *wsEntry, channel string) error {
	if !strings.HasPrefix(channel, "@") {
		return nil
	}
	handle := strings.TrimPrefix(channel, "@")
	var others []string
	for _, e := range r.entries {
		if e != dmIn && e.isReady() && e.hasUser(handle, false) && !e.hasChannel(channel, false) {
			others = append(others, e.name)
		}
	}
	if len(others) == 0 {
		return nil
	}
	return fmt.Errorf("%s is a DM in %s and a user in %s; pass %s", channel, dmIn.name, joinWithAnd(others), workspaceArg)
}

// checkUserBelongsTo is checkChannelBelongsTo for a user ID: a user the chosen
// workspace does not know but another ready one does is most likely a mix-up.
func (r *router) checkUserBelongsTo(chosen *wsEntry, user string) error {
	if chosen.hasUser(user, true) {
		return nil
	}
	var others []string
	for _, e := range r.entries {
		if e != chosen && e.isReady() && e.hasUser(user, true) {
			others = append(others, e.name)
		}
	}
	if len(others) == 0 {
		return nil
	}
	return fmt.Errorf("user %s belongs to workspace %s, not %s; pass the matching %s", user, joinWithAnd(others), chosen.name, workspaceArg)
}

// workspacesWithUser returns the workspaces whose users cache knows the user.
func (r *router) workspacesWithUser(user string, byID bool) []*wsEntry {
	var matches []*wsEntry
	for _, e := range r.entries {
		if e.hasUser(user, byID) {
			matches = append(matches, e)
		}
	}
	return matches
}

// workspacesWithChannel returns the workspaces whose channel cache knows the
// channel, by ID or by name (#general, @user).
func (r *router) workspacesWithChannel(channel string, byID bool) []*wsEntry {
	var matches []*wsEntry
	for _, e := range r.entries {
		if e.hasChannel(channel, byID) {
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
		h := e.handler(tool)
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
