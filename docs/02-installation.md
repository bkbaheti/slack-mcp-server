### 2. Installation

Choose one of these installation methods:

- [DXT Extension](03-configuration-and-usage.md#Using-DXT)
- [Cursor Installer](03-configuration-and-usage.md#Using-Cursor-Installer)
- [npx](03-configuration-and-usage.md#Using-npx)
- [Docker](03-configuration-and-usage.md#Using-Docker)

#### Run as a local macOS service

`make install-local` (or `scripts/install-local.sh`) builds the server from this checkout and runs it as a per-user launchd service named `local.slack-mcp`, with the HTTP transport on `127.0.0.1:13080`. It does not run `tidy` or `format`.

1. Create the workspaces file, `~/.config/slack-mcp/workspaces.json`, with mode `0600`. See [Many workspaces from one server](03-configuration-and-usage.md#many-workspaces-from-one-server) for the format.
2. Run `make install-local`. It installs the binary to `~/.local/bin/slack-mcp-server`, writes `~/Library/LaunchAgents/local.slack-mcp.plist` (mode `0600`) and logs to `~/Library/Logs/slack-mcp/server.log`.
3. Add the printed `type: http` entry to your Claude Code config. The API key is generated once and reused on later runs; it is stored in the plist. Add `--show-key` to print it.

Run the script again to rebuild and restart. It restarts with `launchctl kickstart -k`, or reloads the plist when its content changed.

| Option or variable | Meaning |
| --- | --- |
| `--show-key` | Print the API key in the Claude Code config entry. |
| `--dry-run` | Print the plist and the commands, and change nothing. |
| `--uninstall` | Stop the service and remove the plist. The binary and the workspaces file stay. |
| `PREFIX`, `CONFIG_FILE`, `LAUNCH_AGENTS_DIR`, `LOG_DIR`, `SLACK_MCP_PORT` | Override the install directory, workspaces file, plist directory, log directory and port. |
| `--unset NAME` | Remove a kept setting (see below) from the plist. Repeat it for more names. |
| `SLACK_MCP_ADD_MESSAGE_TOOL`, `SLACK_MCP_ATTACHMENT_TOOL`, `SLACK_MCP_FILES_UPLOAD_TOOL`, `SLACK_MCP_DELETE_MESSAGE_TOOL`, `SLACK_MCP_DRAFTS_TOOL`, `SLACK_MCP_ADD_MESSAGE_MARK`, `SLACK_MCP_ADD_MESSAGE_UNFURLING`, `SLACK_MCP_REACTION_TOOL`, `SLACK_MCP_MARK_TOOL`, `SLACK_MCP_ENABLED_TOOLS`, `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS`, `SLACK_MCP_FILES_UPLOAD_MAX_BYTES`, `SLACK_MCP_APPROVALS_FILE`, `SLACK_MCP_LOG_LEVEL`, `SLACK_MCP_CACHE_TTL` | Written into the plist when set in your shell. When not set, the value already in the plist is kept. |

These settings are kept between runs: a rerun without a variable does not drop it, and a variable set in your shell replaces the kept value. To remove one, run `scripts/install-local.sh --unset SLACK_MCP_ENABLED_TOOLS` (once; it stays removed). The workspaces file and port are not kept this way: they come from `CONFIG_FILE` and `SLACK_MCP_PORT` on every run.

With `make`, pass options as `make install-local ARGS=--show-key`. Test the script with `scripts/install-local_test.sh` (it uses a temp directory and a fake `launchctl`).

See next: [Configuration and Usage](03-configuration-and-usage.md)
