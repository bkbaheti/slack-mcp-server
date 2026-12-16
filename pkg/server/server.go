package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/handler"
	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/korotovsky/slack-mcp-server/pkg/server/auth"
	"github.com/korotovsky/slack-mcp-server/pkg/version"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"go.uber.org/zap"
)

type MCPServer struct {
	server *server.MCPServer
	logger *zap.Logger
	reg    *registry
}

const (
	ToolDraftsCreate                = "drafts_create"
	ToolDraftsList                  = "drafts_list"
	ToolDraftsDelete                = "drafts_delete"
	ToolConversationsHistory        = "conversations_history"
	ToolConversationsReplies        = "conversations_replies"
	ToolConversationsAddMessage     = "conversations_add_message"
	ToolFilesUpload                 = "files_upload"
	ToolConversationsUpdateMessage  = "conversations_update_message"
	ToolConversationsDeleteMessage  = "conversations_delete_message"
	ToolReactionsAdd                = "reactions_add"
	ToolReactionsRemove             = "reactions_remove"
	ToolAttachmentGetData           = "attachment_get_data"
	ToolConversationsSearchMessages = "conversations_search_messages"
	ToolConversationsUnreads        = "conversations_unreads"
	ToolConversationsMark           = "conversations_mark"
	ToolConversationsLeave          = "conversations_leave"
	ToolConversationsJoin           = "conversations_join"
	ToolChannelsList                = "channels_list"
	ToolChannelsMe                  = "channels_me"
	ToolUsergroupsList              = "usergroups_list"
	ToolUsergroupsMe                = "usergroups_me"
	ToolUsergroupsCreate            = "usergroups_create"
	ToolUsergroupsUpdate            = "usergroups_update"
	ToolUsergroupsUsersUpdate       = "usergroups_users_update"
	ToolUsersSearch                 = "users_search"
	ToolSavedList                   = "saved_list"
	ToolSavedUpdate                 = "saved_update"
	ToolSavedClearCompleted         = "saved_clear_completed"
)

var ValidToolNames = []string{
	ToolDraftsCreate,
	ToolDraftsList,
	ToolDraftsDelete,
	ToolConversationsHistory,
	ToolConversationsReplies,
	ToolConversationsAddMessage,
	ToolFilesUpload,
	ToolConversationsUpdateMessage,
	ToolConversationsDeleteMessage,
	ToolReactionsAdd,
	ToolReactionsRemove,
	ToolAttachmentGetData,
	ToolConversationsSearchMessages,
	ToolConversationsUnreads,
	ToolConversationsMark,
	ToolConversationsLeave,
	ToolConversationsJoin,
	ToolChannelsList,
	ToolChannelsMe,
	ToolUsergroupsList,
	ToolUsergroupsMe,
	ToolUsergroupsCreate,
	ToolUsergroupsUpdate,
	ToolUsergroupsUsersUpdate,
	ToolUsersSearch,
	ToolSavedList,
	ToolSavedUpdate,
	ToolSavedClearCompleted,
}

func ValidateEnabledTools(tools []string) error {
	validToolSet := make(map[string]bool, len(ValidToolNames))
	for _, name := range ValidToolNames {
		validToolSet[name] = true
	}

	var invalidTools []string
	for _, tool := range tools {
		if !validToolSet[tool] {
			invalidTools = append(invalidTools, tool)
		}
	}
	if len(invalidTools) > 0 {
		return fmt.Errorf("invalid tool name(s): %s. Valid tools are: %s",
			strings.Join(invalidTools, ", "),
			strings.Join(ValidToolNames, ", "))
	}
	return nil
}

func shouldAddTool(name string, enabledTools []string, envVarName string) bool {
	if envVarName == "" {
		if len(enabledTools) == 0 {
			return true
		}
		return slices.Contains(enabledTools, name)
	}

	if len(enabledTools) > 0 && slices.Contains(enabledTools, name) {
		return true
	}

	if len(enabledTools) == 0 {
		return os.Getenv(envVarName) != ""
	}

	return false
}

// NewMCPServer builds the server for a single workspace. The tool schemas are
// exactly the ones the server always had: there is no workspace argument.
func NewMCPServer(provider *provider.ApiProvider, logger *zap.Logger, enabledTools []string) *MCPServer {
	return newMCPServer(provider.ServerTransport(), []Workspace{{Provider: provider}}, "", false, logger, enabledTools)
}

// NewMultiWorkspaceMCPServer builds one server for many workspaces. Each tool
// is listed once with an optional workspace argument, and a router sends every
// call to the right workspace. A workspace with Err set is kept in the list
// but marked unavailable; it does not stop the others.
func NewMultiWorkspaceMCPServer(transport string, workspaces []Workspace, defaultWorkspace string, logger *zap.Logger, enabledTools []string) *MCPServer {
	return newMCPServer(transport, workspaces, defaultWorkspace, true, logger, enabledTools)
}

