package provider

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func writeWorkspacesFile(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workspaces.json")
	require.NoError(t, os.WriteFile(path, []byte(content), mode))
	require.NoError(t, os.Chmod(path, mode))
	return path
}

const validWorkspacesJSON = `{
  "default_workspace": "pro",
  "workspaces": [
    {"name": "hw", "xoxc_token": "xoxc-1", "xoxd_token": "xoxd-1"},
    {"name": "pro", "xoxp_token": "xoxp-2"}
  ]
}`

func TestUnitLoadWorkspacesFile_Valid(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o400} {
		path := writeWorkspacesFile(t, validWorkspacesJSON, mode)
		cfg, err := LoadWorkspacesFile(path)
		require.NoError(t, err, "mode %o", mode)
		assert.Equal(t, "pro", cfg.DefaultWorkspace)
		assert.Equal(t, []string{"hw", "pro"}, cfg.Names())
		assert.Equal(t, "xoxc-1", cfg.Workspaces[0].Xoxc)
		assert.Equal(t, "xoxd-1", cfg.Workspaces[0].Xoxd)
		assert.Equal(t, "xoxp-2", cfg.Workspaces[1].Xoxp)
	}
}

func TestUnitLoadWorkspacesFile_WrongMode(t *testing.T) {
	for _, mode := range []os.FileMode{0o644, 0o640, 0o604, 0o660, 0o666} {
		path := writeWorkspacesFile(t, validWorkspacesJSON, mode)
		_, err := LoadWorkspacesFile(path)
		require.Error(t, err, "mode %o", mode)
		assert.Contains(t, err.Error(), "chmod 600 "+path)
	}
}

func TestUnitLoadWorkspacesFile_Missing(t *testing.T) {
	_, err := LoadWorkspacesFile(filepath.Join(t.TempDir(), "nope.json"))
	require.Error(t, err)
}

func TestUnitParseWorkspaces_Invalid(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		wantErr string
	}{
		{"bad JSON", `{"workspaces": [`, "bad JSON"},
		{"no workspaces", `{"workspaces": []}`, "no workspaces"},
		{"missing workspaces key", `{}`, "no workspaces"},
		{"duplicate names", `{"workspaces":[{"name":"a","xoxp_token":"x"},{"name":"a","xoxp_token":"y"}]}`, "duplicate"},
		{"empty name", `{"workspaces":[{"name":"","xoxp_token":"x"}]}`, "invalid name"},
		{"uppercase name", `{"workspaces":[{"name":"HW","xoxp_token":"x"}]}`, "invalid name"},
		{"name starts with dash", `{"workspaces":[{"name":"-a","xoxp_token":"x"}]}`, "invalid name"},
		{"name too long", `{"workspaces":[{"name":"abcdefghijklmnopqrstuvwxyz0123456","xoxp_token":"x"}]}`, "invalid name"},
		{"name with space", `{"workspaces":[{"name":"a b","xoxp_token":"x"}]}`, "invalid name"},
		{"unknown default", `{"default_workspace":"zz","workspaces":[{"name":"a","xoxp_token":"x"}]}`, "default_workspace"},
		{"no tokens", `{"workspaces":[{"name":"a"}]}`, "no usable tokens"},
		{"xoxc without xoxd", `{"workspaces":[{"name":"a","xoxc_token":"x"}]}`, "no usable tokens"},
		{"xoxd alone", `{"workspaces":[{"name":"a","xoxd_token":"x"}]}`, "no usable tokens"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseWorkspaces([]byte(tt.json))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestUnitParseWorkspaces_NamesAcceptedAndOptionalDefault(t *testing.T) {
	cfg, err := ParseWorkspaces([]byte(`{"workspaces":[{"name":"a_b-9","xoxb_token":"x"},{"name":"0","xoxp_token":"y"}]}`))
	require.NoError(t, err)
	assert.Equal(t, "", cfg.DefaultWorkspace)
	assert.Equal(t, []string{"a_b-9", "0"}, cfg.Names())
}

func TestUnitNewFromTokens_ErrorsInsteadOfExit(t *testing.T) {
	// No credentials at all: must be an error, not a process exit.
	_, err := NewFromTokens("stdio", Tokens{}, Options{}, zap.NewNop())
	require.Error(t, err)

	// xoxc without xoxd.
	_, err = NewFromTokens("stdio", Tokens{Xoxc: "xoxc-1"}, Options{}, zap.NewNop())
	require.Error(t, err)

	// A conflicting HTTP client configuration used to be a Fatal.
	t.Setenv("SLACK_MCP_PROXY", "http://127.0.0.1:1")
	t.Setenv("SLACK_MCP_CUSTOM_TLS", "1")
	_, err = NewFromTokens("stdio", Tokens{Xoxp: "xoxp-1"}, Options{}, zap.NewNop())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be used together")
}

func TestUnitNewFromTokens_AuthFailureIsAnError(t *testing.T) {
	// The proxy points at a closed port, so auth.test cannot succeed. This
	// stands in for a bad token: the result must be an error, not an exit.
	t.Setenv("SLACK_MCP_CUSTOM_TLS", "")
	t.Setenv("SLACK_MCP_PROXY", "http://127.0.0.1:1")
	_, err := NewFromTokens("stdio", Tokens{Xoxp: "xoxp-bad"}, Options{}, zap.NewNop())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "authentication failed")
}
