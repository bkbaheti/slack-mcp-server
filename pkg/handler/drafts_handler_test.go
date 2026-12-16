package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// fakeDraftsSlack is a fake of the client APIs the drafts tools call.
type fakeDraftsSlack struct {
	mu          sync.Mutex
	calls       []string
	forms       map[string]url.Values // last form per method
	uploadBody  string
	uploadLen   int64
	uploadCount int
	draftsList  string // answer of drafts.list; empty means no drafts
	srv         *httptest.Server
}

func newFakeDraftsSlack(t *testing.T) *fakeDraftsSlack {
	t.Helper()
	f := &fakeDraftsSlack{forms: map[string]url.Values{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/upload/") {
			body, _ := io.ReadAll(r.Body)
			f.uploadBody, f.uploadLen = string(body), r.ContentLength
			f.uploadCount++
			_, _ = w.Write([]byte("ok"))
			return
		}
		require.NoError(t, r.ParseForm())
		f.forms[strings.TrimPrefix(r.URL.Path, "/")] = r.PostForm
		switch r.URL.Path {
		case "/files.getUploadURLExternal":
			_, _ = w.Write([]byte(`{"ok":true,"upload_url":"` + f.srv.URL + `/upload/F1","file_id":"F1"}`))
		case "/files.completeUploadExternal", "/files.info", "/drafts.delete":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/drafts.list":
			list := f.draftsList
			if list == "" {
				list = "[]"
			}
			_, _ = w.Write([]byte(`{"ok":true,"drafts":` + list + `}`))
		case "/drafts.create":
			_, _ = w.Write([]byte(`{"ok":true,"draft":{"id":"Dr1","blocks":[]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDraftsSlack) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeDraftsSlack) form(method string) url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forms[method]
}

type draftsEnv struct {
	t       *testing.T
	dh      *DraftsHandler
	ui      *fakeUI
	slack   *fakeDraftsSlack
	store   *approvals.Store
	project string
	home    string
}

func newDraftsEnv(t *testing.T) *draftsEnv {
	t.Helper()
	return newDraftsEnvWith(t, nil)
}

// newDraftsEnvWith lets a test wrap the Slack API, to add calls to it.
func newDraftsEnvWith(t *testing.T, wrap func(provider.SlackAPI) provider.SlackAPI) *draftsEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(envDraftsTool, "true")
	t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")
	t.Setenv(envFilesUploadMaxBytes, "")
	t.Setenv(envFilesUploadDenyExtension, "")

	project, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	fs := newFakeDraftsSlack(t)
	var client provider.SlackAPI = uploadAPI{teamID: "T1"}
	if wrap != nil {
		client = wrap(client)
	}
	p := provider.NewWithClient("stdio", client, zap.NewNop())
	p.SkipCache()

	ui := &fakeUI{
		supports: true,
		roots:    []mcp.Root{{URI: "file://" + project}},
		answer:   respond(mcp.ElicitationResponseActionCancel),
	}
	store := approvals.New(filepath.Join(t.TempDir(), "approvals.json"))
	dh := NewDraftsHandler(p, zap.NewNop(), NewConversationsHandler(p, zap.NewNop()), store, ui, true)
	dh.apiBase = fs.srv.URL + "/"
	dh.cachedSession = &sessionCreds{Xoxc: "xoxc-test", D: "dcookie"}
	return &draftsEnv{t: t, dh: dh, ui: ui, slack: fs, store: store, project: project, home: home}
}

func (e *draftsEnv) writeProjectFile(rel, content string) string {
	e.t.Helper()
	p := filepath.Join(e.project, rel)
	writeFile(e.t, p, content)
	return p
}

// create returns a tool-level error result as an error too.
func (e *draftsEnv) create(args map[string]any) (*mcp.CallToolResult, error) {
	res, err := e.createRaw(args)
	if err == nil && res != nil && res.IsError {
		return nil, errors.New(res.Content[0].(mcp.TextContent).Text)
	}
	return res, err
}

func (e *draftsEnv) createRaw(args map[string]any) (*mcp.CallToolResult, error) {
	if _, ok := args["channel_id"]; !ok {
		args["channel_id"] = "C123"
	}
	if _, ok := args["text"]; !ok {
		args["text"] = "hello"
	}
	return e.dh.DraftsCreateHandler(context.Background(), callToolRequest(args))
}

func (e *draftsEnv) destination() map[string]any {
	e.t.Helper()
	var dests []map[string]any
	require.NoError(e.t, json.Unmarshal([]byte(e.slack.form("drafts.create").Get("destinations")), &dests))
	require.Len(e.t, dests, 1)
	return dests[0]
}

func TestUnitDraftsCreateReplyBroadcast(t *testing.T) {
	e := newDraftsEnv(t)

	_, err := e.create(map[string]any{"thread_ts": "1700000000.000100", "reply_broadcast": true})
	require.NoError(t, err)
	dest := e.destination()
	assert.Equal(t, "1700000000.000100", dest["thread_ts"])
	assert.Equal(t, true, dest["broadcast"])

	_, err = e.create(map[string]any{"thread_ts": "1700000000.000100", "reply_broadcast": "false"})
	require.NoError(t, err)
	assert.Equal(t, false, e.destination()["broadcast"])

}

func TestUnitDraftsCreateReplyBroadcastNeedsThread(t *testing.T) {
	e := newDraftsEnv(t)
	_, err := e.create(map[string]any{"reply_broadcast": true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "set thread_ts")

	_, err = e.create(map[string]any{"thread_ts": "1700000000.000100", "reply_broadcast": "yes"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be a boolean")
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitDraftsCreateThreadTimestampValidation(t *testing.T) {
	e := newDraftsEnv(t)
	for name, ts := range map[string]any{
		"no dot":      "1234567890",
		"short micro": "1700000000.1",
		"words":       "yesterday",
		"number":      1700000000.000100,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.create(map[string]any{"thread_ts": ts})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "thread_ts")
		})
	}
	assert.Equal(t, 0, e.slack.callCount())

	_, err := e.create(map[string]any{"thread_ts": "1700000000.000100"})
	require.NoError(t, err)
}

func TestUnitDraftsCreateTextOnlyNeedsNoApproval(t *testing.T) {
	e := newDraftsEnv(t)
	res, err := e.create(map[string]any{"text": "hi"})
	require.NoError(t, err)
	assert.Empty(t, e.ui.asked)
	assert.Equal(t, "Dr1", resultJSON(t, res)["draft_id"])
	assert.Equal(t, []string{"/drafts.list", "/drafts.create"}, e.slack.calls)
}

func TestUnitDraftsCreateRefusesProtectedFilesWithoutDialogOrUpload(t *testing.T) {
	e := newDraftsEnv(t)
	env := e.writeProjectFile(".env", "SECRET=1")
	ok := e.writeProjectFile("ok.txt", "fine")
	key := filepath.Join(e.home, ".ssh", "notes.txt")
	writeFile(t, key, "x")
	gitFile := e.writeProjectFile(".git/config", "x")

	for name, paths := range map[string]string{
		"env file":         env,
		"protected folder": key,
		"git folder":       gitFile,
		"one bad of two":   ok + "," + env,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.create(map[string]any{"file_paths": paths})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "never uploaded")
		})
	}
	assert.Empty(t, e.ui.asked, "no dialog for a refused file")
	assert.Equal(t, 0, e.slack.callCount(), "nothing reaches Slack, not even the draft list")

	_, err := e.create(map[string]any{"file_paths": "relative/path.txt"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absolute")
}

func TestUnitDraftsCreateAsksPathApprovalAndUploadsExactBytes(t *testing.T) {
	e := newDraftsEnv(t)
	p := e.writeProjectFile("report.txt", "file bytes")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	res, err := e.create(map[string]any{"file_paths": p})
	require.NoError(t, err)

	require.Len(t, e.ui.asked, 1)
	first := strings.SplitN(e.ui.asked[0].Params.Message, "\n", 2)[0]
	assert.Equal(t, "Attach report.txt (10 B) to a draft in C123 in Acme?", first)
	assert.Contains(t, e.ui.asked[0].Params.Message, p)
	assert.NotContains(t, e.ui.asked[0].Params.Message, "hello", "the draft text is not in the dialog")
	assert.Equal(t, []string{"allow_once", "allow_always", "deny"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "decision"))

	assert.Equal(t, "file bytes", e.slack.uploadBody)
	assert.EqualValues(t, len("file bytes"), e.slack.uploadLen)
	assert.Equal(t, "10", e.slack.form("files.getUploadURLExternal").Get("length"))
	assert.Equal(t, "report.txt", e.slack.form("files.getUploadURLExternal").Get("filename"))
	assert.Empty(t, e.slack.form("files.completeUploadExternal").Get("channel_id"), "private: no channel")
	assert.Equal(t, `["F1"]`, e.slack.form("drafts.create").Get("file_ids"))
	assert.Equal(t, "F1", resultJSON(t, res)["file_ids"].([]any)[0])

	ok, err := e.store.PathApproved(e.project, p)
	require.NoError(t, err)
	assert.False(t, ok, "allow_once remembers nothing")
}

func TestUnitDraftsCreateSummaryCountsFiles(t *testing.T) {
	e := newDraftsEnv(t)
	a := e.writeProjectFile("a.txt", "a")
	b := e.writeProjectFile("sub/b.txt", "b")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.create(map[string]any{"file_paths": a + ", " + b})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, "Attach 2 files (2 B total) to a draft in C123 in Acme?", strings.SplitN(e.ui.asked[0].Params.Message, "\n", 2)[0])
	assert.Equal(t, 2, e.slack.uploadCount)
	assert.Contains(t, strings.Split(e.ui.asked[0].Params.Message, "\n")[1], "a.txt (1 B), b.txt (1 B)")
}

func TestUnitDraftsCreateApprovalAnswers(t *testing.T) {
	tests := []struct {
		name    string
		answer  func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error)
		wantErr string
	}{
		{"deny", accept(map[string]any{"decision": "deny"}), errDraftsAttachDenied},
		{"decline", respond(mcp.ElicitationResponseActionDecline), errDraftsAttachDenied},
		{"cancel", respond(mcp.ElicitationResponseActionCancel), errNoApproval},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newDraftsEnv(t)
			p := e.writeProjectFile("a.txt", "data")
			e.ui.answer = tt.answer

			_, err := e.create(map[string]any{"file_paths": p})
			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err.Error())
			assert.Equal(t, 0, e.slack.uploadCount, "nothing is uploaded")
			assert.NotContains(t, e.slack.calls, "/drafts.create")
		})
	}

	t.Run("client cannot be asked", func(t *testing.T) {
		e := newDraftsEnv(t)
		e.ui.supports = false
		p := e.writeProjectFile("a.txt", "data")
		_, err := e.create(map[string]any{"file_paths": p})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "No approval was given")
		assert.Equal(t, 0, e.slack.uploadCount)
	})
}

func TestUnitDraftsCreateAllowAlwaysSavesPathAndSecondCallDoesNotAsk(t *testing.T) {
	e := newDraftsEnv(t)
	p := e.writeProjectFile("sub/a.txt", "data")
	other := e.writeProjectFile("sub/b.txt", "more")
	e.ui.answer = accept(map[string]any{"decision": "allow_always", "path_scope": "folder"})

	_, err := e.create(map[string]any{"file_paths": p})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)

	// The approval is a path approval only: no channel is remembered.
	okCh, err := e.store.ChannelApproved(e.project, "T1", "C123")
	require.NoError(t, err)
	assert.False(t, okCh)

	e.ui.answer = respond(mcp.ElicitationResponseActionCancel)
	_, err = e.create(map[string]any{"file_paths": p + "," + other})
	require.NoError(t, err)
	assert.Len(t, e.ui.asked, 1, "both files are covered by the saved folder")
}

func TestUnitDraftsCreateAsksOnlyForFilesNotYetApproved(t *testing.T) {
	e := newDraftsEnv(t)
	a := e.writeProjectFile("a.txt", "a")
	b := e.writeProjectFile("b.txt", "b")
	require.NoError(t, e.store.Save(e.project, "", "", &approvals.PathGrant{Path: a, Scope: approvals.ScopeFile}))
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.create(map[string]any{"file_paths": a + "," + b})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)
	msg := e.ui.asked[0].Params.Message
	assert.Contains(t, msg, "File 1: "+strconv.Quote(a)+", 1 bytes  [already approved]")
	assert.Contains(t, msg, "File 2: "+strconv.Quote(b)+", 1 bytes  [needs approval]")
}

func TestUnitDraftsCreateNoProjectCannotSaveApprovals(t *testing.T) {
	e := newDraftsEnv(t)
	e.ui.roots = nil
	p := e.writeProjectFile("a.txt", "data")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.create(map[string]any{"file_paths": p})
	require.NoError(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, []string{"allow_once", "deny"}, enumOf(t, schemaProps(t, e.ui.asked[0]), "decision"))
}

func TestUnitDraftsCreateFileMustBeRegularAndNotEmpty(t *testing.T) {
	e := newDraftsEnv(t)
	empty := e.writeProjectFile("empty.txt", "")
	_, err := e.create(map[string]any{"file_paths": empty})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")

	_, err = e.create(map[string]any{"file_paths": e.project})
	require.Error(t, err)
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitDraftsDisabledByDefault(t *testing.T) {
	e := newDraftsEnv(t)
	t.Setenv(envDraftsTool, "")
	_, err := e.create(map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "disabled")
}

func TestUnitDraftsChannelListPolicy(t *testing.T) {
	e := newDraftsEnv(t)
	t.Setenv(envDraftsTool, "!C123")
	_, err := e.create(map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not allowed for channel")

	t.Setenv(envDraftsTool, "yes")
	_, err = e.create(map[string]any{})
	require.NoError(t, err)
}

func TestUnitDraftsCreateFolderScopeListsExactFolders(t *testing.T) {
	e := newDraftsEnv(t)
	a := e.writeProjectFile("one/a.txt", "a")
	b := e.writeProjectFile("two/b.txt", "b")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.create(map[string]any{"file_paths": a + "," + b})
	require.NoError(t, err)
	msg := e.ui.asked[0].Params.Message
	assert.Contains(t, msg, "- folder: every file in "+filepath.Dir(a)+", "+filepath.Dir(b)+" and below")
}

func TestUnitDraftsCreateFileGrowingAfterCheckSendsOnlyCheckedBytes(t *testing.T) {
	e := newDraftsEnv(t)
	p := e.writeProjectFile("grow.txt", "12345")
	e.ui.answer = func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
		// The file grows while the dialog is open.
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = f.WriteString("-and-more")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return accept(map[string]any{"decision": "allow_once"})(mcp.ElicitationRequest{})
	}

	_, err := e.create(map[string]any{"file_paths": p})
	require.NoError(t, err)
	assert.Equal(t, "12345", e.slack.uploadBody)
	assert.EqualValues(t, 5, e.slack.uploadLen)
	assert.Equal(t, "5", e.slack.form("files.getUploadURLExternal").Get("length"))
}

func TestUnitDraftsCreateRepeatedPathsCountOnceAndCapIsTen(t *testing.T) {
	e := newDraftsEnv(t)
	a := e.writeProjectFile("a.txt", "a")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})
	_, err := e.create(map[string]any{"file_paths": a + "," + a + ", " + filepath.Join(e.project, ".", "a.txt")})
	require.NoError(t, err)
	assert.Equal(t, 1, e.slack.uploadCount)
	assert.Equal(t, "Attach a.txt (1 B) to a draft in C123 in Acme?", strings.SplitN(e.ui.asked[0].Params.Message, "\n", 2)[0])

	var paths []string
	for i := 0; i < 11; i++ {
		paths = append(paths, e.writeProjectFile(fmt.Sprintf("f%d.txt", i), "x"))
	}
	callsBefore := e.slack.callCount()
	res, err := e.createRaw(map[string]any{"file_paths": strings.Join(paths, ",")})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content[0].(mcp.TextContent).Text, "at most 10")
	assert.Equal(t, callsBefore, e.slack.callCount())
}

func TestUnitDraftsCreateOldBroadcastNameAndBadChannel(t *testing.T) {
	e := newDraftsEnv(t)
	_, err := e.create(map[string]any{"thread_ts": "1700000000.000100", "broadcast": true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broadcast was renamed to reply_broadcast")

	_, err = e.create(map[string]any{"channel_id": "general"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a Slack channel ID")
	assert.Equal(t, 0, e.slack.callCount())
}

// existingDraftServer answers drafts.list with a draft of private text.
func TestUnitDraftsCreateExistingDraftTextStaysOutOfErrorsAndLogs(t *testing.T) {
	e := newDraftsEnv(t)
	core, logs := observer.New(zap.DebugLevel)
	e.dh.logger = zap.New(core)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"drafts":[{"id":"Dr9","destinations":[{"channel_id":"C123"}],"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"SECRET DRAFT WORDS"}]}]}]}]}`))
	}))
	defer srv.Close()
	e.dh.apiBase = srv.URL + "/"

	res, err := e.createRaw(map[string]any{"text": "new text"})
	require.NoError(t, err, "no Go error: the middleware would log it at Warn")
	require.True(t, res.IsError)
	assert.Contains(t, res.Content[0].(mcp.TextContent).Text, "SECRET DRAFT WORDS", "the model still sees the preview")
	assert.Contains(t, res.Content[0].(mcp.TextContent).Text, "replace_draft_id")
	for _, entry := range logs.All() {
		assert.NotContains(t, fmt.Sprint(entry.Message, entry.ContextMap()), "SECRET DRAFT WORDS")
		assert.NotContains(t, fmt.Sprint(entry.Message, entry.ContextMap()), "new text")
	}
}

