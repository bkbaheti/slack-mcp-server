package server

import (
	"context"
	"errors"
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeEntry is an active, ready workspace whose channel cache holds the given
// channels: IDs as given, names with their # or @ prefix.
func fakeEntry(name string, ids []string, names []string) *wsEntry {
	cache := &provider.ChannelsCache{
		Channels:    map[string]provider.Channel{},
		ChannelsInv: map[string]string{},
	}
	for _, id := range ids {
		cache.Channels[id] = provider.Channel{ID: id}
	}
	for i, n := range names {
		cache.ChannelsInv[n] = ids[i]
	}
	e := newEntry(name, 0, tokenKind{})
	e.active = true
	e.channels = func() *provider.ChannelsCache { return cache }
	return e
}

// startingEntry is an active workspace whose caches are still loading.
func startingEntry(name string) *wsEntry {
	e := fakeEntry(name, nil, nil)
	e.ready = func() bool { return false }
	return e
}

func failedEntry(name, reason string) *wsEntry {
	e := newEntry(name, 0, tokenKind{})
	e.err = errors.New(reason)
	return e
}

// newTestRouter numbers the entries in config order.
func newTestRouter(defaultName string, entries ...*wsEntry) *router {
	for i, e := range entries {
		e.index = i
	}
	return &router{entries: entries, defaultName: defaultName}
}

func TestUnitRouterResolve(t *testing.T) {
	newRouter := func(defaultName string) *router {
		hw := fakeEntry("hw", []string{"CHW1", "CBOTH", "DHW1"}, []string{"#hw-only", "#both", "@alice"})
		pro := fakeEntry("pro", []string{"CPRO1", "CBOTH", "GPRO1"}, []string{"#pro-only", "#both"})
		return newTestRouter(defaultName, hw, pro)
	}

	const (
		readTool  = ToolConversationsHistory
		writeTool = ToolConversationsAddMessage
	)

	tests := []struct {
		name        string
		defaultName string
		tool        string
		args        map[string]any
		want        string // workspace name
		wantErr     string
	}{
		// Rule 1: explicit workspace.
		{name: "explicit workspace", tool: readTool, args: map[string]any{"workspace": "hw"}, want: "hw"},
		{name: "explicit workspace beats the channel", tool: readTool, args: map[string]any{"workspace": "hw", "channel_id": "CPRO1"}, want: "hw"},
		{name: "explicit workspace beats the default", defaultName: "pro", tool: readTool, args: map[string]any{"workspace": "hw"}, want: "hw"},
		{name: "explicit workspace on a write tool", tool: writeTool, args: map[string]any{"workspace": "pro"}, want: "pro"},
		{name: "explicit workspace resolves an ambiguous channel", tool: writeTool, args: map[string]any{"workspace": "pro", "channel_id": "CBOTH"}, want: "pro"},
		{name: "write, explicit workspace, channel in that workspace", tool: writeTool, args: map[string]any{"workspace": "hw", "channel_id": "CHW1"}, want: "hw"},
		{name: "write, explicit workspace, channel only in the other", tool: writeTool, args: map[string]any{"workspace": "hw", "channel_id": "CPRO1"}, wantErr: "channel CPRO1 belongs to workspace pro, not hw"},
		{name: "write, explicit workspace, channel in neither cache", tool: writeTool, args: map[string]any{"workspace": "hw", "channel_id": "CUNKNOWN"}, want: "hw"},
		{name: "write, explicit workspace, channel name is not checked", tool: writeTool, args: map[string]any{"workspace": "hw", "channel_id": "#pro-only"}, want: "hw"},
		{name: "unknown workspace lists the valid names", tool: readTool, args: map[string]any{"workspace": "nope"}, wantErr: `unknown workspace "nope" (valid: hw, pro)`},
		{name: "workspace of the wrong type", tool: readTool, args: map[string]any{"workspace": 7}, wantErr: "must be a string"},
		{name: "empty workspace is the same as none", defaultName: "pro", tool: readTool, args: map[string]any{"workspace": ""}, want: "pro"},
		{name: "null workspace is the same as none", defaultName: "pro", tool: readTool, args: map[string]any{"workspace": nil}, want: "pro"},

		// Rule 2: channel ID.
		{name: "C ID in one workspace", tool: writeTool, args: map[string]any{"channel_id": "CHW1"}, want: "hw"},
		{name: "C ID in the other workspace", tool: writeTool, args: map[string]any{"channel_id": "CPRO1"}, want: "pro"},
		{name: "D ID", tool: writeTool, args: map[string]any{"channel_id": "DHW1"}, want: "hw"},
		{name: "G ID", tool: writeTool, args: map[string]any{"channel_id": "GPRO1"}, want: "pro"},
		{name: "ambiguous ID", tool: readTool, args: map[string]any{"channel_id": "CBOTH"}, wantErr: "channel CBOTH exists in hw and pro; pass workspace"},
		{name: "ambiguous ID ignores the default", defaultName: "pro", tool: readTool, args: map[string]any{"channel_id": "CBOTH"}, wantErr: "exists in hw and pro; pass workspace"},
		{name: "ID with surrounding spaces", tool: writeTool, args: map[string]any{"channel_id": " CHW1 "}, want: "hw"},

		// Rule 2: channel name.
		{name: "channel name in one workspace", tool: writeTool, args: map[string]any{"channel_id": "#pro-only"}, want: "pro"},
		{name: "user name in one workspace", tool: writeTool, args: map[string]any{"channel_id": "@alice"}, want: "hw"},
		{name: "ambiguous name", tool: writeTool, args: map[string]any{"channel_id": "#both"}, wantErr: "channel #both exists in hw and pro; pass workspace"},

		// Rule 3: default workspace, read tools only.
		{name: "read tool uses the default", defaultName: "pro", tool: readTool, args: map[string]any{}, want: "pro"},
		{name: "read tool, channel in no cache, uses the default", defaultName: "hw", tool: readTool, args: map[string]any{"channel_id": "CUNKNOWN"}, want: "hw"},
		{name: "read tool, channel name in no cache, uses the default", defaultName: "hw", tool: readTool, args: map[string]any{"channel_id": "#unknown"}, want: "hw"},
		{name: "read tool, channel match beats the default", defaultName: "hw", tool: readTool, args: map[string]any{"channel_id": "CPRO1"}, want: "pro"},
		{name: "write tool ignores the default", defaultName: "pro", tool: writeTool, args: map[string]any{}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "write tool, channel in no cache, ignores the default", defaultName: "pro", tool: writeTool, args: map[string]any{"channel_id": "CUNKNOWN"}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "write tool, channel name in no cache, ignores the default", defaultName: "pro", tool: writeTool, args: map[string]any{"channel_id": "#unknown"}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "usergroups write tool ignores the default", defaultName: "pro", tool: ToolUsergroupsUpdate, args: map[string]any{}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "saved write tool ignores the default", defaultName: "pro", tool: ToolSavedClearCompleted, args: map[string]any{}, wantErr: "pass workspace (one of: hw, pro)"},

		// Rule 4.
		{name: "no workspace, no default", tool: readTool, args: map[string]any{}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "no channel match, no default", tool: readTool, args: map[string]any{"channel_id": "CUNKNOWN"}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "not an ID and not a name", tool: readTool, args: map[string]any{"channel_id": "general"}, wantErr: "pass workspace (one of: hw, pro)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newRouter(tt.defaultName).resolve(tt.tool, tt.args)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.name)
		})
	}
}

