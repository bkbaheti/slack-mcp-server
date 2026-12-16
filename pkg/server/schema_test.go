package server

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// fakeSlack is a SlackAPI that only answers auth.test. Everything else would
// panic on the nil embedded interface, which these tests must never reach.
type fakeSlack struct {
	provider.SlackAPI
	team, teamID, user, userID string
}

func (f fakeSlack) AuthTest() (*slack.AuthTestResponse, error) {
	return &slack.AuthTestResponse{
		URL:    "https://" + f.team + ".slack.com/",
		Team:   f.team,
		TeamID: f.teamID,
		User:   f.user,
		UserID: f.userID,
	}, nil
}

func newFakeProvider(team string) *provider.ApiProvider {
	return provider.NewWithClient("stdio", fakeSlack{team: team, teamID: "T" + team, user: "me", userID: "U" + team}, zap.NewNop())
}

// enableAllTools turns on every tool that is off by default.
func enableAllTools(t *testing.T) {
	t.Helper()
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")
	t.Setenv("SLACK_MCP_REACTION_TOOL", "true")
	t.Setenv("SLACK_MCP_ATTACHMENT_TOOL", "true")
}

// listTools returns the raw tools/list result of the server, as a client sees it.
func listTools(t *testing.T, s *MCPServer) []json.RawMessage {
	t.Helper()
	resp := s.server.HandleMessage(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var envelope struct {
		Result struct {
			Tools []json.RawMessage `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &envelope))
	require.NotEmpty(t, envelope.Result.Tools)
	return envelope.Result.Tools
}

// TestUnitSingleWorkspaceSchemasUnchanged pins the tools/list output of a
// single-workspace server to a file recorded from the code before the
// multi-workspace work. A change to any tool schema fails this test; if the
// change is deliberate, re-record with UPDATE_GOLDEN=1.
func TestUnitSingleWorkspaceSchemasUnchanged(t *testing.T) {
	enableAllTools(t)

	s := NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil)
	got, err := json.MarshalIndent(listTools(t, s), "", "  ")
	require.NoError(t, err)

	const golden = "testdata/single_workspace_tools.golden.json"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		require.NoError(t, os.WriteFile(golden, append(got, '\n'), 0o644))
		return
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(got))
	require.Equal(t, string(want), string(got)+"\n", "byte-identical tools/list")
}

func TestUnitEditAndDeleteToolsRegistration(t *testing.T) {
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "")
	t.Setenv("SLACK_MCP_DELETE_MESSAGE_TOOL", "")
	names := toolNames(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	require.NotContains(t, names, ToolConversationsUpdateMessage)
	require.NotContains(t, names, ToolConversationsDeleteMessage)

	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")
	names = toolNames(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	require.Contains(t, names, ToolConversationsUpdateMessage, "registered with add_message")
	require.NotContains(t, names, ToolConversationsDeleteMessage)

	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "")
	t.Setenv("SLACK_MCP_DELETE_MESSAGE_TOOL", "C123")
	names = toolNames(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	require.Contains(t, names, ToolConversationsDeleteMessage)
	require.NotContains(t, names, ToolConversationsUpdateMessage)
}