func newMCPServer(transport string, workspaces []Workspace, defaultWorkspace string, multi bool, logger *zap.Logger, enabledTools []string) *MCPServer {
	s := server.NewMCPServer(
		"Slack MCP Server",
		version.Version,
		server.WithLogging(),
		server.WithElicitation(),
		server.WithRecovery(),
		server.WithToolHandlerMiddleware(buildErrorRecoveryMiddleware(logger)),
		server.WithToolHandlerMiddleware(buildLoggerMiddleware(logger)),
		server.WithToolHandlerMiddleware(auth.BuildMiddleware(transport, logger)),
	)

	reg := newRegistry(s, workspaces, defaultWorkspace, multi, logger)
	conv, chans, ugs, saved, files, msgs, drafts := bindConversations, bindChannels, bindUsergroups, bindSaved, bindFiles, bindMessages, bindDrafts

	// workspaces_list is always there in multi-workspace mode: it is how a
	// client finds out which workspaces are up.
	if multi {
		reg.addWorkspacesList()
	}

	if shouldAddTool(ToolDraftsCreate, enabledTools, "SLACK_MCP_DRAFTS_TOOL") {
		reg.add(mcp.NewTool(ToolDraftsCreate,
			mcp.WithDescription("Save an UNSENT draft in a Slack channel, DM or thread, for the user to review and send from Slack's Drafts & sent. Nothing is posted. Optional local files are uploaded privately (shared only when the user sends the draft). Text accepts paragraphs, '- ' bullets (indent nested bullets by two spaces), **bold**, `code` and [text](url) links. Needs a browser session (SLACK_MCP_XOXC_TOKEN/SLACK_MCP_XOXD_TOKEN or SLACK_MCP_SESSION_CREDS_COMMAND)."),
			mcp.WithTitleAnnotation("Create Draft"),
			mcp.WithDestructiveHintAnnotation(false),
			mcp.WithString("channel_id", mcp.Required(), mcp.Description("Channel or DM ID, or a resolvable name such as #general or @username_dm. A user ID (Uxxxxxxxxxx) or an @handle with no DM yet starts a DM with that person.")),
			mcp.WithString("text", mcp.Required(), mcp.Description("Draft text in the markdown subset described above.")),
			mcp.WithString("thread_ts", mcp.Description("Optional parent message timestamp in format 1234567890.123456 to draft a thread reply.")),
			mcp.WithBoolean("reply_broadcast", mcp.Description("For thread replies only (needs thread_ts): also send to the channel when the user sends it. Default false.")),
			mcp.WithString("file_paths", mcp.Description("Optional comma-separated absolute paths of local files to attach. Uploaded privately. Sensitive files (.env, keys, protected folders) are refused, and the user approves each file location in the session.")),
			mcp.WithString("file_ids", mcp.Description("Optional comma-separated IDs of files already in Slack to attach.")),
			mcp.WithString("replace_draft_id", mcp.Description("Slack keeps one unsent draft per channel. To replace the existing one, pass its ID from drafts_list; it is deleted before the new draft is saved.")),
		), drafts((*handler.DraftsHandler).DraftsCreateHandler))
	}

	if shouldAddTool(ToolDraftsList, enabledTools, "SLACK_MCP_DRAFTS_TOOL") {
		reg.add(mcp.NewTool(ToolDraftsList,
			mcp.WithDescription("List the user's unsent Slack drafts (ID, channel, thread, text preview, attached file IDs). Needs a browser session."),
			mcp.WithTitleAnnotation("List Drafts"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("channel_id", mcp.Description("Optional channel or DM ID (or #name) to filter on.")),
		), drafts((*handler.DraftsHandler).DraftsListHandler))
	}

	if shouldAddTool(ToolDraftsDelete, enabledTools, "SLACK_MCP_DRAFTS_TOOL") {
		reg.add(mcp.NewTool(ToolDraftsDelete,
			mcp.WithDescription("Delete one unsent Slack draft by ID (from drafts_list). Files attached to it are kept. Cannot be undone."),
			mcp.WithTitleAnnotation("Delete Draft"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("draft_id", mcp.Required(), mcp.Description("Draft ID such as Dr0123ABCD, from drafts_list.")),
		), drafts((*handler.DraftsHandler).DraftsDeleteHandler))
	}

	if shouldAddTool(ToolConversationsHistory, enabledTools, "") {
		reg.add(mcp.NewTool(ToolConversationsHistory,
			mcp.WithDescription("Get messages from the channel (or DM) by channel_id, the last row/column in the response is used as 'cursor' parameter for pagination if not empty"),
			mcp.WithTitleAnnotation("Get Conversation History"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("    - `channel_id` (string): ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm."),
			),
			mcp.WithBoolean("include_activity_messages",
				mcp.Description("If true, the response will include activity messages such as 'channel_join' or 'channel_leave'. Default is boolean false."),
				mcp.DefaultBool(false),
			),
			mcp.WithString("cursor",
				mcp.Description("Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request."),
			),
			mcp.WithString("limit",
				mcp.DefaultString("1d"),
				mcp.Description("Limit of messages to fetch in format of maximum ranges of time (e.g. 1d - 1 day, 1w - 1 week, 30d - 30 days, 90d - 90 days which is a default limit for free tier history) or number of messages (e.g. 50). Must be empty when 'cursor' is provided."),
			),
		), conv((*handler.ConversationsHandler).ConversationsHistoryHandler))
	}

	if shouldAddTool(ToolConversationsReplies, enabledTools, "") {
		reg.add(mcp.NewTool(ToolConversationsReplies,
			mcp.WithDescription("Get a thread of messages posted to a conversation by channelID and thread_ts, the last row/column in the response is used as 'cursor' parameter for pagination if not empty"),
			mcp.WithTitleAnnotation("Get Thread Replies"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm."),
			),
			mcp.WithString("thread_ts",
				mcp.Required(),
				mcp.Description("Unique identifier of either a thread's parent message or a message in the thread. ts must be the timestamp in format 1234567890.123456 of an existing message with 0 or more replies."),
			),
			mcp.WithBoolean("include_activity_messages",
				mcp.Description("If true, the response will include activity messages such as 'channel_join' or 'channel_leave'. Default is boolean false."),
				mcp.DefaultBool(false),
			),
			mcp.WithString("cursor",
				mcp.Description("Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request."),
			),
			mcp.WithString("limit",
				mcp.DefaultString("1d"),
				mcp.Description("Limit of messages to fetch in format of maximum ranges of time (e.g. 1d - 1 day, 30d - 30 days, 90d - 90 days which is a default limit for free tier history) or number of messages (e.g. 50). Must be empty when 'cursor' is provided."),
			),
		), conv((*handler.ConversationsHandler).ConversationsRepliesHandler))
	}

	if shouldAddTool(ToolConversationsAddMessage, enabledTools, "SLACK_MCP_ADD_MESSAGE_TOOL") {
		reg.add(mcp.NewTool(ToolConversationsAddMessage,
			mcp.WithDescription("Add a message to a public channel, private channel, or direct message (DM, or IM) conversation by channel_id and thread_ts."),
			mcp.WithTitleAnnotation("Send Message"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm. A user ID (Uxxxxxxxxxx) or an @handle with no DM yet starts a DM with that person."),
			),
			mcp.WithString("thread_ts",
				mcp.Description("Unique identifier of either a thread's parent message or a message in the thread_ts must be the timestamp in format 1234567890.123456 of an existing message with 0 or more replies. Optional, if not provided the message will be added to the channel itself, otherwise it will be added to the thread."),
			),
			mcp.WithString("text",
				mcp.Description("Message text in specified content_type format. Example: 'Hello, world!' for text/plain or '# Hello, world!' for text/markdown."),
			),
			mcp.WithString("content_type",
				mcp.DefaultString("text/markdown"),
				mcp.Description("Content type of the message. Default is 'text/markdown'. Allowed values: 'text/markdown', 'text/plain'. Ignored when blocks is provided."),
			),
			mcp.WithString("blocks",
				mcp.Description("Raw Slack Block Kit JSON array for rich message formatting (rich_text lists, code blocks, etc.). When provided, this takes precedence over text/content_type for rendering. The text parameter becomes the notification fallback text."),
			),
			mcp.WithBoolean("reply_broadcast",
				mcp.DefaultBool(false),
				mcp.Description("Only with thread_ts: also post the thread reply to the channel (Slack's 'Also send to channel'). Use sparingly, it notifies the whole channel. Setting it to true without thread_ts is an error. Default false."),
			),
		), conv((*handler.ConversationsHandler).ConversationsAddMessageHandler))
	}

	if shouldAddTool(ToolFilesUpload, enabledTools, "SLACK_MCP_FILES_UPLOAD_TOOL") {
		reg.add(mcp.NewTool(ToolFilesUpload,
			mcp.WithDescription("Upload a local file, or text as a file, to a public channel, private channel or direct message (DM, or IM) conversation, optionally in a thread. "+
				"The first time a channel or a file location is used in a project, the user is asked to approve it in the session. "+
				"If the user denies the upload, do not retry it. Secret files (keys, .env, credentials, ssh and cloud config) are never uploaded."),
			mcp.WithTitleAnnotation("Upload File"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm. A user ID (Uxxxxxxxxxx) or an @handle with no DM yet starts a DM with that person."),
			),
			mcp.WithString("file_path",
				mcp.Description("Absolute path of a local file to upload. Give exactly one of file_path or content."),
			),
			mcp.WithString("content",
				mcp.Description("UTF-8 text to upload as a file. Requires filename. Give exactly one of file_path or content."),
			),
			mcp.WithString("filename",
				mcp.Description("Name of the file in Slack. Required with content. Defaults to the base name of file_path."),
			),
			mcp.WithString("title",
				mcp.Description("Title of the file in Slack. Defaults to the file name."),
			),
			mcp.WithString("initial_comment",
				mcp.Description("Message posted together with the file."),
			),
			mcp.WithString("thread_ts",
				mcp.Description("Timestamp in format 1234567890.123456 of an existing message: the file is posted in its thread. Optional, if not provided the file is posted in the channel itself."),
			),
		), files((*handler.FilesHandler).FilesUploadHandler))
	}

	if shouldAddTool(ToolConversationsUpdateMessage, enabledTools, "SLACK_MCP_ADD_MESSAGE_TOOL") {
		reg.add(mcp.NewTool(ToolConversationsUpdateMessage,
			mcp.WithDescription("Edit an existing message you sent in a public channel, private channel, or direct message. Identify the message by channel_id and ts (original timestamp). Same formatting options as conversations_add_message."),
			mcp.WithTitleAnnotation("Update Message"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm."),
			),
			mcp.WithString("ts",
				mcp.Required(),
				mcp.Description("Timestamp of the message to edit, in format 1234567890.123456. This is the ts of the message returned when it was originally posted."),
			),
			mcp.WithString("text",
				mcp.Description("New message text in specified content_type format."),
			),
			mcp.WithString("content_type",
				mcp.DefaultString("text/markdown"),
				mcp.Description("Content type of the new message. Default is 'text/markdown'. Allowed values: 'text/markdown', 'text/plain'. Ignored when blocks is provided."),
			),
			mcp.WithString("blocks",
				mcp.Description("Raw Slack Block Kit JSON array for rich message formatting. When provided, this takes precedence over text/content_type for rendering. The text parameter becomes the notification fallback text."),
			),
		), conv((*handler.ConversationsHandler).ConversationsUpdateMessageHandler))
	}

	if shouldAddTool(ToolConversationsDeleteMessage, enabledTools, "SLACK_MCP_DELETE_MESSAGE_TOOL") {
		reg.add(mcp.NewTool(ToolConversationsDeleteMessage,
			mcp.WithDescription("Delete a message that you sent, in a public channel, private channel, or direct message. Identify the message by channel_id and ts. "+
				"Only your own messages are deleted, never other people's. The user may be asked to confirm; if the user keeps the message, do not retry."),
			mcp.WithTitleAnnotation("Delete Message"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm."),
			),
			mcp.WithString("ts",
				mcp.Required(),
				mcp.Description("Timestamp of the message to delete, in format 1234567890.123456."),
			),
			mcp.WithString("thread_ts",
				mcp.Description("Timestamp in format 1234567890.123456 of the thread's parent message. Optional; give it when the message to delete is a reply in a thread, so it can be found."),
			),
		), msgs((*handler.MessagesHandler).ConversationsDeleteMessageHandler))
	}

	if shouldAddTool(ToolReactionsAdd, enabledTools, "SLACK_MCP_REACTION_TOOL") {
		reg.add(mcp.NewTool(ToolReactionsAdd,
			mcp.WithDescription("Add an emoji reaction to a message in a public channel, private channel, or direct message (DM, or IM) conversation."),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm."),
			),
			mcp.WithString("timestamp",
				mcp.Required(),
				mcp.Description("Timestamp of the message to add reaction to, in format 1234567890.123456."),
			),
			mcp.WithString("emoji",
				mcp.Required(),
				mcp.Description("The name of the emoji to add as a reaction (without colons). Example: 'thumbsup', 'heart', 'rocket'."),
			),
		), conv((*handler.ConversationsHandler).ReactionsAddHandler))
	}

	if shouldAddTool(ToolReactionsRemove, enabledTools, "SLACK_MCP_REACTION_TOOL") {
		reg.add(mcp.NewTool(ToolReactionsRemove,
			mcp.WithDescription("Remove an emoji reaction from a message in a public channel, private channel, or direct message (DM, or IM) conversation."),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... aka #general or @username_dm."),
			),
			mcp.WithString("timestamp",
				mcp.Required(),
				mcp.Description("Timestamp of the message to remove reaction from, in format 1234567890.123456."),
			),
			mcp.WithString("emoji",
				mcp.Required(),
				mcp.Description("The name of the emoji to remove as a reaction (without colons). Example: 'thumbsup', 'heart', 'rocket'."),
			),
		), conv((*handler.ConversationsHandler).ReactionsRemoveHandler))
	}

	if shouldAddTool(ToolAttachmentGetData, enabledTools, "SLACK_MCP_ATTACHMENT_TOOL") {
		reg.add(mcp.NewTool(ToolAttachmentGetData,
			mcp.WithDescription("Download an attachment's content by file ID. Returns file metadata and content (text files as-is, binary files as base64). Maximum file size is 5MB."),
			mcp.WithTitleAnnotation("Get Attachment Data"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("file_id",
				mcp.Required(),
				mcp.Description("The ID of the attachment to download, in format Fxxxxxxxxxx. Attachment IDs (with filenames) can be found in the AttachmentIDs field of message metadata when FileCount > 0."),
			),
		), conv((*handler.ConversationsHandler).FilesGetHandler))
	}

	conversationsSearchTool := mcp.NewTool(ToolConversationsSearchMessages,
		mcp.WithDescription("Search messages in a public channel, private channel, or direct message (DM, or IM) conversation using filters. All filters are optional, if not provided then search_query is required."),
		mcp.WithTitleAnnotation("Search Messages"),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("search_query",
			mcp.Description("Search query to filter messages. Example: 'marketing report' or full URL of Slack message e.g. 'https://slack.com/archives/C1234567890/p1234567890123456', then the tool will return a single message matching given URL, herewith all other parameters will be ignored."),
		),
		mcp.WithString("filter_in_channel",
			mcp.Description("Filter messages in a specific public/private channel by its ID or name. Example: 'C1234567890', 'G1234567890', or '#general'. If not provided, all channels will be searched."),
		),
		mcp.WithString("filter_in_im_or_mpim",
			mcp.Description("Filter messages in a direct message (DM) or multi-person direct message (MPIM) conversation by its ID or name. Example: 'D1234567890' or '@username_dm'. If not provided, all DMs and MPIMs will be searched."),
		),
		mcp.WithString("filter_users_with",
			mcp.Description("Filter messages with a specific user by their ID or display name in threads and DMs. Example: 'U1234567890' or '@username'. If not provided, all threads and DMs will be searched."),
		),
		mcp.WithString("filter_users_from",
			mcp.Description("Filter messages from a specific user by their ID or display name. Example: 'U1234567890' or '@username'. If not provided, all users will be searched."),
		),
		mcp.WithString("filter_date_before",
			mcp.Description("Filter messages sent before a specific date in format 'YYYY-MM-DD'. Example: '2023-10-01', 'July', 'Yesterday' or 'Today'. If not provided, all dates will be searched."),
		),
		mcp.WithString("filter_date_after",
			mcp.Description("Filter messages sent after a specific date in format 'YYYY-MM-DD'. Example: '2023-10-01', 'July', 'Yesterday' or 'Today'. If not provided, all dates will be searched."),
		),
		mcp.WithString("filter_date_on",
			mcp.Description("Filter messages sent on a specific date in format 'YYYY-MM-DD'. Example: '2023-10-01', 'July', 'Yesterday' or 'Today'. If not provided, all dates will be searched."),
		),
		mcp.WithString("filter_date_during",
			mcp.Description("Filter messages sent during a specific period in format 'YYYY-MM-DD'. Example: 'July', 'Yesterday' or 'Today'. If not provided, all dates will be searched."),
		),
		mcp.WithBoolean("filter_threads_only",
			mcp.Description("If true, the response will include only messages from threads. Default is boolean false."),
		),
		mcp.WithString("cursor",
			mcp.DefaultString(""),
			mcp.Description("Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request."),
		),
		mcp.WithNumber("limit",
			mcp.DefaultNumber(20),
			mcp.Description("The maximum number of items to return. Must be an integer between 1 and 100."),
		),
	)
	// Only register search tool for non-bot tokens (bot tokens cannot use search.messages API)
	if shouldAddTool(ToolConversationsSearchMessages, enabledTools, "") {
		reg.add(conversationsSearchTool, conv((*handler.ConversationsHandler).ConversationsSearchHandler), requireUserToken)
	}

	if shouldAddTool(ToolUsersSearch, enabledTools, "") {
		reg.add(mcp.NewTool(ToolUsersSearch,
			mcp.WithDescription("Search for users by name, email, display name, or Slack user ID. If a Slack user ID is provided (e.g. U07VCEPP4N5), the user is looked up directly. Returns user details and DM channel ID if available."),
			mcp.WithTitleAnnotation("Search Users"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("query",
				mcp.Required(),
				mcp.Description("Search query - matches against real name, display name, username, email, or a Slack user ID (e.g. U07VCEPP4N5)."),
			),
			mcp.WithNumber("limit",
				mcp.DefaultNumber(10),
				mcp.Description("Maximum number of results to return (1-100). Default is 10."),
			),
		), conv((*handler.ConversationsHandler).UsersSearchHandler))
	}

	// Register unreads tool - gets all unread messages across channels efficiently.
	// Bot tokens (xoxb) don't support unread tracking, so exclude them (same pattern as search tool).
	if shouldAddTool(ToolConversationsUnreads, enabledTools, "") {
		reg.add(mcp.NewTool(ToolConversationsUnreads,
			mcp.WithDescription("Get unread messages across all channels. With browser session tokens (xoxc/xoxd), uses a single API call for complete results. With OAuth user tokens (xoxp), scans a subset of channels per type (limited by max_channels) — results may be partial on large workspaces. Results are prioritized: DMs > group DMs > partner channels > internal channels."),
			mcp.WithTitleAnnotation("Get Unread Messages"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithBoolean("include_messages",
				mcp.Description("If true (default), returns the actual unread messages. If false, returns only a summary of channels with unreads."),
				mcp.DefaultBool(true),
			),
			mcp.WithString("channel_types",
				mcp.Description("Filter by channel type: 'all' (default), 'dm' (direct messages), 'group_dm' (group DMs), 'partner' (ext-* channels), 'internal' (other channels)."),
				mcp.DefaultString("all"),
			),
			mcp.WithNumber("max_channels",
				mcp.Description("Maximum number of channels to fetch unreads from. Default is 50."),
				mcp.DefaultNumber(50),
			),
			mcp.WithNumber("max_messages_per_channel",
				mcp.Description("Maximum messages to fetch per channel. Default is 10."),
				mcp.DefaultNumber(10),
			),
			mcp.WithBoolean("mentions_only",
				mcp.Description("If true, only returns channels where you have @mentions. Default is false."),
				mcp.DefaultBool(false),
			),
			mcp.WithBoolean("include_muted",
				mcp.Description("If true, includes muted channels in results. Default is false (muted channels are excluded, matching Slack app behavior)."),
				mcp.DefaultBool(false),
			),
		), conv((*handler.ConversationsHandler).ConversationsUnreadsHandler), requireUserToken)
	}

	// Register mark tool - marks a channel as read
	if shouldAddTool(ToolConversationsMark, enabledTools, "") {
		reg.add(mcp.NewTool(ToolConversationsMark,
			mcp.WithDescription("Mark a channel or DM as read. If no timestamp is provided, marks all messages as read."),
			mcp.WithTitleAnnotation("Mark as Read"),
			mcp.WithDestructiveHintAnnotation(false),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... (e.g., #general, @username)."),
			),
			mcp.WithString("ts",
				mcp.Description("Timestamp of the message to mark as read up to. If not provided, marks all messages as read."),
			),
		), conv((*handler.ConversationsHandler).ConversationsMarkHandler))
	}

	if shouldAddTool(ToolConversationsLeave, enabledTools, "") {
		reg.add(mcp.NewTool(ToolConversationsLeave,
			mcp.WithDescription("Leave a channel, group conversation, or DM. Cannot leave the #general channel."),
			mcp.WithTitleAnnotation("Leave Channel"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... or @... (e.g., #general, @username)."),
			),
		), conv((*handler.ConversationsHandler).ConversationsLeaveHandler))
	}

	if shouldAddTool(ToolConversationsJoin, enabledTools, "") {
		reg.add(mcp.NewTool(ToolConversationsJoin,
			mcp.WithDescription("Join a public channel. Use channels_list or channels_me to find channel IDs."),
			mcp.WithTitleAnnotation("Join Channel"),
			mcp.WithIdempotentHintAnnotation(true),
			mcp.WithString("channel_id",
				mcp.Required(),
				mcp.Description("ID of the channel in format Cxxxxxxxxxx or its name starting with #... (e.g., #general)."),
			),
		), conv((*handler.ConversationsHandler).ConversationsJoinHandler))
	}
	if shouldAddTool(ToolChannelsList, enabledTools, "") {
		reg.add(mcp.NewTool(ToolChannelsList,
			mcp.WithDescription("Get list of channels"),
			mcp.WithTitleAnnotation("List Channels"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("channel_types",
				mcp.Required(),
				mcp.Description("Comma-separated channel types. Allowed values: 'mpim', 'im', 'public_channel', 'private_channel'. Example: 'public_channel,private_channel,im'"),
			),
			mcp.WithString("sort",
				mcp.Description("Type of sorting. Allowed values: 'popularity' - sort by number of members/participants in each channel."),
			),
			mcp.WithNumber("limit",
				mcp.DefaultNumber(100),
				mcp.Description("The maximum number of items to return. Must be an integer between 1 and 1000 (maximum 999)."), // context fix for cursor: https://github.com/korotovsky/slack-mcp-server/issues/7
			),
			mcp.WithString("cursor",
				mcp.Description("Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request."),
			),
			mcp.WithString("query",
				mcp.Description("Optional keyword to filter channels. Case-insensitive substring match against the fields specified by query_targets. Example: 'marketing' returns channels like #marketing, #marketing-ops."),
			),
			mcp.WithString("query_targets",
				mcp.DefaultString("name"),
				mcp.Description("Comma-separated list of fields to match the query against. Allowed values: 'name', 'topic', 'purpose'. Example: 'name,topic,purpose' to search all fields. Default is 'name'."),
			),
		), chans((*handler.ChannelsHandler).ChannelsHandler))
	}

	if shouldAddTool(ToolChannelsMe, enabledTools, "") {
		reg.add(mcp.NewTool(ToolChannelsMe,
			mcp.WithDescription("List channels you are a member of. Unlike channels_list which returns all workspace channels, this returns only channels you have joined. Useful on large workspaces where channels_list returns thousands of results."),
			mcp.WithTitleAnnotation("My Channels"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("channel_types",
				mcp.Description("Comma-separated channel types. Allowed values: 'mpim', 'im', 'public_channel', 'private_channel'. Default: 'public_channel,private_channel'."),
			),
			mcp.WithNumber("limit",
				mcp.DefaultNumber(100),
				mcp.Description("Maximum number of items to return (1-999)."),
			),
			mcp.WithString("cursor",
				mcp.Description("Cursor for pagination."),
			),
		), chans((*handler.ChannelsHandler).ChannelsMeHandler))
	}

	// User groups tools
	if shouldAddTool(ToolUsergroupsList, enabledTools, "") {
		reg.add(mcp.NewTool(ToolUsergroupsList,
			mcp.WithDescription("List all user groups (subteams) in the Slack workspace. User groups are mention groups like @engineering or @design that notify all members. Use this to discover available groups, check group membership counts, or find a group's ID before joining/updating it. Returns CSV with columns: id, name, handle, description, user_count, is_external."),
			mcp.WithTitleAnnotation("List User Groups"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithBoolean("include_users",
				mcp.Description("Include list of user IDs in each group. Default is false."),
				mcp.DefaultBool(false),
			),
			mcp.WithBoolean("include_count",
				mcp.Description("Include user count for each group. Default is true."),
				mcp.DefaultBool(true),
			),
			mcp.WithBoolean("include_disabled",
				mcp.Description("Include disabled/archived groups. Default is false."),
				mcp.DefaultBool(false),
			),
		), ugs((*handler.UsergroupsHandler).UsergroupsListHandler))
	}

	if shouldAddTool(ToolUsergroupsMe, enabledTools, "") {
		reg.add(mcp.NewTool(ToolUsergroupsMe,
			mcp.WithDescription("Manage your own user group membership. Use action='list' to see which groups you belong to. Use action='join' with a usergroup_id to add yourself to a group (e.g., to receive @mentions). Use action='leave' with a usergroup_id to remove yourself. This is the easiest way to join/leave groups without needing to know the full member list."),
			mcp.WithTitleAnnotation("My User Groups"),
			mcp.WithString("action",
				mcp.Required(),
				mcp.Description("Action to perform: 'list' returns CSV of groups you're a member of, 'join' adds you to a group, 'leave' removes you from a group."),
			),
			mcp.WithString("usergroup_id",
				mcp.Description("ID of the user group (starts with 'S', e.g., 'S0123456789'). Required for 'join' and 'leave' actions. Get IDs from usergroups_list."),
			),
		), ugs((*handler.UsergroupsHandler).UsergroupsMeHandler))
	}

	if shouldAddTool(ToolUsergroupsCreate, enabledTools, "") {
		reg.add(mcp.NewTool(ToolUsergroupsCreate,
			mcp.WithDescription("Create a new user group (mention group) in the Slack workspace. After creation, use usergroups_users_update to add members, or users can join themselves with usergroups_me. The handle becomes the @mention (e.g., handle='engineering' creates @engineering)."),
			mcp.WithTitleAnnotation("Create User Group"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("name",
				mcp.Required(),
				mcp.Description("Display name of the user group (e.g., 'Engineering Team', 'Design Squad')."),
			),
			mcp.WithString("handle",
				mcp.Description("The @mention handle without the @ symbol (e.g., 'engineering' for @engineering). Keep it short and lowercase. If omitted, Slack auto-generates one from the name."),
			),
			mcp.WithString("description",
				mcp.Description("Purpose or description shown in group details (e.g., 'Backend and frontend engineers')."),
			),
			mcp.WithString("channels",
				mcp.Description("Comma-separated channel IDs where this group is commonly mentioned. Members get suggestions to join these channels."),
			),
		), ugs((*handler.UsergroupsHandler).UsergroupsCreateHandler))
	}

	if shouldAddTool(ToolUsergroupsUpdate, enabledTools, "") {
		reg.add(mcp.NewTool(ToolUsergroupsUpdate,
			mcp.WithDescription("Update a user group's metadata: name, handle (@mention), description, or default channels. Does NOT change members - use usergroups_users_update for that. At least one field must be provided."),
			mcp.WithTitleAnnotation("Update User Group"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("usergroup_id",
				mcp.Required(),
				mcp.Description("ID of the user group to update (starts with 'S', e.g., 'S0123456789'). Get IDs from usergroups_list."),
			),
			mcp.WithString("name",
				mcp.Description("New display name for the group."),
			),
			mcp.WithString("handle",
				mcp.Description("New @mention handle (without @). Changing this changes how users mention the group."),
			),
			mcp.WithString("description",
				mcp.Description("New description for the group."),
			),
			mcp.WithString("channels",
				mcp.Description("New default channel IDs (comma-separated). Replaces existing default channels."),
			),
		), ugs((*handler.UsergroupsHandler).UsergroupsUpdateHandler))
	}

	if shouldAddTool(ToolUsergroupsUsersUpdate, enabledTools, "") {
		reg.add(mcp.NewTool(ToolUsergroupsUsersUpdate,
			mcp.WithDescription("Replace all members of a user group with a new list. WARNING: This completely replaces the member list - any user not in the 'users' parameter will be removed. To add/remove just yourself, use usergroups_me instead. To add a single user without removing others, first get current members from usergroups_list with include_users=true, then call this with the combined list."),
			mcp.WithTitleAnnotation("Update User Group Members"),
			mcp.WithDestructiveHintAnnotation(true),
			mcp.WithString("usergroup_id",
				mcp.Required(),
				mcp.Description("ID of the user group (starts with 'S', e.g., 'S0123456789'). Get IDs from usergroups_list."),
			),
			mcp.WithString("users",
				mcp.Required(),
				mcp.Description("Comma-separated user IDs that will become the COMPLETE member list (e.g., 'U0123456789,U9876543210'). All current members not in this list will be removed."),
			),
		), ugs((*handler.UsergroupsHandler).UsergroupsUsersUpdateHandler))
	}

	// Register saved items tools — "Save for Later" panel management.
	// Requires browser session tokens (xoxc/xoxd); not available for bot or OAuth tokens.
	if shouldAddTool(ToolSavedList, enabledTools, "") {
		reg.add(mcp.NewTool(ToolSavedList,
			mcp.WithDescription("List saved items from Slack's 'Save for Later' panel. Returns items the user has saved, with optional message content. Replaces the deprecated stars.list API. Requires browser session tokens (xoxc/xoxd)."),
			mcp.WithTitleAnnotation("List Saved Items"),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithString("filter",
				mcp.Description("Filter saved items: 'saved' (active/in-progress, default), 'completed' (marked done), 'archived'."),
				mcp.DefaultString("saved"),
			),
			mcp.WithNumber("limit",
				mcp.Description("Maximum number of items to return. Auto-paginates. Default is 50."),
				mcp.DefaultNumber(50),
			),
			mcp.WithBoolean("include_messages",
				mcp.Description("If true (default), fetches the actual saved message content. If false, returns metadata only."),
				mcp.DefaultBool(true),
			),
			mcp.WithNumber("max_messages_per_item",
				mcp.Description("Max messages to fetch per saved item (for thread replies). Default is 5."),
				mcp.DefaultNumber(5),
			),
		), saved((*handler.SavedHandler).SavedListHandler), requireBrowserToken)

		if shouldAddTool(ToolSavedUpdate, enabledTools, "") {
			reg.add(mcp.NewTool(ToolSavedUpdate,
				mcp.WithDescription("Update a saved item: mark as completed, set a due date, or both. Use item_id and ts values from saved_list output. Replaces the deprecated stars.add/stars.remove APIs."),
				mcp.WithTitleAnnotation("Update Saved Item"),
				mcp.WithDestructiveHintAnnotation(true),
				mcp.WithString("item_id",
					mcp.Required(),
					mcp.Description("Channel/DM ID where the saved message lives (from saved_list output)."),
				),
				mcp.WithString("ts",
					mcp.Required(),
					mcp.Description("Message timestamp of the saved item (from saved_list output)."),
				),
				mcp.WithString("mark",
					mcp.Description("Set to 'completed' to mark the item as done."),
				),
				mcp.WithNumber("date_due",
					mcp.Description("Unix timestamp for due date/reminder. Set to 0 to clear."),
				),
			), saved((*handler.SavedHandler).SavedUpdateHandler), requireBrowserToken)
		}

		if shouldAddTool(ToolSavedClearCompleted, enabledTools, "") {
			reg.add(mcp.NewTool(ToolSavedClearCompleted,
				mcp.WithDescription("Clear all completed saved items from the 'Save for Later' panel. This is a bulk operation that removes all items with state='completed'."),
				mcp.WithTitleAnnotation("Clear Completed Saved Items"),
				mcp.WithDestructiveHintAnnotation(true),
			), saved((*handler.SavedHandler).SavedClearCompletedHandler), requireBrowserToken)
		}
	}

	reg.addResources()

	return &MCPServer{
		server: s,
		logger: logger,
		reg:    reg,
	}
}

// ActivateWorkspace makes a workspace that started after the server was built
// usable. It returns an error, and marks the workspace as failed, when it
// authenticates to the same Slack team as a workspace that comes earlier in the
// config.
func (s *MCPServer) ActivateWorkspace(name string, p *provider.ApiProvider) error {
	e := s.reg.byName(name)
	if e == nil {
		return fmt.Errorf("unknown workspace %q", name)
	}
	return s.reg.activate(e, p)
}

// SetWorkspaceError records why a workspace is not running. retrying says a
// background retry is under way; without it the error is final.
func (s *MCPServer) SetWorkspaceError(name string, err error, retrying bool) {
	if e := s.reg.byName(name); e != nil {
		e.setFailed(err, retrying)
	}
}

// SetWarmupError records the last cache warm-up failure of a workspace; nil
// clears it. retrying says the warm-up is retried; without it the error is final.
func (s *MCPServer) SetWarmupError(name string, err error, retrying bool) {
	if e := s.reg.byName(name); e != nil {
		e.mu.Lock()
		e.warmErr, e.warmRetrying = err, retrying && err != nil
		e.mu.Unlock()
	}
}

// WorkspaceActive reports whether the workspace is running. A workspace that
// was deactivated (a duplicate team) is not, and its supervisor should stop.
func (s *MCPServer) WorkspaceActive(name string) bool {
	e := s.reg.byName(name)
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.active
}

// WorkspacesReady reports whether every configured workspace is ready.
func (s *MCPServer) WorkspacesReady() bool {
	return s.reg.router.firstNotReady() == nil
}

func (s *MCPServer) ServeSSE(addr string) *server.SSEServer {
	s.logger.Info("Creating SSE server",
		zap.String("context", "console"),
		zap.String("version", version.Version),
		zap.String("build_time", version.BuildTime),
		zap.String("commit_hash", version.CommitHash),
		zap.String("address", addr),
	)
	return server.NewSSEServer(s.server,
		server.WithBaseURL(fmt.Sprintf("http://%s", addr)),
		server.WithSSEContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			ctx = auth.AuthFromRequest(s.logger)(ctx, r)

			return ctx
		}),
	)
}

func (s *MCPServer) ServeHTTP(addr string) *server.StreamableHTTPServer {
	s.logger.Info("Creating HTTP server",
		zap.String("context", "console"),
		zap.String("version", version.Version),
		zap.String("build_time", version.BuildTime),
		zap.String("commit_hash", version.CommitHash),
		zap.String("address", addr),
	)
	return server.NewStreamableHTTPServer(s.server,
		server.WithEndpointPath("/mcp"),
		server.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			ctx = auth.AuthFromRequest(s.logger)(ctx, r)

			return ctx
		}),
	)
}

func (s *MCPServer) ServeStdio() error {
	s.logger.Info("Starting STDIO server",
		zap.String("version", version.Version),
		zap.String("build_time", version.BuildTime),
		zap.String("commit_hash", version.CommitHash),
	)
	err := server.ServeStdio(s.server)
	if err != nil {
		s.logger.Error("STDIO server error", zap.Error(err))
	}
	return err
}

// buildErrorRecoveryMiddleware converts tool handler errors into MCP tool results
// with isError=true, allowing LLMs to see the error and retry with different parameters.
// Without this, errors become JSON-RPC -32603 protocol errors that crash MCP clients.
func buildErrorRecoveryMiddleware(logger *zap.Logger) server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res, err := next(ctx, req)
			if err != nil {
				logger.Warn("Tool call returned error, converting to isError tool result",
					zap.String("tool", req.Params.Name),
					zap.Error(err),
				)
				return mcp.NewToolResultError(err.Error()), nil
			}
			return res, nil
		}
	}
}

func buildLoggerMiddleware(logger *zap.Logger) server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			logger.Info("Request received",
				zap.String("tool", req.Params.Name),
				zap.Any("params", redactedLogParams(req.Params)),
			)

			startTime := time.Now()

			res, err := next(ctx, req)

			duration := time.Since(startTime)

			logger.Info("Request finished",
				zap.String("tool", req.Params.Name),
				zap.Duration("duration", duration),
			)

			return res, err
		}
	}
}

