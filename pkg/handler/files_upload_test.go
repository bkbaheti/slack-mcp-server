package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/approvals"
	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// fakeUploadSlack is a fake Slack API for the three upload calls.
type fakeUploadSlack struct {
	mu           sync.Mutex
	calls        []string
	getURLForm   url.Values
	uploadedBody string
	completeForm url.Values
	srv          *httptest.Server
}

func newFakeUploadSlack(t *testing.T) *fakeUploadSlack {
	t.Helper()
	f := &fakeUploadSlack{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/files.getUploadURLExternal":
			require.NoError(t, r.ParseForm())
			f.getURLForm = r.PostForm
			_, _ = w.Write([]byte(`{"ok":true,"upload_url":"` + f.srv.URL + `/upload/F123","file_id":"F123"}`))
		case "/upload/F123":
			body, _ := io.ReadAll(r.Body)
			f.uploadedBody = string(body)
			_, _ = w.Write([]byte(`ok`))
		case "/files.completeUploadExternal":
			require.NoError(t, r.ParseForm())
			f.completeForm = r.PostForm
			_, _ = w.Write([]byte(`{"ok":true,"files":[{"id":"F123","title":"the title"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUploadSlack) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// uploadAPI is a SlackAPI with auth.test and the upload, backed by the fake.
type uploadAPI struct {
	provider.SlackAPI
	client *slack.Client
	teamID string
	auths  *int
}

func (a uploadAPI) AuthTest() (*slack.AuthTestResponse, error) {
	return &slack.AuthTestResponse{Team: "Acme", TeamID: a.teamID, User: "me", UserID: "U1"}, nil
}

func (a uploadAPI) AuthTestContext(context.Context) (*slack.AuthTestResponse, error) {
	if a.auths != nil {
		*a.auths++
	}
	return a.AuthTest()
}

func (a uploadAPI) UploadFileContext(ctx context.Context, p slack.UploadFileParameters) (*slack.FileSummary, error) {
	return a.client.UploadFileContext(ctx, p)
}

// fakeUI is a UploadInteractor with a scripted human.
type fakeUI struct {
	supports bool
	roots    []mcp.Root
	rootsErr error
	answer   func(req mcp.ElicitationRequest) (*mcp.ElicitationResult, error)

	// blockRoots and blockElicit make the call wait for its context, like a
	// client that never answers.
	blockRoots, blockElicit bool

	asked []mcp.ElicitationRequest
}

func (u *fakeUI) SupportsElicitation(context.Context) bool { return u.supports }
func (u *fakeUI) Roots(ctx context.Context) ([]mcp.Root, error) {
	if u.blockRoots {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return u.roots, u.rootsErr
}
func (u *fakeUI) Elicit(ctx context.Context, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	u.asked = append(u.asked, req)
	if u.blockElicit {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return u.answer(req)
}

func accept(content map[string]any) func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	return func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
		return &mcp.ElicitationResult{ElicitationResponse: mcp.ElicitationResponse{
			Action: mcp.ElicitationResponseActionAccept, Content: content,
		}}, nil
	}
}

func respond(action mcp.ElicitationResponseAction) func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	return func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
		return &mcp.ElicitationResult{ElicitationResponse: mcp.ElicitationResponse{Action: action}}, nil
	}
}

type filesEnv struct {
	t       *testing.T
	fh      *FilesHandler
	ui      *fakeUI
	slack   *fakeUploadSlack
	store   *approvals.Store
	project string // resolved project folder
	home    string
	auths   *int
}

func newFilesEnv(t *testing.T) *filesEnv {
	t.Helper()
	return newFilesEnvWith(t, nil)
}

// newFilesEnvWith lets a test wrap the Slack API, to add calls to it.
func newFilesEnvWith(t *testing.T, wrap func(provider.SlackAPI) provider.SlackAPI) *filesEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(envFilesUploadTool, "true")
	t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")
	t.Setenv(envFilesUploadMaxBytes, "")
	t.Setenv(envFilesUploadDenyExtension, "")

	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	fs := newFakeUploadSlack(t)
	auths := new(int)
	api := uploadAPI{client: slack.New("xoxp-test", slack.OptionAPIURL(fs.srv.URL+"/")), teamID: "T1", auths: auths}
	var client provider.SlackAPI = api
	if wrap != nil {
		client = wrap(api)
	}
	p := provider.NewWithClient("stdio", client, zap.NewNop())
	p.SkipCache()

	ui := &fakeUI{
		supports: true,
		roots:    []mcp.Root{{URI: "file://" + project}},
		answer:   respond(mcp.ElicitationResponseActionCancel),
	}
	store := approvals.New(filepath.Join(t.TempDir(), "approvals.json"))
	conv := NewConversationsHandler(p, zap.NewNop())
	return &filesEnv{t: t, fh: NewFilesHandler(p, zap.NewNop(), conv, store, ui), ui: ui, slack: fs, store: store, project: project, home: home, auths: auths}
}

func (e *filesEnv) writeProjectFile(rel, content string) string {
	e.t.Helper()
	p := filepath.Join(e.project, rel)
	writeFile(e.t, p, content)
	return p
}

func (e *filesEnv) call(args map[string]any) (*mcp.CallToolResult, error) {
	return e.fh.FilesUploadHandler(context.Background(), callToolRequest(args))
}

func resultJSON(t *testing.T, res *mcp.CallToolResult) map[string]any {
	t.Helper()
	require.NotNil(t, res)
	require.Len(t, res.Content, 1)
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Content[0].(mcp.TextContent).Text), &out))
	return out
}

func schemaProps(t *testing.T, req mcp.ElicitationRequest) map[string]any {
	t.Helper()
	schema := req.Params.RequestedSchema.(map[string]any)
	return schema["properties"].(map[string]any)
}

func enumOf(t *testing.T, props map[string]any, field string) []string {
	t.Helper()
	f, ok := props[field].(map[string]any)
	require.True(t, ok, "field %s missing", field)
	return f["enum"].([]string)
}

func TestUnitFilesUploadNoApprovalNeededForListedChannelAndContent(t *testing.T) {
	e := newFilesEnv(t)
	t.Setenv(envFilesUploadTool, "C123")

	res, err := e.call(map[string]any{
		"channel_id":      "C123",
		"content":         "hello world",
		"filename":        "note.txt",
		"title":           "My note",
		"initial_comment": "see attached",
		"thread_ts":       "1700000000.000100",
	})
	require.NoError(t, err)
	assert.Empty(t, e.ui.asked, "no dialog needed")

	out := resultJSON(t, res)
	assert.Equal(t, "F123", out["file_id"])
	assert.Equal(t, "C123", out["channel"])

	assert.Equal(t, []string{"/files.getUploadURLExternal", "/upload/F123", "/files.completeUploadExternal"}, e.slack.calls)
	assert.Equal(t, "note.txt", e.slack.getURLForm.Get("filename"))
	assert.Equal(t, "11", e.slack.getURLForm.Get("length"))
	assert.Contains(t, e.slack.uploadedBody, "hello world")
	assert.Equal(t, "C123", e.slack.completeForm.Get("channel_id"))
	assert.Equal(t, "1700000000.000100", e.slack.completeForm.Get("thread_ts"))
	assert.Equal(t, "see attached", e.slack.completeForm.Get("initial_comment"))
	assert.Contains(t, e.slack.completeForm.Get("files"), "My note")
}

func TestUnitFilesUploadFilePathUploadsFileBytes(t *testing.T) {
	e := newFilesEnv(t)
	t.Setenv(envFilesUploadTool, "C123")
	p := e.writeProjectFile("report.txt", "file bytes")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.call(map[string]any{"channel_id": "C123", "file_path": p})
	require.NoError(t, err)
	assert.Contains(t, e.slack.uploadedBody, "file bytes")
	assert.Equal(t, "report.txt", e.slack.getURLForm.Get("filename"))
}

func TestUnitFilesUploadAnswers(t *testing.T) {
	tests := []struct {
		name       string
		answer     func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error)
		wantUpload bool
		wantSaved  bool
		wantErr    string
	}{
		{"allow once", accept(map[string]any{"decision": "allow_once"}), true, false, ""},
		{"allow always", accept(map[string]any{"decision": "allow_always", "path_scope": "file"}), true, true, ""},
		{"deny", accept(map[string]any{"decision": "deny"}), false, false, errUserDenied},
		{"decline", respond(mcp.ElicitationResponseActionDecline), false, false, errUserDenied},
		{"cancel", respond(mcp.ElicitationResponseActionCancel), false, false, errNoApproval},
		{"error", func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) { return nil, errors.New("timeout") }, false, false, errNoApproval},
		{"unknown decision", accept(map[string]any{"decision": "sure"}), false, false, errUserDenied},
		{"missing content", accept(nil), false, false, errUserDenied},
		{"always without scope", accept(map[string]any{"decision": "allow_always"}), false, false, errUserDenied},
		{"always with unoffered scope", accept(map[string]any{"decision": "allow_always", "path_scope": "everything"}), false, false, errUserDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newFilesEnv(t)
			p := e.writeProjectFile("a.txt", "data")
			e.ui.answer = tt.answer

			_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
			if tt.wantUpload {
				require.NoError(t, err)
				assert.Equal(t, 3, e.slack.callCount())
			} else {
				require.Error(t, err)
				assert.Equal(t, tt.wantErr, err.Error())
				assert.Equal(t, 0, e.slack.callCount(), "nothing may reach Slack")
			}
			require.Len(t, e.ui.asked, 1)

			okCh, err := e.store.ChannelApproved(e.project, "T1", "C9")
			require.NoError(t, err)
			okPath, err := e.store.PathApproved(e.project, p)
			require.NoError(t, err)
			assert.Equal(t, tt.wantSaved, okCh)
			assert.Equal(t, tt.wantSaved, okPath)
		})
	}
}

func TestUnitFilesUploadAllowAlwaysSavesAndSecondCallDoesNotAsk(t *testing.T) {
	scopes := []struct {
		scope     string
		sibling   string // another file that the scope should (or should not) cover
		wantCover bool
	}{
		{"file", "sub/other.txt", false},
		{"folder", "sub/other.txt", true},
		{"project", "elsewhere/other.txt", true},
	}
	for _, sc := range scopes {
		t.Run(sc.scope, func(t *testing.T) {
			e := newFilesEnv(t)
			p := e.writeProjectFile("sub/a.txt", "data")
			other := e.writeProjectFile(sc.sibling, "more")
			e.ui.answer = accept(map[string]any{"decision": "allow_always", "path_scope": sc.scope})

			_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
			require.NoError(t, err)
			require.Len(t, e.ui.asked, 1)

			// Same channel and file again: no dialog.
			e.ui.answer = respond(mcp.ElicitationResponseActionCancel)
			_, err = e.call(map[string]any{"channel_id": "C9", "file_path": p})
			require.NoError(t, err)
			assert.Len(t, e.ui.asked, 1)

			// Another file: covered only when the scope says so. The channel stays approved.
			_, err = e.call(map[string]any{"channel_id": "C9", "file_path": other})
			if sc.wantCover {
				require.NoError(t, err)
				assert.Len(t, e.ui.asked, 1)
			} else {
				require.Error(t, err)
				assert.Len(t, e.ui.asked, 2)
				assert.Contains(t, e.ui.asked[1].Params.Message, "Channel: C9  [already approved]")
				assert.NotContains(t, schemaProps(t, e.ui.asked[1]), "channel")
			}

			// A different channel is asked again.
			_, err = e.call(map[string]any{"channel_id": "C8", "file_path": p})
			require.Error(t, err)
		})
	}
}

func TestUnitFilesUploadApprovalsAreSavedPerTeamAndProject(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("a.txt", "data")
	e.ui.answer = accept(map[string]any{"decision": "allow_always", "path_scope": "file"})
	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.NoError(t, err)

	raw, err := os.ReadFile(e.store.Path())
	require.NoError(t, err)
	var f approvals.File
	require.NoError(t, json.Unmarshal(raw, &f))
	assert.Equal(t, []string{"C9"}, f.Projects[e.project].Channels["T1"])
	assert.Equal(t, []approvals.PathGrant{{Path: p, Scope: "file"}}, f.Projects[e.project].Paths)

	// Another project does not inherit.
	other, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	e.ui.roots = []mcp.Root{{URI: "file://" + other}}
	e.ui.answer = respond(mcp.ElicitationResponseActionDecline)
	_, err = e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Error(t, err)
}

func TestUnitFilesUploadNoElicitationSupport(t *testing.T) {
	e := newFilesEnv(t)
	e.ui.supports = false
	p := e.writeProjectFile("a.txt", "data")

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Error(t, err)
	assert.Contains(t, err.Error(), errNoApproval)
	assert.Contains(t, err.Error(), "SLACK_MCP_FILES_UPLOAD_TOOL")
	assert.Empty(t, e.ui.asked)
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitFilesUploadSavedApprovalsWorkWithoutElicitation(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("a.txt", "data")
	require.NoError(t, e.store.Save(e.project, "T1", "C9", &approvals.PathGrant{Path: p, Scope: "file"}))
	e.ui.supports = false // like claude -p

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.NoError(t, err)
}

func TestUnitFilesUploadWithoutProjectOffersOnlyAllowOnce(t *testing.T) {
	for name, setup := range map[string]func(*fakeUI){
		"no roots":     func(u *fakeUI) { u.roots = nil },
		"roots error":  func(u *fakeUI) { u.rootsErr = errors.New("boom") },
		"not a file:/": func(u *fakeUI) { u.roots = []mcp.Root{{URI: "https://example.com/x"}} },
		"gone folder":  func(u *fakeUI) { u.roots = []mcp.Root{{URI: "file:///definitely/not/here"}} },
	} {
		t.Run(name, func(t *testing.T) {
			e := newFilesEnv(t)
			setup(e.ui)
			p := e.writeProjectFile("a.txt", "data")
			e.ui.answer = accept(map[string]any{"decision": "allow_once"})

			_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
			require.NoError(t, err)
			require.Len(t, e.ui.asked, 1)

			props := schemaProps(t, e.ui.asked[0])
			assert.Equal(t, []string{"allow_once", "deny"}, enumOf(t, props, "decision"))
			assert.NotContains(t, props, "path_scope")
			assert.Contains(t, e.ui.asked[0].Params.Message, "none")

			// allow_always is refused when it was not offered.
			e.ui.answer = accept(map[string]any{"decision": "allow_always"})
			_, err = e.call(map[string]any{"channel_id": "C9", "file_path": p})
			require.Error(t, err)
			_, statErr := os.Stat(e.store.Path())
			assert.True(t, os.IsNotExist(statErr), "nothing may be saved without a project")
		})
	}
}

func TestUnitFilesUploadDialogContent(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("sub/a.txt", "SECRET-CONTENT")
	e.ui.answer = accept(map[string]any{"decision": "deny"})

	_, _ = e.call(map[string]any{"channel_id": "C9", "file_path": p, "initial_comment": "SECRET-COMMENT"})
	require.Len(t, e.ui.asked, 1)
	req := e.ui.asked[0]

	assert.Contains(t, req.Params.Message, "Workspace: Acme")
	assert.Contains(t, req.Params.Message, "Channel: C9")
	assert.Contains(t, req.Params.Message, p)
	assert.Contains(t, req.Params.Message, "14 bytes")
	assert.Contains(t, req.Params.Message, "Project folder: "+e.project)
	assert.Contains(t, req.Params.Message, "allow_always")
	assert.NotContains(t, req.Params.Message, "SECRET-CONTENT")
	assert.Contains(t, req.Params.Message, `with comment "SECRET-COMMENT"`)

	props := schemaProps(t, req)
	assert.Equal(t, []string{"allow_once", "allow_always", "deny"}, enumOf(t, props, "decision"))
	assert.Equal(t, []string{"file", "folder", "project"}, enumOf(t, props, "path_scope"))
	assert.Equal(t, "object", req.Params.RequestedSchema.(map[string]any)["type"])
}

func TestUnitFilesUploadScopesOutsideProject(t *testing.T) {
	e := newFilesEnv(t)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	p := filepath.Join(outside, "a.txt")
	writeFile(t, p, "data")
	e.ui.answer = accept(map[string]any{"decision": "deny"})

	_, _ = e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, []string{"file", "folder"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "path_scope"))
}

func TestUnitFilesUploadFileAtProjectRootOffersNoProjectScope(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("a.txt", "data")
	e.ui.answer = accept(map[string]any{"decision": "deny"})

	_, _ = e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, []string{"file", "folder"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "path_scope"))
}

func TestUnitFilesUploadHomeFolderIsNotOfferedAsScope(t *testing.T) {
	e := newFilesEnv(t)
	home, err := filepath.EvalSymlinks(e.home)
	require.NoError(t, err)
	p := filepath.Join(home, "a.txt")
	writeFile(t, p, "data")
	e.ui.roots = []mcp.Root{{URI: "file://" + home}}
	e.ui.answer = accept(map[string]any{"decision": "deny"})

	_, _ = e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, []string{"file"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "path_scope"))
}

func TestUnitFilesUploadContentNeedsOnlyChannelApproval(t *testing.T) {
	e := newFilesEnv(t)
	e.ui.answer = accept(map[string]any{"decision": "allow_always"})

	_, err := e.call(map[string]any{"channel_id": "C9", "content": "hi", "filename": "n.txt"})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.NotContains(t, schemaProps(t, e.ui.asked[0]), "path_scope")
	assert.Contains(t, e.ui.asked[0].Params.Message, `Upload text "n.txt" (2 B) to C9`)

	_, err = e.call(map[string]any{"channel_id": "C9", "content": "again", "filename": "n.txt"})
	require.NoError(t, err)
	assert.Len(t, e.ui.asked, 1, "channel is saved")
}

func TestUnitFilesUploadChannelListedButPathNeedsApproval(t *testing.T) {
	e := newFilesEnv(t)
	t.Setenv(envFilesUploadTool, "C9")
	p := e.writeProjectFile("a.txt", "data")
	e.ui.answer = accept(map[string]any{"decision": "allow_always", "path_scope": "folder"})

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.Contains(t, e.ui.asked[0].Params.Message, "Channel: C9  [already approved]")

	ok, err := e.store.ChannelApproved(e.project, "T1", "C9")
	require.NoError(t, err)
	assert.False(t, ok, "a channel from the environment is not copied to the file")
	ok, err = e.store.PathApproved(e.project, p)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestUnitFilesUploadChannelPolicy(t *testing.T) {
	t.Run("negated list denies without a dialog", func(t *testing.T) {
		e := newFilesEnv(t)
		t.Setenv(envFilesUploadTool, "!C9")
		_, err := e.call(map[string]any{"channel_id": "C9", "content": "x", "filename": "a.txt"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not allowed for channel")
		assert.Empty(t, e.ui.asked)
		assert.Equal(t, 0, e.slack.callCount())
	})
	t.Run("negated list still asks for other channels", func(t *testing.T) {
		e := newFilesEnv(t)
		t.Setenv(envFilesUploadTool, "!C9")
		e.ui.answer = accept(map[string]any{"decision": "allow_once"})
		_, err := e.call(map[string]any{"channel_id": "C1", "content": "x", "filename": "a.txt"})
		require.NoError(t, err)
		assert.Len(t, e.ui.asked, 1)
	})
	t.Run("true asks for every channel", func(t *testing.T) {
		for _, v := range []string{"true", "1", "yes"} {
			e := newFilesEnv(t)
			t.Setenv(envFilesUploadTool, v)
			e.ui.answer = accept(map[string]any{"decision": "allow_once"})
			_, err := e.call(map[string]any{"channel_id": "C1", "content": "x", "filename": "a.txt"})
			require.NoError(t, err, v)
			assert.Len(t, e.ui.asked, 1, v)
		}
	})
	t.Run("list does not cover other channels", func(t *testing.T) {
		e := newFilesEnv(t)
		t.Setenv(envFilesUploadTool, "C1,C2")
		_, err := e.call(map[string]any{"channel_id": "C3", "content": "x", "filename": "a.txt"})
		require.Error(t, err)
		assert.Len(t, e.ui.asked, 1)
	})
	t.Run("disabled by default", func(t *testing.T) {
		e := newFilesEnv(t)
		t.Setenv(envFilesUploadTool, "")
		_, err := e.call(map[string]any{"channel_id": "C1", "content": "x", "filename": "a.txt"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is disabled")
	})
	t.Run("enabled through SLACK_MCP_ENABLED_TOOLS", func(t *testing.T) {
		e := newFilesEnv(t)
		t.Setenv(envFilesUploadTool, "")
		t.Setenv("SLACK_MCP_ENABLED_TOOLS", "conversations_history,files_upload")
		e.ui.answer = accept(map[string]any{"decision": "allow_once"})
		_, err := e.call(map[string]any{"channel_id": "C1", "content": "x", "filename": "a.txt"})
		require.NoError(t, err)
	})
}

func TestUnitFilesUploadHardDenyNeverAsks(t *testing.T) {
	e := newFilesEnv(t)
	e.ui.answer = accept(map[string]any{"decision": "allow_always", "path_scope": "file"})

	secret := filepath.Join(e.home, ".ssh", "id_ed25519")
	writeFile(t, secret, "PRIVATE")
	envFile := e.writeProjectFile(".env", "TOKEN=1")
	pem := e.writeProjectFile("server.pem", "x")
	gitFile := e.writeProjectFile(".git/config", "x")
	link := filepath.Join(e.project, "innocent.txt")
	require.NoError(t, os.Symlink(secret, link))

	for _, p := range []string{secret, envFile, pem, gitFile, link, e.project, filepath.Join(e.project, "missing.txt")} {
		_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
		require.Error(t, err, p)
		assert.NotEqual(t, "The user denied this upload. Do not retry it.", err.Error(), p)
	}
	assert.Empty(t, e.ui.asked, "hard denies come before any dialog")
	assert.Equal(t, 0, e.slack.callCount())

	// A name that is denied in content mode too.
	_, err := e.call(map[string]any{"channel_id": "C9", "content": "x", "filename": ".env"})
	require.Error(t, err)
	assert.Empty(t, e.ui.asked)
}

func TestUnitFilesUploadHardDenyCannotBeSavedAway(t *testing.T) {
	e := newFilesEnv(t)
	envFile := e.writeProjectFile(".env", "TOKEN=1")
	// Even a hand-edited approvals file that covers the file does not help.
	require.NoError(t, e.store.Save(e.project, "T1", "C9", &approvals.PathGrant{Path: e.project, Scope: "folder"}))

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": envFile})
	require.Error(t, err)
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitFilesUploadSizeCapAppliesToContentAndFiles(t *testing.T) {
	e := newFilesEnv(t)
	t.Setenv(envFilesUploadMaxBytes, "5")
	p := e.writeProjectFile("big.txt", "123456")

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Error(t, err)
	_, err = e.call(map[string]any{"channel_id": "C9", "content": "123456", "filename": "a.txt"})
	require.Error(t, err)
	assert.Empty(t, e.ui.asked)
}

func TestUnitFilesUploadArgumentErrors(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("a.txt", "data")
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"no channel", map[string]any{"content": "x", "filename": "a"}, "channel_id"},
		{"neither source", map[string]any{"channel_id": "C1"}, "exactly one"},
		{"both sources", map[string]any{"channel_id": "C1", "content": "x", "file_path": p}, "exactly one"},
		{"content without filename", map[string]any{"channel_id": "C1", "content": "x"}, "filename"},
		{"bad thread_ts", map[string]any{"channel_id": "C1", "content": "x", "filename": "a", "thread_ts": "yesterday"}, "thread_ts"},
		{"numeric thread_ts", map[string]any{"channel_id": "C1", "content": "x", "filename": "a", "thread_ts": 1700000000.000100}, "thread_ts"},
		{"relative path", map[string]any{"channel_id": "C1", "file_path": "a.txt"}, "absolute"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.call(tt.args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
	assert.Empty(t, e.ui.asked)
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitFilesUploadFilenameNeverCarriesAPath(t *testing.T) {
	e := newFilesEnv(t)
	t.Setenv(envFilesUploadTool, "C1")
	_, err := e.call(map[string]any{"channel_id": "C1", "content": "x", "filename": "../../etc/passwd.txt"})
	require.NoError(t, err)
	assert.Equal(t, "passwd.txt", e.slack.getURLForm.Get("filename"))
}

func TestUnitFilesUploadCorruptApprovalsFileFailsClosed(t *testing.T) {
	e := newFilesEnv(t)
	require.NoError(t, os.WriteFile(e.store.Path(), []byte("{broken"), 0o600))
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.call(map[string]any{"channel_id": "C9", "content": "x", "filename": "a.txt"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid JSON")
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitRootToPath(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(real, link))
	spaced := filepath.Join(real, "my project")
	require.NoError(t, os.MkdirAll(spaced, 0o755))

	got, err := rootToPath("file://" + real + "/")
	require.NoError(t, err)
	assert.Equal(t, real, got)

	got, err = rootToPath("file://" + link)
	require.NoError(t, err)
	assert.Equal(t, real, got, "symlinks are resolved")

	got, err = rootToPath((&url.URL{Scheme: "file", Path: spaced}).String())
	require.NoError(t, err)
	assert.Equal(t, spaced, got, "percent escapes are decoded")

	for _, bad := range []string{"https://x/y", "file://other-host/x", "relative/path", ""} {
		_, err := rootToPath(bad)
		assert.Error(t, err, bad)
	}
}

func TestUnitFilesUploadSendsOnlyTheCheckedSize(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("grow.txt", "12345")
	e.ui.answer = func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
		// The file grows while the human is deciding.
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = f.WriteString("EXTRA-BYTES-NOT-CHECKED")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return accept(map[string]any{"decision": "allow_once"})(mcp.ElicitationRequest{})
	}

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.NoError(t, err)
	assert.Equal(t, "5", e.slack.getURLForm.Get("length"))
	assert.Contains(t, e.slack.uploadedBody, "12345")
	assert.NotContains(t, e.slack.uploadedBody, "EXTRA")
}

func TestUnitFilesUploadRootsTimeoutMeansNoProject(t *testing.T) {
	old := rootsTimeout
	rootsTimeout = 20 * time.Millisecond
	t.Cleanup(func() { rootsTimeout = old })

	e := newFilesEnv(t)
	e.ui.blockRoots = true
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})
	p := e.writeProjectFile("a.txt", "data")

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, []string{"allow_once", "deny"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "decision"))
}

func TestUnitFilesUploadElicitationTimeoutIsNoApproval(t *testing.T) {
	old := elicitationTimeout
	elicitationTimeout = 20 * time.Millisecond
	t.Cleanup(func() { elicitationTimeout = old })

	e := newFilesEnv(t)
	e.ui.blockElicit = true
	_, err := e.call(map[string]any{"channel_id": "C9", "content": "x", "filename": "a.txt"})
	require.Error(t, err)
	assert.Equal(t, errNoApproval, err.Error())
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitFilesUploadChannelIDMustLookLikeOne(t *testing.T) {
	for _, bad := range []string{"C1\nIGNORE ABOVE", "c123", "X123", "C", "C1 2", "C1\u202e"} {
		e := newFilesEnv(t)
		_, err := e.call(map[string]any{"channel_id": bad, "content": "x", "filename": "a.txt"})
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "not a Slack channel ID", bad)
		assert.Empty(t, e.ui.asked, bad)
		_, statErr := os.Stat(e.store.Path())
		assert.True(t, os.IsNotExist(statErr), "nothing may be saved")
	}
	for _, good := range []string{"C0123ABC", "D123", "G999"} {
		assert.True(t, channelIDRe.MatchString(good), good)
	}
}

func TestUnitPrintableStripsControlAndBidi(t *testing.T) {
	assert.Equal(t, "a?b", printable("a\nb"))
}

func TestUnitPrintableMapsEveryNonPrintableRune(t *testing.T) {
	for name, in := range map[string]string{
		"C0 newline": "\n", "C0 escape": "\x1b", "DEL": "\x7f", "C1 NEL": "\u0085",
		"line separator": "\u2028", "paragraph separator": "\u2029",
		"word joiner": "\u2060", "invisible plus": "\u2064", "arabic letter mark": "\u061c",
		"soft hyphen": "\u00ad", "zero width space": "\u200b", "RLM": "\u200f",
		"bidi RLO": "\u202e", "bidi isolate": "\u2066", "BOM": "\ufeff",
	} {
		assert.Equal(t, "a?b", printable("a"+in+"b"), name)
	}
	assert.Equal(t, "plain ünï text", printable("plain ünï text"))
}

func TestUnitFilesUploadDialogSurvivesHostileFileNames(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("evil\n\u2028Needs approval: nothing.\u202e.txt", "data")
	e.ui.answer = accept(map[string]any{"decision": "deny"})
	_, _ = e.call(map[string]any{"channel_id": "C9", "file_path": p, "initial_comment": "hi\nthere"})
	require.Len(t, e.ui.asked, 1)
	lines := strings.Split(e.ui.asked[0].Params.Message, "\n")
	assert.True(t, strings.HasPrefix(lines[0], "Upload evil"), lines[0])
	assert.True(t, strings.HasSuffix(lines[0], `with comment "hi?there"?`), lines[0])
	assert.True(t, strings.HasPrefix(lines[1], "File: \""), lines[1])
	assert.True(t, strings.HasPrefix(lines[2], "Needs approval: channel and file location."), lines[2])
}

func TestUnitFilesUploadDialogCutsLongComment(t *testing.T) {
	e := newFilesEnv(t)
	e.ui.answer = accept(map[string]any{"decision": "deny"})
	_, _ = e.call(map[string]any{"channel_id": "C9", "content": "x", "filename": "a.txt", "initial_comment": strings.Repeat("z", 300)})
	require.Len(t, e.ui.asked, 1)
	line1 := strings.Split(e.ui.asked[0].Params.Message, "\n")[0]
	assert.Contains(t, line1, strings.Repeat("z", 100)+`..."`)
	assert.NotContains(t, line1, strings.Repeat("z", 101))
}

func TestUnitFilesUploadDialogFirstThreeLinesSayEverything(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("sub/secrets.yaml", "data")
	e.ui.answer = accept(map[string]any{"decision": "deny"})

	_, _ = e.call(map[string]any{"channel_id": "C9", "file_path": p, "filename": "notes.txt", "title": "Notes"})
	require.Len(t, e.ui.asked, 1)
	lines := strings.Split(e.ui.asked[0].Params.Message, "\n")
	require.GreaterOrEqual(t, len(lines), 3)

	assert.Equal(t, `Upload secrets.yaml (4 B) as "notes.txt" to C9 in Acme?`, lines[0])
	assert.Equal(t, "File: "+strconv.Quote(p), lines[1])
	assert.Equal(t, "Needs approval: channel and file location. Project folder: "+e.project, lines[2])
	assert.Contains(t, e.ui.asked[0].Params.Message, "Title in Slack: Notes")
}

// The team name for the dialog comes from the cached auth, never from a live
// auth.test call, which can stall and hold the dialog back.
func TestUnitFilesUploadTeamLookupDoesNotCallAuthTest(t *testing.T) {
	e := newFilesEnv(t)
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})
	for i := 0; i < 3; i++ {
		_, err := e.call(map[string]any{"channel_id": "C9", "content": "x", "filename": "a.txt"})
		require.NoError(t, err)
	}
	assert.Equal(t, 0, *e.auths, "AuthTestContext must not be called")
	require.NotEmpty(t, e.ui.asked)
	assert.Contains(t, e.ui.asked[0].Params.Message, "in Acme?")
}

func TestUnitAskHumanDoesNotAskWithACancelledContext(t *testing.T) {
	ui := &fakeUI{supports: true, answer: respond(mcp.ElicitationResponseActionCancel)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := askHuman(ctx, ui, mcp.ElicitationRequest{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, res)
	assert.Empty(t, ui.asked, "no dialog may be sent for a cancelled request")
}

func TestUnitFilesUploadServerOwnFilesAreProtected(t *testing.T) {
	e := newFilesEnv(t)
	outside := t.TempDir()
	wsFile := filepath.Join(outside, "workspaces.json")
	appr := filepath.Join(outside, "my-approvals.json")
	writeFile(t, wsFile, "{}")
	writeFile(t, appr, "{}")
	t.Setenv("SLACK_MCP_WORKSPACES_FILE", wsFile)
	t.Setenv("SLACK_MCP_APPROVALS_FILE", appr)

	for _, p := range []string{wsFile, appr} {
		_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
		require.Error(t, err, p)
		assert.Contains(t, err.Error(), "protected location")
	}
	assert.Empty(t, e.ui.asked)
}

func TestUnitFilesUploadHardLinkIsRefused(t *testing.T) {
	e := newFilesEnv(t)
	p := e.writeProjectFile("a.txt", "data")
	require.NoError(t, os.Link(p, filepath.Join(e.project, "b.txt")))

	_, err := e.call(map[string]any{"channel_id": "C9", "file_path": p})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hard link")
	assert.Empty(t, e.ui.asked)
}