func TestUnitDraftsCreateRefusedFileNamesStayOutOfGoErrors(t *testing.T) {
	e := newDraftsEnv(t)
	env := e.writeProjectFile(".env", "X=1")
	res, err := e.createRaw(map[string]any{"file_paths": env})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Content[0].(mcp.TextContent).Text, "never uploaded")
}

// writeSessionCommand writes an executable that prints creds and records that it ran.
func writeSessionCommand(t *testing.T, exitCode int, output string) (cmd, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "ran")
	cmd = filepath.Join(dir, "creds.sh")
	script := "#!/bin/sh\ntouch '" + marker + "'\ncat <<'EOF'\n" + output + "\nEOF\nexit " + fmt.Sprint(exitCode) + "\n"
	require.NoError(t, os.WriteFile(cmd, []byte(script), 0o755))
	return cmd, marker
}

const goodSessionJSON = `{"xoxc":"xoxc-cmd","d":"dcmd"}`

func TestUnitDraftsSessionCommandIgnoredInMultiWorkspaceMode(t *testing.T) {
	e := newDraftsEnv(t)
	cmd, marker := writeSessionCommand(t, 0, goodSessionJSON)
	t.Setenv("SLACK_MCP_SESSION_CREDS_COMMAND", cmd)
	e.dh.cachedSession = nil
	e.dh.allowSessionCommand = false

	_, err := e.create(map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no browser session")
	_, statErr := os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "the command is never run")
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitDraftsSessionCommandSingleMode(t *testing.T) {
	cases := []struct {
		name    string
		exit    int
		output  string
		wantErr string
	}{
		{"works", 0, goodSessionJSON, ""},
		{"non-zero exit even with good JSON", 1, goodSessionJSON, "command failed"},
		{"invalid output", 0, "not json", "invalid output"},
		{"no usable session", 0, `{"xoxc":"xoxp-x","d":"d"}`, "no usable session"},
		{"too much output", 0, strings.Repeat("x", 70<<10), "too much output"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newDraftsEnv(t)
			cmd, _ := writeSessionCommand(t, tc.exit, tc.output)
			t.Setenv("SLACK_MCP_SESSION_CREDS_COMMAND", cmd)
			e.dh.cachedSession = nil

			_, err := e.create(map[string]any{})
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, "xoxc-cmd", e.slack.form("drafts.create").Get("token"))
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.Equal(t, 0, e.slack.callCount())
		})
	}
}

