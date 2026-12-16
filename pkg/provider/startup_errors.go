package provider

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"

	"github.com/slack-go/slack"
)

// transientSlackErrors are Slack API error codes that say "try again later".
// Every other Slack error code (invalid_auth, not_authed, token_revoked,
// token_expired, account_inactive, ...) is permanent: retrying cannot help.
var transientSlackErrors = map[string]bool{
	"ratelimited":         true,
	"rate_limited":        true,
	"service_unavailable": true,
	"internal_error":      true,
	"fatal_error":         true,
	"request_timeout":     true,
}

// IsTransientStartError reports whether a failure to start a workspace may go
// away on its own (network, DNS, timeouts, 5xx, rate limits), so the caller
// should retry. A permanent error (a rejected token, a bad configuration)
// returns false.
func IsTransientStartError(err error) bool {
	if err == nil {
		return false
	}

	var slackErr slack.SlackErrorResponse
	if errors.As(err, &slackErr) {
		return transientSlackErrors[slackErr.Err]
	}

	var rateLimited *slack.RateLimitedError
	if errors.As(err, &rateLimited) {
		return true
	}

	var statusErr slack.StatusCodeError
	if errors.As(err, &statusErr) {
		return statusErr.Code == 429 || statusErr.Code >= 500
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	// Covers *url.Error, *net.OpError, DNS errors and timeouts.
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	// Some transports flatten errors into strings.
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"connection refused", "connection reset", "no such host", "i/o timeout", "network is unreachable", "tls handshake timeout", "temporary failure"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}
