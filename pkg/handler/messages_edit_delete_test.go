package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const (
	testTs       = "1700000000.000100"
	testThreadTs = "1700000000.000050"
)

// fakeMessagesSlack is a fake Slack API for edit and delete.
type fakeMessagesSlack struct {
	mu      sync.Mutex
	calls   []string
	forms   map[string]url.Values
	history []map[string]any // answer of conversations.history
	replies []map[string]any // answer of conversations.replies
	srv     *httptest.Server
}

func newFakeMessagesSlack(t *testing.T) *fakeMessagesSlack {
	t.Helper()
	f := &fakeMessagesSlack{forms: map[string]url.Values{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		require.NoError(t, r.ParseForm())
		f.calls = append(f.calls, r.URL.Path)
		f.forms[r.URL.Path] = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/chat.update":
			write(map[string]any{"ok": true, "channel": "C123", "ts": r.PostForm.Get("ts")})
		case "/chat.delete":
			write(map[string]any{"ok": true, "channel": "C123", "ts": r.PostForm.Get("ts")})
		case "/conversations.history":
			write(map[string]any{"ok": true, "messages": f.history})
		case "/conversations.replies":
			write(map[string]any{"ok": true, "messages": f.replies})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMessagesSlack) called(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == path {
			return true
		}
	}
	return false
}

type messagesAPI struct {
	provider.SlackAPI
	client *slack.Client
	auths  *int
}

func (a messagesAPI) AuthTest() (*slack.AuthTestResponse, error) {
	return &slack.AuthTestResponse{Team: "Acme", TeamID: "T1", User: "me", UserID: "UME"}, nil
}

func (a messagesAPI) AuthTestContext(context.Context) (*slack.AuthTestResponse, error) {
	if a.auths != nil {
		*a.auths++
	}
	return a.AuthTest()
}

func (a messagesAPI) UpdateMessageContext(ctx context.Context, channel, ts string, o ...slack.MsgOption) (string, string, string, error) {
	return a.client.UpdateMessageContext(ctx, channel, ts, o...)
}

func (a messagesAPI) PostMessageContext(ctx context.Context, channel string, o ...slack.MsgOption) (string, string, error) {
	return a.client.PostMessageContext(ctx, channel, o...)
}

func (a messagesAPI) DeleteMessageContext(ctx context.Context, channel, ts string) (string, string, error) {
	return a.client.DeleteMessageContext(ctx, channel, ts)
}

func (a messagesAPI) GetConversationHistoryContext(ctx context.Context, p *slack.GetConversationHistoryParameters) (*slack.GetConversationHistoryResponse, error) {
	return a.client.GetConversationHistoryContext(ctx, p)
}

func (a messagesAPI) GetConversationRepliesContext(ctx context.Context, p *slack.GetConversationRepliesParameters) ([]slack.Message, bool, string, error) {
	return a.client.GetConversationRepliesContext(ctx, p)
}

type messagesEnv struct {
	t     *testing.T
	mh    *MessagesHandler
	ch    *ConversationsHandler
	ui    *fakeUI
	slack *fakeMessagesSlack
	auths *int
}

func newMessagesEnv(t *testing.T) *messagesEnv {
	t.Helper()
	t.Setenv(envDeleteMessageTool, "true")
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")
	t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")

	fs := newFakeMessagesSlack(t)
	auths := new(int)
	api := messagesAPI{client: slack.New("xoxp-test", slack.OptionAPIURL(fs.srv.URL+"/")), auths: auths}
	p := provider.NewWithClient("stdio", api, zap.NewNop())
	p.SkipCache()

	ui := &fakeUI{supports: true, answer: respond(mcp.ElicitationResponseActionCancel)}
	conv := NewConversationsHandler(p, zap.NewNop())
	return &messagesEnv{t: t, mh: NewMessagesHandler(p, zap.NewNop(), conv, ui), ch: conv, ui: ui, slack: fs, auths: auths}
}

func (e *messagesEnv) del(args map[string]any) (*mcp.CallToolResult, error) {
	return e.mh.ConversationsDeleteMessageHandler(context.Background(), callToolRequest(args))
}

func (e *messagesEnv) edit(args map[string]any) (*mcp.CallToolResult, error) {
	return e.ch.ConversationsUpdateMessageHandler(context.Background(), callToolRequest(args))
}

func resultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	require.NotNil(t, res)
	require.Len(t, res.Content, 1)
	return res.Content[0].(mcp.TextContent).Text
}

