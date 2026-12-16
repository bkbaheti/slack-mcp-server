package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func toolNames(t *testing.T, s *MCPServer) []string {
	t.Helper()
	var names []string
	for _, raw := range listTools(t, s) {
		var tool struct {
			Name string `json:"name"`
		}
		require.NoError(t, json.Unmarshal(raw, &tool))
		names = append(names, tool.Name)
	}
	return names
}

func TestUnitFilesUploadToolIsOffByDefault(t *testing.T) {
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "")
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")

	s := NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil)
	assert.NotContains(t, toolNames(t, s), ToolFilesUpload)
}

func TestUnitFilesUploadToolRegisteredByEnvOrEnabledTools(t *testing.T) {
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "true")
	s := NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil)
	assert.Contains(t, toolNames(t, s), ToolFilesUpload)

	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "")
	s = NewMCPServer(newFakeProvider("acme"), zap.NewNop(), []string{ToolFilesUpload})
	assert.Contains(t, toolNames(t, s), ToolFilesUpload)
}

func TestUnitFilesUploadToolHasNoApprovalArgument(t *testing.T) {
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "true")
	s := NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil)

	var props map[string]any
	for _, raw := range listTools(t, s) {
		var tool struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			} `json:"inputSchema"`
		}
		require.NoError(t, json.Unmarshal(raw, &tool))
		if tool.Name == ToolFilesUpload {
			props = tool.InputSchema.Properties
			assert.Equal(t, []string{"channel_id"}, tool.InputSchema.Required)
		}
	}
	require.NotNil(t, props)
	assert.ElementsMatch(t, []string{"channel_id", "file_path", "content", "filename", "title", "initial_comment", "thread_ts"}, keysOf(props))
}

func keysOf(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestUnitFilesUploadToolInMultiWorkspaceModeTakesWorkspaceArg(t *testing.T) {
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "true")
	s := NewMultiWorkspaceMCPServer("stdio", []Workspace{
		{Name: "acme", Provider: newFakeProvider("acme")},
		{Name: "beta", Provider: newFakeProvider("beta")},
	}, "acme", zap.NewNop(), nil)

	found := false
	for _, raw := range listTools(t, s) {
		var tool struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]any `json:"properties"`
			} `json:"inputSchema"`
		}
		require.NoError(t, json.Unmarshal(raw, &tool))
		if tool.Name == ToolFilesUpload {
			found = true
			assert.Contains(t, tool.InputSchema.Properties, "workspace")
		}
	}
	assert.True(t, found)
}

type scriptedClient struct {
	elicit func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error)
	roots  []mcp.Root
	rootsN int
}

func (c *scriptedClient) Elicit(_ context.Context, r mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	return c.elicit(r)
}

func (c *scriptedClient) ListRoots(context.Context, mcp.ListRootsRequest) (*mcp.ListRootsResult, error) {
	c.rootsN++
	return &mcp.ListRootsResult{Roots: c.roots}, nil
}

func sessionCtx(s *server.MCPServer, client *scriptedClient, caps mcp.ClientCapabilities) context.Context {
	sess := server.NewInProcessSessionWithHandlers("s1", nil, client, client)
	sess.SetClientCapabilities(caps)
	return s.WithContext(context.Background(), sess)
}

func TestUnitSessionInteractorUsesDeclaredCapabilities(t *testing.T) {
	raw := server.NewMCPServer("t", "0", server.WithElicitation())
	ui := newSessionInteractor(raw)

	client := &scriptedClient{
		roots: []mcp.Root{{URI: "file:///proj"}},
		elicit: func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
			return &mcp.ElicitationResult{ElicitationResponse: mcp.ElicitationResponse{Action: mcp.ElicitationResponseActionAccept}}, nil
		},
	}

	t.Run("client declared both", func(t *testing.T) {
		ctx := sessionCtx(raw, client, mcp.ClientCapabilities{
			Elicitation: &mcp.ElicitationCapability{Form: &struct{}{}},
			Roots: &struct {
				ListChanged bool `json:"listChanged,omitempty"`
			}{},
		})
		assert.True(t, ui.SupportsElicitation(ctx))

		res, err := ui.Elicit(ctx, mcp.ElicitationRequest{Params: mcp.ElicitationParams{
			Message:         "ok?",
			RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		}})
		require.NoError(t, err)
		assert.Equal(t, mcp.ElicitationResponseActionAccept, res.Action)

		roots, err := ui.Roots(ctx)
		require.NoError(t, err)
		require.Len(t, roots, 1)
		assert.Equal(t, "file:///proj", roots[0].URI)
	})

	t.Run("client declared nothing", func(t *testing.T) {
		before := client.rootsN
		ctx := sessionCtx(raw, client, mcp.ClientCapabilities{})
		assert.False(t, ui.SupportsElicitation(ctx))

		_, err := ui.Elicit(ctx, mcp.ElicitationRequest{})
		require.Error(t, err)
		assert.True(t, errors.Is(err, server.ErrElicitationNotSupported))

		roots, err := ui.Roots(ctx)
		require.NoError(t, err)
		assert.Empty(t, roots)
		assert.Equal(t, before, client.rootsN, "roots must not be requested from a client that did not declare them")
	})

	t.Run("no session", func(t *testing.T) {
		assert.False(t, ui.SupportsElicitation(context.Background()))
		roots, err := ui.Roots(context.Background())
		require.NoError(t, err)
		assert.Empty(t, roots)
	})
}

