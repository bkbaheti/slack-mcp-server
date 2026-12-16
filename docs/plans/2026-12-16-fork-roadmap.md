# Plan: build the open ideas (fork roadmap)

Specs: `docs/designs/multi-workspace.md`, `docs/designs/file-uploads-and-approvals.md`. Ideas list: `docs/open-ideas.md`.

Order and batching (each task is one PR on the fork, merged before the next starts):

1. Task 1: small fixes (ideas 5, 7, 10). Independent and quick.
2. Task 2: upstream rate-limit fixes (idea 8). Taken before the big refactor, so the upstream commits apply to upstream-shaped code.
3. Task 3: many workspaces (idea 2). Before the new tools, so they are written against the router from the start.
4. Task 4: repeatable local install (idea 6). Installs the single multi-workspace service.
5. Task 5: file uploads with approvals (idea 1).
6. Task 6: edit and delete messages (idea 3).
7. Task 7: drafts (idea 4). Reuses the upload path checks and approvals from Task 5.

Idea 9 (keep in step with upstream) is a process, not code. The Claude Code `/feedback` item is outside this repo.

## Global Constraints

- Go module `github.com/korotovsky/slack-mcp-server`, Go toolchain in the repo. Run `go build ./...`, `go vet ./...`, and `go test -count=1 -run '.*Unit.*' ./...`. New unit tests must have `Unit` in their names so `make test` runs them.
- `gofmt` clean for every file you touch.
- Do not change the behaviour of existing tools in single-workspace mode except where a task says so.
- New write tools are off by default and follow the `SLACK_MCP_ADD_MESSAGE_TOOL` pattern (env var: `true`/`1`/`yes`, or a comma-separated channel list, `!` to deny; or listed in `SLACK_MCP_ENABLED_TOOLS`).
- Never log tokens, file content, message text of uploads, or `initial_comment`.
- When taking an upstream PR, keep the original author: `git fetch upstream pull/<N>/head:upstream-pr-<N>` then `git cherry-pick`. Resolve conflicts; mention the PR in the commit message.
- Unit tests must not call the real Slack API. Use `httptest` fakes with `slack.OptionAPIURL`, like `pkg/handler/reply_broadcast_test.go`.
- Update `README.md` and `docs/03-configuration-and-usage.md` for every new tool, argument and env var.
- Commit on the task's branch. Do not push. Do not open PRs. The controller does that.

## Task 1: Small fixes

Branch: `fix/small-fixes`.

1. **Timestamp arguments.** `thread_ts` in `conversations_add_message` and `conversations_replies`, and `timestamp` in `reactions_add` and `reactions_remove`, are read with `request.GetString`, which turns a JSON number into `""`. Add one helper in `pkg/handler` that reads the raw argument:
   - Missing or empty string: treated as not given (required arguments still fail as today).
   - A JSON number: error `"<name> must be a string like \"1234567890.123456\"; send it in quotes, because a number loses precision"`. Do not convert numbers.
   - A string: must match `^\d+\.\d{6}$`, else error `"<name> must be a timestamp like 1234567890.123456"`.
   - Use it for those four arguments. `parseReplyBroadcastArg` keeps working with the result.
   - Unit tests: table test for the helper; one test per tool that a number is rejected.
2. **HTTP auth on every request.** When `SLACK_MCP_API_KEY` (or the deprecated `SLACK_MCP_SSE_API_KEY`) is set, the `http` and `sse` transports must reject any HTTP request without a matching `Authorization: Bearer <key>` header with `401` and `WWW-Authenticate: Bearer`, before the MCP layer runs. This closes `tools/list` without a key. Compare keys in constant time (`crypto/subtle`). Keep the existing tool middleware check. Implement by serving the mcp-go `StreamableHTTPServer` / `SSEServer` through your own `http.Server` with a wrapping handler (they implement `http.Handler`), or another clean way. Unit tests with `httptest`: no header, wrong key, right key, and no key configured (all allowed).
3. **gofmt.** Run `gofmt -w pkg/handler/channels.go`. No other changes in that file.

## Task 2: Upstream rate-limit fixes

Branch: `fix/upstream-rate-limits`.

