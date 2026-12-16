# Design: file uploads with in-session approvals

Status: approved for build, 16 Dec 2026.

## Goal

Upload a file (or text as a file) to a channel, DM or thread. The first time a channel or file location is used in a project, the human approves it in the Claude session. The approval is saved for that project, so later uploads there do not ask again.

Inspired by upstream [#334](https://github.com/korotovsky/slack-mcp-server/pull/334) (upload that works with browser tokens, safe file open), [#309](https://github.com/korotovsky/slack-mcp-server/pull/309) (default off, channel and path allow-lists), [#366](https://github.com/korotovsky/slack-mcp-server/pull/366) (size cap, no content in logs) and [#380](https://github.com/korotovsky/slack-mcp-server/pull/380) (confirm before sending).

## How approval reaches the server

MCP **elicitation**. During the tool call the server sends `elicitation/create`. Claude Code shows a dialog to the human and returns the answer. The model cannot answer it. (Claude Code v2.1.76 or later. In `claude -p`, elicitation is cancelled, so only saved approvals work there.)

The **project** is the session's first MCP root (`roots/list`), which Claude Code sets to the session's working directory. If the client gives no roots, there is no project: only "allow once" is offered.

## Tool: `files_upload`

Registered only when `SLACK_MCP_FILES_UPLOAD_TOOL` is set, or the tool is listed in `SLACK_MCP_ENABLED_TOOLS` (same pattern as `conversations_add_message`). It is a write tool for workspace routing.

Arguments:

| Name | Required | Notes |
| --- | --- | --- |
| `channel_id` | yes | ID or `#name` / `@user`, like `conversations_add_message`. |
| `file_path` | one of these two | Absolute path to a local file. |
| `content` | one of these two | UTF-8 text to upload as a file. |
| `filename` | with `content` | Defaults to the base name of `file_path`. |
| `title` | no | |
| `initial_comment` | no | Message posted with the file. |
| `thread_ts` | no | Post the file in a thread. Same validation as `conversations_add_message`. |
| `workspace` | no | Multi-workspace routing. |

Upload uses slack-go `UploadFileContext` (`files.getUploadURLExternal`, upload, `files.completeUploadExternal`). Take the browser-token handling and safe-open code from #334.

## Checks, in order

1. **Hard deny.** These can never be approved. The call fails with a clear reason and no dialog.
   - Path cannot be resolved, is not a regular file, or is a directory.
   - The path after resolving symlinks (`filepath.EvalSymlinks`) is inside a protected location:
     `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.azure`, `~/.kube`, `~/.docker`, `~/.config/gcloud`, `~/.config/gh`, `~/.password-store`, `~/.config/slack-mcp` (this server's own config), `~/.claude`, `~/.claude.json`, `~/Library/Keychains`, `~/Library/Cookies`, `~/Library/LaunchAgents`, `~/Library/Application Support/Google/Chrome`, `~/Library/Application Support/Firefox`, `/etc`, `/private/etc`, or any path with a `.git` directory component.
   - File name or extension is prohibited (case-insensitive):
     - Extensions: `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.keystore`, `.kdbx`, `.kdb`, `.ppk`, `.gpg`, `.pgp`, `.asc`, `.ovpn`, `.mobileprovision`, `.tfstate`.
     - Names: `.env` and `.env.*`, `.envrc`, `.netrc`, `.npmrc`, `.pypirc`, `.git-credentials`, `.htpasswd`, `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519` (the `.pub` files are allowed), `credentials`, `.bash_history`, `.zsh_history`.
     - `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS` (comma-separated, for example `.sqlite,.db`) adds to the list. It cannot remove defaults.
   - Size over `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` (default 25 MiB). Applies to `content` too.
   - Channel is denied by a `!C…` entry in `SLACK_MCP_FILES_UPLOAD_TOOL`.
   - The file is checked again on the opened file descriptor (regular file, size), so a swap after the check cannot slip through.
2. **Is approval needed?**
   - Channel: approved if listed in `SLACK_MCP_FILES_UPLOAD_TOOL` (a comma-separated channel list, like `SLACK_MCP_ADD_MESSAGE_TOOL`), or saved for this project and this team.
   - Path (only with `file_path`): approved if the resolved path equals a saved file, or is inside a saved folder, for this project. Folder matching works on whole path parts: `/a/b` does not cover `/a/bc`.
   - Nothing needs approval: upload.
3. **Ask.** If the client did not declare elicitation support, fail with: "This upload needs your approval. Run it in an interactive Claude Code session, which asks you, or add the channel to SLACK_MCP_FILES_UPLOAD_TOOL." Otherwise send one form:
   - Message: workspace, channel name and ID, file path (or "text content, N bytes"), size, project folder, and which parts need approval.
   - Field `decision` (required, string enum): `allow_once`, `allow_always` (only offered when there is a project), `deny`.
   - Field `path_scope` (only when the path needs approval and there is a project; string enum): `file`, `folder` (the file's folder), `project` (the project folder; only offered when the file is inside it).
4. **Answer.**
   - `allow_once`: upload, save nothing.
   - `allow_always`: save the channel (if it needed approval) and the path scope (if the path needed approval) for this project, then upload.
   - `deny`, decline, cancel, or no answer: fail with "The user denied this upload. Do not retry it."

## Approval store

- File: `SLACK_MCP_APPROVALS_FILE`, default `~/.config/slack-mcp/approvals.json`. Created with mode `0600` (folder `0700`). Writes are atomic (temp file and rename) and serialized with a mutex.
- Shape:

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

- Channels are saved under the team ID, so renaming a workspace in the config keeps approvals.
- There is no tool to add approvals. To remove one, edit the file. (The model must not be able to grant itself access.)

## Logging

Never log file content, `content`, or `initial_comment`. Log the path, size, channel and decision.

## Tests

- Hard-deny table tests: each protected folder (via a temp HOME), symlink into a protected folder, prohibited names and extensions, `.pub` allowed, size cap, directory, extra deny extensions.
- Path matching: file, folder, project; part boundaries; symlinked project roots.
- Store: create with the right modes, atomic write, reload, concurrent saves.
- Flow with fake elicitation and roots: no approval needed; each answer; no elicitation support; no roots (only allow once offered); decline and cancel.
- Upload against a fake Slack API (`httptest`): the three upload calls, `thread_ts` and `initial_comment` passed through.
