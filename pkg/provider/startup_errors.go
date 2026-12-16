package provider

import (
	"errors"

	"github.com/korotovsky/slack-mcp-server/pkg/transport"
	"github.com/slack-go/slack"
)

// permanentSlackErrors are the Slack error codes that say the credentials or
// the account will not work however often we try. Any other code is unknown
// and is retried.
var permanentSlackErrors = map[string]bool{
	"invalid_auth":            true,
	"not_authed":              true,
	"token_revoked":           true,
	"token_expired":           true,
	"account_inactive":        true,
	"no_permission":           true,
	"missing_scope":           true,
	"not_allowed_token_type":  true,
	"team_access_not_granted": true,
	"user_removed_from_team":  true,
	"team_disabled":           true,
	"ekm_access_denied":       true,
	"invalid_cookie":          true,
	"invalid_token":           true,
	"token_type_not_allowed":  true,
}

// IsPermanentStartError reports whether a failure to start a workspace is one
// that retrying cannot fix: a known auth or account error from Slack, or a
// configuration error. Everything else is retried (network, DNS, timeouts, 5xx,
// rate limits, unknown Slack codes, unparsable responses such as a captive
// portal page): a service that heals itself should only give up on what it
// knows is final.
func IsPermanentStartError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, transport.ErrInvalidConfig) {
		return true
	}
	var slackErr slack.SlackErrorResponse
	if errors.As(err, &slackErr) {
		return permanentSlackErrors[slackErr.Err]
	}
	return false
}