Take upstream PRs [#384](https://github.com/korotovsky/slack-mcp-server/pull/384) (retry Slack 429s during channel pagination, keep the cache on error) and [#338](https://github.com/korotovsky/slack-mcp-server/pull/338) (retry and checkpoint the users cache walk), keeping authorship (see Global Constraints). Both touch `pkg/provider/api.go`; resolve conflicts between them and with our `master`. Keep their tests. All unit tests must pass. In the report, list any behaviour from either PR you had to change and why.

## Task 3: Many workspaces from one server

Branch: `feat/multi-workspace`.

Implement `docs/designs/multi-workspace.md` exactly. Notes:

- Read `cmd/slack-mcp-server/main.go`, `pkg/provider/api.go` (`New`, `NewMCPSlackClient`, `ApiProvider`), `pkg/server/server.go` (`NewMCPServer`, tool and resource registration) first.
- Put config loading in a new file, for example `pkg/provider/workspaces.go`, with a type the rest of the code can use.
- The router lives in `pkg/server`. The set of write tools is a single list in one place, used by the router; future tasks add to it.
- Find every `logger.Fatal` reachable from building one workspace's provider and make it return an error instead, so multi-workspace mode can mark that workspace unavailable. Single-workspace mode may keep failing fast as today.
- `workspaces_list` is registered only in multi-workspace mode.
- Document the config file, the `workspace` argument and the routing rules in `README.md` and `docs/03-configuration-and-usage.md`.
- Tests listed in the spec, all named with `Unit`.

## Task 4: Repeatable local install

Branch: `feat/install-local`.

Add `scripts/install-local.sh` and a `make install-local` target (macOS only; exit with a clear message elsewhere).

- Builds `./cmd/slack-mcp-server` with the same `-ldflags` as `make build` into `${PREFIX:-$HOME/.local/bin}/slack-mcp-server`. Must not run `tidy` or `format`.
- Writes `~/Library/LaunchAgents/local.slack-mcp.plist` (mode `0600`) for one service: `--transport http`, `RunAtLoad`, `KeepAlive`, logs to `~/Library/Logs/slack-mcp/server.log` (folder `0700`, file `0600`).
- Env in the plist: `SLACK_MCP_WORKSPACES_FILE` (default `~/.config/slack-mcp/workspaces.json`; the script fails if the file is missing or not mode `0600`, and prints the expected format), `SLACK_MCP_HOST=127.0.0.1`, `SLACK_MCP_PORT` (default `13080`), `SLACK_MCP_API_KEY` (reuse the key from an existing plist if present, else generate 32 random bytes, URL-safe base64), and pass-through of these if set in the caller's env: `SLACK_MCP_ADD_MESSAGE_TOOL`, `SLACK_MCP_ATTACHMENT_TOOL`, `SLACK_MCP_FILES_UPLOAD_TOOL`, `SLACK_MCP_DELETE_MESSAGE_TOOL`, `SLACK_MCP_DRAFTS_TOOL`, `SLACK_MCP_ADD_MESSAGE_MARK`, `SLACK_MCP_ADD_MESSAGE_UNFURLING`.
- If the service is loaded: `launchctl kickstart -k`. Else `launchctl bootstrap gui/$UID`.
- Prints the Claude Code config entry to use (`type: http`, URL, `Authorization` header) with the key shown only if `--show-key` is passed; otherwise prints where the key is.
- `--uninstall` boots out the service and removes the plist (not the binary, not the config file).
- `shellcheck`-clean if `shellcheck` is installed.
- Document it in `docs/02-installation.md` (short section "Run as a local macOS service").

## Task 5: File uploads with approvals

Branch: `feat/files-upload`.

Implement `docs/designs/file-uploads-and-approvals.md` exactly. Notes:

- Read upstream [#334](https://github.com/korotovsky/slack-mcp-server/pull/334) first (`gh pr diff 334 --repo korotovsky/slack-mcp-server`). Reuse its upload and safe-open code where it fits; credit it in the commit message. Do not take its tool schema or policy as is.
- Suggested layout: `pkg/approvals` (store, path matching), `pkg/handler/files_upload.go` (tool), `pkg/handler/upload_guard.go` (hard-deny checks, reusable by Task 7).
- Elicitation and roots: mcp-go v0.44 has `server.WithElicitation()`, `(*MCPServer).RequestElicitation`, `(*MCPServer).RequestRoots`. Check the client's declared capabilities from the session before asking. Put elicitation and roots behind small interfaces so tests can fake them.
- Add `files_upload` to the router's write-tool list.
- Must work over both `stdio` and `http` transports.

## Task 6: Edit and delete messages

Branch: `feat/edit-delete-messages`.

1. **Edit.** Take upstream [#303](https://github.com/korotovsky/slack-mcp-server/pull/303) (`conversations_update_message`), keeping authorship. Adapt it: same channel policy as `conversations_add_message`; `ts` validated with the Task 1 helper; registered under the same conditions as `conversations_add_message`; add to the write-tool list.
2. **Delete.** New tool `conversations_delete_message(channel_id, ts, workspace)`:
   - Registered only when `SLACK_MCP_DELETE_MESSAGE_TOOL` is set or the tool is listed in `SLACK_MCP_ENABLED_TOOLS`. Channel policy from `SLACK_MCP_DELETE_MESSAGE_TOOL` when it is a channel list.
   - Only deletes messages whose author is the authenticated user (from `auth.test`). Fetch the message first (`conversations.history` with `latest=ts`, `inclusive=true`, `limit=1`; if not found there, `conversations.replies`). Not found or another author: error, nothing deleted. Workspace admins could otherwise delete other people's messages.
   - If the client supports elicitation, ask: show channel and the first 200 characters of the message; `decision` enum `delete`/`keep`. Anything but `delete` cancels with "The user kept the message. Do not retry." Without elicitation support, the env opt-in is the consent: delete.
   - Add to the write-tool list. Unit tests with a fake Slack API: own message deleted; other author refused; not found; confirmation declined.

## Task 7: Drafts

Branch: `feat/drafts`.

Take upstream [#376](https://github.com/korotovsky/slack-mcp-server/pull/376) (`drafts_create`, `drafts_list`, `drafts_delete`), keeping authorship. Adapt it:

- Registered only when `SLACK_MCP_DRAFTS_TOOL` is set or listed in `SLACK_MCP_ENABLED_TOOLS`.
- Rename its broadcast argument to `reply_broadcast` for consistency with `conversations_add_message`.
- Local `file_paths` go through the Task 5 hard-deny checks and path approvals (no channel approval: nothing is posted).
- `thread_ts` validated with the Task 1 helper.
- Add `drafts_create` and `drafts_delete` to the write-tool list.
- In the report, say which token types the drafts API works with, based on the PR and Slack's behaviour.
