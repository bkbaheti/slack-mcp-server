package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
)

func TestUnitIsTransientStartError(t *testing.T) {
	wrap := func(err error) error { return fmt.Errorf("authentication failed - check your Slack tokens: %w", err) }

	transient := map[string]error{
		"dial error":          wrap(&url.Error{Op: "Post", URL: "https://slack.com/api/auth.test", Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}}),
		"dns error":           wrap(&net.DNSError{Err: "no such host", Name: "slack.com", IsNotFound: true}),
		"deadline":            wrap(context.DeadlineExceeded),
		"rate limited":        wrap(&slack.RateLimitedError{RetryAfter: time.Second}),
		"http 503":            wrap(slack.StatusCodeError{Code: 503, Status: "503 Service Unavailable"}),
		"http 429":            wrap(slack.StatusCodeError{Code: 429, Status: "429 Too Many Requests"}),
		"slack ratelimited":   wrap(slack.SlackErrorResponse{Err: "ratelimited"}),
		"slack service down":  wrap(slack.SlackErrorResponse{Err: "service_unavailable"}),
		"flattened to string": errors.New(`Post "https://slack.com/api/auth.test": dial tcp: lookup slack.com: no such host`),
	}
	for name, err := range transient {
		assert.True(t, IsTransientStartError(err), name)
	}

	permanent := map[string]error{
		"nil":              nil,
		"invalid_auth":     wrap(slack.SlackErrorResponse{Err: "invalid_auth"}),
		"not_authed":       wrap(slack.SlackErrorResponse{Err: "not_authed"}),
		"token_revoked":    wrap(slack.SlackErrorResponse{Err: "token_revoked"}),
		"token_expired":    wrap(slack.SlackErrorResponse{Err: "token_expired"}),
		"account_inactive": wrap(slack.SlackErrorResponse{Err: "account_inactive"}),
		"http 401":         wrap(slack.StatusCodeError{Code: 401, Status: "401 Unauthorized"}),
		"config error":     errors.New("SLACK_MCP_PROXY and SLACK_MCP_CUSTOM_TLS cannot be used together"),
		"no tokens":        errors.New("authentication required: an xoxp token is needed"),
	}
	for name, err := range permanent {
		assert.False(t, IsTransientStartError(err), name)
	}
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
