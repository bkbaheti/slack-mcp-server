package handler

import (
	"fmt"
	"regexp"

	"github.com/mark3labs/mcp-go/mcp"
)

var slackTimestampRe = regexp.MustCompile(`^\d+\.\d{6}$`)

// parseTimestampArg reads a Slack message timestamp argument such as
// thread_ts or timestamp.
//
// request.GetString turns a JSON number into "", so a client that sends
// 1234567890.123456 unquoted would look like it sent nothing. This reads the
// raw argument instead. A missing, null or empty argument returns "" with no
// error, so callers decide whether it is required. A JSON number is rejected
// and never converted, because a float64 loses the microsecond digits.
func parseTimestampArg(request mcp.CallToolRequest, name string) (string, error) {
	raw, ok := request.GetArguments()[name]
	if !ok || raw == nil {
		return "", nil
	}

	switch v := raw.(type) {
	case string:
		if v == "" {
			return "", nil
		}
		if !slackTimestampRe.MatchString(v) {
			return "", fmt.Errorf("%s must be a timestamp like 1234567890.123456", name)
		}
		return v, nil
	case float64, float32, int, int32, int64, uint, uint32, uint64:
		return "", fmt.Errorf("%s must be a string like \"1234567890.123456\"; send it in quotes, because a number loses precision", name)
	default:
		return "", fmt.Errorf("%s must be a timestamp like 1234567890.123456", name)
	}
}
