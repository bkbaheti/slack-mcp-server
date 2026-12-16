package main

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestUnitValidateToolEnvsCoversEveryChannelPolicy(t *testing.T) {
	for _, name := range channelPolicyEnvs {
		for _, other := range channelPolicyEnvs {
			t.Setenv(other, "")
		}
		t.Setenv(name, "C1,!C2")
		got, err := validateToolEnvs()
		assert.Error(t, err, name)
		assert.Equal(t, name, got)

		t.Setenv(name, "!C1,!C2")
		_, err = validateToolEnvs()
		assert.NoError(t, err, name)
	}
	assert.ElementsMatch(t, []string{
		"SLACK_MCP_ADD_MESSAGE_TOOL", "SLACK_MCP_FILES_UPLOAD_TOOL",
		"SLACK_MCP_DELETE_MESSAGE_TOOL", "SLACK_MCP_DRAFTS_TOOL",
	}, channelPolicyEnvs)
}

func TestUnitResolveEnabledTools(t *testing.T) {
	t.Run("flag sets an empty variable", func(t *testing.T) {
		t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")
		assert.Equal(t, "files_upload,drafts_create", resolveEnabledTools("files_upload,drafts_create"))
		assert.Equal(t, "files_upload,drafts_create", getenvEnabled())
	})
	t.Run("flag does not replace a variable that is set", func(t *testing.T) {
		t.Setenv("SLACK_MCP_ENABLED_TOOLS", "channels_list")
		assert.Equal(t, "files_upload", resolveEnabledTools("files_upload"))
		assert.Equal(t, "channels_list", getenvEnabled())
	})
	t.Run("no flag uses the variable", func(t *testing.T) {
		t.Setenv("SLACK_MCP_ENABLED_TOOLS", "channels_list")
		assert.Equal(t, "channels_list", resolveEnabledTools(""))
	})
}

func TestUnitHTTPServerHasHeaderTimeoutOnly(t *testing.T) {
	s := newHTTPServer(":0", nil)
	assert.Equal(t, 10*time.Second, s.ReadHeaderTimeout)
	assert.Zero(t, s.ReadTimeout)
	assert.Zero(t, s.WriteTimeout)
}

func getenvEnabled() string { return os.Getenv("SLACK_MCP_ENABLED_TOOLS") }
