package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/korotovsky/slack-mcp-server/pkg/transport"
)

// WorkspacesFileEnv names the env var that points to the workspaces file.
const WorkspacesFileEnv = "SLACK_MCP_WORKSPACES_FILE"

var workspaceNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// errNoCredentials is a configuration error: retrying cannot supply tokens.
var errNoCredentials = fmt.Errorf("%w: authentication required: an xoxp token, an xoxb token, or both xoxc and xoxd tokens must be provided", transport.ErrInvalidConfig)

// Tokens holds the Slack credentials of one workspace. The rules and priority
// match the SLACK_MCP_*_TOKEN env vars: xoxp, then xoxb, then xoxc with xoxd.
type Tokens struct {
	Xoxp string `json:"xoxp_token"`
	Xoxb string `json:"xoxb_token"`
	Xoxc string `json:"xoxc_token"`
	Xoxd string `json:"xoxd_token"`
}

// TokensFromEnv reads the tokens of the single-workspace setup.
func TokensFromEnv() Tokens {
	return Tokens{
		Xoxp: os.Getenv("SLACK_MCP_XOXP_TOKEN"),
		Xoxb: os.Getenv("SLACK_MCP_XOXB_TOKEN"),
		Xoxc: os.Getenv("SLACK_MCP_XOXC_TOKEN"),
		Xoxd: os.Getenv("SLACK_MCP_XOXD_TOKEN"),
	}
}

// IsDemo reports whether the tokens are the "demo" placeholders.
func (t Tokens) IsDemo() bool {
	return t.Xoxp == "demo" || (t.Xoxc == "demo" && t.Xoxd == "demo")
}

// effective returns the token the provider authenticates with, by the
// priority xoxp, xoxb, xoxc.
func (t Tokens) effective() string {
	switch {
	case t.Xoxp != "":
		return t.Xoxp
	case t.Xoxb != "":
		return t.Xoxb
	default:
		return t.Xoxc
	}
}

// IsBotToken reports whether the effective token is a bot token. It matches
// MCPSlackClient, so tools can be chosen before the workspace has started.
func (t Tokens) IsBotToken() bool {
	tok := t.effective()
	return strings.HasPrefix(tok, "xoxb-") || strings.HasPrefix(tok, "xoxe.xoxb-")
}

// IsOAuth reports whether the effective token is an official OAuth token
// (user or bot), as opposed to a browser session token.
func (t Tokens) IsOAuth() bool {
	tok := t.effective()
	return strings.HasPrefix(tok, "xoxp-") || strings.HasPrefix(tok, "xoxb-") ||
		strings.HasPrefix(tok, "xoxe.xoxp-") || strings.HasPrefix(tok, "xoxe.xoxb-")
}

// hasCredentials reports whether the tokens are enough to authenticate.
func (t Tokens) hasCredentials() bool {
	return t.Xoxp != "" || t.Xoxb != "" || (t.Xoxc != "" && t.Xoxd != "")
}

// WorkspaceConfig is one entry of the workspaces file.
type WorkspaceConfig struct {
	Name string `json:"name"`
	Tokens
}

// WorkspacesConfig is the parsed and validated workspaces file.
type WorkspacesConfig struct {
	// DefaultWorkspace is optional; it only applies to read tools.
	DefaultWorkspace string            `json:"default_workspace"`
	Workspaces       []WorkspaceConfig `json:"workspaces"`
}

// Names returns the workspace names in file order.
func (c *WorkspacesConfig) Names() []string {
	names := make([]string, len(c.Workspaces))
	for i, w := range c.Workspaces {
		names[i] = w.Name
	}
	return names
}

// LoadWorkspacesFile reads and validates the workspaces file. The file holds
// secrets, so a file readable or writable by group or others is refused.
func LoadWorkspacesFile(path string) (*WorkspacesConfig, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", WorkspacesFileEnv, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %s is not a regular file", WorkspacesFileEnv, path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("%s: %s has mode %04o, it holds Slack tokens and must not be accessible by group or others; run: chmod 600 %s", WorkspacesFileEnv, path, perm, path)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", WorkspacesFileEnv, err)
	}
	return ParseWorkspaces(data)
}

// ParseWorkspaces parses and validates the workspaces JSON.
func ParseWorkspaces(data []byte) (*WorkspacesConfig, error) {
	var cfg WorkspacesConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("invalid workspaces file: bad JSON: %w", err)
	}
	if len(cfg.Workspaces) == 0 {
		return nil, errors.New("invalid workspaces file: no workspaces configured")
	}

	seen := make(map[string]bool, len(cfg.Workspaces))
	for i, w := range cfg.Workspaces {
		if !workspaceNamePattern.MatchString(w.Name) {
			return nil, fmt.Errorf("invalid workspaces file: workspace #%d has invalid name %q (must match %s)", i+1, w.Name, workspaceNamePattern)
		}
		if seen[w.Name] {
			return nil, fmt.Errorf("invalid workspaces file: duplicate workspace name %q", w.Name)
		}
		seen[w.Name] = true
		if !w.hasCredentials() {
			return nil, fmt.Errorf("invalid workspaces file: workspace %q has no usable tokens (set xoxp_token, xoxb_token, or both xoxc_token and xoxd_token)", w.Name)
		}
	}

	if cfg.DefaultWorkspace != "" && !seen[cfg.DefaultWorkspace] {
		return nil, fmt.Errorf("invalid workspaces file: default_workspace %q is not a configured workspace (one of: %s)", cfg.DefaultWorkspace, strings.Join(cfg.Names(), ", "))
	}
	return &cfg, nil
}
