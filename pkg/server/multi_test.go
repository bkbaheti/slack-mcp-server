package server

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type listedTool struct {
	Name        string `json:"name"`
	InputSchema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	} `json:"inputSchema"`
}

func parseTools(t *testing.T, s *MCPServer) map[string]listedTool {
	t.Helper()
	out := map[string]listedTool{}
	for _, raw := range listTools(t, s) {
		var lt listedTool
		require.NoError(t, json.Unmarshal(raw, &lt))
		_, dup := out[lt.Name]
		require.False(t, dup, "tool %s is listed twice", lt.Name)
		out[lt.Name] = lt
	}
	return out
}

func newMultiServer(t *testing.T, defaultName string) *MCPServer {
	t.Helper()
	enableAllTools(t)
	return NewMultiWorkspaceMCPServer("stdio", []Workspace{
		{Name: "hw", Provider: newFakeProvider("HouseWorks")},
		{Name: "pro", Provider: newFakeProvider("Procedure")},
	}, defaultName, zap.NewNop(), nil)
}

func TestUnitSchemaWorkspaceArgOnlyInMultiMode(t *testing.T) {
	enableAllTools(t)

	single := parseTools(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	multi := parseTools(t, newMultiServer(t, "pro"))

	for name, tool := range single {
		assert.NotContains(t, tool.InputSchema.Properties, "workspace", "single mode: %s has no workspace argument", name)
	}
	assert.NotContains(t, single, ToolWorkspacesList, "workspaces_list is multi-workspace only")

	require.Contains(t, multi, ToolWorkspacesList)
	for name, tool := range single {
		mt, ok := multi[name]
		require.True(t, ok, "multi mode lists %s once", name)

		// The multi schema is the single schema plus the workspace property.
		require.Contains(t, mt.InputSchema.Properties, "workspace", name)
		props := map[string]json.RawMessage{}
		for k, v := range mt.InputSchema.Properties {
			if k != "workspace" {
				props[k] = v
			}
		}
		assert.Equal(t, tool.InputSchema.Properties, props, "%s: other properties unchanged", name)
		assert.Equal(t, tool.InputSchema.Required, mt.InputSchema.Required, "%s: workspace is optional", name)
	}
	assert.Len(t, multi, len(single)+1, "multi mode lists the same tools plus workspaces_list")
}

func TestUnitSchemaWorkspaceArgEnumAndDescription(t *testing.T) {
	tools := parseTools(t, newMultiServer(t, "pro"))

	var arg struct {
		Type        string   `json:"type"`
		Enum        []string `json:"enum"`
		Description string   `json:"description"`
	}
	require.NoError(t, json.Unmarshal(tools[ToolConversationsHistory].InputSchema.Properties["workspace"], &arg))
	assert.Equal(t, "string", arg.Type)
	assert.Equal(t, []string{"hw", "pro"}, arg.Enum)
	assert.Contains(t, arg.Description, "hw = HouseWorks, pro = Procedure")
	assert.Contains(t, arg.Description, "default workspace (pro)")

	require.NoError(t, json.Unmarshal(tools[ToolConversationsAddMessage].InputSchema.Properties["workspace"], &arg))
	assert.Contains(t, arg.Description, "never uses a default workspace")
	assert.NotContains(t, arg.Description, "default workspace (pro)")

	require.NoError(t, json.Unmarshal(tools[ToolUsergroupsCreate].InputSchema.Properties["workspace"], &arg))
	assert.Contains(t, arg.Description, "Required")
}

func TestUnitSchemaFailedWorkspaceStaysInEnumNameOnly(t *testing.T) {
	enableAllTools(t)
	s := NewMultiWorkspaceMCPServer("stdio", []Workspace{
		{Name: "hw", Err: errors.New("invalid_auth")},
		{Name: "pro", Provider: newFakeProvider("Procedure")},
	}, "", zap.NewNop(), nil)

	tools := parseTools(t, s)
	var arg struct {
		Enum        []string `json:"enum"`
		Description string   `json:"description"`
	}
	require.NoError(t, json.Unmarshal(tools[ToolChannelsList].InputSchema.Properties["workspace"], &arg))
	assert.Equal(t, []string{"hw", "pro"}, arg.Enum)
	assert.Contains(t, arg.Description, "hw, pro = Procedure")
}

func callTool(t *testing.T, s *MCPServer, tool string, args map[string]any) (text string, isError bool) {
	t.Helper()
	params, err := json.Marshal(map[string]any{"name": tool, "arguments": args})
	require.NoError(t, err)
	msg := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":` + string(params) + `}`
	raw, err := json.Marshal(s.server.HandleMessage(context.Background(), []byte(msg)))
	require.NoError(t, err)

	var resp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(raw, &resp))
	require.Nil(t, resp.Error, string(raw))
	require.NotEmpty(t, resp.Result.Content, string(raw))
	return resp.Result.Content[0].Text, resp.Result.IsError
}