func TestUnitServerDeclaresElicitation(t *testing.T) {
	s := NewMCPServer(newFakeProvider("acme"), zap.NewNop(), nil)
	resp := s.server.HandleMessage(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"elicitation"`)
}

type e2eClient struct {
	asked []mcp.ElicitationRequest
	roots []mcp.Root
}

func (c *e2eClient) Elicit(_ context.Context, r mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	c.asked = append(c.asked, r)
	return &mcp.ElicitationResult{ElicitationResponse: mcp.ElicitationResponse{
		Action:  mcp.ElicitationResponseActionAccept,
		Content: map[string]any{"decision": "deny"},
	}}, nil
}

func (c *e2eClient) ListRoots(context.Context, mcp.ListRootsRequest) (*mcp.ListRootsResult, error) {
	return &mcp.ListRootsResult{Roots: c.roots}, nil
}

// TestUnitFilesUploadAsksOverStreamableHTTP runs a real MCP client against the
// streamable HTTP handler: the server must send roots/list and
// elicitation/create to the client during the tool call, and the denial must
// come back as a tool error.
func TestUnitFilesUploadAsksOverStreamableHTTP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "true")
	t.Setenv("SLACK_MCP_APPROVALS_FILE", filepath.Join(home, "approvals.json"))

	p := newFakeProvider("acme")
	p.SkipCache()
	s := NewMCPServer(p, zap.NewNop(), nil)

	httpSrv := httptest.NewServer(s.ServeHTTP("127.0.0.1:0"))
	defer httpSrv.Close()

	fake := &e2eClient{roots: []mcp.Root{{URI: "file://" + home}}}
	tr, err := transport.NewStreamableHTTP(httpSrv.URL+"/mcp", transport.WithContinuousListening())
	require.NoError(t, err)
	c := client.NewClient(tr, client.WithElicitationHandler(fake), client.WithRootsHandler(fake))
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, c.Start(ctx))
	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "1"}
	_, err = c.Initialize(ctx, initReq)
	require.NoError(t, err)

	var call mcp.CallToolRequest
	call.Params.Name = ToolFilesUpload
	call.Params.Arguments = map[string]any{"channel_id": "C1", "content": "hello", "filename": "a.txt"}
	res, err := c.CallTool(ctx, call)
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Content[0].(mcp.TextContent).Text, "The user denied this upload. Do not retry it.")

	require.Len(t, fake.asked, 1, "the human must have been asked exactly once")
	assert.Contains(t, fake.asked[0].Params.Message, "Channel: C1")
	assert.Contains(t, fake.asked[0].Params.Message, "Project folder: ")
}

// TestUnitFilesUploadAsksOverStdio drives the stdio transport with raw
// JSON-RPC lines: the server must send roots/list and elicitation/create to
// the client during the tool call.
func TestUnitFilesUploadAsksOverStdio(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "true")
	t.Setenv("SLACK_MCP_APPROVALS_FILE", filepath.Join(home, "approvals.json"))

	p := newFakeProvider("acme")
	p.SkipCache()
	s := NewMCPServer(p, zap.NewNop(), nil)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	go func() {
		_ = server.NewStdioServer(s.server).Listen(ctx, inR, outW)
		_ = outW.Close()
	}()

	send := func(v any) {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		_, err = inW.Write(append(raw, '\n'))
		require.NoError(t, err)
	}
	reader := bufio.NewReader(outR)
	next := func() map[string]any {
		line, err := reader.ReadBytes('\n')
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(line, &m))
		return m
	}

	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{"elicitation": map[string]any{"form": map[string]any{}}, "roots": map[string]any{}},
		"clientInfo":      map[string]any{"name": "t", "version": "1"},
	}})
	require.EqualValues(t, 1, next()["id"])
	send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})

	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name":      ToolFilesUpload,
		"arguments": map[string]any{"channel_id": "C1", "content": "hello", "filename": "a.txt"},
	}})

	var asked, rootsAsked bool
	for {
		m := next()
		switch m["method"] {
		case "roots/list":
			rootsAsked = true
			send(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{
				"roots": []any{map[string]any{"uri": "file://" + home}},
			}})
		case "elicitation/create":
			asked = true
			params := m["params"].(map[string]any)
			assert.Contains(t, params["message"], "Channel: C1")
			send(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": map[string]any{
				"action": "accept", "content": map[string]any{"decision": "deny"},
			}})
		default:
			if m["id"] == float64(2) {
				assert.True(t, rootsAsked, "roots/list must be asked")
				assert.True(t, asked, "elicitation/create must be asked")
				assert.Contains(t, m["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"], "The user denied this upload")
				return
			}
		}
	}
}

func TestUnitRedactedLogParams(t *testing.T) {
	args := map[string]any{"channel_id": "C1", "content": "TOP-SECRET-TEXT", "initial_comment": "PRIVATE-COMMENT", "filename": "a.txt"}
	var p mcp.CallToolParams
	p.Name = ToolFilesUpload
	p.Arguments = args

	got := redactedLogParams(p)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "TOP-SECRET-TEXT")
	assert.NotContains(t, string(raw), "PRIVATE-COMMENT")
	assert.Contains(t, string(raw), "C1")
	assert.Contains(t, string(raw), "a.txt")
	assert.Equal(t, "TOP-SECRET-TEXT", args["content"], "the real arguments are not changed")

	// An unexpected shape is dropped, not logged.
	p.Arguments = "TOP-SECRET-TEXT"
	raw, _ = json.Marshal(redactedLogParams(p))
	assert.NotContains(t, string(raw), "TOP-SECRET-TEXT")

	// Other tools are logged as before.
	var other mcp.CallToolParams
	other.Name = ToolConversationsHistory
	other.Arguments = map[string]any{"content": "kept"}
	raw, _ = json.Marshal(redactedLogParams(other))
	assert.Contains(t, string(raw), "kept")
}

// TestUnitFilesUploadNeverLogsContent calls the tool through the real server
// and checks every log entry, at every level the server writes.
func TestUnitFilesUploadNeverLogsContent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SLACK_MCP_FILES_UPLOAD_TOOL", "true")
	t.Setenv("SLACK_MCP_APPROVALS_FILE", filepath.Join(home, "approvals.json"))

	core, logs := observer.New(zap.DebugLevel)
	p := newFakeProvider("acme")
	p.SkipCache()
	s := NewMCPServer(p, zap.New(core), nil)

	call := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"files_upload","arguments":{` +
		`"channel_id":"C1","content":"TOP-SECRET-TEXT","filename":"a.txt","initial_comment":"PRIVATE-COMMENT"}}}`
	resp := s.server.HandleMessage(context.Background(), []byte(call))
	require.NotNil(t, resp)

	require.NotEmpty(t, logs.All())
	for _, e := range logs.All() {
		dump := e.Message
		for k, v := range e.ContextMap() {
			dump += " " + k + "=" + fmt.Sprint(v)
		}
		assert.NotContains(t, dump, "TOP-SECRET-TEXT", e.Message)
		assert.NotContains(t, dump, "PRIVATE-COMMENT", e.Message)
	}
	var sawRequest bool
	for _, e := range logs.All() {
		if e.Message == "Request received" {
			sawRequest = true
		}
	}
	assert.True(t, sawRequest, "the request log line must still be written")
}

func (f fakeSlack) AuthTestContext(context.Context) (*slack.AuthTestResponse, error) {
	return f.AuthTest()
}

func TestUnitRedactedLogParamsHidesMessageTextAndBlocks(t *testing.T) {
	for _, tool := range []string{ToolConversationsAddMessage, ToolConversationsUpdateMessage} {
		var p mcp.CallToolParams
		p.Name = tool
		p.Arguments = map[string]any{"channel_id": "C1", "ts": "1.2", "text": "PRIVATE-TEXT", "blocks": `[{"text":"PRIVATE-BLOCK"}]`}
		raw, err := json.Marshal(redactedLogParams(p))
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "PRIVATE-TEXT", tool)
		assert.NotContains(t, string(raw), "PRIVATE-BLOCK", tool)
		assert.Contains(t, string(raw), "C1", tool)
	}
}