func TestUnitRouterUnavailableWorkspace(t *testing.T) {
	newRouter := func(defaultName string) *router {
		return newTestRouter(defaultName, failedEntry("hw", "invalid_auth"), fakeEntry("pro", []string{"CPRO1"}, []string{"#pro-only"}))
	}

	t.Run("explicit workspace that failed", func(t *testing.T) {
		_, err := newRouter("").resolve(ToolConversationsHistory, map[string]any{"workspace": "hw"})
		require.EqualError(t, err, "workspace hw is unavailable: invalid_auth")
	})

	t.Run("default workspace that failed", func(t *testing.T) {
		_, err := newRouter("hw").resolve(ToolConversationsHistory, map[string]any{})
		require.EqualError(t, err, "workspace hw is unavailable: invalid_auth")
	})

	t.Run("a read still infers the workspace from the ready ones", func(t *testing.T) {
		got, err := newRouter("").resolve(ToolConversationsHistory, map[string]any{"channel_id": "CPRO1"})
		require.NoError(t, err)
		assert.Equal(t, "pro", got.name)
	})

	t.Run("a write is not placed by inference while a workspace failed", func(t *testing.T) {
		_, err := newRouter("").resolve(ToolConversationsAddMessage, map[string]any{"channel_id": "CPRO1"})
		require.EqualError(t, err, "workspace hw is not ready (error: invalid_auth); pass workspace explicitly")
	})

	t.Run("a write with an explicit workspace works", func(t *testing.T) {
		got, err := newRouter("").resolve(ToolConversationsAddMessage, map[string]any{"workspace": "pro", "channel_id": "CPRO1"})
		require.NoError(t, err)
		assert.Equal(t, "pro", got.name)
	})

	t.Run("the failed workspace is listed among the valid names", func(t *testing.T) {
		_, err := newRouter("").resolve(ToolConversationsHistory, map[string]any{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "one of: hw, pro")
	})

	t.Run("a workspace that is retrying says so", func(t *testing.T) {
		hw := failedEntry("hw", "dial tcp: no such host")
		hw.retrying = true
		_, err := newTestRouter("", hw).resolve(ToolConversationsHistory, map[string]any{"workspace": "hw"})
		require.EqualError(t, err, "workspace hw is unavailable: dial tcp: no such host (retrying in the background)")
	})

	t.Run("a workspace that has not started yet", func(t *testing.T) {
		hw := newEntry("hw", 0, tokenKind{})
		_, err := newTestRouter("", hw).resolve(ToolConversationsHistory, map[string]any{"workspace": "hw"})
		require.EqualError(t, err, "workspace hw is unavailable: still starting")
	})
}

func TestUnitRouterWriteNeedsEveryWorkspaceReadyToInfer(t *testing.T) {
	newRouter := func() *router {
		return newTestRouter("", startingEntry("hw"), fakeEntry("pro", []string{"CPRO1", "CSHARED"}, []string{"#general"}))
	}

	// The name and the ID are both refused: hw is still loading, and could
	// hold #general (or the shared channel ID) too.
	for _, channel := range []string{"#general", "CPRO1", "CSHARED"} {
		_, err := newRouter().resolve(ToolConversationsAddMessage, map[string]any{"channel_id": channel})
		require.EqualError(t, err, "workspace hw is not ready (starting); pass workspace explicitly", channel)
	}

	// Reads keep inferring from the ready workspaces.
	for _, channel := range []string{"#general", "CPRO1"} {
		got, err := newRouter().resolve(ToolConversationsHistory, map[string]any{"channel_id": channel})
		require.NoError(t, err, channel)
		assert.Equal(t, "pro", got.name)
	}

	// An explicit workspace needs no inference.
	got, err := newRouter().resolve(ToolConversationsAddMessage, map[string]any{"workspace": "pro", "channel_id": "#general"})
	require.NoError(t, err)
	assert.Equal(t, "pro", got.name)

	// A cache that returns nothing is no match, for a read.
	nilCache := fakeEntry("hw", nil, nil)
	nilCache.channels = func() *provider.ChannelsCache { return nil }
	got, err = newTestRouter("", nilCache, fakeEntry("pro", []string{"CPRO1"}, []string{"#pro-only"})).
		resolve(ToolConversationsHistory, map[string]any{"channel_id": "#pro-only"})
	require.NoError(t, err)
	assert.Equal(t, "pro", got.name)
}

func TestUnitRouterWarmupFailureShowsAsError(t *testing.T) {
	hw := startingEntry("hw")
	hw.warmErr, hw.warmRetrying = errors.New("ratelimited"), true
	r := newTestRouter("hw", hw)

	assert.Equal(t, "error: cache warm-up failed: ratelimited (retrying in the background)", hw.status())

	_, err := r.resolve(ToolConversationsHistory, map[string]any{})
	require.EqualError(t, err, "workspace hw is unavailable: cache warm-up failed: ratelimited (retrying in the background)")

	_, err = newTestRouter("", hw, fakeEntry("pro", []string{"CPRO1"}, nil)).resolve(ToolConversationsAddMessage, map[string]any{"channel_id": "CPRO1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workspace hw is not ready (error: cache warm-up failed")

	// A later success clears it.
	hw.warmErr = nil
	hw.ready = nil
	assert.Equal(t, "ready", hw.status())
	_, err = r.resolve(ToolConversationsHistory, map[string]any{})
	require.NoError(t, err)

	// A warm-up error with a usable (stale) cache does not make it unavailable.
	hw.warmErr = errors.New("ratelimited")
	assert.Equal(t, "ready", hw.status())
}

func TestUnitRouterRouteCallsTheChosenWorkspace(t *testing.T) {
	var calledOn string
	handlerFor := func(name string) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calledOn = name
			return mcp.NewToolResultText("ok from " + name), nil
		}
	}

	hw := fakeEntry("hw", []string{"CHW1"}, []string{"#hw-only"})
	pro := fakeEntry("pro", []string{"CPRO1"}, []string{"#pro-only"})
	hw.tools = map[string]server.ToolHandlerFunc{ToolConversationsAddMessage: handlerFor("hw"), ToolConversationsHistory: handlerFor("hw")}
	pro.tools = map[string]server.ToolHandlerFunc{ToolConversationsAddMessage: handlerFor("pro")}
	r := newTestRouter("pro", hw, pro)

	call := func(tool string, args map[string]any) (*mcp.CallToolResult, error) {
		var req mcp.CallToolRequest
		req.Params.Name = tool
		req.Params.Arguments = args
		return r.route(tool)(context.Background(), req)
	}

	_, err := call(ToolConversationsAddMessage, map[string]any{"channel_id": "CHW1", "text": "hi"})
	require.NoError(t, err)
	assert.Equal(t, "hw", calledOn)

	_, err = call(ToolConversationsAddMessage, map[string]any{"workspace": "pro", "text": "hi"})
	require.NoError(t, err)
	assert.Equal(t, "pro", calledOn, "explicit workspace wins")

	// A write with no way to tell the workspace is refused and calls nothing.
	calledOn = ""
	_, err = call(ToolConversationsAddMessage, map[string]any{"channel_id": "CUNKNOWN", "text": "hi"})
	require.Error(t, err)
	assert.Equal(t, "", calledOn)

	// The default workspace does not support this tool (token type): clear error.
	_, err = call(ToolConversationsHistory, map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not available for workspace pro")
	assert.Equal(t, "", calledOn)
}

func TestUnitWriteToolsList(t *testing.T) {
	for _, name := range []string{
		ToolConversationsAddMessage, ToolConversationsUpdateMessage, ToolConversationsDeleteMessage, ToolFilesUpload, ToolReactionsAdd, ToolReactionsRemove, ToolConversationsMark,
		ToolConversationsJoin, ToolConversationsLeave, ToolUsergroupsCreate, ToolUsergroupsUpdate,
		ToolUsergroupsUsersUpdate, ToolUsergroupsMe, ToolSavedUpdate, ToolSavedClearCompleted,
	} {
		assert.True(t, IsWriteTool(name), "%s must be a write tool", name)
	}
	for _, name := range []string{
		ToolConversationsHistory, ToolConversationsReplies, ToolChannelsList, ToolChannelsMe,
		ToolUsergroupsList, ToolUsersSearch, ToolSavedList, ToolConversationsSearchMessages,
		ToolConversationsUnreads, ToolAttachmentGetData, ToolWorkspacesList,
	} {
		assert.False(t, IsWriteTool(name), "%s must be a read tool", name)
	}
	for _, name := range WriteTools {
		assert.Contains(t, ValidToolNames, name, "every write tool must be a known tool")
	}
}

// withUsers gives a fake workspace a users cache: ID to handle.
func withUsers(e *wsEntry, users map[string]string) *wsEntry {
	cache := &provider.UsersCache{Users: map[string]slack.User{}, UsersInv: map[string]string{}}
	for id, handle := range users {
		cache.Users[id] = slack.User{ID: id, Name: handle}
		cache.UsersInv[handle] = id
	}
	e.users = func() *provider.UsersCache { return cache }
	return e
}

func TestUnitRouterResolveUser(t *testing.T) {
	newRouter := func() *router {
		hw := withUsers(fakeEntry("hw", []string{"CHW1", "DHW1"}, []string{"#hw-only", "@alice"}),
			map[string]string{"UHW0001": "hwonly", "UBOTH01": "both", "UALICE1": "alice"})
		pro := withUsers(fakeEntry("pro", []string{"CPRO1"}, []string{"#pro-only"}),
			map[string]string{"UPRO0001": "proonly", "UBOTH01": "both", "WPRO0002": "wuser"})
		return newTestRouter("", hw, pro)
	}
	const write = ToolConversationsAddMessage

	tests := []struct {
		name    string
		tool    string
		args    map[string]any
		want    string
		wantErr string
	}{
		{name: "U ID known by one workspace", tool: write, args: map[string]any{"channel_id": "UHW0001"}, want: "hw"},
		{name: "U ID known by the other", tool: write, args: map[string]any{"channel_id": "UPRO0001"}, want: "pro"},
		{name: "W ID", tool: write, args: map[string]any{"channel_id": "WPRO0002"}, want: "pro"},
		{name: "U ID known by two", tool: write, args: map[string]any{"channel_id": "UBOTH01"}, wantErr: "user UBOTH01 exists in hw and pro; pass workspace"},
		{name: "U ID known by none, write", tool: write, args: map[string]any{"channel_id": "UGHOST1"}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "handle only in one users cache", tool: write, args: map[string]any{"channel_id": "@proonly"}, want: "pro"},
		{name: "handle in two users caches", tool: write, args: map[string]any{"channel_id": "@both"}, wantErr: "user @both exists in hw and pro; pass workspace"},
		{name: "handle that is a DM in one workspace keeps the channel rule", tool: write, args: map[string]any{"channel_id": "@alice"}, want: "hw"},
		{name: "handle in no cache", tool: write, args: map[string]any{"channel_id": "@nobody"}, wantErr: "pass workspace (one of: hw, pro)"},
		{name: "explicit workspace knows the user", tool: write, args: map[string]any{"workspace": "pro", "channel_id": "UPRO0001"}, want: "pro"},
		{name: "explicit workspace, user of the other", tool: write, args: map[string]any{"workspace": "hw", "channel_id": "UPRO0001"}, wantErr: "user UPRO0001 belongs to workspace pro, not hw"},
		{name: "explicit workspace, user of both", tool: write, args: map[string]any{"workspace": "hw", "channel_id": "UBOTH01"}, want: "hw"},
		{name: "explicit workspace, user of neither", tool: write, args: map[string]any{"workspace": "hw", "channel_id": "UGHOST1"}, want: "hw"},
		{name: "read tool, user known by none, has no default", tool: ToolConversationsHistory, args: map[string]any{"channel_id": "UGHOST1"}, wantErr: "pass workspace"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newRouter().resolve(tt.tool, tt.args)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.name)
		})
	}

	t.Run("a user in no cache falls through to the default for a read", func(t *testing.T) {
		r := newRouter()
		r.defaultName = "pro"
		got, err := r.resolve(ToolConversationsHistory, map[string]any{"channel_id": "UGHOST1"})
		require.NoError(t, err)
		assert.Equal(t, "pro", got.name)
	})

	t.Run("a write does not infer while a workspace is not ready", func(t *testing.T) {
		hw := withUsers(fakeEntry("hw", nil, nil), map[string]string{"UHW0001": "hwonly"})
		r := newTestRouter("", hw, startingEntry("pro"))
		for _, ch := range []string{"UHW0001", "@hwonly"} {
			_, err := r.resolve(write, map[string]any{"channel_id": ch})
			require.Error(t, err, ch)
			assert.Contains(t, err.Error(), "workspace pro is not ready")
		}
	})

	t.Run("the mix-up guard ignores a workspace that is not ready", func(t *testing.T) {
		hw := fakeEntry("hw", nil, nil)
		pro := withUsers(startingEntry("pro"), map[string]string{"UPRO0001": "proonly"})
		r := newTestRouter("", hw, pro)
		got, err := r.resolve(write, map[string]any{"workspace": "hw", "channel_id": "UPRO0001"})
		require.NoError(t, err)
		assert.Equal(t, "hw", got.name)
	})
}