func TestUnitDraftsSessionCommandWithChildrenStopsAtTimeout(t *testing.T) {
	oldTimeout, oldDelay := sessionCommandTimeout, sessionCommandWaitDelay
	sessionCommandTimeout, sessionCommandWaitDelay = 500*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() { sessionCommandTimeout, sessionCommandWaitDelay = oldTimeout, oldDelay })

	// A wrapper that starts long-running children that hold the output pipe.
	dir := t.TempDir()
	cmd := filepath.Join(dir, "slow.sh")
	require.NoError(t, os.WriteFile(cmd, []byte("#!/bin/sh\nsleep 30 &\nsleep 30\n"), 0o755))

	start := time.Now()
	_, err := runSessionCommand(context.Background(), cmd)
	require.Error(t, err)
	assert.Less(t, time.Since(start), sessionCommandTimeout+sessionCommandWaitDelay+time.Second)
}

func TestUnitDraftsApprovalLogCarriesChannelPathAndSize(t *testing.T) {
	e := newDraftsEnv(t)
	core, logs := observer.New(zap.InfoLevel)
	e.dh.logger = zap.New(core)
	p := e.writeProjectFile("a.txt", "data")
	e.ui.answer = accept(map[string]any{"decision": "allow_once"})

	_, err := e.create(map[string]any{"file_paths": p})
	require.NoError(t, err)
	entries := logs.FilterMessageSnippet("approval answered").All()
	require.Len(t, entries, 1)
	ctxMap := entries[0].ContextMap()
	assert.Equal(t, "allow_once", ctxMap["decision"])
	assert.Equal(t, "C123", ctxMap["channel"])
	assert.Equal(t, []any{p}, ctxMap["paths"])
	assert.Equal(t, []any{int64(4)}, ctxMap["sizes"])
	assert.NotContains(t, fmt.Sprint(ctxMap), "data")
}

