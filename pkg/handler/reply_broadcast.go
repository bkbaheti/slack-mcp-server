package handler

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// parseReplyBroadcastArg reads the optional reply_broadcast argument of
// conversations_add_message.
//
// mcp-go does not check arguments against the tool schema, and
// request.GetBool returns the default for any value it cannot parse. So a
// value like "yes" would silently post to the thread only. This reads the raw
// argument and accepts only a JSON boolean or the strings "true" and "false".
//
// reply_broadcast ("Also send to channel") only means something for a thread
// reply. When it is true and threadTs is empty, this returns an error, so the
// caller learns it forgot thread_ts instead of assuming a broadcast happened.
func parseReplyBroadcastArg(request mcp.CallToolRequest, threadTs string) (bool, error) {
	raw, ok := request.GetArguments()["reply_broadcast"]
	if !ok || raw == nil {
		return false, nil
	}

	var broadcast bool
	switch v := raw.(type) {
	case bool:
		broadcast = v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			broadcast = true
		case "false", "":
			broadcast = false
		default:
			return false, fmt.Errorf("reply_broadcast must be a boolean (true or false), got the string %q", v)
		}
	default:
		return false, fmt.Errorf("reply_broadcast must be a boolean (true or false), got %T", raw)
	}

	if broadcast && threadTs == "" {
		return false, errors.New("reply_broadcast only applies to thread replies: set thread_ts to the thread's parent message, or drop reply_broadcast (a message without thread_ts is posted to the channel anyway)")
	}
	return broadcast, nil
}
