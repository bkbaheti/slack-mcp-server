package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func callToolRequest(args map[string]any) mcp.CallToolRequest {
	var req mcp.CallToolRequest
	req.Params.Arguments = args
	return req
}

func TestUnitParseReplyBroadcastArg(t *testing.T) {
	const ts = "1234567890.123456"

	tests := []struct {
		name     string
		args     map[string]any
		threadTs string
		want     bool
		wantErr  string
	}{
		{name: "missing, in thread", args: map[string]any{}, threadTs: ts, want: false},
		{name: "missing, top level", args: map[string]any{}, threadTs: "", want: false},
		{name: "null", args: map[string]any{"reply_broadcast": nil}, threadTs: ts, want: false},
		{name: "bool true", args: map[string]any{"reply_broadcast": true}, threadTs: ts, want: true},
		{name: "bool false", args: map[string]any{"reply_broadcast": false}, threadTs: ts, want: false},
		{name: "bool false, top level", args: map[string]any{"reply_broadcast": false}, threadTs: "", want: false},
		{name: "string true", args: map[string]any{"reply_broadcast": "true"}, threadTs: ts, want: true},
		{name: "string TRUE with spaces", args: map[string]any{"reply_broadcast": " TRUE "}, threadTs: ts, want: true},
		{name: "string false", args: map[string]any{"reply_broadcast": "false"}, threadTs: ts, want: false},
		{name: "empty string", args: map[string]any{"reply_broadcast": ""}, threadTs: ts, want: false},
		{name: "string yes", args: map[string]any{"reply_broadcast": "yes"}, threadTs: ts, wantErr: `got the string "yes"`},
		{name: "string 1", args: map[string]any{"reply_broadcast": "1"}, threadTs: ts, wantErr: `got the string "1"`},
		{name: "number 1", args: map[string]any{"reply_broadcast": float64(1)}, threadTs: ts, wantErr: "got float64"},
		{name: "object", args: map[string]any{"reply_broadcast": map[string]any{}}, threadTs: ts, wantErr: "must be a boolean"},
		{name: "true without thread_ts", args: map[string]any{"reply_broadcast": true}, threadTs: "", wantErr: "set thread_ts"},
		{name: "string true without thread_ts", args: map[string]any{"reply_broadcast": "true"}, threadTs: "", wantErr: "set thread_ts"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseReplyBroadcastArg(callToolRequest(tt.args), tt.threadTs)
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

// postAndCapture sends the options through a real slack-go client to a fake
// Slack API and returns the form values chat.postMessage received.
func postAndCapture(t *testing.T, params *addMessageParams) url.Values {
	t.Helper()

	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat.postMessage" {
			http.NotFound(w, r)
			return
		}
		require.NoError(t, r.ParseForm())
		got = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"channel":"C123","ts":"1700000000.000200"}`))
	}))
	defer srv.Close()

	options, err := buildAddMessageOptions(params, zap.NewNop())
	require.NoError(t, err)

	client := slack.New("xoxp-test", slack.OptionAPIURL(srv.URL+"/"))
	_, _, err = client.PostMessageContext(context.Background(), params.channel, options...)
	require.NoError(t, err)
	require.NotNil(t, got, "chat.postMessage was not called")
	return got
}

func TestUnitBuildAddMessageOptions_ReplyBroadcast(t *testing.T) {
	const ts = "1234567890.123456"

	blocks := slack.Blocks{}
	require.NoError(t, blocks.UnmarshalJSON([]byte(`[{"type":"section","text":{"type":"mrkdwn","text":"hi"}}]`)))

	tests := []struct {
		name          string
		params        addMessageParams
		wantBroadcast bool
	}{
		{name: "thread reply, broadcast, markdown", params: addMessageParams{channel: "C123", threadTs: ts, text: "**hi**", contentType: "text/markdown", replyBroadcast: true}, wantBroadcast: true},
		{name: "thread reply, broadcast, plain", params: addMessageParams{channel: "C123", threadTs: ts, text: "hi", contentType: "text/plain", replyBroadcast: true}, wantBroadcast: true},
		{name: "thread reply, broadcast, raw blocks", params: addMessageParams{channel: "C123", threadTs: ts, text: "hi", contentType: "text/markdown", blocks: blocks.BlockSet, replyBroadcast: true}, wantBroadcast: true},
		{name: "thread reply, no broadcast", params: addMessageParams{channel: "C123", threadTs: ts, text: "hi", contentType: "text/plain"}, wantBroadcast: false},
		{name: "top level, no broadcast", params: addMessageParams{channel: "C123", text: "hi", contentType: "text/plain"}, wantBroadcast: false},
		// The parser rejects this combination; the builder must still never send the flag without thread_ts.
		{name: "top level, broadcast flag set anyway", params: addMessageParams{channel: "C123", text: "hi", contentType: "text/plain", replyBroadcast: true}, wantBroadcast: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := postAndCapture(t, &tt.params)

			assert.Equal(t, "C123", form.Get("channel"))
			assert.Equal(t, tt.params.threadTs, form.Get("thread_ts"))
			if tt.wantBroadcast {
				assert.Equal(t, "true", form.Get("reply_broadcast"))
			} else {
				_, present := form["reply_broadcast"]
				assert.False(t, present, "reply_broadcast must not be sent")
			}
			if tt.params.blocks != nil || tt.params.contentType == "text/markdown" {
				assert.NotEmpty(t, form.Get("blocks"), "blocks must still be sent")
			}
		})
	}
}