func TestUnitRouterUserFormOnlyForStartTools(t *testing.T) {
	newRouter := func(defaultName string) *router {
		hw := withUsers(fakeEntry("hw", nil, nil), map[string]string{"UHW0001": "hwonly"})
		pro := withUsers(fakeEntry("pro", nil, nil), map[string]string{"UPRO0001": "proonly"})
		return newTestRouter(defaultName, hw, pro)
	}
	for _, tool := range []string{ToolConversationsAddMessage, ToolFilesUpload, ToolDraftsCreate} {
		got, err := newRouter("").resolve(tool, map[string]any{"channel_id": "UPRO0001"})
		require.NoError(t, err, tool)
		assert.Equal(t, "pro", got.name, tool)
	}
	// Other tools route as before: a user ID is not a channel.
	for _, tool := range []string{ToolConversationsHistory, ToolConversationsUpdateMessage, ToolReactionsAdd, ToolConversationsMark} {
		got, err := newRouter("hw").resolve(tool, map[string]any{"channel_id": "UPRO0001"})
		if IsWriteTool(tool) {
			require.Error(t, err, tool)
			assert.Contains(t, err.Error(), "pass workspace", tool)
		} else {
			require.NoError(t, err, tool)
			assert.Equal(t, "hw", got.name, "a read falls back to the default: "+tool)
		}
	}
	// The mix-up guard is also only for the start tools.
	_, err := newRouter("").resolve(ToolReactionsAdd, map[string]any{"workspace": "hw", "channel_id": "UPRO0001"})
	require.NoError(t, err)
	_, err = newRouter("").resolve(ToolConversationsAddMessage, map[string]any{"workspace": "hw", "channel_id": "UPRO0001"})
	require.Error(t, err)
}

func TestUnitRouterHandleCollisionDMInOneUserInAnother(t *testing.T) {
	newRouter := func() *router {
		hw := fakeEntry("hw", []string{"DHW1"}, []string{"@alice"})
		pro := withUsers(fakeEntry("pro", nil, nil), map[string]string{"UALICE2": "alice"})
		return newTestRouter("", hw, pro)
	}
	_, err := newRouter().resolve(ToolConversationsAddMessage, map[string]any{"channel_id": "@alice"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "@alice is a DM in hw and a user in pro; pass workspace")

	// An explicit workspace settles it, and reads keep today's rule.
	got, err := newRouter().resolve(ToolConversationsAddMessage, map[string]any{"workspace": "pro", "channel_id": "@alice"})
	require.NoError(t, err)
	assert.Equal(t, "pro", got.name)
	got, err = newRouter().resolve(ToolConversationsHistory, map[string]any{"channel_id": "@alice"})
	require.NoError(t, err)
	assert.Equal(t, "hw", got.name)
}
