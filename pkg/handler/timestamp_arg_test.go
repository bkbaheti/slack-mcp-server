package handler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const numberTsErr = `must be a string like "1234567890.123456"; send it in quotes, because a number loses precision`

func TestUnitParseTimestampArg(t *testing.T) {
	tests := []struct {
		name    string
		args    map[string]any
		want    string
		wantErr string
	}{
		{name: "missing", args: map[string]any{}, want: ""},
		{name: "null", args: map[string]any{"ts": nil}, want: ""},
		{name: "empty string", args: map[string]any{"ts": ""}, want: ""},
		{name: "valid", args: map[string]any{"ts": "1234567890.123456"}, want: "1234567890.123456"},
		{name: "number", args: map[string]any{"ts": float64(1234567890.123456)}, wantErr: "ts " + numberTsErr},
		{name: "integer number", args: map[string]any{"ts": float64(1234567890)}, wantErr: "ts " + numberTsErr},
		{name: "no dot", args: map[string]any{"ts": "1234567890"}, wantErr: "ts must be a timestamp like 1234567890.123456"},
		{name: "five decimals", args: map[string]any{"ts": "1234567890.12345"}, wantErr: "ts must be a timestamp like"},
		{name: "seven decimals", args: map[string]any{"ts": "1234567890.1234567"}, wantErr: "ts must be a timestamp like"},
		{name: "letters", args: map[string]any{"ts": "abc.123456"}, wantErr: "ts must be a timestamp like"},
		{name: "surrounding space", args: map[string]any{"ts": " 1234567890.123456"}, wantErr: "ts must be a timestamp like"},
		{name: "bool", args: map[string]any{"ts": true}, wantErr: "ts must be a timestamp like"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTimestampArg(callToolRequest(tt.args), "ts")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// The tools below must reject a numeric timestamp before any Slack call, so a
// handler with no provider is enough.
func newTimestampTestHandler() *ConversationsHandler {
	return &ConversationsHandler{logger: zap.NewNop()}
}

func TestUnitAddMessageRejectsNumericThreadTs(t *testing.T) {
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")
	_, err := newTimestampTestHandler().parseParamsToolAddMessage(context.Background(), callToolRequest(map[string]any{
		"channel_id": "C123",
		"payload":    "hi",
		"thread_ts":  float64(1234567890.123456),
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "thread_ts "+numberTsErr)
}

func TestUnitRepliesRejectsNumericThreadTs(t *testing.T) {
	_, err := newTimestampTestHandler().ConversationsRepliesHandler(context.Background(), callToolRequest(map[string]any{
		"channel_id": "C123",
		"thread_ts":  float64(1234567890.123456),
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "thread_ts "+numberTsErr)
}

func TestUnitRepliesRequiresThreadTs(t *testing.T) {
	_, err := newTimestampTestHandler().ConversationsRepliesHandler(context.Background(), callToolRequest(map[string]any{
		"channel_id": "C123",
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "thread_ts must be a string")
}

// reactions_add and reactions_remove both parse their arguments with
// parseParamsToolReaction, and their handlers need a provider, so the shared
// parser is what the test calls.
func TestUnitReactionsRejectNumericTimestamp(t *testing.T) {
	t.Setenv("SLACK_MCP_REACTION_TOOL", "true")
	_, err := newTimestampTestHandler().parseParamsToolReaction(context.Background(), callToolRequest(map[string]any{
		"channel_id": "C123",
		"timestamp":  float64(1234567890.123456),
		"emoji":      "thumbsup",
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timestamp "+numberTsErr)
}

func TestUnitReactionsRequireTimestamp(t *testing.T) {
	t.Setenv("SLACK_MCP_REACTION_TOOL", "true")
	_, err := newTimestampTestHandler().parseParamsToolReaction(context.Background(), callToolRequest(map[string]any{
		"channel_id": "C123",
		"emoji":      "thumbsup",
	}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timestamp is required")
}
