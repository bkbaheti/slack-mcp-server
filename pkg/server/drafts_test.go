package server

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var draftsToolNames = []string{ToolDraftsCreate, ToolDraftsList, ToolDraftsDelete}

func TestUnitDraftsToolsAreOffByDefault(t *testing.T) {
	t.Setenv("SLACK_MCP_DRAFTS_TOOL", "")
	enableAllTools(t)

	names := toolNames(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	for _, tool := range draftsToolNames {
		assert.NotContains(t, names, tool)
	}
}

func TestUnitDraftsToolsRegisteredByEnvOrEnabledTools(t *testing.T) {
	t.Setenv("SLACK_MCP_DRAFTS_TOOL", "true")
	names := toolNames(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	for _, tool := range draftsToolNames {
		assert.Contains(t, names, tool)
	}

	t.Setenv("SLACK_MCP_DRAFTS_TOOL", "")
	names = toolNames(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), []string{ToolDraftsCreate, ToolDraftsList}))
	assert.Contains(t, names, ToolDraftsCreate)
	assert.Contains(t, names, ToolDraftsList)
	assert.NotContains(t, names, ToolDraftsDelete)
}

func TestUnitDraftsCreateSchemaUsesReplyBroadcast(t *testing.T) {
	t.Setenv("SLACK_MCP_DRAFTS_TOOL", "true")
	tools := parseTools(t, NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil))
	props := tools[ToolDraftsCreate].InputSchema.Properties

	assert.Contains(t, props, "reply_broadcast")
	assert.NotContains(t, props, "broadcast")
	assert.Equal(t, []string{"channel_id", "text"}, tools[ToolDraftsCreate].InputSchema.Required)

	var arg struct {
		Type string `json:"type"`
	}
	require.NoError(t, json.Unmarshal(props["reply_broadcast"], &arg))
	assert.Equal(t, "boolean", arg.Type)
}

func TestUnitDraftsWriteToolsNeedAWorkspaceInMultiMode(t *testing.T) {
	assert.True(t, IsWriteTool(ToolDraftsCreate))
	assert.True(t, IsWriteTool(ToolDraftsDelete))
	assert.False(t, IsWriteTool(ToolDraftsList), "listing drafts only reads")

	t.Setenv("SLACK_MCP_DRAFTS_TOOL", "true")
	tools := parseTools(t, newMultiServer(t, "pro"))
	for _, tool := range draftsToolNames {
		require.Contains(t, tools, tool)
		assert.Contains(t, tools[tool].InputSchema.Properties, "workspace", tool)
	}
}

func TestUnitSessionCommandWarnedAboutOnlyInMultiMode(t *testing.T) {
	t.Setenv("SLACK_MCP_SESSION_CREDS_COMMAND", "/usr/local/bin/creds")
	build := func(multi bool) *observer.ObservedLogs {
		core, logs := observer.New(zap.WarnLevel)
		logger := zap.New(core)
		if multi {
			NewMultiWorkspaceMCPServer("stdio", []Workspace{
				{Name: "hw", Provider: newFakeProvider("HouseWorks")},
				{Name: "pro", Provider: newFakeProvider("Procedure")},
			}, "pro", logger, nil)
		} else {
			NewMCPServer(newFakeProvider("acme"), logger, nil)
		}
		return logs
	}

	logs := build(true)
	require.Equal(t, 1, logs.FilterMessageSnippet("SLACK_MCP_SESSION_CREDS_COMMAND is ignored").Len())
	assert.Zero(t, build(false).FilterMessageSnippet("SLACK_MCP_SESSION_CREDS_COMMAND").Len())
}