// draftJSON is one unsent draft of private text in the channel.
func draftJSON(id, channel, text string) string {
	return `[{"id":"` + id + `","destinations":[{"channel_id":"` + channel + `"}],"blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"` + text + `"}]}]}]}]`
}

func (e *draftsEnv) deleteDraftCall(id string) (*mcp.CallToolResult, error) {
	return e.dh.DraftsDeleteHandler(context.Background(), callToolRequest(map[string]any{"draft_id": id}))
}

func (e *draftsEnv) called(path string) bool {
	e.slack.mu.Lock()
	defer e.slack.mu.Unlock()
	for _, c := range e.slack.calls {
		if c == path {
			return true
		}
	}
	return false
}

func TestUnitDraftsDeleteLooksUpDraftFirst(t *testing.T) {
	e := newDraftsEnv(t)
	e.ui.supports = false
	_, err := e.deleteDraftCall("Dr404")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an unsent draft")
	assert.False(t, e.called("/drafts.delete"))
}

func TestUnitDraftsDeleteAppliesChannelPolicy(t *testing.T) {
	for _, cfg := range []string{"C999", "!C123"} {
		e := newDraftsEnv(t)
		t.Setenv(envDraftsTool, cfg)
		e.slack.draftsList = draftJSON("Dr1", "C123", "hi")
		_, err := e.deleteDraftCall("Dr1")
		require.Error(t, err, cfg)
		assert.Contains(t, err.Error(), "not allowed for channel", cfg)
		assert.False(t, e.called("/drafts.delete"), cfg)
		assert.Empty(t, e.ui.asked, cfg)
	}
}