// redactedArguments lists, per tool, the arguments whose values must never
// reach a log: file text and message text of uploads and drafts. Add every new
// tool that takes such content here.
var redactedArguments = map[string][]string{
	ToolFilesUpload:  {"content", "initial_comment"},
	ToolDraftsCreate: {"text"},

	ToolConversationsAddMessage:    {"text", "blocks"},
	ToolConversationsUpdateMessage: {"text", "blocks"},
}

// redactedLogParams returns a copy of the call parameters that is safe to log:
// for the tools in redactedArguments the sensitive values are replaced with
// their length. Other tools are logged as they are.
func redactedLogParams(params mcp.CallToolParams) mcp.CallToolParams {
	secret, ok := redactedArguments[params.Name]
	if !ok {
		return params
	}
	args, ok := params.Arguments.(map[string]any)
	if !ok {
		// Unknown shape: log nothing rather than risk the content.
		params.Arguments = "[redacted]"
		return params
	}
	safe := make(map[string]any, len(args))
	for k, v := range args {
		safe[k] = v
	}
	for _, k := range secret {
		if v, present := safe[k]; present {
			safe[k] = fmt.Sprintf("[redacted, %d chars]", len(fmt.Sprint(v)))
		}
	}
	params.Arguments = safe
	return params
}
