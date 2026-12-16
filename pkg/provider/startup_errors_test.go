package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/transport"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestUnitIsPermanentStartError(t *testing.T) {
	wrap := func(err error) error { return fmt.Errorf("authentication failed - check your Slack tokens: %w", err) }

	jsonErr := json.Unmarshal([]byte("<html>captive portal</html>"), &struct{}{})
	require.Error(t, jsonErr)

	retried := map[string]error{
		"nil":                 nil,
		"plain error":         errors.New("something odd"),
		"json decode error":   wrap(jsonErr),
		"dial error":          wrap(&url.Error{Op: "Post", URL: "https://slack.com/api/auth.test", Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}}),
		"dns error":           wrap(&net.DNSError{Err: "no such host", Name: "slack.com", IsNotFound: true}),
		"deadline":            wrap(context.DeadlineExceeded),
		"rate limited":        wrap(&slack.RateLimitedError{RetryAfter: time.Second}),
		"http 503":            wrap(slack.StatusCodeError{Code: 503, Status: "503 Service Unavailable"}),
		"http 429":            wrap(slack.StatusCodeError{Code: 429, Status: "429 Too Many Requests"}),
		"http 401":            wrap(slack.StatusCodeError{Code: 401, Status: "401 Unauthorized"}),
		"slack ratelimited":   wrap(slack.SlackErrorResponse{Err: "ratelimited"}),
		"unknown slack code":  wrap(slack.SlackErrorResponse{Err: "some_unknown_code"}),
		"flattened to string": errors.New(`Post "https://slack.com/api/auth.test": dial tcp: lookup slack.com: no such host`),
	}
	for name, err := range retried {
		assert.False(t, IsPermanentStartError(err), name)
	}

	for _, code := range []string{
		"invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive",
		"no_permission", "missing_scope", "not_allowed_token_type", "team_access_not_granted",
		"user_removed_from_team", "team_disabled", "ekm_access_denied", "invalid_cookie",
	} {
		assert.True(t, IsPermanentStartError(wrap(slack.SlackErrorResponse{Err: code})), code)
	}

	assert.True(t, IsPermanentStartError(fmt.Errorf("%w: SLACK_MCP_PROXY and SLACK_MCP_CUSTOM_TLS cannot be used together", transport.ErrInvalidConfig)), "config error")
	_, err := NewFromTokens("stdio", Tokens{}, Options{}, zap.NewNop())
	assert.True(t, IsPermanentStartError(err), "no tokens")
}

func TestUnitTokensKind(t *testing.T) {
	tests := []struct {
		name       string
		tokens     Tokens
		bot, oauth bool
	}{
		{"xoxp", Tokens{Xoxp: "xoxp-1"}, false, true},
		{"xoxb", Tokens{Xoxb: "xoxb-1"}, true, true},
		{"xoxc+xoxd", Tokens{Xoxc: "xoxc-1", Xoxd: "xoxd-1"}, false, false},
		{"xoxp beats xoxb", Tokens{Xoxp: "xoxp-1", Xoxb: "xoxb-1"}, false, true},
		{"rotating bot", Tokens{Xoxb: "xoxe.xoxb-1"}, true, true},
		{"rotating user", Tokens{Xoxp: "xoxe.xoxp-1"}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.bot, tt.tokens.IsBotToken())
			assert.Equal(t, tt.oauth, tt.tokens.IsOAuth())
		})
	}
}
