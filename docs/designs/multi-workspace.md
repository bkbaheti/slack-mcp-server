# Design: many workspaces from one server

Status: approved for build, 16 Dec 2026.

## Goal

One server process serves every Slack workspace. Each tool is listed once, not once per workspace.

## Non-goals

- Different posting policies per workspace. Policies stay global env vars (`SLACK_MCP_ADD_MESSAGE_TOOL` and others). Channel IDs are unique across workspaces, so one allow-list can name channels from any workspace.
- OAuth multi-user sign-in (upstream #166 solves a different problem).

## Configuration

A new env var `SLACK_MCP_WORKSPACES_FILE` points to a JSON file:

```json
{
  "default_workspace": "pro",
  "workspaces": [
    { "name": "hw",  "xoxc_token": "xoxc-…", "xoxd_token": "xoxd-…" },
    { "name": "pro", "xoxp_token": "xoxp-…" }
  ]
}
```

- `name`: required, unique, matches `^[a-z0-9][a-z0-9_-]{0,31}$`.
- Token fields: `xoxp_token`, `xoxb_token`, `xoxc_token`, `xoxd_token`. The same rules and priority as the matching `SLACK_MCP_*_TOKEN` env vars.
- `default_workspace`: optional. Must name a configured workspace. Used only for read tools (see "Choosing the workspace").
- The file holds secrets. The server refuses to start if the file is readable or writable by group or others (mode must be `0600` or `0400`). The error says how to fix it (`chmod 600 <path>`).
- When `SLACK_MCP_WORKSPACES_FILE` is not set, the server works exactly as before: one workspace from the env vars. Tool schemas are unchanged and there is no `workspace` argument. This keeps the fork compatible with upstream usage.
- In multi-workspace mode, `SLACK_MCP_USERS_CACHE` and `SLACK_MCP_CHANNELS_CACHE` are ignored, with a warning in the log. Cache files are already named per team ID.

## Architecture

- `main.go` loads the config. For each workspace it builds one `ApiProvider` (refactor `provider.New` so token values come from a parameter instead of env vars; the env path calls the same code).
- `server.NewMCPServer` builds one set of handlers (`ConversationsHandler`, `ChannelsHandler`, `UsergroupsHandler`, `SavedHandler`, and later ones) per workspace. Handlers keep their single `apiProvider` field. No handler code changes for routing.
- Each tool is registered once. Its handler is a router: it picks the workspace, then calls that workspace's handler.
- MCP resources (`slack://<ws>/channels`, `slack://<ws>/users`) are registered per workspace, with the workspace name in the URI.

## The `workspace` argument

In multi-workspace mode every tool gets an optional string argument `workspace`:

- Schema: `enum` of the configured names.
- Description: lists each name with its Slack team name, for example `hw = HouseWorks, pro = Procedure`. Team names come from `auth.test` at startup. If a workspace has not finished starting, show the name only.

## Choosing the workspace

The router decides in this order:

1. `workspace` given: use it. An unknown name is an error that lists the valid names.
2. The tool has a channel argument (`channel_id`):
   - A channel ID (starts with `C`, `D` or `G`): look it up in each workspace's channel cache. Exactly one match: use it.
   - A name (`#general`, `@user`): look it up by name in each workspace. Exactly one match: use it.
   - More than one match: error, "channel X exists in hw and pro; pass workspace".
   - A user (a user ID starting with `U` or `W`, or an `@handle` that no workspace has as a DM): look it up in each workspace's users cache, by ID or by handle. Exactly one match: use it. More than one: error, "user X exists in hw and pro; pass workspace". No match: continue with rule 3 or 4. This applies only to `conversations_add_message`, `files_upload` and `drafts_create`, the tools that can start a DM with a person; every other tool routes as before. If `@handle` is a DM in one workspace and a user without a DM in another, a write is an error asking for `workspace`.
3. Read tools only: use `default_workspace` if set.
4. Otherwise: error, "pass workspace (one of: hw, pro)".

A write with an explicit `workspace` is refused when the `channel_id` is a user ID that the chosen workspace does not know but another ready workspace does, like a channel ID. A write still does not infer the workspace while any workspace is not ready. Write tools never fall back to `default_workspace`. They need an explicit `workspace` or an unambiguous channel. Write tools are: `conversations_add_message`, `reactions_add`, `reactions_remove`, `conversations_mark`, `conversations_join`, `conversations_leave`, `usergroups_create`, `usergroups_update`, `usergroups_users_update`, `usergroups_me`, `saved_update`, `saved_clear_completed`, and every tool added later that changes Slack (uploads, message edit and delete, drafts).

## New tool: `workspaces_list`

Only in multi-workspace mode. Returns CSV with: `name, team, team_id, user, user_id, default, status`. `status` is `ready`, `starting` or `error: <message>`.

## Failure isolation

One workspace failing (bad or expired token) must not stop the others.

- At startup, a workspace whose auth fails is marked `error` with the reason. The server keeps running.
- Calls routed to that workspace return `workspace hw is unavailable: <reason>`.
- No `logger.Fatal` for a single workspace's auth failure in multi-workspace mode. Config errors (bad JSON, bad names, wrong file mode, no workspaces) still stop startup.

## Tests

- Config parsing: valid file, bad JSON, duplicate names, bad name, unknown default, wrong file mode, no tokens.
- Router: table tests with fake channel maps for every rule above, including ambiguous IDs and names, write tools ignoring the default, and an unavailable workspace.
- Schema: `workspace` argument present only in multi-workspace mode; single-workspace schemas unchanged.
