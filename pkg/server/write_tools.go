package server

import "slices"

// WriteTools lists every tool that changes Slack. In multi-workspace mode the
// router never sends these to the default workspace: the call must name the
// workspace or give a channel that exists in exactly one workspace.
//
// Add every new tool that changes Slack (uploads, message edit and delete,
// drafts) here. A tool missing from this list would fall back to the default
// workspace and could write to the wrong one.
var WriteTools = []string{
	ToolConversationsAddMessage,
	ToolConversationsUpdateMessage,
	ToolConversationsDeleteMessage,
	ToolFilesUpload,
	ToolDraftsCreate,
	ToolDraftsDelete,
	ToolReactionsAdd,
	ToolReactionsRemove,
	ToolConversationsMark,
	ToolConversationsJoin,
	ToolConversationsLeave,
	ToolUsergroupsCreate,
	ToolUsergroupsUpdate,
	ToolUsergroupsUsersUpdate,
	ToolUsergroupsMe,
	ToolSavedUpdate,
	ToolSavedClearCompleted,
}

// IsWriteTool reports whether the named tool changes Slack.
func IsWriteTool(name string) bool {
	return slices.Contains(WriteTools, name)
}
