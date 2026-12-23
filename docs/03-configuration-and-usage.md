## 3. Configuration and Usage

You can configure the MCP server using command line arguments and environment variables.

### Using DXT

For [Claude Desktop](https://claude.ai/download) users, you can use the DXT extension to run the MCP server without needing to edit the `claude_desktop_config.json` file directly. Download the [latest version](https://github.com/korotovsky/slack-mcp-server/releases/latest/download/slack-mcp-server.dxt) of the DXT Extension from [releases](https://github.com/korotovsky/slack-mcp-server/releases) page.

1. Open Claude Desktop and go to the `Settings` menu.
2. Click on the `Extensions` tab.
3. Drag and drop the downloaded .dxt file to install it and click "Install".
5. Fill all required configuration fields
    - Authentication method: `xoxc/xoxd`, `xoxp`, or `xoxb`.
    - Value for `SLACK_MCP_XOXC_TOKEN` and `SLACK_MCP_XOXD_TOKEN` in case of `xoxc/xoxd` method, `SLACK_MCP_XOXP_TOKEN` in case of `xoxp`, or `SLACK_MCP_XOXB_TOKEN` in case of `xoxb`.
    - You may also enable `Add Message Tool` to allow posting messages to channels.
    - You may also change User-Agent if needed if you have Enterprise Slack.
6. Enable MCP Server.

> [!IMPORTANT]
> You may need to disable bundled node in Claude Desktop and let it use node from host machine to avoid some startup issues in case you encounter them. It is DXT known bug: https://github.com/anthropics/dxt/issues/45#issuecomment-3050284228

### Using Cursor Installer

The MCP server can be installed using the Cursor One-Click method.

Below are prepared configurations:

 - `npx` and `xoxc/xoxd` method: [![Install MCP Server](https://cursor.com/deeplink/mcp-install-light.svg)](cursor://anysphere.cursor-deeplink/mcp/install?name=slack-mcp-server&config=eyJjb21tYW5kIjogIm5weCAteSBzbGFjay1tY3Atc2VydmVyQGxhdGVzdCAtLXRyYW5zcG9ydCBzdGRpbyIsImVudiI6IHsiU0xBQ0tfTUNQX1hPWENfVE9LRU4iOiAieG94Yy0uLi4iLCAiU0xBQ0tfTUNQX1hPWERfVE9LRU4iOiAieG94ZC0uLi4ifSwiZGlzYWJsZWQiOiBmYWxzZSwiYXV0b0FwcHJvdmUiOiBbXX0%3D)
 - `npx` and `xoxp` method: [![Install MCP Server](https://cursor.com/deeplink/mcp-install-light.svg)](cursor://anysphere.cursor-deeplink/mcp/install?name=slack-mcp-server&config=eyJjb21tYW5kIjogIm5weCAteSBzbGFjay1tY3Atc2VydmVyQGxhdGVzdCAtLXRyYW5zcG9ydCBzdGRpbyIsImVudiI6IHsiU0xBQ0tfTUNQX1hPWFBfVE9LRU4iOiAieG94cC0uLi4ifSwiZGlzYWJsZWQiOiBmYWxzZSwiYXV0b0FwcHJvdmUiOiBbXX0%3D)
 - `npx` and `xoxb` method: [![Install MCP Server](https://cursor.com/deeplink/mcp-install-light.svg)](cursor://anysphere.cursor-deeplink/mcp/install?name=slack-mcp-server&config=eyJjb21tYW5kIjogIm5weCAteSBzbGFjay1tY3Atc2VydmVyQGxhdGVzdCAtLXRyYW5zcG9ydCBzdGRpbyIsImVudiI6IHsiU0xBQ0tfTUNQX1hPWEJfVE9LRU4iOiAieG94Yi0uLi4ifSwiZGlzYWJsZWQiOiBmYWxzZSwiYXV0b0FwcHJvdmUiOiBbXX0%3D)

> [!IMPORTANT]
> Remember to replace tokens in the configuration with your own tokens, as they are just examples.

### Using npx

If you have npm installed, this is the fastest way to get started with `slack-mcp-server` on Claude Desktop.

Open your `claude_desktop_config.json` and add the mcp server to the list of `mcpServers`:

> [!WARNING]  
> If you are using Enterprise Slack, you may set `SLACK_MCP_USER_AGENT` environment variable to match your browser's User-Agent string from where you extracted `xoxc` and `xoxd` and enable `SLACK_MCP_CUSTOM_TLS` to enable custom TLS-handshakes to start to look like a real browser. This is required for the server to work properly in some environments with higher security policies.

**Option 1: Using XOXP Token**
``` json
{
  "mcpServers": {
    "slack": {
      "command": "npx",
      "args": [
        "-y",
        "slack-mcp-server@latest",
        "--transport",
        "stdio"
      ],
      "env": {
        "SLACK_MCP_XOXP_TOKEN": "xoxp-..."
      }
    }
  }
}
```

**Option 2: Using XOXB Token (Bot)**
``` json
{
  "mcpServers": {
    "slack": {
      "command": "npx",
      "args": [
        "-y",
        "slack-mcp-server@latest",
        "--transport",
        "stdio"
      ],
      "env": {
        "SLACK_MCP_XOXB_TOKEN": "xoxb-..."
      }
    }
  }
}
```

**Option 3: Using XOXC/XOXD Tokens**
``` json
{
  "mcpServers": {
    "slack": {
      "command": "npx",
      "args": [
        "-y",
        "slack-mcp-server@latest",
        "--transport",
        "stdio"
      ],
      "env": {
        "SLACK_MCP_XOXC_TOKEN": "xoxc-...",
        "SLACK_MCP_XOXD_TOKEN": "xoxd-..."
      }
    }
  }
}
```

<details>
<summary>Or, stdio transport with docker.</summary>

**Option 1: Using XOXP Token**
```json
{
  "mcpServers": {
    "slack": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-e",
        "SLACK_MCP_XOXP_TOKEN",
        "ghcr.io/korotovsky/slack-mcp-server",
        "--transport",
        "stdio"
      ],
      "env": {
        "SLACK_MCP_XOXP_TOKEN": "xoxp-..."
      }
    }
  }
}
```

**Option 2: Using XOXC/XOXD Tokens**
```json
{
  "mcpServers": {
    "slack": {
      "command": "docker",
      "args": [
        "run",
        "-i",
        "--rm",
        "-e",
        "SLACK_MCP_XOXC_TOKEN",
        "-e",
        "SLACK_MCP_XOXD_TOKEN",
        "ghcr.io/korotovsky/slack-mcp-server",
        "--transport",
        "stdio"
      ],
      "env": {
        "SLACK_MCP_XOXC_TOKEN": "xoxc-...",
        "SLACK_MCP_XOXD_TOKEN": "xoxd-..."
      }
    }
  }
}
```

Please see [Docker](#Using-Docker) for more information.
</details>

### Using npx with `sse` transport:

In case you would like to run it in `sse` mode, then you  should use `mcp-remote` wrapper for Claude Desktop and deploy/expose MCP server somewhere e.g. with `ngrok` or `docker-compose`.

```json
{
  "mcpServers": {
    "slack": {
      "command": "npx",
      "args": [
        "-y",
        "mcp-remote",
        "https://x.y.z.q:3001/sse",
        "--header",
        "Authorization: Bearer ${SLACK_MCP_API_KEY}"
      ],
      "env": {
        "SLACK_MCP_API_KEY": "my-$$e-$ecret"
      }
    }
  }
}
```

<details>
<summary>Or, sse transport for Windows.</summary>

```json
{
  "mcpServers": {
    "slack": {
      "command": "C:\\Progra~1\\nodejs\\npx.cmd",
      "args": [
        "-y",
        "mcp-remote",
        "https://x.y.z.q:3001/sse",
        "--header",
        "Authorization: Bearer ${SLACK_MCP_API_KEY}"
      ],
      "env": {
        "SLACK_MCP_API_KEY": "my-$$e-$ecret"
      }
    }
  }
}
```
</details>

### TLS and Exposing to the Internet

There are several reasons why you might need to setup HTTPS for your SSE.
- `mcp-remote` is capable to handle only https schemes;
- it is generally a good practice to use TLS for any service exposed to the internet;

You could use `ngrok`:

```bash
ngrok http 3001
```

and then use the endpoint `https://903d-xxx-xxxx-xxxx-10b4.ngrok-free.app` for your `mcp-remote` argument.

### Using Docker

For detailed information about all environment variables, see [Environment Variables](https://github.com/korotovsky/slack-mcp-server?tab=readme-ov-file#environment-variables).

```bash
export SLACK_MCP_XOXC_TOKEN=xoxc-...
export SLACK_MCP_XOXD_TOKEN=xoxd-...

docker pull ghcr.io/korotovsky/slack-mcp-server:latest
docker run -i --rm \
  -e SLACK_MCP_XOXC_TOKEN \
  -e SLACK_MCP_XOXD_TOKEN \
  ghcr.io/korotovsky/slack-mcp-server:latest --transport stdio
```

Or, the docker-compose way:

```bash
wget -O docker-compose.yml https://github.com/korotovsky/slack-mcp-server/releases/latest/download/docker-compose.yml
wget -O .env https://github.com/korotovsky/slack-mcp-server/releases/latest/download/default.env.dist
nano .env # Edit .env file with your tokens from step 1 of the setup guide
docker network create app-tier
docker-compose up -d
```

### Console Arguments

| Argument                    | Required ? | Description                                                                                                                                                                                                         |
|-----------------------------|------------|---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `--transport` or `-t`       | Yes        | Select transport for the MCP Server, possible values are: `stdio`, `sse`                                                                                                                                            |
| `--enabled-tools` or `-e`   | No         | Comma-separated list of tools to register. If not set, all tools are registered. Runtime permissions (e.g., `SLACK_MCP_ADD_MESSAGE_TOOL`) are still enforced. Available tools: `conversations_history`, `conversations_replies`, `conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `reactions_add`, `reactions_remove`, `attachment_get_data`, `conversations_search_messages`, `conversations_join`, `conversations_leave`, `conversations_unreads`, `conversations_mark`, `channels_list`, `channels_me`, `usergroups_list`, `usergroups_me`, `usergroups_create`, `usergroups_update`, `usergroups_users_update`, `users_search`, `saved_list`, `saved_update`, `saved_clear_completed`, `drafts_create`, `drafts_list`, `drafts_delete`. |

### Environment Variables

| Variable                          | Required? | Default                   | Description                                                                                                                                                                                                                                                                               |
|-----------------------------------|-----------|---------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `SLACK_MCP_XOXC_TOKEN`            | Yes*      | `nil`                     | Slack browser token (`xoxc-...`)                                                                                                                                                                                                                                                          |
| `SLACK_MCP_XOXD_TOKEN`            | Yes*      | `nil`                     | Slack browser cookie `d` (`xoxd-...`)                                                                                                                                                                                                                                                     |
| `SLACK_MCP_XOXP_TOKEN`            | Yes*      | `nil`                     | User OAuth token (`xoxp-...`) — alternative to xoxc/xoxd                                                                                                                                                                                                                                  |
| `SLACK_MCP_WORKSPACES_FILE`       | No        | `nil`                     | Path to a JSON file that lists several workspaces, to serve them all from one process. The file must be mode `0600` or `0400`. See [Many workspaces from one server](#many-workspaces-from-one-server). When set, the `SLACK_MCP_*_TOKEN` variables, `SLACK_MCP_USERS_CACHE` and `SLACK_MCP_CHANNELS_CACHE` are not used for the workspaces. |
| `SLACK_MCP_PORT`                  | No        | `13080`                   | Port for the MCP server to listen on                                                                                                                                                                                                                                                      |
| `SLACK_MCP_HOST`                  | No        | `127.0.0.1`               | Host for the MCP server to listen on                                                                                                                                                                                                                                                      |
| `SLACK_MCP_API_KEY`           | No        | `nil`                     | Bearer token for SSE and HTTP transports; when set, every HTTP request (including tools/list) needs `Authorization: Bearer <key>` or gets 401                                                                                                                                                                                                                                                            |
| `SLACK_MCP_PROXY`                 | No        | `nil`                     | Proxy URL for outgoing requests                                                                                                                                                                                                                                                           |
| `SLACK_MCP_USER_AGENT`            | No        | `nil`                     | Custom User-Agent (for Enterprise Slack environments)                                                                                                                                                                                                                                     |
| `SLACK_MCP_CUSTOM_TLS`            | No        | `nil`                     | Send custom TLS-handshake to Slack servers based on `SLACK_MCP_USER_AGENT` or default User-Agent. (for Enterprise Slack environments)                                                                                                                                                     |
| `SLACK_MCP_SERVER_CA`             | No        | `nil`                     | Path to CA certificate                                                                                                                                                                                                                                                                    |
| `SLACK_MCP_SERVER_CA_TOOLKIT`     | No        | `nil`                     | Inject HTTPToolkit CA certificate to root trust-store for MitM debugging                                                                                                                                                                                                                  |
| `SLACK_MCP_SERVER_CA_INSECURE`    | No        | `false`                   | Trust all insecure requests (NOT RECOMMENDED)                                                                                                                                                                                                                                             |
| `SLACK_MCP_ADD_MESSAGE_TOOL`      | No        | `nil`                     | Enable message posting via `conversations_add_message` by setting it to `true` for all channels, a comma-separated list of channel IDs to whitelist specific channels, or use `!` before a channel ID to allow all except specified ones. If empty, the tool is only registered when explicitly listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_ADD_MESSAGE_MARK`      | No        | `nil`                     | When `conversations_add_message` is enabled (via `SLACK_MCP_ADD_MESSAGE_TOOL` or `SLACK_MCP_ENABLED_TOOLS`), setting this to `true` will automatically mark sent messages as read.                                                                                                        |
| `SLACK_MCP_DRAFTS_TOOL`          | No        | `nil`                     | Enable `drafts_create`, `drafts_list` and `drafts_delete` with `true`/`1`/`yes`, or a comma-separated channel ID allowlist for `drafts_create` (`!C123` blocks a channel). Local attachments need your approval in the session. If empty, the tools are only registered when explicitly listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_SESSION_CREDS_COMMAND` | No       | `nil`                     | Single-workspace mode only (ignored, with a warning, in many-workspaces mode): path to an executable, no arguments, that exits 0 and prints `{"xoxc": "...", "d": "..."}` for a signed-in browser session. Used by the drafts tools when the workspace has no `SLACK_MCP_XOXC_TOKEN`/`SLACK_MCP_XOXD_TOKEN`. Must finish within 30 seconds and print at most 64 KiB. |
| `SLACK_MCP_ADD_MESSAGE_UNFURLING` | No        | `nil`                     | Enable to let Slack unfurl posted links or set comma-separated list of domains e.g. `github.com,slack.com` to whitelist unfurling only for them. If text contains whitelisted and unknown domain unfurling will be disabled for security reasons.                                         |
| `SLACK_MCP_DELETE_MESSAGE_TOOL`   | No        | `nil`                     | Enable `conversations_delete_message`. `true`/`1`/`yes` turns it on for all channels, a comma-separated list of channel IDs limits it to those channels, `!C123` blocks a channel. Only your own messages are deleted, and a client that supports elicitation asks you to confirm each delete. If empty, the tool is only registered when listed in `SLACK_MCP_ENABLED_TOOLS`. `conversations_update_message` follows `SLACK_MCP_ADD_MESSAGE_TOOL`. |
| `SLACK_MCP_FILES_UPLOAD_TOOL`     | No        | `nil`                     | Enable `files_upload`. `true`/`1`/`yes` turns it on for all channels (each channel still needs your approval in the session), a comma-separated list of channel IDs turns it on and treats those channels as approved, `!C123` blocks a channel. If empty, the tool is only registered when listed in `SLACK_MCP_ENABLED_TOOLS`. |
| `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` | No       | `26214400` (25 MiB)       | Largest upload `files_upload` accepts, for files and for `content`.                                                                                                                                                                                                                       |
| `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS` | No | `nil`                     | Comma-separated extra file extensions `files_upload` refuses, for example `.sqlite,.db`. Adds to the built-in list; cannot remove from it.                                                                                                                                                  |
| `SLACK_MCP_APPROVALS_FILE`        | No        | `~/.config/slack-mcp/approvals.json` | Where `files_upload` saves the channels and file locations you approved, per project. `drafts_create` saves approved file locations there too (no channels). `~` is expanded.                                                                                                                                                                  |
| `SLACK_MCP_USERS_CACHE`           | No        | `.users_cache.json`       | Path to the users cache file. Used to cache Slack user information to avoid repeated API calls on startup.                                                                                                                                                                                |
| `SLACK_MCP_CHANNELS_CACHE`        | No        | `.channels_cache_v2.json` | Path to the channels cache file. Used to cache Slack channel information to avoid repeated API calls on startup.                                                                                                                                                                          |
| `SLACK_MCP_USERS_MAX_RETRIES`     | No        | `6`                       | How many times a failed page of the users list is retried (5xx and rate limits, with backoff) before the fetch stops and keeps what it already has. |
| `SLACK_MCP_USERS_CHECKPOINT_PAGES` | No       | `10`                      | Save the users cache every N pages while it is fetched, so a failure keeps the progress. `0` turns checkpoints off. |
| `SLACK_MCP_CACHE_TTL`             | No        | `24h`                     | Cache time-to-live. Supports duration format (`24h`, `30m`) or seconds (`3600`). Set to `0` to disable TTL (cache forever). When the cache expires, stale data is served immediately while a background refresh fetches fresh data.                                                       |
| `SLACK_MCP_MIN_REFRESH_INTERVAL`  | No        | `30s`                     | Minimum interval between forced cache refreshes. Prevents API abuse from repeated force-refresh requests. Supports duration format (`30s`, `1m`) or seconds (`60`). Set to `0` to disable rate limiting.                                                                                  |
| `SLACK_MCP_LOG_LEVEL`             | No        | `info`                    | Log-level for stdout or stderr. Valid values are: `debug`, `info`, `warn`, `error`, `panic` and `fatal`                                                                                                                                                                                   |
| `SLACK_MCP_ENABLED_TOOLS`         | No        | `nil`                     | Comma-separated list of tools to register. If empty, all read-only tools and usergroups tools are registered; write tools (`conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `reactions_add`, `reactions_remove`, `attachment_get_data`, `drafts_create`, `drafts_list`, `drafts_delete`) require their specific env var to be set OR must be explicitly listed here. When a write tool is listed here, it's enabled without channel restrictions. Available tools: `conversations_history`, `conversations_replies`, `conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `reactions_add`, `reactions_remove`, `attachment_get_data`, `conversations_search_messages`, `conversations_join`, `conversations_leave`, `conversations_unreads`, `conversations_mark`, `channels_list`, `channels_me`, `usergroups_list`, `usergroups_me`, `usergroups_create`, `usergroups_update`, `usergroups_users_update`, `users_search`, `saved_list`, `saved_update`, `saved_clear_completed`, `drafts_create`, `drafts_list`, `drafts_delete`. |

### Many workspaces from one server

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

#### The `workspace` argument

Every tool is listed once and gets an optional string argument `workspace`, an enum of the configured names. Its description lists each name with the Slack team name (for example `hw = HouseWorks, pro = Procedure`). `workspaces_list` takes no arguments and has no `workspace` argument.

#### How the workspace is chosen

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

#### `workspaces_list`

Registered only in multi-workspace mode, and always, even when `SLACK_MCP_ENABLED_TOOLS` or `--enabled-tools` is set (naming it there is ignored; in single-workspace mode it is ignored with a warning). Returns CSV with the columns `name, team, team_id, user, user_id, default, status`. `status` is `ready`, `starting` (caches still loading) or `error: <message>`.

#### When one workspace fails

One workspace failing does not stop the others, and the HTTP and SSE servers never wait for workspaces to start.

- Only a known permanent auth or account error from Slack (`invalid_auth`, `not_authed`, `token_revoked`, `token_expired`, `account_inactive`, `no_permission`, `missing_scope`, `not_allowed_token_type`, `team_access_not_granted`, `user_removed_from_team`, `team_disabled`, `ekm_access_denied`, `invalid_cookie`) or a configuration error is final. The workspace is marked `error: <reason>` and is not retried; fix the token and restart.
- Everything else is retried in the background with exponential backoff, starting at 2 seconds and capped at 5 minutes, until it works: network or DNS failures, timeouts, HTTP 5xx, rate limits, unknown Slack error codes and responses that cannot be parsed. This covers a service that starts at login before the network is up. While it retries, the status is `error: <reason> (retrying in the background)`. When a retry works, the workspace is used without a restart.
- A failed cache warm-up is retried the same way, unless the error is a permanent auth error: then it is final, with status `error: cache warm-up failed: <reason>` and no retry text. A workspace that is dropped as a duplicate team stops warming up. Until it works the status is `error: cache warm-up failed: <reason> (retrying in the background)`, and calls to that workspace fail with the same text. A later success clears it.
- If two entries authenticate to the same Slack team, the later one in the file is marked `error: duplicate of <name> (same team)`.
- Calls routed to a workspace that is not usable return `workspace hw is unavailable: <reason>`.
- With the `stdio` transport the server waits until every workspace is ready or has failed at least once, so a workspace that keeps retrying does not block it.

#### Resources

In multi-workspace mode the resources are registered once per configured workspace, using the configured name in the URI: `slack://hw/channels`, `slack://hw/users`, `slack://pro/channels`, `slack://pro/users`. In single-workspace mode the URI uses the Slack subdomain, as before.

### When the browser tokens expire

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

#### Sign in for the server in a separate Chrome profile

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

#### What the popup shows

- **Used by your MCP**: Slack workspaces that a workspace name of the server points to, with how the server last started each one. They are ticked. Saving one gets it fresh tokens.
- **Not used yet**: other Slack workspaces you are signed in to. Nothing is saved for them unless you tick them.
- **Signed out**: Slack workspaces whose sign-in did not pass the check, with Slack's error. Sign in again at the address shown, then open the popup again.
- A line for each workspace name that has no matching sign-in in this Chrome.

Each row says which Slack user you are signed in as. For a ticked row, the popup warns you when the server last signed in as another user, because saving makes it act as the user in Chrome.

#### Add a workspace

Tick it under **Not used yet**. The popup suggests a name from its Slack address (`arca-fko4122` gives `arca`). A name has lower-case letters, digits, `-` and `_`, at most 32, and starts with a letter or digit. The new workspace goes at the end of the workspaces file. The default workspace does not change.

#### Move a name to another Slack workspace

If a company moves to a new Slack workspace, sign in to the new one, tick it under **Not used yet** and pick the existing name under **or use it for an existing workspace instead**. That name then points to the new Slack workspace. A name whose entry has an `xoxp_token` or `xoxb_token` cannot be moved this way, because the server signs in with that token; change it in the workspaces file.

The popup never deletes a workspace. To remove one, edit the workspaces file and restart the service with `make install-local`.

#### What happens when you save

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

### Uploading files and approvals

`files_upload` lets the model send a file to Slack, but only to channels and file locations that **you** approved for the current project. The model cannot approve anything: the approval is a dialog that your MCP client shows to you (MCP elicitation), and there is no tool that adds an approval.

`channel_id` may be a user ID (`Uxxxxxxxxxx`) or an `@handle` of a person you have no DM with yet: the server starts the DM first, then the policy and approval checks run on the new `D...` ID, and the dialog names the person (`DM @anna (D123)`).

Requirements and how it works:

- The client must support elicitation and roots. Claude Code v2.1.76 or later does, over stdio and over HTTP. In `claude -p` (no human to ask) elicitation is cancelled, so only approvals that are already saved work there.
- The **project** is the first root the client reports (Claude Code reports the session's working directory). If the client reports no root, there is no project: only "allow once" is offered and nothing is saved.
- A **channel** needs approval unless it is listed in `SLACK_MCP_FILES_UPLOAD_TOOL` (for example `C123,C456`) or was approved earlier for this project and workspace (saved under the Slack team ID, so renaming a workspace in your config keeps its approvals). `SLACK_MCP_FILES_UPLOAD_TOOL=true` turns the tool on but approves no channel. A channel written as `!C123` is blocked outright.
- A **file location** (only with `file_path`) needs approval unless the resolved path is a saved file, or is inside a saved folder, of this project. Folders match whole path parts: `/a/b` does not cover `/a/bc`. Uploading `content` needs no path approval.
- When something needs approval, you get one dialog with the workspace, channel, file, size and project. Choose `allow_once` (upload, remember nothing), `allow_always` (upload and save the channel and the file location for this project; `path_scope` picks `file`, `folder` or `project`) or `deny` (nothing is uploaded and the model is told not to retry). Declining or choosing `deny` tells the model the user denied it. Cancelling, not answering (the dialog times out after 10 minutes), or a client that cannot ask, such as `claude -p`, tells the model that no approval was given and to ask you in an interactive session.

#### Files that are never uploaded

These checks run first, cannot be approved, and show no dialog:

- A path that does not exist, is a folder, is not a regular file, or has more than one hard link.
- A file whose path, after resolving symlinks, is inside `~/.ssh`, `~/.gnupg`, `~/.aws`, `~/.azure`, `~/.kube`, `~/.docker`, `~/.config/gcloud`, `~/.config/gh`, `~/.password-store`, `~/.config/slack-mcp` (this server's own config, including the approvals file), `~/.claude`, `~/.claude.json`, `~/Library/Keychains`, `~/Library/Cookies`, `~/Library/LaunchAgents`, `~/Library/Application Support/Google/Chrome`, `~/Library/Application Support/Firefox`, `/etc`, `/private/etc`, `/dev`, `/proc`, the files named by `SLACK_MCP_WORKSPACES_FILE` and `SLACK_MCP_APPROVALS_FILE`, or any `.git` folder. On macOS and Windows these names match without regard to case (`.SSH` is `.ssh`).
- Extensions `.pem`, `.key`, `.p12`, `.pfx`, `.jks`, `.keystore`, `.kdbx`, `.kdb`, `.ppk`, `.gpg`, `.pgp`, `.asc`, `.ovpn`, `.mobileprovision`, `.tfstate` (any case).
- Names `.env` and `.env.*`, `.envrc`, `.netrc`, `.npmrc`, `.pypirc`, `.git-credentials`, `.htpasswd`, `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519` (the `.pub` files are allowed), `credentials`, `.bash_history`, `.zsh_history`. The same names are refused as the upload `filename`.
- Anything over `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` (default 25 MiB, also for `content`).
- Extensions you add with `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS`. This only adds to the list; the defaults cannot be removed.

The file is opened without following symlinks and checked again on the open file handle, including the handle's real path, so a file or parent folder swapped after the check is not uploaded. Exactly the checked number of bytes is sent.

#### Where approvals are saved and how to revoke them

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

### Drafts and attachment approvals

`drafts_create`, `drafts_list` and `drafts_delete` manage the **unsent** drafts of the signed-in user. They are off by default: set `SLACK_MCP_DRAFTS_TOOL` (`true`, `1` or `yes` for every channel, a comma-separated list of channel IDs to allow only those, `!C123` to block a channel) or list the tools in `SLACK_MCP_ENABLED_TOOLS`. The channel list applies to `drafts_create` and `drafts_delete` (for a delete, the channel of the draft). If your MCP client supports elicitation, `drafts_delete` and `drafts_create` with `replace_draft_id` ask you first ("Delete your draft in ...?", with the start of the draft text; the default answer is keep). A client without elicitation support cannot ask, so the setting is the consent. `drafts_create` and `drafts_delete` count as write tools: in many-workspaces mode they need the `workspace` argument or a channel that exists in one workspace only.

`drafts_create` also accepts a user ID (`Uxxxxxxxxxx`) or an `@handle` of a person you have no DM with yet as `channel_id`: the server starts the DM first, then `SLACK_MCP_DRAFTS_TOOL` is checked against the new `D...` ID.

Drafts are a Slack client API. They work only with a browser session: an `xoxc` token plus the `xoxd` cookie of the workspace (`SLACK_MCP_XOXC_TOKEN` and `SLACK_MCP_XOXD_TOKEN`, or `xoxc_token` and `xoxd_token` in the workspaces file). That pair is used for drafts even when an `xoxp` token is also set and is the one the server uses for everything else. OAuth user (`xoxp`) and bot (`xoxb`) tokens get `not_allowed_token_type` from Slack. If you run with an OAuth token only, set `SLACK_MCP_SESSION_CREDS_COMMAND` to a command that prints `{"xoxc": "...", "d": "..."}`; it is used in single-workspace mode only (many-workspaces mode ignores it, with a startup warning, because one command cannot know which workspace it belongs to; a workspace without its own browser session gets a clear error from the drafts tools).

Draft text is private until you send it: it is replaced by its length in the request log, and a message that quotes an existing draft (when a channel already has one) is shown to the model but kept out of the server log. The old argument name `broadcast` is refused with an error that points to `reply_broadcast`.

`thread_ts` has the same format as in `conversations_add_message`. `reply_broadcast` (also send the reply to the channel) works as in `conversations_add_message`: only with `thread_ts`, and `true` without `thread_ts` is an error.

#### Attaching local files

`file_paths` (a comma-separated list of absolute paths) goes through the same checks as `files_upload`:

- The files listed under [Files that are never uploaded](#files-that-are-never-uploaded) (`.env`, keys, protected folders, `.git`, and so on) are refused before anything else happens, with no dialog and no call to Slack. The limits `SLACK_MCP_FILES_UPLOAD_MAX_BYTES` and `SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS` apply as well.
- A file location needs your approval in the session, exactly as for `files_upload`: the same dialog with `allow_once`, `allow_always` (with `path_scope` `file`, `folder` or `project`) and `deny`, the same project and the same approvals file. Locations that are already approved are not asked again. The first line of the dialog says what is attached where, for example `Attach 2 files (1.2 KB total) to a draft in channel general (C123) in Procedure?` (for one file it names the file and its size).
- No channel approval is asked, because nothing is posted: the files are uploaded without a channel and stay private until you send the draft.
- Exactly the checked number of bytes of the opened file is uploaded. A draft takes at most 10 local files; a path repeated in `file_paths` counts once.
- The first line of the dialog names the file and its size for one file (`Attach report.csv (26 B) to a draft in DM @x (D...) in Procedure?`), or gives the count and total size for several, with the names on the next line. The `folder` choice lists the exact folders that would be saved.

### Tool Registration and Permissions

#### Overview

Tools are controlled at two levels:
- **Registration** (`SLACK_MCP_ENABLED_TOOLS`) — determines which tools are visible to MCP clients
- **Runtime permissions** (tool-specific env vars like `SLACK_MCP_ADD_MESSAGE_TOOL`) — channel restrictions for write tools

Write tools (`conversations_add_message`, `conversations_update_message`, `conversations_delete_message`, `files_upload`, `drafts_create`, `drafts_list`, `drafts_delete`, `reactions_add`, `reactions_remove`, `attachment_get_data`) are **not registered by default** to prevent accidental exposure (`drafts_list` only reads, but needs the same browser session as the other drafts tools, so it is off too). To enable them, you must either:
1. Set their specific environment variable (e.g., `SLACK_MCP_ADD_MESSAGE_TOOL`), or
2. Explicitly list them in `SLACK_MCP_ENABLED_TOOLS`

`conversations_update_message` is registered whenever `conversations_add_message` is enabled, by `SLACK_MCP_ADD_MESSAGE_TOOL` or by `SLACK_MCP_ENABLED_TOOLS`; it follows the same channel list.

To message someone you have no DM with yet, `conversations_add_message` accepts a user ID (`Uxxxxxxxxxx`) or an `@handle` as `channel_id`. The server starts the DM (Slack `conversations.open`, invisible to the other person until a message is sent), and `SLACK_MCP_ADD_MESSAGE_TOOL` is checked against the new `D...` ID. `conversations_update_message` and the other tools do not do this.

Usergroups tools (`usergroups_list`, `usergroups_me`, `usergroups_create`, `usergroups_update`, `usergroups_users_update`) are **registered by default**. They require appropriate OAuth scopes (`usergroups:read` for read operations, `usergroups:write` for write operations).

#### Examples

**Example 1: Read-only mode (default)**

By default, only read-only tools are available. No write tools are registered.

```json
{
  "env": {
    "SLACK_MCP_XOXP_TOKEN": "xoxp-..."
  }
}
```

**Example 2: Enable messaging to specific channels**

Use `SLACK_MCP_ADD_MESSAGE_TOOL` to enable messaging with channel restrictions:

```json
{
  "env": {
    "SLACK_MCP_XOXP_TOKEN": "xoxp-...",
    "SLACK_MCP_ADD_MESSAGE_TOOL": "C123456789,C987654321"
  }
}
```

**Example 3: Enable messaging without channel restrictions**

Use `SLACK_MCP_ENABLED_TOOLS` to register write tools without restrictions:

```json
{
  "env": {
    "SLACK_MCP_XOXP_TOKEN": "xoxp-...",
    "SLACK_MCP_ENABLED_TOOLS": "conversations_history,conversations_add_message,reactions_add"
  }
}
```

**Example 4: Minimal read-only setup**

Expose only specific tools:

```json
{
  "env": {
    "SLACK_MCP_XOXP_TOKEN": "xoxp-...",
    "SLACK_MCP_ENABLED_TOOLS": "channels_list,conversations_history"
  }
}
```

#### Behavior Matrix

| `ENABLED_TOOLS` | Tool-specific env var | Write tool registered? | Channel restrictions |
|-----------------|----------------------|------------------------|---------------------|
| empty/not set   | not set              | No                     | N/A                 |
| empty/not set   | `true`               | Yes                    | None                |
| empty/not set   | `C123,C456`          | Yes                    | Only listed channels |
| includes tool   | not set              | Yes                    | None                |
| includes tool   | `C123,C456`          | Yes                    | Only listed channels |
| excludes tool   | any                  | No                     | N/A                 |

For `files_upload` a channel list does not mean "only these channels". Channels in the list are pre-approved: no question is asked for them. Other channels are still allowed, but each needs your approval in the session the first time. `!C123` is different: the channel is never allowed, and no dialog is shown for it.
