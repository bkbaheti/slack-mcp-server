package server

import (
	"context"
	"errors"
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeEntry is a workspace whose channel cache holds the given channels:
// IDs as given, names with their # or @ prefix.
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
	return &wsEntry{name: name, channels: func() *provider.ChannelsCache { return cache }}
}

func failedEntry(name, reason string) *wsEntry {
	return &wsEntry{name: name, err: errors.New(reason)}
}

func TestUnitRouterResolve(t *testing.T) {
	newRouter := func(defaultName string) *router {
		hw := fakeEntry("hw", []string{"CHW1", "CBOTH", "DHW1"}, []string{"#hw-only", "#both", "@alice"})
		pro := fakeEntry("pro", []string{"CPRO1", "CBOTH", "GPRO1"}, []string{"#pro-only", "#both"})
		return &router{entries: []*wsEntry{hw, pro}, defaultName: defaultName}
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
	hw := failedEntry("hw", "invalid_auth")
	pro := fakeEntry("pro", []string{"CPRO1"}, []string{"#pro-only"})

	t.Run("explicit workspace that failed", func(t *testing.T) {
		r := &router{entries: []*wsEntry{hw, pro}}
		_, err := r.resolve(ToolConversationsHistory, map[string]any{"workspace": "hw"})
		require.EqualError(t, err, "workspace hw is unavailable: invalid_auth")
	})

	t.Run("default workspace that failed", func(t *testing.T) {
		r := &router{entries: []*wsEntry{hw, pro}, defaultName: "hw"}
		_, err := r.resolve(ToolConversationsHistory, map[string]any{})
		require.EqualError(t, err, "workspace hw is unavailable: invalid_auth")
	})

	t.Run("a failed workspace never matches a channel, the others still work", func(t *testing.T) {
		r := &router{entries: []*wsEntry{hw, pro}}
		got, err := r.resolve(ToolConversationsAddMessage, map[string]any{"channel_id": "CPRO1"})
		require.NoError(t, err)
		assert.Equal(t, "pro", got.name)
	})

	t.Run("the failed workspace is listed among the valid names", func(t *testing.T) {
		r := &router{entries: []*wsEntry{hw, pro}}
		_, err := r.resolve(ToolConversationsHistory, map[string]any{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "one of: hw, pro")
	})
}

func TestUnitRouterCacheNotReadyIsNoMatch(t *testing.T) {
	// A workspace whose cache is still empty must neither match nor block.
	starting := &wsEntry{name: "hw", channels: func() *provider.ChannelsCache {
		return &provider.ChannelsCache{Channels: map[string]provider.Channel{}, ChannelsInv: map[string]string{}}
	}}
	pro := fakeEntry("pro", []string{"CPRO1"}, []string{"#pro-only"})
	r := &router{entries: []*wsEntry{starting, pro}}

	got, err := r.resolve(ToolConversationsAddMessage, map[string]any{"channel_id": "CPRO1"})
	require.NoError(t, err)
	assert.Equal(t, "pro", got.name)

	nilCache := &wsEntry{name: "hw", channels: func() *provider.ChannelsCache { return nil }}
	r = &router{entries: []*wsEntry{nilCache, pro}}
	got, err = r.resolve(ToolConversationsAddMessage, map[string]any{"channel_id": "#pro-only"})
	require.NoError(t, err)
	assert.Equal(t, "pro", got.name)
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
	r := &router{entries: []*wsEntry{hw, pro}, defaultName: "pro"}

	call := func(tool string, args map[string]any) (*mcp.CallToolResult, error) {
		var req mcp.CallToolRequest
		req.Params.Name = tool
		req.Params.Arguments = args
		return r.route(tool)(context.Background(), req)
	}

	_, err := call(ToolConversationsAddMessage, map[string]any{"channel_id": "CHW1", "text": "hi"})
	require.NoError(t, err)
	assert.Equal(t, "hw", calledOn)

	_, err = call(ToolConversationsAddMessage, map[string]any{"workspace": "pro", "channel_id": "CHW1"})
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
		ToolConversationsAddMessage, ToolReactionsAdd, ToolReactionsRemove, ToolConversationsMark,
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