func msg(ts, user, text string) map[string]any {
	m := map[string]any{"type": "message", "ts": ts, "text": text}
	if user != "" {
		m["user"] = user
	}
	return m
}

// --- edit ---

func TestUnitUpdateMessageHappyPath(t *testing.T) {
	e := newMessagesEnv(t)
	res, err := e.edit(map[string]any{"channel_id": "C123", "ts": testTs, "text": "fixed", "content_type": "text/plain"})
	require.NoError(t, err)
	assert.Contains(t, resultText(t, res), "Successfully updated message in channel C123")
	form := e.slack.forms["/chat.update"]
	assert.Equal(t, "C123", form.Get("channel"))
	assert.Equal(t, testTs, form.Get("ts"))
	assert.Equal(t, "fixed", form.Get("text"))
}

func TestUnitUpdateMessagePolicyAndArguments(t *testing.T) {
	tests := []struct {
		name    string
		cfg     string
		args    map[string]any
		wantErr string
	}{
		{name: "channel not in list", cfg: "C999", args: map[string]any{"channel_id": "C123", "ts": testTs, "text": "x"}, wantErr: "not allowed for channel"},
		{name: "channel denied", cfg: "!C123", args: map[string]any{"channel_id": "C123", "ts": testTs, "text": "x"}, wantErr: "not allowed for channel"},
		{name: "ts missing", cfg: "true", args: map[string]any{"channel_id": "C123", "text": "x"}, wantErr: "ts is required"},
		{name: "ts is a number", cfg: "true", args: map[string]any{"channel_id": "C123", "ts": 1700000000.0001, "text": "x"}, wantErr: "send it in quotes"},
		{name: "ts malformed", cfg: "true", args: map[string]any{"channel_id": "C123", "ts": "yesterday", "text": "x"}, wantErr: "ts must be a timestamp"},
		{name: "no text and no blocks", cfg: "true", args: map[string]any{"channel_id": "C123", "ts": testTs}, wantErr: "either text or blocks"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newMessagesEnv(t)
			t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", tt.cfg)
			_, err := e.edit(tt.args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.False(t, e.slack.called("/chat.update"))
		})
	}
}

func TestUnitUpdateMessageDisabledByDefault(t *testing.T) {
	e := newMessagesEnv(t)
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "")
	_, err := e.edit(map[string]any{"channel_id": "C123", "ts": testTs, "text": "x"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is disabled")
}

// --- delete ---

func TestUnitDeleteMessageOwnMessageNoElicitation(t *testing.T) {
	e := newMessagesEnv(t)
	e.ui.supports = false
	e.slack.history = []map[string]any{msg(testTs, "UME", "oops")}

	res, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
	require.NoError(t, err)
	assert.Contains(t, resultText(t, res), "Successfully deleted message in channel C123")
	assert.Equal(t, testTs, e.slack.forms["/chat.delete"].Get("ts"))
	assert.Empty(t, e.ui.asked)

	hist := e.slack.forms["/conversations.history"]
	assert.Equal(t, testTs, hist.Get("latest"))
	assert.Equal(t, "1", hist.Get("inclusive"))
	assert.Equal(t, "1", hist.Get("limit"))
}

func TestUnitDeleteMessageRefusals(t *testing.T) {
	tests := []struct {
		name    string
		history []map[string]any
		wantErr string
	}{
		{name: "other author", history: []map[string]any{msg(testTs, "UOTHER", "hi")}, wantErr: "not written by you"},
		{name: "empty user", history: []map[string]any{msg(testTs, "", "hi")}, wantErr: "not written by you"},
		{name: "bot message", history: []map[string]any{{"type": "message", "ts": testTs, "text": "hi", "bot_id": "B1", "subtype": "bot_message"}}, wantErr: "not written by you"},
		{name: "app message under our user", history: []map[string]any{{"type": "message", "ts": testTs, "user": "UME", "text": "hi", "bot_id": "B1"}}, wantErr: "sent by a bot or app"},
		{name: "not found", history: nil, wantErr: "no message with ts"},
		{name: "history returns a different ts", history: []map[string]any{msg("1699999999.000001", "UME", "older")}, wantErr: "no message with ts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newMessagesEnv(t)
			e.ui.supports = false
			e.slack.history = tt.history
			_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.False(t, e.slack.called("/chat.delete"), "nothing may be deleted")
		})
	}
}