func TestUnitMultiServerRoutingErrorsReachTheClient(t *testing.T) {
	s := newMultiServer(t, "")

	text, isErr := callTool(t, s, ToolConversationsHistory, map[string]any{"channel_id": "C1", "workspace": "nope"})
	assert.True(t, isErr)
	assert.Contains(t, text, `unknown workspace "nope" (valid: hw, pro)`)

	text, isErr = callTool(t, s, ToolConversationsAddMessage, map[string]any{"channel_id": "C1", "text": "hi"})
	assert.True(t, isErr)
	assert.Contains(t, text, "pass workspace (one of: hw, pro)")
}

func TestUnitMultiServerFailedWorkspaceDoesNotStopTheOthers(t *testing.T) {
	enableAllTools(t)
	s := NewMultiWorkspaceMCPServer("stdio", []Workspace{
		{Name: "hw", Err: errors.New("invalid_auth")},
		{Name: "pro", Provider: newFakeProvider("Procedure")},
	}, "hw", zap.NewNop(), nil)

	// A call routed to the failed workspace says why it is unavailable.
	text, isErr := callTool(t, s, ToolChannelsList, map[string]any{"channel_types": "public_channel", "workspace": "hw"})
	assert.True(t, isErr)
	assert.Equal(t, "workspace hw is unavailable: invalid_auth", text)

	// So does a read that falls back to a default workspace that failed.
	text, isErr = callTool(t, s, ToolChannelsList, map[string]any{"channel_types": "public_channel"})
	assert.True(t, isErr)
	assert.Equal(t, "workspace hw is unavailable: invalid_auth", text)

	// The other workspace is routed to its handler (its cache is not ready in
	// this test, which is the handler's own answer and proves it was reached).
	text, isErr = callTool(t, s, ToolChannelsList, map[string]any{"channel_types": "public_channel", "workspace": "pro"})
	assert.True(t, isErr)
	assert.Contains(t, text, "not ready")
}

func TestUnitWorkspacesListTool(t *testing.T) {
	enableAllTools(t)
	s := NewMultiWorkspaceMCPServer("stdio", []Workspace{
		{Name: "hw", Err: errors.New("invalid_auth")},
		{Name: "pro", Provider: newFakeProvider("Procedure")},
	}, "pro", zap.NewNop(), nil)

	text, isErr := callTool(t, s, ToolWorkspacesList, map[string]any{})
	require.False(t, isErr, text)

	assert.Equal(t, "name,team,team_id,user,user_id,default,status\n"+
		"hw,,,,,false,error: invalid_auth\n"+
		"pro,Procedure,TProcedure,me,UProcedure,true,starting\n", text)
}

func TestUnitMultiServerResourcesUniquePerWorkspace(t *testing.T) {
	s := newMultiServer(t, "")

	resp := s.server.HandleMessage(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`))
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var envelope struct {
		Result struct {
			Resources []struct {
				URI string `json:"uri"`
			} `json:"resources"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &envelope))

	var uris []string
	for _, r := range envelope.Result.Resources {
		uris = append(uris, r.URI)
	}
	assert.ElementsMatch(t, []string{
		"slack://hw/channels", "slack://hw/users",
		"slack://pro/channels", "slack://pro/users",
	}, uris)
}

func TestUnitMultiServerAllWorkspacesFailedStillRuns(t *testing.T) {
	enableAllTools(t)
	// With every workspace failed the server still starts: only
	// workspaces_list is listed, and it reports the failure.
	s := NewMultiWorkspaceMCPServer("stdio", []Workspace{
		{Name: "hw", Err: errors.New("invalid_auth")},
	}, "", zap.NewNop(), nil)

	text, isErr := callTool(t, s, ToolWorkspacesList, map[string]any{})
	require.False(t, isErr, text)
	assert.Contains(t, text, "hw,,,,,false,error: invalid_auth")
}