func TestUnitDraftsDeleteConfirmationDialog(t *testing.T) {
	e := newDraftsEnv(t)
	e.slack.draftsList = draftJSON("Dr1", "C123", "Dear team,\\nline two "+strings.Repeat("w", 200))
	e.ui.answer = accept(map[string]any{"decision": "delete"})

	res, err := e.deleteDraftCall("Dr1")
	require.NoError(t, err)
	assert.Contains(t, resultText(t, res), `"deleted":true`)
	require.Len(t, e.ui.asked, 1)
	req := e.ui.asked[0]
	lines := strings.Split(req.Params.Message, "\n")
	assert.Equal(t, "Delete your draft in C123 in Acme?", lines[0])
	assert.True(t, strings.HasPrefix(lines[1], `Text: "Dear team,`), lines[1])
	assert.LessOrEqual(t, len([]rune(lines[1])), len(`Text: ""`)+121+2)
	props := schemaProps(t, req)
	assert.Equal(t, []string{"delete", "keep"}, enumOf(t, props, "decision"))
	assert.Equal(t, "keep", props["decision"].(map[string]any)["default"])
	assert.True(t, e.called("/drafts.delete"))
}

func TestUnitDraftsDeleteConfirmationAnswers(t *testing.T) {
	tests := []struct {
		name    string
		answer  func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error)
		wantErr string
	}{
		{"decline", respond(mcp.ElicitationResponseActionDecline), "The user kept the draft. Do not retry."},
		{"keep", accept(map[string]any{"decision": "keep"}), "The user kept the draft. Do not retry."},
		{"garbage", accept(map[string]any{"decision": "sure"}), "The user kept the draft. Do not retry."},
		{"cancel", respond(mcp.ElicitationResponseActionCancel), "No confirmation was given; the draft was not deleted. Do not retry it now."},
		{"error", func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) { return nil, errors.New("boom") }, "No confirmation was given; the draft was not deleted. Do not retry it now."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newDraftsEnv(t)
			e.slack.draftsList = draftJSON("Dr1", "C123", "hi")
			e.ui.answer = tt.answer
			_, err := e.deleteDraftCall("Dr1")
			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err.Error())
			assert.False(t, e.called("/drafts.delete"))
		})
	}
}