func TestUnitDeleteMessageThreadReplyFoundWithThreadTs(t *testing.T) {
	e := newMessagesEnv(t)
	e.ui.supports = false
	e.slack.history = []map[string]any{msg("1699999999.000001", "UME", "older top-level")}
	e.slack.replies = []map[string]any{msg(testTs, "UME", "reply")}

	// Without thread_ts the reply is not found, and the error says what to do.
	_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "thread_ts")
	assert.False(t, e.slack.called("/chat.delete"))

	_, err = e.del(map[string]any{"channel_id": "C123", "ts": testTs, "thread_ts": testThreadTs})
	require.NoError(t, err)
	assert.True(t, e.slack.called("/chat.delete"))
	assert.Equal(t, testThreadTs, e.slack.forms["/conversations.replies"].Get("ts"))
}

func TestUnitDeleteMessageThreadReplyOfSomeoneElseRefused(t *testing.T) {
	e := newMessagesEnv(t)
	e.ui.supports = false
	e.slack.replies = []map[string]any{msg(testTs, "UOTHER", "reply")}
	_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs, "thread_ts": testThreadTs})
	require.Error(t, err)
	assert.False(t, e.slack.called("/chat.delete"))
}

func TestUnitDeleteMessageConfirmation(t *testing.T) {
	tests := []struct {
		name    string
		answer  func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error)
		deleted bool
		wantErr string
	}{
		{name: "accept delete", answer: accept(map[string]any{"decision": "delete"}), deleted: true},
		{name: "accept keep", answer: accept(map[string]any{"decision": "keep"}), wantErr: "The user kept the message. Do not retry."},
		{name: "accept garbage", answer: accept(map[string]any{"decision": "yes please"}), wantErr: "The user kept the message. Do not retry."},
		{name: "accept without content", answer: accept(nil), wantErr: "The user kept the message. Do not retry."},
		{name: "decline", answer: respond(mcp.ElicitationResponseActionDecline), wantErr: "The user kept the message. Do not retry."},
		{name: "cancel", answer: respond(mcp.ElicitationResponseActionCancel), wantErr: "No confirmation was given; the message was not deleted. Do not retry it now."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newMessagesEnv(t)
			e.slack.history = []map[string]any{msg(testTs, "UME", "oops")}
			e.ui.answer = tt.answer
			_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Equal(t, tt.wantErr, err.Error())
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.deleted, e.slack.called("/chat.delete"))
			require.Len(t, e.ui.asked, 1)
		})
	}
}

func TestUnitDeleteMessageConfirmationTimeoutIsNoAnswer(t *testing.T) {
	e := newMessagesEnv(t)
	e.slack.history = []map[string]any{msg(testTs, "UME", "oops")}
	e.ui.blockElicit = true
	old := elicitationTimeout
	elicitationTimeout = 50 * time.Millisecond
	t.Cleanup(func() { elicitationTimeout = old })

	_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No confirmation was given")
	assert.False(t, e.slack.called("/chat.delete"))
}

