# Open ideas

Ideas for improving this fork of the Slack MCP server. Add new ideas as we find them. When an idea is done, move it to "Done" with a link to the PR.

Last updated: 17 Dec 2026.

## How we run it today

- One server process for both workspaces, run by launchd: `~/Library/LaunchAgents/local.slack-mcp.plist`, HTTP on `127.0.0.1:13080`, protected by an API key.
- Claude Code has one MCP server entry, `slack` (tools `mcp__slack__*`). Each tool is listed once and takes an optional `workspace` argument (`hw` or `pro`).
- Workspaces and tokens: `~/.config/slack-mcp/workspaces.json` (mode 600). `pro` is the default for read tools. Write tools never use the default.
- Binary: `~/.local/bin/slack-mcp-server`, built from this fork's `master`. Rebuild and restart with `make install-local` (keeps the API key and the existing settings).
- Write tools turned on in the plist: post and edit (`SLACK_MCP_ADD_MESSAGE_TOOL`), uploads (`SLACK_MCP_FILES_UPLOAD_TOOL`, `SLACK_MCP_ATTACHMENT_TOOL`), drafts (`SLACK_MCP_DRAFTS_TOOL`) and, since 17 Dec 2026, message delete (`SLACK_MCP_DELETE_MESSAGE_TOOL`). Delete removes only your own messages and asks for confirmation in an interactive session; `claude -p` cannot ask, so there it deletes without asking.
- Upload approvals: `~/.config/slack-mcp/approvals.json` (mode 600). Edit it to remove an approval.
- Logs: `~/Library/Logs/slack-mcp/server.log`.
- Upstream ([korotovsky/slack-mcp-server](https://github.com/korotovsky/slack-mcp-server)) has merged nothing since 14 May 2026. We take the upstream PRs we want into the fork ourselves, keeping their authors.

## Open

### Keep the fork in step with upstream

A process, not code. Once a month: look at new upstream merges and PRs, take the ones we need through our own PRs (cherry-pick to keep the author), and keep argument names the same as upstream. Upstream CI integration tests have failed on every PR for weeks ([#341](https://github.com/korotovsky/slack-mcp-server/issues/341), an open issue about CI giving no signal).

### Report a Claude Code bug

Reconnecting a stdio MCP server in `/mcp` left the old server process running. Report it with `/feedback`. Our HTTP setup avoids it.

### Known small follow-ups (from the reviews)

None of these is a safety problem. Each fails closed or is cosmetic.

- Slack `Retry-After` has no upper cap in the users and channels retries, and a zero value in the users path retries at once.
- A cold start can wait about 63 s per failing users page (bounded and cancellable).
- `envPositiveInt` accepts 0; the users retry delay is not injectable, so a few tests sleep for real (about 5 s).
- `TestUnitPartialUsersCache_NextStartTreatsAsStale` can still be flaky under `-race`.
- A tiny race between two config entries for the same team can show a misleading error.
- `install-local --dry-run` shows the hidden key as `<lt;hidden>gt;`.
- `broadFolder` and `offeredScopes` compare against `HOME` case-sensitively (worst case: a wider scope is offered; protected folders are still refused).
- The "no elicitation" error text puts "Or add the channel…" after "Do not retry", and does not help when a file location needs approval.
- `conversations_delete_message` finds thread replies with `limit 1` (worked live; not found deletes nothing).
- No test for a bot token deleting its own bot message.
- Drafts: a draft that appears while the approval dialog is open makes `drafts.create` fail after the files were uploaded privately (the error lists the file IDs).
- The cherry-picked upstream drafts commits do not mention #376, and one does not build on its own (bisect only).
- Approval dialogs show `?` for some legitimate characters: the narrow no-break space in macOS screenshot names (`10.23.45?AM.png`), NBSP, and ZWJ/ZWNJ (emoji sequences, Persian). Display only.
- The undocumented `payload` alias of `conversations_add_message` is not in the log redaction list (the log is mode 600).
- `drafts_delete` sends the current time as `client_last_updated_ts`; sending the looked-up draft's timestamp would let Slack refuse a delete if the draft was edited while the dialog was open.
- `install-local --unset NAME` is overridden when NAME is also set in the shell; the install test can be affected by exported variables.
- The `SLACK_MCP_DRAFTS_TOOL` rows in the README and docs/03 env tables still describe only `drafts_create`; the `drafts_delete` tool description does not mention the confirmation.
- `SLACK_MCP_MARK_TOOL` is documented as off by default, but `conversations_mark` is always registered (upstream).
- Starting a DM uses the standard Slack client only. It works with our browser-session tokens, but is untested on Enterprise Grid and edge-only workspaces.
- A Slack call stalled past the 30-second client limit on 17 Dec (auth.test, right after a new Claude Code tab started; the client also left roots/list unanswered for that first call). Approval dialogs no longer make that call, but the cause of the stall is not known.
- A background channels refresh can drop a just-opened DM from the cache; the next send calls `conversations.open` again (safe). The in-memory record of opened DMs is never cleared (tiny).
- Sending to an unknown `@handle` still forces one channel-list refresh before the error (old behaviour; opens nothing).
- Four `TestIntegration*` tests fail instead of skipping when no Slack tokens are set.

## Done

All built on 16 Dec 2026, one PR each on the fork, reviewed and tested live with Claude Code.

1. **Reply in a thread and also send to the channel.** `reply_broadcast` on `conversations_add_message`. Commit `640eee6`, based on upstream [#312](https://github.com/korotovsky/slack-mcp-server/pull/312) (open PR adding `reply_broadcast`).
2. **Small fixes.** [#3](https://github.com/bkbaheti/slack-mcp-server/pull/3): a `thread_ts` sent as a number is refused instead of posting to the channel; the API key is checked on every HTTP request; gofmt.
3. **Rate-limit and cache resilience.** [#4](https://github.com/bkbaheti/slack-mcp-server/pull/4): upstream [#384](https://github.com/korotovsky/slack-mcp-server/pull/384) (retry 429s during channel pagination) and [#338](https://github.com/korotovsky/slack-mcp-server/pull/338) (retry and checkpoint the users walk), plus partial rosters marked stale.
4. **Many workspaces from one server.** [#5](https://github.com/bkbaheti/slack-mcp-server/pull/5): one process, tools listed once, a `workspace` argument with routing by channel, writes refused while any workspace is not ready, background retry when a workspace fails at startup. Design: `docs/designs/multi-workspace.md`.
5. **Repeatable local install.** [#6](https://github.com/bkbaheti/slack-mcp-server/pull/6): `make install-local` runs the server as a launchd service.
6. **Send attachments.** [#7](https://github.com/bkbaheti/slack-mcp-server/pull/7): `files_upload` with approvals asked in the Claude session and saved per project; secrets folders and key files can never be uploaded. Design: `docs/designs/file-uploads-and-approvals.md`. Safe-open code from upstream [#334](https://github.com/korotovsky/slack-mcp-server/pull/334).
7. **Edit and delete messages.** [#8](https://github.com/bkbaheti/slack-mcp-server/pull/8): `conversations_update_message` (upstream [#303](https://github.com/korotovsky/slack-mcp-server/pull/303)) and `conversations_delete_message` (own messages only, with confirmation).
8. **Drafts.** [#9](https://github.com/bkbaheti/slack-mcp-server/pull/9): `drafts_create`, `drafts_list`, `drafts_delete` (upstream [#376](https://github.com/korotovsky/slack-mcp-server/pull/376)), with the same attachment approvals.
9. **Final review fixes.** Hardened approval dialogs, confirmation for draft deletes, install-local keeps settings, no message text in logs, more.
10. **Start a DM when sending.** `conversations_add_message`, `files_upload` and `drafts_create` accept a person (user ID or `@handle`) and start a DM if there is none. Policy and approval checks run on the new DM, and the dialog names the person. Found when sending a file to a colleague failed (17 Dec 2026).
