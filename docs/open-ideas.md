# Open ideas

Ideas for improving this fork of the Slack MCP server. Add new ideas as we find them. When an idea is done, move it to "Done" with a link to the PR.

Last updated: 16 Dec 2026.

## How we run it today

- One shared HTTP server per workspace, started by launchd:
  - `hw_slack` on `127.0.0.1:13080`
  - `pro_slack` on `127.0.0.1:13081`
- Both run `~/.local/bin/slack-mcp-server`, built from this fork's `master`.
- Tokens and the API key are in `~/Library/LaunchAgents/local.slack-mcp.{hw,pro}.plist`.
- Upstream ([korotovsky/slack-mcp-server](https://github.com/korotovsky/slack-mcp-server)) has merged nothing since 14 May 2026. So we take the upstream PRs we want into the fork ourselves.

## Requested

### 1. Send attachments (file upload)

**Goal:** post a file (a log, CSV, image or snippet) to a channel, DM or thread.

**Today:** the server can only download attachments (`attachment_get_data`). It cannot upload.

**Library:** slack-go v0.19.0 has `UploadFileContext`. It uses Slack's current upload flow: `files.getUploadURLExternal`, then an upload, then `files.completeUploadExternal`.

**Upstream work:**

| Item | What it is | State |
| --- | --- | --- |
| [#247](https://github.com/korotovsky/slack-mcp-server/issues/247) | Issue: support file upload and snippet sharing | Open |
| [#334](https://github.com/korotovsky/slack-mcp-server/pull/334) | PR: `file_upload` tool. Says it works with browser tokens (xoxc/xoxd), with test evidence. File from disk or text content. | Open, mergeable, +884 lines |
| [#309](https://github.com/korotovsky/slack-mcp-server/pull/309) | PR: `files_upload` tool. Default off, channel allow-list, file-path allow-list. | Open, mergeable, +689 lines |
| [#366](https://github.com/korotovsky/slack-mcp-server/pull/366) | PR: `files_upload` tool. Text or base64 content, 5 MB cap, needs the `files:write` scope. | Open, mergeable, +365 lines |
| [#380](https://github.com/korotovsky/slack-mcp-server/pull/380) | Draft PR: full attachment workflows (multi-file, previews, edit and delete). Includes #334 and #312. | Draft, +3278 lines in 30 files. Too big to take as is. |

**Proposal:** start from [#334](https://github.com/korotovsky/slack-mcp-server/pull/334), because we use browser tokens. Before merging, check that it has:

- Default off, with its own env var, like `SLACK_MCP_ADD_MESSAGE_TOOL`.
- The same channel allow-list rules as posting.
- A file-path allow-list, so the model cannot upload any file on the machine (for example `~/.ssh`).
- A size cap.
- `thread_ts` support. Ideally also `reply_broadcast`, to match `conversations_add_message`.

**Effort:** small to medium. Review and test the PR, about half a day to a day.

**Next step:** read #334 in full, then bring it into the fork through a PR.

### 2. Many workspaces from one server

**Goal:** one server for all workspaces, instead of one server per workspace.

**Today:** two servers (`hw_slack`, `pro_slack`). With the shared HTTP setup this is cheap: about 55 MB in total. The remaining costs are:

- Every Claude session loads every tool twice (2 × 20 tool definitions). This uses context in every session.
- Two services to configure, restart and update.
- Each new workspace means a new port, plist and Claude config entry.

**Upstream work:** nothing that fits.

- [#166](https://github.com/korotovsky/slack-mcp-server/pull/166) (PR: OAuth 2.0 multi-user support) is about many users signing in with OAuth. It does not cover one user with browser tokens in many workspaces. It is also large (+2506 lines) and has conflicts.
- [#131](https://github.com/korotovsky/slack-mcp-server/issues/131) (issue: multi-tenant server without startup tokens) was closed.

**How the code works now:**

- `main.go` builds one `ApiProvider` and one MCP server.
- Tokens and settings come from env vars, read in about 50 places (`main.go`, `pkg/provider/api.go`, `pkg/handler/conversations.go`, `pkg/transport/transport.go`). Some are read at call time, for example the posting allow-list.
- Caches are already kept apart per workspace (team ID in the file name), from upstream [#183](https://github.com/korotovsky/slack-mcp-server/pull/183), a merged PR that added workspace-isolated cache paths.

**Options:**

| Option | How | Good | Bad |
| --- | --- | --- | --- |
| A. Keep two servers | No change | Works now. Workspaces stay fully apart. | Tools are listed twice. More config. |
| B. One process, one URL per workspace | Read a config file listing workspaces. Build one provider and MCP server each. Serve them at `/hw/mcp`, `/pro/mcp` on one port. | One service and one binary. Tool names and behaviour stay the same, so it is hard to post to the wrong workspace. | Claude still has two entries, and tools are still listed twice. Settings must move from env vars into a per-workspace config. |
| C. One process, one URL, a `workspace` argument | Every tool gets a `workspace` argument and picks the provider. | Tools are listed once. One Claude entry. | Every tool changes. The model can pick the wrong workspace. Channel IDs only mean something within one workspace. Hard to keep in step with upstream. |

**Proposal:** do B first. It removes the second service and keeps each workspace safe. Consider C later only if tool context becomes a real problem. If we do C, make `workspace` required for every write tool.

**Effort:** B is medium (2 to 3 days): a config struct instead of env vars, a provider per workspace, routing, and tests. C is large.

**Next step:** decide between A and B. If B, write a short design for the config file format first.

## Found while working

### 3. Edit and delete messages

We could not delete our own test messages through the server. Upstream [#303](https://github.com/korotovsky/slack-mcp-server/pull/303) (PR: `conversations_update_message` tool for editing messages) is small (+187 lines) and mergeable. [#380](https://github.com/korotovsky/slack-mcp-server/pull/380) also has edit and delete. Delete needs care: it should only remove messages we posted, and be off by default.

### 4. Save a draft instead of posting

Upstream [#376](https://github.com/korotovsky/slack-mcp-server/pull/376) (PR: `drafts_create`, `drafts_list`, `drafts_delete`) lets the model prepare a message, with attachments, for us to review and send from Slack. Nothing is posted. It is a safer default for anything important. It already supports thread replies and broadcast.

### 5. `thread_ts` sent as a number is lost

`conversations_add_message` reads `thread_ts` with `GetString`. A number becomes an empty string, and the message goes to the channel instead of the thread. With `reply_broadcast: true` it fails with a confusing "set thread_ts" error. Fix: read the raw argument and check it against `^\d+\.\d{6}$`. Small.

### 6. Make the launchd setup repeatable

The two services were set up by hand. Add a script or `make` target that:

- Builds the binary into `~/.local/bin`.
- Writes a plist for a workspace, with mode 600.
- Starts it, or restarts it after a rebuild (`launchctl kickstart -k`).

Small. Useful even if we do idea 2.

### 7. Tool list is visible without the API key

In HTTP mode, a call without the key cannot run a tool, but it can list the tools. The risk is low because the server only listens on 127.0.0.1. Fix: check the key for every request, not only tool calls. Small. Upstream may want this too.

### 8. Browser tokens and Slack rate limits

Upstream [#86](https://github.com/korotovsky/slack-mcp-server/issues/86) (open issue: Slack invalidates xoxc/xoxd tokens when the server caches users) is a risk for us. We use browser tokens. Running one shared server per workspace already cuts startup calls a lot. Watch the logs (`~/Library/Logs/slack-mcp/`) for `invalid_auth` or `ratelimited`. Upstream [#384](https://github.com/korotovsky/slack-mcp-server/pull/384) (PR: retry Slack 429s during channel pagination) and [#338](https://github.com/korotovsky/slack-mcp-server/pull/338) (PR: retry and checkpoint the users cache walk) may help.

### 9. Keep the fork in step with upstream

Upstream has 55 open PRs and no merges since May. Its CI integration tests have failed on every PR for weeks ([#341](https://github.com/korotovsky/slack-mcp-server/issues/341), open issue about CI giving no signal). Plan: check upstream once a month, take the PRs we need through our own PRs, and keep parameter names the same as upstream so a later upstream merge is easy.

### 10. Small clean-ups

- `pkg/handler/channels.go` is not `gofmt`-clean on `master` (this was there before our changes).

## Outside this repo

- **Claude Code:** reconnecting a stdio MCP server in `/mcp` left the old server process running. Report it with `/feedback`. Our HTTP setup avoids it.

## Done

- **Reply in a thread and also send to the channel** (`reply_broadcast` on `conversations_add_message`). Commit `640eee6` on `master`, based on upstream [#312](https://github.com/korotovsky/slack-mcp-server/pull/312) (open PR adding `reply_broadcast`). Tested live in both workspaces on 16 Dec 2026.