func TestUnitDeleteMessageDialogFirstThreeLines(t *testing.T) {
	e := newMessagesEnv(t)
	long := strings.Repeat("a", 250)
	e.slack.history = []map[string]any{msg(testTs, "UME", "line one\nline two "+long)}
	e.ui.answer = accept(map[string]any{"decision": "delete"})

	_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)

	lines := strings.Split(e.ui.asked[0].Params.Message, "\n")
	assert.Equal(t, "Delete your message in C123 in Acme?", lines[0])
	assert.True(t, strings.HasPrefix(lines[1], `Text: "line one line two aaaa`), lines[1])
	assert.True(t, strings.HasSuffix(lines[1], `..."`), lines[1])
	assert.LessOrEqual(t, len([]rune(lines[1])), len(`Text: ""`)+deleteTextPreviewCharacters+3)
	assert.Equal(t, "Sent: ts "+testTs, lines[2])
	assert.Equal(t, []string{"delete", "keep"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "decision"))
}

func TestUnitDeleteMessagePolicyAndDefaults(t *testing.T) {
	t.Run("is disabled", func(t *testing.T) {
		e := newMessagesEnv(t)
		t.Setenv(envDeleteMessageTool, "")
		_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is disabled")
	})
	t.Run("enabled through the enabled tools list", func(t *testing.T) {
		e := newMessagesEnv(t)
		e.ui.supports = false
		e.slack.history = []map[string]any{msg(testTs, "UME", "x")}
		t.Setenv(envDeleteMessageTool, "")
		t.Setenv("SLACK_MCP_ENABLED_TOOLS", "conversations_delete_message")
		_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
		require.NoError(t, err)
	})
	t.Run("channel not in list", func(t *testing.T) {
		e := newMessagesEnv(t)
		t.Setenv(envDeleteMessageTool, "C999")
		_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed for channel")
		assert.Empty(t, e.slack.calls)
	})
	t.Run("channel denied", func(t *testing.T) {
		e := newMessagesEnv(t)
		t.Setenv(envDeleteMessageTool, "!C123")
		_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
		require.Error(t, err)
		assert.Empty(t, e.slack.calls)
	})
	t.Run("bad ts", func(t *testing.T) {
		e := newMessagesEnv(t)
		_, err := e.del(map[string]any{"channel_id": "C123", "ts": "soon"})
		require.Error(t, err)
		assert.Empty(t, e.slack.calls)
	})
	t.Run("who am I comes from the cached auth, not a live call", func(t *testing.T) {
		e := newMessagesEnv(t)
		e.ui.supports = false
		e.slack.history = []map[string]any{msg(testTs, "UME", "x")}
		for i := 0; i < 2; i++ {
			_, err := e.del(map[string]any{"channel_id": "C123", "ts": testTs})
			require.NoError(t, err)
		}
		assert.Equal(t, 0, *e.auths, "AuthTestContext must not be called")
		assert.True(t, e.slack.called("/chat.delete"))
	})
}

func TestUnitMessageHandlersDoNotDebugLogText(t *testing.T) {
	e := newMessagesEnv(t)
	core, logs := observer.New(zap.DebugLevel)
	e.ch.logger = zap.New(core)
	args := map[string]any{"channel_id": "C123", "ts": testTs, "text": "PRIVATE-TEXT", "content_type": "text/plain"}
	_, err := e.edit(args)
	require.NoError(t, err)
	delete(args, "ts")
	_, _ = e.ch.ConversationsAddMessageHandler(context.Background(), callToolRequest(args))

	require.NotZero(t, logs.Len())
	for _, entry := range logs.All() {
		assert.NotContains(t, fmt.Sprint(entry.Message, entry.ContextMap()), "PRIVATE-TEXT")
	}
	found := false
	for _, entry := range logs.FilterMessage("ConversationsUpdateMessageHandler called").All() {
		assert.Equal(t, "C123", entry.ContextMap()["channel"])
		assert.Equal(t, testTs, entry.ContextMap()["ts"])
		found = true
	}
	assert.True(t, found)
}