func TestUnitDraftsDeleteWithoutElicitationProceeds(t *testing.T) {
	e := newDraftsEnv(t)
	e.ui.supports = false
	e.slack.draftsList = draftJSON("Dr1", "C123", "hi")
	_, err := e.deleteDraftCall("Dr1")
	require.NoError(t, err)
	assert.True(t, e.called("/drafts.delete"))
	assert.Empty(t, e.ui.asked)
}

func TestUnitDraftsReplaceAsksBeforeUploadingOrDeleting(t *testing.T) {
	e := newDraftsEnv(t)
	e.slack.draftsList = draftJSON("Dr1", "C123", "old words")
	e.ui.answer = respond(mcp.ElicitationResponseActionDecline)
	_, err := e.create(map[string]any{"replace_draft_id": "Dr1", "text": "new"})
	require.Error(t, err)
	assert.Equal(t, "The user kept the draft. Do not retry.", err.Error())
	require.Len(t, e.ui.asked, 1)
	assert.Equal(t, "Replace your draft in C123 in Acme?", strings.Split(e.ui.asked[0].Params.Message, "\n")[0])
	assert.False(t, e.called("/drafts.delete"))
	assert.False(t, e.called("/drafts.create"))

	e.ui.answer = accept(map[string]any{"decision": "replace"})
	_, err = e.create(map[string]any{"replace_draft_id": "Dr1", "text": "new"})
	require.NoError(t, err)
	assert.True(t, e.called("/drafts.delete"))
	assert.True(t, e.called("/drafts.create"))

	e.ui.answer = respond(mcp.ElicitationResponseActionCancel)
	_, err = e.create(map[string]any{"replace_draft_id": "Dr1", "text": "new"})
	require.Error(t, err)
	assert.Equal(t, "No confirmation was given; the draft was not replaced. Do not retry it now.", err.Error())
}

func TestUnitDraftsDeleteNeverLogsThePreview(t *testing.T) {
	e := newDraftsEnv(t)
	core, logs := observer.New(zap.DebugLevel)
	e.dh.logger = zap.New(core)
	e.slack.draftsList = draftJSON("Dr1", "C123", "SECRET DRAFT WORDS")
	e.ui.answer = respond(mcp.ElicitationResponseActionDecline)
	_, _ = e.deleteDraftCall("Dr1")
	e.ui.answer = func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) { return nil, errors.New("boom") }
	_, _ = e.deleteDraftCall("Dr1")
	for _, entry := range logs.All() {
		assert.NotContains(t, fmt.Sprint(entry.Message, entry.ContextMap()), "SECRET DRAFT WORDS")
	}
}
