# Slack MCP Server
[![Trust Score](https://archestra.ai/mcp-catalog/api/badge/quality/korotovsky/slack-mcp-server)](https://archestra.ai/mcp-catalog/korotovsky__slack-mcp-server)

Model Context Protocol (MCP) server for Slack Workspaces. The most powerful MCP Slack server — supports Stdio, SSE and HTTP transports, proxy settings, DMs, Group DMs, Smart History fetch (by date or count), may work via OAuth or in complete stealth mode with no permissions and scopes in Workspace 😏.

> [!IMPORTANT]  
> We need your support! Each month, over 30,000 engineers visit this repository, and more than 9,000 are already using it.
> 
> If you appreciate the work our [contributors](https://github.com/korotovsky/slack-mcp-server/graphs/contributors) have put into this project, please consider giving the repository a star.

This feature-rich Slack MCP Server has:
- **Stealth and OAuth Modes**: Run the server without requiring additional permissions or bot installations (stealth mode), or use secure OAuth tokens for access without needing to refresh or extract tokens from the browser (OAuth mode).
- **Enterprise Workspaces Support**: Possibility to integrate with Enterprise Slack setups.
- **Channel and Thread Support with `#Name` `@Lookup`**: Fetch messages from channels and threads, including activity messages, and retrieve channels using their names (e.g., #general) as well as their IDs.
- **Smart History**: Fetch messages with pagination by date (d1, 7d, 1m) or message count.
- **Unread Messages**: Get all unread messages across channels efficiently with priority sorting (DMs > partner channels > internal), @mention filtering, and mark-as-read support.
- **Search Messages**: Search messages in channels, threads, and DMs using various filters like date, user, and content.
- **Safe File Uploads**: `files_upload` is off by default. You approve each channel and file location in your Claude session, secret files can never be uploaded, and approvals are saved per project.
- **Safe Message Posting**: The `conversations_add_message` tool is disabled by default for safety. Enable it via an environment variable, with optional channel restrictions.
- **DM and Group DM support**: Retrieve direct messages and group direct messages.
- **Embedded user information**: Embed user information in messages, for better context.
- **Cache support**: Cache users and channels for faster access.
- **Stdio/SSE/HTTP Transports & Proxy Support**: Use the server with any MCP client that supports Stdio, SSE or HTTP transports, and configure it to route outgoing requests through a proxy if needed.

### Analytics Demo

![Analytics](images/feature-1.gif)

### Add Message Demo

![Add Message](images/feature-2.gif)

## Tools

### 1. conversations_history:
Get messages from the channel (or DM) by channel_id, the last row/column in the response is used as 'cursor' parameter for pagination if not empty
- **Parameters:**
  - `channel_id` (string, required):     - `channel_id` (string): ID of the channel in format Cxxxxxxxxxx or its name starting with `#...` or `@...` aka `#general` or `@username_dm`.
  - `include_activity_messages` (boolean, default: false): If true, the response will include activity messages such as `channel_join` or `channel_leave`. Default is boolean false.
  - `cursor` (string, optional): Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request.
  - `limit` (string, default: "1d"): Limit of messages to fetch in format of maximum ranges of time (e.g. 1d - 1 day, 1w - 1 week, 30d - 30 days, 90d - 90 days which is a default limit for free tier history) or number of messages (e.g. 50). Must be empty when 'cursor' is provided.

### 2. conversations_replies:
Get a thread of messages posted to a conversation by channelID and `thread_ts`, the last row/column in the response is used as `cursor` parameter for pagination if not empty.
- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...` aka `#general` or `@username_dm`.
  - `thread_ts` (string, required): Unique identifier of either a thread’s parent message or a message in the thread. ts must be the timestamp in format `1234567890.123456` of an existing message with 0 or more replies.
  - `include_activity_messages` (boolean, default: false): If true, the response will include activity messages such as 'channel_join' or 'channel_leave'. Default is boolean false.
  - `cursor` (string, optional): Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request.
  - `limit` (string, default: "1d"): Limit of messages to fetch in format of maximum ranges of time (e.g. 1d - 1 day, 1w - 1 week, 30d - 30 days, 90d - 90 days which is a default limit for free tier history) or number of messages (e.g. 50). Must be empty when 'cursor' is provided.

### 3. conversations_add_message
Add a message to a public channel, private channel, or direct message (DM, or IM) conversation by channel_id and thread_ts.

> **Note:** Posting messages is disabled by default for safety. To enable, set the `SLACK_MCP_ADD_MESSAGE_TOOL` environment variable. If set to a comma-separated list of channel IDs, posting is enabled only for those specific channels. See the Environment Variables section below for details.

> **Starting a DM:** `channel_id` may also be a user ID (`Uxxxxxxxxxx`) or an `@handle` of a person you have no DM with yet. The server then starts the DM (Slack `conversations.open`, which shows nothing to the other person) and posts there. The channel list in `SLACK_MCP_ADD_MESSAGE_TOOL` is checked against the new `D...` ID. `conversations_update_message` and the other tools do not do this.

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...` aka `#general` or `@username_dm`.
  - `thread_ts` (string, optional): Unique identifier of either a thread’s parent message or a message in the thread_ts must be the timestamp in format `1234567890.123456` of an existing message with 0 or more replies. Optional, if not provided the message will be added to the channel itself, otherwise it will be added to the thread.
  - `payload` (string, required): Message payload in specified content_type format. Example: 'Hello, world!' for text/plain or '# Hello, world!' for text/markdown.
  - `content_type` (string, default: "text/markdown"): Content type of the message. Default is 'text/markdown'. Allowed values: 'text/markdown', 'text/plain'.
  - `reply_broadcast` (boolean, default: false): When posting a threaded reply (`thread_ts` is set), also make the reply visible in the channel ("also send to channel"). Use sparingly: it notifies the whole channel. Setting it to `true` without `thread_ts` returns an error.

### 4. conversations_search_messages
Search messages in a public channel, private channel, or direct message (DM, or IM) conversation using filters. All filters are optional, if not provided then search_query is required.

> **Note**: This tool is not available when using bot tokens (`xoxb-*`). Bot tokens cannot use the `search.messages` API.
- **Parameters:**
  - `search_query` (string, optional): Search query to filter messages. Example: 'marketing report' or full URL of Slack message e.g. 'https://slack.com/archives/C1234567890/p1234567890123456', then the tool will return a single message matching given URL, herewith all other parameters will be ignored.
  - `filter_in_channel` (string, optional): Filter messages in a specific channel by its ID or name. Example: `C1234567890` or `#general`. If not provided, all channels will be searched.
  - `filter_in_im_or_mpim` (string, optional): Filter messages in a direct message (DM) or multi-person direct message (MPIM) conversation by its ID or name. Example: `D1234567890` or `@username_dm`. If not provided, all DMs and MPIMs will be searched.
  - `filter_users_with` (string, optional): Filter messages with a specific user by their ID or display name in threads and DMs. Example: `U1234567890` or `@username`. If not provided, all threads and DMs will be searched.
  - `filter_users_from` (string, optional): Filter messages from a specific user by their ID or display name. Example: `U1234567890` or `@username`. If not provided, all users will be searched.
  - `filter_date_before` (string, optional): Filter messages sent before a specific date in format `YYYY-MM-DD`. Example: `2023-10-01`, `July`, `Yesterday` or `Today`. If not provided, all dates will be searched.
  - `filter_date_after` (string, optional): Filter messages sent after a specific date in format `YYYY-MM-DD`. Example: `2023-10-01`, `July`, `Yesterday` or `Today`. If not provided, all dates will be searched.
  - `filter_date_on` (string, optional): Filter messages sent on a specific date in format `YYYY-MM-DD`. Example: `2023-10-01`, `July`, `Yesterday` or `Today`. If not provided, all dates will be searched.
  - `filter_date_during` (string, optional): Filter messages sent during a specific period in format `YYYY-MM-DD`. Example: `July`, `Yesterday` or `Today`. If not provided, all dates will be searched.
  - `filter_threads_only` (boolean, default: false): If true, the response will include only messages from threads. Default is boolean false.
  - `cursor` (string, default: ""): Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request.
  - `limit` (number, default: 20): The maximum number of items to return. Must be an integer between 1 and 100.

### 5. channels_list:
Get list of channels
- **Parameters:**
  - `channel_types` (string, required): Comma-separated channel types. Allowed values: `mpim`, `im`, `public_channel`, `private_channel`. Example: `public_channel,private_channel,im`
  - `sort` (string, optional): Type of sorting. Allowed values: `popularity` - sort by number of members/participants in each channel.
  - `limit` (number, default: 100): The maximum number of items to return. Must be an integer between 1 and 1000 (maximum 999).
  - `cursor` (string, optional): Cursor for pagination. Use the value of the last row and column in the response as next_cursor field returned from the previous request.

### 6. reactions_add:
Add an emoji reaction to a message in a public channel, private channel, or direct message (DM, or IM) conversation.

> **Note:** Adding reactions is disabled by default for safety. To enable, set the `SLACK_MCP_REACTION_TOOL` environment variable. If set to a comma-separated list of channel IDs, reactions are enabled only for those specific channels. See the Environment Variables section below for details.

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...` aka `#general` or `@username_dm`.
  - `timestamp` (string, required): Timestamp of the message to add reaction to, in format `1234567890.123456`.
  - `emoji` (string, required): The name of the emoji to add as a reaction (without colons). Example: `thumbsup`, `heart`, `rocket`.

### 7. reactions_remove:
Remove an emoji reaction from a message in a public channel, private channel, or direct message (DM, or IM) conversation.

> **Note:** Removing reactions follows the same permission model as `reactions_add`. To enable, set the `SLACK_MCP_REACTION_TOOL` environment variable.

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...` aka `#general` or `@username_dm`.
  - `timestamp` (string, required): Timestamp of the message to remove reaction from, in format `1234567890.123456`.
  - `emoji` (string, required): The name of the emoji to remove as a reaction (without colons). Example: `thumbsup`, `heart`, `rocket`.

### 8. users_search:
Search for users by name, email, or display name. Returns user details and DM channel ID if available.

> **Note:** For OAuth tokens (`xoxp`/`xoxb`), this tool searches the local users cache using pattern matching. For browser session tokens (`xoxc`/`xoxd`), it uses the Slack edge API for real-time search.

- **Parameters:**
  - `query` (string, required): Search query - matches against real name, display name, username, or email.
  - `limit` (number, default: 10): Maximum number of results to return (1-100).

- **Returns:** CSV with fields:
  - `UserID`: User ID (e.g., `U1234567890`)
  - `UserName`: Slack username
  - `RealName`: User's real name
  - `DisplayName`: User's display name
  - `Email`: User's email address
  - `Title`: User's job title
  - `DMChannelID`: DM channel ID if available in cache (for quick messaging)

### 9. usergroups_list:
List all user groups (subteams) in the workspace.

- **Parameters:**
  - `include_users` (boolean, default: false): Include list of user IDs in each group.
  - `include_count` (boolean, default: true): Include user count for each group.
  - `include_disabled` (boolean, default: false): Include disabled/archived groups.

- **Returns:** CSV with fields: id, name, handle, description, user_count, is_external

> **Required OAuth scopes:** `usergroups:read`

### 10. usergroups_create:
Create a new user group in the workspace.

- **Parameters:**
  - `name` (string, required): Name of the user group (e.g., "Engineering Team").
  - `handle` (string, optional): Mention handle without @ (e.g., "engineering"). If not provided, Slack will auto-generate one.
  - `description` (string, optional): Purpose or description of the group.
  - `channels` (string, optional): Comma-separated channel IDs for default channels where group mentions will be highlighted.

- **Returns:** JSON with created group details (id, name, handle, description)

> **Required OAuth scopes:** `usergroups:write`

### 11. usergroups_update:
Update an existing user group's metadata.

- **Parameters:**
  - `usergroup_id` (string, required): ID of the user group (e.g., "S1234567890").
  - `name` (string, optional): New name for the group.
  - `handle` (string, optional): New mention handle.
  - `description` (string, optional): New description.
  - `channels` (string, optional): New default channels (comma-separated IDs). This replaces existing default channels.

- **Returns:** JSON with updated group details

> **Required OAuth scopes:** `usergroups:write`

### 12. usergroups_users_update:
Update the members of a user group. This replaces all existing members.

- **Parameters:**
  - `usergroup_id` (string, required): ID of the user group (e.g., "S1234567890").
  - `users` (string, required): Comma-separated user IDs to set as members (e.g., "U123,U456,U789").

- **Returns:** JSON with updated group details including new user list

> **Required OAuth scopes:** `usergroups:write`

### 13. usergroups_me:
Manage your user group membership: list groups you're in, join a group, or leave a group.

- **Parameters:**
  - `action` (string, required): Action to perform - `list` to see your groups, `join` to add yourself, `leave` to remove yourself.
  - `usergroup_id` (string, optional): ID of the user group (e.g., "S1234567890"). Required for `join` and `leave` actions.

- **Returns:**
  - For `list`: CSV with groups you're a member of
  - For `join`/`leave`: JSON with result message and updated group info

> **Required OAuth scopes:** `usergroups:read` (for list), `usergroups:read` + `usergroups:write` (for join/leave)

### 14. conversations_unreads
Get unread messages across all channels efficiently. Uses a single API call to identify channels with unreads, then fetches only those messages. Results are prioritized: DMs > partner channels (Slack Connect) > internal channels.

> **Note:** This tool works best with browser session tokens (`xoxc`/`xoxd`), which use the efficient `client.counts` API. For standard OAuth tokens (`xoxp`), a fallback method using `conversations.info` is used, which requires one API call per channel and may be slower for large workspaces. Not available with bot tokens (`xoxb`).

- **Parameters:**
  - `include_messages` (boolean, default: true): If true, returns the actual unread messages. If false, returns only a summary of channels with unreads.
  - `channel_types` (string, default: "all"): Filter by channel type: `all`, `dm` (direct messages), `group_dm` (group DMs), `partner` (externally shared channels), `internal` (regular workspace channels).
  - `max_channels` (number, default: 50): Maximum number of channels to fetch unreads from.
  - `max_messages_per_channel` (number, default: 10): Maximum messages to fetch per channel.
  - `mentions_only` (boolean, default: false): If true, only returns channels where you have @mentions. Note: This filter only works with browser tokens; OAuth tokens will return all unread channels.

### 15. conversations_mark
Mark a channel or DM as read.

> **Note:** Marking messages as read is disabled by default for safety. To enable, set the `SLACK_MCP_MARK_TOOL` environment variable to `true` or `1`. See the Environment Variables section below for details.

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...` (e.g., `#general`, `@username`).
  - `ts` (string, optional): Timestamp of the message to mark as read up to. If not provided, marks all messages as read.

### 16. saved_list
List saved items from Slack's "Save for Later" panel. Returns items the user has saved, with optional message content. This replaces the deprecated `stars.list` API ([changelog](https://api.slack.com/changelog/2023-07-its-later-already-for-stars-and-reminders)).

> **Note:** This tool requires browser session tokens (`xoxc`/`xoxd`). It is not available with standard OAuth (`xoxp`) or bot (`xoxb`) tokens.

- **Parameters:**
  - `filter` (string, default `"saved"`): Filter saved items: `"saved"` (active/in-progress), `"completed"` (marked done), `"archived"`.
  - `limit` (number, default `50`): Maximum number of items to return. Auto-paginates.
  - `include_messages` (boolean, default `true`): If true, fetches the actual saved message content. If false, returns metadata only.
  - `max_messages_per_item` (number, default `5`): Max messages to fetch per saved item (for thread replies).

### 17. saved_update
Update a saved item: mark as completed, set a due date/reminder, or both. Use `item_id` and `ts` values from `saved_list` output. This replaces the deprecated `stars.add`/`stars.remove` APIs.

> **Note:** This tool requires browser session tokens (`xoxc`/`xoxd`). It is not available with standard OAuth (`xoxp`) or bot (`xoxb`) tokens.

- **Parameters:**
  - `item_id` (string, required): Channel/DM ID where the saved message lives (from `saved_list` output).
  - `ts` (string, required): Message timestamp of the saved item (from `saved_list` output).
  - `mark` (string, optional): Set to `"completed"` to mark the item as done.
  - `date_due` (number, optional): Unix timestamp for due date/reminder. Set to `0` to clear.

### 18. saved_clear_completed
Clear all completed saved items from the "Save for Later" panel. This is a bulk operation that removes all items with `state="completed"`.

> **Note:** This tool requires browser session tokens (`xoxc`/`xoxd`). It is not available with standard OAuth (`xoxp`) or bot (`xoxb`) tokens.

- **Parameters:** None.

### 19. files_upload
Upload a local file, or text as a file, to a public channel, private channel or direct message (DM, or IM) conversation, optionally in a thread.

> **Note:** Uploading is disabled by default. To enable it, set `SLACK_MCP_FILES_UPLOAD_TOOL` (or list `files_upload` in `SLACK_MCP_ENABLED_TOOLS`). The first time a channel or a file location is used in a project, you approve it in your Claude session, and the approval is saved for that project. See [Uploading files and approvals](#uploading-files-and-approvals).

> **Starting a DM:** `channel_id` may also be a user ID (`Uxxxxxxxxxx`) or an `@handle` of a person you have no DM with yet. The server starts the DM first, then the usual policy and approval checks run on the new `D...` ID, and the dialog names the person (`DM @anna (D123)`).

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...` aka `#general` or `@username_dm`.
  - `file_path` (string, one of `file_path` or `content`): Absolute path of a local file.
  - `content` (string, one of `file_path` or `content`): UTF-8 text to upload as a file. Needs `filename`.
  - `filename` (string, required with `content`): Name of the file in Slack. With `file_path` it defaults to the base name of the file.
  - `title` (string, optional): Title of the file in Slack.
  - `initial_comment` (string, optional): Message posted together with the file.
  - `thread_ts` (string, optional): Timestamp in format `1234567890.123456` of an existing message. The file is posted in its thread.
  - `workspace` (string, optional, many-workspaces mode only): Which workspace to use.

### 20. conversations_update_message
Edit a message you sent, in a public channel, private channel or direct message. The message is identified by `channel_id` and `ts`. Taken from upstream pull request #303.

> **Note:** Editing is disabled by default. It is switched on and limited to channels by the same `SLACK_MCP_ADD_MESSAGE_TOOL` variable as `conversations_add_message` (or by listing the tool in `SLACK_MCP_ENABLED_TOOLS`).

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...`.
  - `ts` (string, required): Timestamp of the message to edit, in format `1234567890.123456`. Send it as a string.
  - `text` (string): New message text in the given `content_type`. Give `text` or `blocks`.
  - `content_type` (string, default: "text/markdown"): `text/markdown` or `text/plain`. Ignored when `blocks` is given.
  - `blocks` (string, optional): Raw Slack Block Kit JSON array. Takes precedence over `text` for rendering.
  - `workspace` (string, optional, many-workspaces mode only): Which workspace to use.

### 21. conversations_delete_message
Delete a message that **you** sent. The tool first reads the message and refuses when its author is not the authenticated user, so it never deletes other people's messages, even with a token that could (workspace admins). Messages from bots and apps are refused too.

> **Note:** Deleting is disabled by default. To enable it, set `SLACK_MCP_DELETE_MESSAGE_TOOL` to `true`, or to a comma-separated list of channel IDs (or `!C123` to block channels), or list `conversations_delete_message` in `SLACK_MCP_ENABLED_TOOLS`. If your MCP client supports elicitation, you are asked to confirm each delete (the dialog shows the channel, the first 200 characters of the text and the timestamp). Only an explicit `delete` deletes; declining, cancelling or no answer keeps the message. A client without elicitation support cannot ask, so setting the variable is the consent and the message is deleted.

- **Parameters:**
  - `channel_id` (string, required): ID of the channel in format `Cxxxxxxxxxx` or its name starting with `#...` or `@...`.
  - `ts` (string, required): Timestamp of the message to delete, in format `1234567890.123456`.
  - `thread_ts` (string, optional): Timestamp of the thread's parent message. Give it when the message is a reply in a thread, so that it can be found.
  - `workspace` (string, optional, many-workspaces mode only): Which workspace to use.

### 22. drafts_create
Save an **unsent** draft in a channel, DM or thread. Nothing is posted: the user reviews and sends it from Slack's "Drafts & sent". Optional local files are uploaded privately and only shared when the user sends the draft. Disabled unless `SLACK_MCP_DRAFTS_TOOL` is set or the tool is listed in `SLACK_MCP_ENABLED_TOOLS`.

> **Note:** Slack only serves drafts to browser session tokens (`xoxc`/`xoxd`). With `SLACK_MCP_XOXC_TOKEN`/`SLACK_MCP_XOXD_TOKEN` this works as is. With an OAuth token in single-workspace mode, set `SLACK_MCP_SESSION_CREDS_COMMAND` to the path of an executable (no arguments) that prints `{"xoxc": "...", "d": "..."}`. Local files in `file_paths` go through the same checks and approvals as `files_upload`; see [Drafts and attachment approvals](#drafts-and-attachment-approvals).

> **Starting a DM:** `channel_id` may also be a user ID (`Uxxxxxxxxxx`) or an `@handle` of a person you have no DM with yet. The server starts the DM first, then the `SLACK_MCP_DRAFTS_TOOL` list is checked against the new `D...` ID.

- **Parameters:**
  - `channel_id` (string, required): Channel or DM ID, or `#name` / `@username_dm`.
  - `text` (string, required): Paragraphs, `- ` bullets (two-space indent for nesting), `**bold**`, `` `code` `` and `[text](url)` links, converted to Slack rich text.
  - `thread_ts` (string, optional): Parent message timestamp in format `1234567890.123456`, to draft a thread reply.
  - `reply_broadcast` (boolean, optional): For thread replies, also send to the channel when the draft is sent. Only with `thread_ts`; `true` without it is an error.
  - `file_paths` (string, optional): Comma-separated absolute paths of local files to attach. Sensitive files are refused and the file locations need your approval in the session.
  - `file_ids` (string, optional): Comma-separated IDs of files already in Slack.
  - `replace_draft_id` (string, optional): Slack keeps one unsent draft per channel; pass the existing draft's ID (from `drafts_list`) to replace it.

### 23. drafts_list
List the user's unsent drafts: ID, channel, thread, text preview and attached file IDs. Same session requirement as `drafts_create`.

- **Parameters:**
  - `channel_id` (string, optional): Only list drafts for this channel or DM.

### 24. drafts_delete
Delete one unsent draft. Attached files are kept. Same session requirement as `drafts_create`.

- **Parameters:**
  - `draft_id` (string, required): Draft ID from `drafts_list`.

## Many workspaces from one server

By default the server talks to one Slack workspace, taken from the `SLACK_MCP_*_TOKEN` environment variables. To serve several workspaces from one process, set `SLACK_MCP_WORKSPACES_FILE` to a JSON file:

```json
{
  "default_workspace": "pro",
  "workspaces": [
    { "name": "hw",  "xoxc_token": "xoxc-...", "xoxd_token": "xoxd-..." },
    { "name": "pro", "xoxp_token": "xoxp-..." }
  ]
}
```

- `name` is required and unique. It must match `^[a-z0-9][a-z0-9_-]{0,31}$`.
- The token fields are `xoxp_token`, `xoxb_token`, `xoxc_token` and `xoxd_token`, with the same rules and priority as the matching `SLACK_MCP_*_TOKEN` variables (`xoxp`, then `xoxb`, then `xoxc` together with `xoxd`).
- `default_workspace` is optional and must name a configured workspace. It is used only by read tools (see below).
- The file holds secrets. The server refuses to start if group or others can read or write it; run `chmod 600 <path>`.
- A bad config (invalid JSON, bad or duplicate names, unknown default, a workspace without usable tokens, no workspaces, wrong file mode) stops startup.
- `SLACK_MCP_USERS_CACHE` and `SLACK_MCP_CHANNELS_CACHE` are ignored in this mode (the server logs a warning). Each workspace caches under its own team ID.
- Without `SLACK_MCP_WORKSPACES_FILE` nothing changes: tool schemas are the same and there is no `workspace` argument.
- Policy variables (`SLACK_MCP_ADD_MESSAGE_TOOL`, `SLACK_MCP_DELETE_MESSAGE_TOOL`, `SLACK_MCP_FILES_UPLOAD_TOOL`, `SLACK_MCP_REACTION_TOOL`, `SLACK_MCP_ENABLED_TOOLS` and the others) stay global. Channel IDs are unique across workspaces, so one allow-list can name channels from any workspace.

### The `workspace` argument

Every tool is listed once and gets an optional string argument `workspace`, an enum of the configured names. Its description lists each name with the Slack team name (for example `hw = HouseWorks, pro = Procedure`). `workspaces_list` takes no arguments and has no `workspace` argument.

### How the workspace is chosen

For each call the server decides in this order:

1. `workspace` given: that workspace. An unknown name is an error that lists the valid names.
2. The tool has a `channel_id` argument:
   - A channel ID (starts with `C`, `D` or `G`) is looked up in every workspace's channel cache. If exactly one workspace has it, that one is used.
   - A name (`#general`, `@user`) is looked up by name in every workspace. Exactly one match is used.
   - More than one match is an error: `channel X exists in hw and pro; pass workspace`.
   - For read tools, a workspace whose cache is not ready counts as no match; the lookup never waits. Write tools are refused while any workspace is not ready (see below).
3. Read tools only: `default_workspace`, if set.
4. Otherwise an error: `pass workspace (one of: hw, pro)`.

Write tools never use `default_workspace`. They need an explicit `workspace` or a channel that exists in exactly one workspace. Two more safety rules apply to write tools:

- A write is placed from the channel only when every configured workspace is ready. If one is still loading its caches, or is in error, the call fails with `workspace hw is not ready (starting); pass workspace explicitly`, because that workspace could hold the same channel name or ID. Read tools keep inferring from the ready workspaces.
- If you pass `workspace` and `channel_id` is a channel ID that is not in that workspace's cache but is in another ready workspace's cache, the call fails (`channel C123 belongs to workspace pro, not hw`). The same holds for a user ID (`user U123 belongs to workspace pro, not hw`). Without `workspace`, a user ID, or an `@handle` that is no DM or channel anywhere, is looked up in each workspace's users cache; exactly one match picks that workspace, more than one is an error. The write tools are `conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `drafts_create`, `drafts_delete`, `reactions_add`, `reactions_remove`, `conversations_mark`, `conversations_join`, `conversations_leave`, `usergroups_create`, `usergroups_update`, `usergroups_users_update`, `usergroups_me`, `saved_update` and `saved_clear_completed`. Tools without a `channel_id` (such as `usergroups_update` and `saved_update`) always need `workspace`. Because `channel_id` is read from the cache, a channel that is not cached yet (or any call under `--no-cache`) needs `workspace` too.

Search tools and unread tracking are not available for bot tokens, and saved items need `xoxc`/`xoxd` tokens. In multi-workspace mode such a tool is listed if at least one configured workspace can use it (decided from the token types in the file, not from which workspaces have started); a call routed to a workspace that cannot returns a clear error. The set of tools and the `workspace` enum never change while the server runs. The team names in the `workspace` description are those known when the server starts.

### `workspaces_list`

Registered only in multi-workspace mode, and always, even when `SLACK_MCP_ENABLED_TOOLS` or `--enabled-tools` is set (naming it there is ignored; in single-workspace mode it is ignored with a warning). Returns CSV with the columns `name, team, team_id, user, user_id, default, status`. `status` is `ready`, `starting` (caches still loading) or `error: <message>`.

### When one workspace fails

One workspace failing does not stop the others, and the HTTP and SSE servers never wait for workspaces to start.

- Only a known permanent auth or account error from Slack (`invalid_auth`, `not_authed`, `token_revoked`, `token_expired`, `account_inactive`, `no_permission`, `missing_scope`, `not_allowed_token_type`, `team_access_not_granted`, `user_removed_from_team`, `team_disabled`, `ekm_access_denied`, `invalid_cookie`) or a configuration error is final. The workspace is marked `error: <reason>` and is not retried; fix the token and restart.
- Everything else is retried in the background with exponential backoff, starting at 2 seconds and capped at 5 minutes, until it works: network or DNS failures, timeouts, HTTP 5xx, rate limits, unknown Slack error codes and responses that cannot be parsed. This covers a service that starts at login before the network is up. While it retries, the status is `error: <reason> (retrying in the background)`. When a retry works, the workspace is used without a restart.
- A failed cache warm-up is retried the same way, unless the error is a permanent auth error: then it is final, with status `error: cache warm-up failed: <reason>` and no retry text. A workspace that is dropped as a duplicate team stops warming up. Until it works the status is `error: cache warm-up failed: <reason> (retrying in the background)`, and calls to that workspace fail with the same text. A later success clears it.
- If two entries authenticate to the same Slack team, the later one in the file is marked `error: duplicate of <name> (same team)`.
- Calls routed to a workspace that is not usable return `workspace hw is unavailable: <reason>`.
- With the `stdio` transport the server waits until every workspace is ready or has failed at least once, so a workspace that keeps retrying does not block it.

### Resources

In multi-workspace mode the resources are registered once per configured workspace, using the configured name in the URI: `slack://hw/channels`, `slack://hw/users`, `slack://pro/channels`, `slack://pro/users`. In single-workspace mode the URI uses the Slack subdomain, as before.

## When the browser tokens expire

When the browser session ends, a workspace fails with `invalid_auth`. If you run the local macOS service (`make install-local`), you can send fresh tokens to it from your own Chrome. The same popup adds a Slack workspace to the server, or points a workspace name to another Slack workspace.

**Set up once**

1. In this repository, run `make install-token-helper`. It needs python3 3.10 or later.
2. In Chrome, open `chrome://extensions` and turn on **Developer mode** (top right).
3. Click **Load unpacked** and select the `extension/` folder of this repository.

The helper runs from this checkout. If you move the folder, run `make install-token-helper` again. To remove it, run `make install-token-helper ARGS=--uninstall` and remove the extension in Chrome. After you update this repository, run `make install-token-helper` again and reload the extension in `chrome://extensions`. The helper refuses a request from another version.

**Each time the tokens expire**

1. In Chrome, sign in to each Slack workspace at [app.slack.com](https://app.slack.com). If your Chrome binds Slack sign-ins to your Mac, use the separate profile in **Sign in for the server in a separate Chrome profile** below.
2. Click the **Slack MCP tokens** icon and wait until it has checked your sign-ins.
3. Leave the workspaces you want ticked and press **Save and restart**. It can take a minute, and it goes on if you close the popup. Open the popup again within a minute to see the result.

### Sign in for the server in a separate Chrome profile

Recent Chrome versions bind a Slack sign-in to your Mac. This is Chrome's Device Bound Session Credentials. Slack then sets a short-lived cookie, `dbd`, that only that Chrome can renew, with a key in the Mac's secure hardware. The server cannot renew it. Slack refuses the server's requests with `403 Forbidden`, and after about 30 seconds it ends the session: Slack signs you out in Chrome too. `SLACK_MCP_USER_AGENT` and `SLACK_MCP_CUSTOM_TLS` do not change this.

To see if your sign-in is bound, open Slack in Chrome, open DevTools, and look under **Application > Cookies** for a cookie named `dbd` on `.slack.com`. If it is there, the server cannot use that sign-in.

Sign in for the server in a separate Chrome profile that has the feature turned off. Your normal Chrome keeps it on.

1. Start the profile. It works while your normal Chrome is open:

   ```sh
   P="$HOME/.config/slack-mcp/chrome-profile"
   mkdir -p "$P/NativeMessagingHosts" && chmod 700 "$P"
   cp "$HOME/Library/Application Support/Google/Chrome/NativeMessagingHosts/com.slack_mcp.tokens.json" "$P/NativeMessagingHosts/"
   open -na "Google Chrome" --args --user-data-dir="$P" \
     --disable-features=DeviceBoundSessions,EnableBoundSessionCredentials \
     --no-first-run --no-default-browser-check
   ```

   Run `make install-token-helper` first, because the `cp` line copies the file it writes. The copy is there in case Chrome looks for the helper in the profile folder.
2. In the new window, sign in to each Slack workspace.
3. Before you save, check that there is no `dbd` cookie (see above). If there is one, quit every window of this profile and start it again with the command.
4. Load the extension in this profile too (`chrome://extensions`, **Developer mode**, **Load unpacked**, the `extension/` folder), then save as in **Each time the tokens expire**.

Always start this profile with the command above. The feature is on again if you open the profile another way, and Chrome ignores the flags if a window of this profile is already open. Do not sign out of Slack in this profile: that ends the session the server uses.

### What the popup shows

- **Used by your MCP**: Slack workspaces that a workspace name of the server points to, with how the server last started each one. They are ticked. Saving one gets it fresh tokens.
- **Not used yet**: other Slack workspaces you are signed in to. Nothing is saved for them unless you tick them.
- **Signed out**: Slack workspaces whose sign-in did not pass the check, with Slack's error. Sign in again at the address shown, then open the popup again.
- A line for each workspace name that has no matching sign-in in this Chrome.

Each row says which Slack user you are signed in as. For a ticked row, the popup warns you when the server last signed in as another user, because saving makes it act as the user in Chrome.

### Add a workspace

Tick it under **Not used yet**. The popup suggests a name from its Slack address (`arca-fko4122` gives `arca`). A name has lower-case letters, digits, `-` and `_`, at most 32, and starts with a letter or digit. The new workspace goes at the end of the workspaces file. The default workspace does not change.

### Move a name to another Slack workspace

If a company moves to a new Slack workspace, sign in to the new one, tick it under **Not used yet** and pick the existing name under **or use it for an existing workspace instead**. That name then points to the new Slack workspace. A name whose entry has an `xoxp_token` or `xoxb_token` cannot be moved this way, because the server signs in with that token; change it in the workspaces file.

The popup never deletes a workspace. To remove one, edit the workspaces file and restart the service with `make install-local`.

### What happens when you save

The extension checks each token with Slack inside your Slack tab, so Slack sees your own Chrome. It does this when the popup opens and again when you save. If no Slack tab is open, it opens one in the background and closes it again. The helper never calls Slack. It takes the request as a whole: if one item is not valid, it says why and writes nothing. Otherwise it:

1. Writes the workspaces file (mode `0600`). Before that it keeps a backup next to it, as `<file>.bak-<date>-<time>`. Backups hold tokens. It keeps the five newest and deletes older ones.
2. Writes `~/.config/slack-mcp/token-refresh.json`, which says which Slack team each workspace name means: `{ "workspaces": { "hw": { "team_id": "T0123456789", "domain": "example" } } }`. The team ID is the `T...` part of the address `https://app.slack.com/client/T.../...` when that workspace is open. The popup writes this file when you add or move a workspace. For a name that the file does not have, you can add it by hand or pick the name in the popup.
3. Sets the service's `SLACK_MCP_USER_AGENT` to your Chrome's user agent and `SLACK_MCP_CUSTOM_TLS` to `1` in `~/Library/LaunchAgents/local.slack-mcp.plist`. It does not set `SLACK_MCP_CUSTOM_TLS` when the file has `SLACK_MCP_PROXY`, because the server refuses the two together.
4. Restarts the service: it reloads it when step 3 changed the file or the service is not loaded, and only restarts it otherwise. If step 3 fails, it does not restart it. The restart runs apart from the helper, so it finishes also when you close Chrome meanwhile.

The popup then shows for each workspace whether the server started it. The helper's log is `~/Library/Logs/slack-mcp/token-host.log`; it holds no tokens.

**Good to know**

- The server must look like the browser it got the session from. Slack can end a session that a different client uses, and then signs you out in Chrome too.
- The server shares your Chrome Slack session. If you sign out of Slack in Chrome, the server's session ends too.

To see whether the server signed in at its last start:

```bash
make check-tokens
```

It reads the server log (`~/Library/Logs/slack-mcp/server.log`) and does not call Slack, so it does not see a session that ended after the server started.

## Resources

The Slack MCP Server exposes two special directory resources for easy access to workspace metadata:

### 1. `slack://<workspace>/channels` — Directory of Channels

Fetches a CSV directory of all channels in the workspace, including public channels, private channels, DMs, and group DMs.

- **URI:** `slack://<workspace>/channels`
- **Format:** `text/csv`
- **Fields:**
  - `id`: Channel ID (e.g., `C1234567890`)
  - `name`: Channel name (e.g., `#general`, `@username_dm`)
  - `topic`: Channel topic (if any)
  - `purpose`: Channel purpose/description
  - `memberCount`: Number of members in the channel

### 2. `slack://<workspace>/users` — Directory of Users

Fetches a CSV directory of all users in the workspace.

- **URI:** `slack://<workspace>/users`
- **Format:** `text/csv`
- **Fields:**
  - `userID`: User ID (e.g., `U1234567890`)
  - `userName`: Slack username (e.g., `john`)
  - `realName`: User’s real name (e.g., `John Doe`)

## Uploading files and approvals

`files_upload` lets the model send a file to Slack, but only to channels and file locations that **you** approved for the current project. The model cannot approve anything: the approval is a dialog that your MCP client shows to you (MCP elicitation), and there is no tool that adds an approval.

Requirements and how it works:

- The client must support elicitation and roots. Claude Code v2.1.76 or later does, over stdio and over HTTP. In `claude -p` (no human to ask) elicitation is cancelled, so only approvals that are already saved work there.
- The **project** is the first root the client reports (Claude Code reports the session's working directory). If the client reports no root, there is no project: only "allow once" is offered and nothing is saved.
- A **channel** needs approval unless it is listed in `SLACK_MCP_FILES_UPLOAD_TOOL` (for example `C123,C456`) or was approved earlier for this project and workspace (saved under the Slack team ID, so renaming a workspace in your config keeps its approvals). `SLACK_MCP_FILES_UPLOAD_TOOL=true` turns the tool on but approves no channel. A channel written as `!C123` is blocked outright.
- A **file location** (only with `file_path`) needs approval unless the resolved path is a saved file, or is inside a saved folder, of this project. Folders match whole path parts: `/a/b` does not cover `/a/bc`. Uploading `content` needs no path approval.
- When something needs approval, you get one dialog with the workspace, channel, file, size and project. Choose `allow_once` (upload, remember nothing), `allow_always` (upload and save the channel and the file location for this project; `path_scope` picks `file`, `folder` or `project`) or `deny` (nothing is uploaded and the model is told not to retry). Declining or choosing `deny` tells the model the user denied it. Cancelling, not answering (the dialog times out after 10 minutes), or a client that cannot ask, such as `claude -p`, tells the model that no approval was given and to ask you in an interactive session.

### Files that are never uploaded

These checks run first, cannot be approved, and show no dialog:

- A path that does not exist, is a folder, is not a regular file, or has more than one hard link.
- A file whose path, after resolving symlinks, is inside `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.azure`, `~/.kube`, `~/.docker`, `~/.config/gcloud`, `~/.config/gh`, `~/.password-store`, `~/.config/slack-mcp` (this server's own config, including the approvals file), `~/.claude`, `~/.claude.json`, `~/Library/Keychains`, `~/Library/Cookies`, `~/Library/LaunchAgents`, `~/Library/Application Support/Google/Chrome`, `~/Library/Application Support/Firefox`, `/etc`, `/private/etc`, `/dev`, `/proc`, the files named by `SLACK_MCP_WORKSPACES_FILE` and `SLACK_MCP_APPROVALS_FILE`, or any `.git` folder. On macOS and Windows these names match without regard to case (`.SSH` is `.ssh`).
- Extensions `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.keystore`, `.kdbx`, `.kdb`, `.ppk`, `.gpg`, `.pgp`, `.asc`, `.ovpn`, `.mobileprovision`, `.tfstate` (any case).
- Names `.env` and `.env.*`, `.envrc`, `.netrc`, `.npmrc`, `.pypirc`, `.git-credentials`, `.htpasswd`, `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519` (the `.pub` files are allowed), `credentials`, `.bash_history`, `.zsh_history`. The same names are refused as the upload `filename`.
- Anything over `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` (default 25 MiB, also for `content`).
- Extensions you add with `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS`. This only adds to the list; the defaults cannot be removed.

The file is opened without following symlinks and checked again on the open file handle, including the handle's real path, so a file or parent folder swapped after the check is not uploaded. Exactly the checked number of bytes is sent.

### Where approvals are saved and how to revoke them

Approvals live in `SLACK_MCP_APPROVALS_FILE` (default `~/.config/slack-mcp/approvals.json`, created with mode `0600`; the folder `0700`). `files_upload` and `drafts_create` (for local attachments) share it. The server rereads it on every upload or attachment, so edits take effect at once. To revoke an approval, delete its entry from the file (or the whole file):

```json
{
  "version": 1,
  "projects": {
    "/Users/me/projects/app": {
      "channels": { "T1TQVQ3C0": ["C3WQVA3M5"] },
      "paths": [ { "path": "/Users/me/projects/app", "scope": "folder" } ]
    }
  }
}
```

Keep `SLACK_MCP_APPROVALS_FILE` outside your project folders (the default is fine): the model could otherwise edit it with its file tools. The server refuses an approvals file that other users can write or that belongs to another user.

The server never logs file content, `content` or `initial_comment`. It logs the channel (for `files_upload` and `drafts_create`), the resolved path or paths, the size or sizes and your decision.

## Drafts and attachment approvals

`drafts_create`, `drafts_list` and `drafts_delete` manage the **unsent** drafts of the signed-in user. They are off by default: set `SLACK_MCP_DRAFTS_TOOL` (`true`, `1` or `yes` for every channel, a comma-separated list of channel IDs to allow only those, `!C123` to block a channel) or list the tools in `SLACK_MCP_ENABLED_TOOLS`. The channel list applies to `drafts_create` and `drafts_delete` (for a delete, the channel of the draft). If your MCP client supports elicitation, `drafts_delete` and `drafts_create` with `replace_draft_id` ask you first ("Delete your draft in ...?", with the start of the draft text; the default answer is keep). A client without elicitation support cannot ask, so the setting is the consent. `drafts_create` and `drafts_delete` count as write tools: in many-workspaces mode they need the `workspace` argument or a channel that exists in one workspace only.

Drafts are a Slack client API. They work only with a browser session: an `xoxc` token plus the `xoxd` cookie of the workspace (`SLACK_MCP_XOXC_TOKEN` and `SLACK_MCP_XOXD_TOKEN`, or `xoxc_token` and `xoxd_token` in the workspaces file). That pair is used for drafts even when an `xoxp` token is also set and is the one the server uses for everything else. OAuth user (`xoxp`) and bot (`xoxb`) tokens get `not_allowed_token_type` from Slack. If you run with an OAuth token only, set `SLACK_MCP_SESSION_CREDS_COMMAND` to a command that prints `{"xoxc": "...", "d": "..."}`; it is used in single-workspace mode only (many-workspaces mode ignores it, with a startup warning, because one command cannot know which workspace it belongs to; a workspace without its own browser session gets a clear error from the drafts tools).

Draft text is private until you send it: it is replaced by its length in the request log, and a message that quotes an existing draft (when a channel already has one) is shown to the model but kept out of the server log. The old argument name `broadcast` is refused with an error that points to `reply_broadcast`.

`thread_ts` has the same format as in `conversations_add_message`. `reply_broadcast` (also send the reply to the channel) works as in `conversations_add_message`: only with `thread_ts`, and `true` without `thread_ts` is an error.

### Attaching local files

`file_paths` (a comma-separated list of absolute paths) goes through the same checks as `files_upload`:

- The files listed under [Files that are never uploaded](#files-that-are-never-uploaded) (`.env`, keys, protected folders, `.git`, and so on) are refused before anything else happens, with no dialog and no call to Slack. The limits `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` and `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS` apply as well.
- A file location needs your approval in the session, exactly as for `files_upload`: the same dialog with `allow_once`, `allow_always` (with `path_scope` `file`, `folder` or `project`) and `deny`, the same project and the same approvals file. Locations that are already approved are not asked again. The first line of the dialog says what is attached where, for example `Attach 2 files (1.2 KB total) to a draft in channel general (C123) in Procedure?` (for one file it names the file and its size).
- No channel approval is asked, because nothing is posted: the files are uploaded without a channel and stay private until you send the draft.
- Exactly the checked number of bytes of the opened file is uploaded. A draft takes at most 10 local files; a path repeated in `file_paths` counts once.
- The first line of the dialog names the file and its size for one file (`Attach report.csv (26 B) to a draft in DM @x (D...) in Procedure?`), or gives the count and total size for several, with the names on the next line. The `folder` choice lists the exact folders that would be saved.

## Setup Guide

- [Authentication Setup](docs/01-authentication-setup.md)
- [Installation](docs/02-installation.md)
- [Configuration and Usage](docs/03-configuration-and-usage.md)

### Environment Variables (Quick Reference)

| Variable                          | Required? | Default                   | Description                                                                                                                                                                                                                                                                               |
|-----------------------------------|-----------|---------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `SLACK_MCP_XOXC_TOKEN`            | Yes*      | `nil`                     | Slack browser token (`xoxc-...`)                                                                                                                                                                                                                                                          |
| `SLACK_MCP_XOXD_TOKEN`            | Yes*      | `nil`                     | Slack browser cookie `d` (`xoxd-...`)                                                                                                                                                                                                                                                     |
| `SLACK_MCP_XOXP_TOKEN`            | Yes*      | `nil`                     | User OAuth token (`xoxp-...`) — alternative to xoxc/xoxd                                                                                                                                                                                                                                  |
| `SLACK_MCP_XOXB_TOKEN`            | Yes*      | `nil`                     | Bot token (`xoxb-...`) — alternative to xoxp/xoxc/xoxd. Bot has limited access (invited channels only, no search)                                                                                                                                                                         |
| `SLACK_MCP_WORKSPACES_FILE`       | No        | `nil`                     | Path to a JSON file that lists several workspaces, to serve them all from one process. The file must be mode `0600` or `0400`. See [Many workspaces from one server](#many-workspaces-from-one-server). When set, the `SLACK_MCP_*_TOKEN` variables, `SLACK_MCP_USERS_CACHE` and `SLACK_MCP_CHANNELS_CACHE` are not used for the workspaces. |
| `SLACK_MCP_PORT`                  | No        | `13080`                   | Port for the MCP server to listen on                                                                                                                                                                                                                                                      |
| `SLACK_MCP_HOST`                  | No        | `127.0.0.1`               | Host for the MCP server to listen on                                                                                                                                                                                                                                                      |
| `SLACK_MCP_API_KEY`               | No        | `nil`                     | Bearer token for SSE and HTTP transports; when set, every HTTP request (including tools/list) needs `Authorization: Bearer <key>` or gets 401                                                                                                                                                                                                                                                            |
| `SLACK_MCP_PROXY`                 | No        | `nil`                     | Proxy URL for outgoing requests                                                                                                                                                                                                                                                           |
| `SLACK_MCP_USER_AGENT`            | No        | `nil`                     | Custom User-Agent (for Enterprise Slack environments)                                                                                                                                                                                                                                     |
| `SLACK_MCP_CUSTOM_TLS`            | No        | `nil`                     | Send custom TLS-handshake to Slack servers based on `SLACK_MCP_USER_AGENT` or default User-Agent. (for Enterprise Slack environments)                                                                                                                                                     |
| `SLACK_MCP_SERVER_CA`             | No        | `nil`                     | Path to CA certificate                                                                                                                                                                                                                                                                    |
| `SLACK_MCP_SERVER_CA_TOOLKIT`     | No        | `nil`                     | Inject HTTPToolkit CA certificate to root trust-store for MitM debugging                                                                                                                                                                                                                  |
| `SLACK_MCP_SERVER_CA_INSECURE`    | No        | `false`                   | Trust all insecure requests (NOT RECOMMENDED)                                                                                                                                                                                                                                             |
| `SLACK_MCP_ADD_MESSAGE_TOOL`      | No        | `nil`                     | Enable message posting via `conversations_add_message` by setting it to `true` for all channels, a comma-separated list of channel IDs to whitelist specific channels, or use `!` before a channel ID to allow all except specified ones. If empty, the tool is only registered when explicitly listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_ADD_MESSAGE_MARK`      | No        | `nil`                     | When `conversations_add_message` is enabled (via `SLACK_MCP_ADD_MESSAGE_TOOL` or `SLACK_MCP_ENABLED_TOOLS`), setting this to `true` will automatically mark sent messages as read.                                                                                                        |
| `SLACK_MCP_ADD_MESSAGE_UNFURLING` | No        | `nil`                     | Enable to let Slack unfurl posted links or set comma-separated list of domains e.g. `github.com,slack.com` to whitelist unfurling only for them. If text contains whitelisted and unknown domain unfurling will be disabled for security reasons.                                         |
| `SLACK_MCP_DELETE_MESSAGE_TOOL`   | No        | `nil`                     | Enable `conversations_delete_message`. `true`/`1`/`yes` turns it on for all channels, a comma-separated list of channel IDs limits it to those channels, `!C123` blocks a channel. Only your own messages are deleted, and a client that supports elicitation asks you to confirm each delete. If empty, the tool is only registered when listed in `SLACK_MCP_ENABLED_TOOLS`. `conversations_update_message` follows `SLACK_MCP_ADD_MESSAGE_TOOL`. |
| `SLACK_MCP_FILES_UPLOAD_TOOL`     | No        | `nil`                     | Enable `files_upload`. `true`/`1`/`yes` turns it on for all channels (each channel still needs your approval in the session), a comma-separated list of channel IDs turns it on and treats those channels as approved, `!C123` blocks a channel. If empty, the tool is only registered when listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` | No       | `26214400` (25 MiB)       | Largest upload `files_upload` accepts, for files and for `content`.                                                                                                                                                                                                                       |
| `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS` | No | `nil`                     | Comma-separated extra file extensions `files_upload` refuses, for example `.sqlite,.db`. Adds to the built-in list; cannot remove from it.                                                                                                                                                  |
| `SLACK_MCP_APPROVALS_FILE`        | No        | `~/.config/slack-mcp/approvals.json` | Where `files_upload` saves the channels and file locations you approved, per project. `drafts_create` saves approved file locations there too (no channels). `~` is expanded.                                                                                                                                                                  |
| `SLACK_MCP_REACTION_TOOL`        | No        | `nil`                     | Enable `reactions_add` and `reactions_remove` tools by setting to `true` for all channels, a comma-separated list of channel IDs to whitelist specific channels, or use `!` before a channel ID to allow all except specified ones. If empty, the tools are only registered when explicitly listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_ATTACHMENT_TOOL`      | No        | `nil`                     | Enable the `attachment_get_data` tool by setting to `true`, `1`, or `yes`. Does not support channel-level restrictions. If empty, the tool is only registered when explicitly listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_DRAFTS_TOOL`          | No        | `nil`                     | Enable `drafts_create`, `drafts_list` and `drafts_delete` with `true`/`1`/`yes`, or a comma-separated channel ID allowlist for `drafts_create` (`!C123` blocks a channel). Local attachments need your approval in the session. If empty, the tools are only registered when explicitly listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_SESSION_CREDS_COMMAND` | No       | `nil`                     | Single-workspace mode only (ignored, with a warning, in many-workspaces mode): path to an executable, no arguments, that exits 0 and prints `{"xoxc": "...", "d": "..."}` for a signed-in browser session. Used by the drafts tools when the workspace has no `SLACK_MCP_XOXC_TOKEN`/`SLACK_MCP_XOXD_TOKEN`. Must finish within 30 seconds and print at most 64 KiB. |
| `SLACK_MCP_MARK_TOOL`             | No        | `nil`                     | Enable the `conversations_mark` tool by setting to `true` or `1`. Disabled by default to prevent accidental marking of messages as read.                                                                                                                                                  |
| `SLACK_MCP_USERS_CACHE`           | No        | `~/Library/Caches/slack-mcp-server/users_cache.json` (macOS)<br>`~/.cache/slack-mcp-server/users_cache.json` (Linux)<br>`%LocalAppData%/slack-mcp-server/users_cache.json` (Windows) | Path to the users cache file. Used to cache Slack user information to avoid repeated API calls on startup. |
| `SLACK_MCP_CHANNELS_CACHE`        | No        | `~/Library/Caches/slack-mcp-server/channels_cache_v2.json` (macOS)<br>`~/.cache/slack-mcp-server/channels_cache_v2.json` (Linux)<br>`%LocalAppData%/slack-mcp-server/channels_cache_v2.json` (Windows) | Path to the channels cache file. Used to cache Slack channel information to avoid repeated API calls on startup. |
| `SLACK_MCP_USERS_MAX_RETRIES`     | No        | `6`                       | How many times a failed page of the users list is retried (5xx and rate limits, with backoff) before the fetch stops and keeps what it already has. |
| `SLACK_MCP_USERS_CHECKPOINT_PAGES` | No       | `10`                      | Save the users cache every N pages while it is fetched, so a failure keeps the progress. `0` turns checkpoints off. |
| `SLACK_MCP_LOG_LEVEL`             | No        | `info`                    | Log-level for stdout or stderr. Valid values are: `debug`, `info`, `warn`, `error`, `panic` and `fatal`                                                                                                                                                                                   |
| `SLACK_MCP_GOVSLACK`              | No        | `nil`                     | Set to `true` to enable [GovSlack](https://slack.com/solutions/govslack) mode. Routes API calls to `slack-gov.com` endpoints instead of `slack.com` for FedRAMP-compliant government workspaces.                                                                                          |
| `SLACK_MCP_ENABLED_TOOLS`         | No        | `nil`                     | Comma-separated list of tools to register. If empty, all read-only tools and usergroups tools are registered; write tools (`conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `reactions_add`, `reactions_remove`, `attachment_get_data`, `drafts_create`, `drafts_list`, `drafts_delete`) require their specific env var OR must be explicitly listed here. When a write tool is listed here, it's enabled without channel restrictions. Available tools: `conversations_history`, `conversations_replies`, `conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `reactions_add`, `reactions_remove`, `attachment_get_data`, `conversations_search_messages`, `conversations_join`, `conversations_leave`, `conversations_unreads`, `conversations_mark`, `channels_list`, `channels_me`, `usergroups_list`, `usergroups_me`, `usergroups_create`, `usergroups_update`, `usergroups_users_update`, `users_search`, `saved_list`, `saved_update`, `saved_clear_completed`, `drafts_create`, `drafts_list`, `drafts_delete`. |

*You need one of: `xoxp` (user), `xoxb` (bot), or both `xoxc`/`xoxd` tokens for authentication.

### Limitations matrix & Cache

| Users Cache        | Channels Cache     | Limitations                                                                                                                                                                                                                                                                                                                  |
|--------------------|--------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| :x:                | :x:                | No cache, No LLM context enhancement with user data, tool `channels_list` will be fully not functional. Tools `conversations_*` will have limited capabilities and you won't be able to search messages by `@userHandle` or `#channel-name`, getting messages by `@userHandle` or `#channel-name` won't be available either. |
| :white_check_mark: | :x:                | No channels cache, tool `channels_list` will be fully not functional. Tools `conversations_*` will have limited capabilities and you won't be able to search messages by `@userHandle` or `#channel-name`, getting messages by `@userHandle` or `#channel-name` won't be available either.                                   |
| :white_check_mark: | :white_check_mark: | No limitations, fully functional Slack MCP Server.                                                                                                                                                                                                                                                                           |

### Debugging Tools

```bash
# Run the inspector with stdio transport
npx @modelcontextprotocol/inspector go run mcp/mcp-server.go --transport stdio

# View logs
tail -n 20 -f ~/Library/Logs/Claude/mcp*.log
```

## Security

- Never share API tokens
- Keep .env files secure and private

## License

Licensed under MIT - see [LICENSE](LICENSE) file. This is not an official Slack product.
