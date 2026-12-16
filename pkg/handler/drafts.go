package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/korotovsky/slack-mcp-server/pkg/approvals"
	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
)

// Slack drafts (drafts.create, drafts.list, drafts.delete) are client APIs:
// they are only served to a browser session token (xoxc + "d" cookie); OAuth
// tokens get not_allowed_token_type. The session is the workspace's own
// xoxc/xoxd pair when it has one (even if an xoxp token is the one the server
// authenticates with), otherwise the one printed by the command named in
// SLACK_MCP_SESSION_CREDS_COMMAND (single-workspace mode only: the path of an
// executable, no arguments), which must exit 0 and print {"xoxc": "...", "d":
// "..."} on stdout. The session is kept in memory only and never logged.
//
// Attached files are uploaded with the same session and no channel, so they
// stay private until the user sends the draft.

const (
	envDraftsTool         = "SLACK_MCP_DRAFTS_TOOL"
	errDraftsAttachDenied = "The user denied attaching these files. Do not retry it."
)

type sessionCreds struct {
	Xoxc  string `json:"xoxc"`
	D     string `json:"d"`
	Error string `json:"error"`
}

// DraftsHandler serves the drafts tools of one workspace.
type DraftsHandler struct {
	apiProvider *provider.ApiProvider
	logger      *zap.Logger
	conv        *ConversationsHandler
	store       *approvals.Store
	ui          UploadInteractor
	teamInfo    teamLookup

	// apiBase is the Slack API URL (with trailing slash), taken from the
	// workspace; tests point it at a fake.
	apiBase string

	// allowSessionCommand lets SLACK_MCP_SESSION_CREDS_COMMAND supply the
	// session. It is off in many-workspaces mode: one global command cannot
	// know which workspace it belongs to.
	allowSessionCommand bool

	sessionMu     sync.Mutex
	cachedSession *sessionCreds
	fromCommand   bool
}

// NewDraftsHandler builds the drafts handler. conv resolves channel names;
// store and ui serve the approval of local attachments and are shared by all
// workspaces.
//
// allowSessionCommand is true in single-workspace mode only.
func NewDraftsHandler(p *provider.ApiProvider, logger *zap.Logger, conv *ConversationsHandler, store *approvals.Store, ui UploadInteractor, allowSessionCommand bool) *DraftsHandler {
	return &DraftsHandler{apiProvider: p, logger: logger, conv: conv, store: store, ui: ui, apiBase: p.APIBase(), allowSessionCommand: allowSessionCommand}
}

const sessionCommandMaxOut = 64 << 10

// Variables so tests can shorten them. WaitDelay bounds the wait for a child
// that keeps the output pipe open after the command was killed.
var (
	sessionCommandTimeout   = 30 * time.Second
	sessionCommandWaitDelay = 2 * time.Second
)

// limitWriter keeps at most max bytes and remembers when more came.
type limitWriter struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		w.overflow = true
		return len(p), nil
	}
	return w.buf.Write(p)
}

func (dh *DraftsHandler) loadSession(ctx context.Context, refresh bool) (*sessionCreds, error) {
	dh.sessionMu.Lock()
	if dh.cachedSession != nil && !refresh {
		defer dh.sessionMu.Unlock()
		return dh.cachedSession, nil
	}
	if xoxc, xoxd := dh.apiProvider.BrowserSession(); strings.HasPrefix(xoxc, "xoxc-") && xoxd != "" {
		defer dh.sessionMu.Unlock()
		dh.cachedSession, dh.fromCommand = &sessionCreds{Xoxc: xoxc, D: xoxd}, false
		return dh.cachedSession, nil
	}
	dh.sessionMu.Unlock()

	command := strings.TrimSpace(os.Getenv("SLACK_MCP_SESSION_CREDS_COMMAND"))
	if !dh.allowSessionCommand || command == "" {
		return nil, errNoBrowserSession
	}
	// The command runs without the lock, so a slow command does not block
	// other calls.
	creds, err := runSessionCommand(ctx, command)
	if err != nil {
		return nil, err
	}
	dh.sessionMu.Lock()
	defer dh.sessionMu.Unlock()
	dh.cachedSession, dh.fromCommand = creds, true
	return creds, nil
}

// runSessionCommand runs the executable (no arguments) and reads the session
// it prints. A non-zero exit, too much output or unusable output is an error.
func runSessionCommand(ctx context.Context, command string) (*sessionCreds, error) {
	runCtx, cancel := context.WithTimeout(ctx, sessionCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, command)
	cmd.WaitDelay = sessionCommandWaitDelay
	ownProcessGroup(cmd)
	out := &limitWriter{max: sessionCommandMaxOut}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("session credentials command failed: %v", err)
	}
	if out.overflow {
		return nil, errors.New("session credentials command printed too much output")
	}
	var creds sessionCreds
	if err := json.Unmarshal(out.buf.Bytes(), &creds); err != nil {
		return nil, errors.New("session credentials command returned invalid output")
	}
	if creds.Error != "" {
		return nil, fmt.Errorf("session credentials: %s", creds.Error)
	}
	if !strings.HasPrefix(creds.Xoxc, "xoxc-") || creds.D == "" {
		return nil, errors.New("session credentials command returned no usable session")
	}
	return &creds, nil
}

// httpDo sends a request with the workspace's HTTP client. The d cookie is
// added here unless that client already sends it.
func (dh *DraftsHandler) httpDo(req *http.Request, creds *sessionCreds) (*http.Response, error) {
	client, hasCookie := dh.apiProvider.SessionHTTP()
	if !hasCookie && creds != nil {
		req.Header.Set("Cookie", "d="+creds.D)
	}
	return client.Do(req)
}

func (dh *DraftsHandler) sessionAPICall(ctx context.Context, method string, form url.Values) (map[string]any, error) {
	for attempt := 0; attempt < 2; attempt++ {
		creds, err := dh.loadSession(ctx, attempt > 0)
		if err != nil {
			return nil, err
		}
		body := url.Values{}
		for key, values := range form {
			body[key] = values
		}
		body.Set("token", creds.Xoxc)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, dh.apiBase+method, strings.NewReader(body.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := dh.httpDo(req, creds)
		if err != nil {
			return nil, fmt.Errorf("%s request failed: %w", method, err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: reading response: %w", method, err)
		}
		var result map[string]any
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("%s: HTTP %d, invalid JSON", method, resp.StatusCode)
		}
		if ok, _ := result["ok"].(bool); ok {
			return result, nil
		}
		slackErr, _ := result["error"].(string)
		dh.sessionMu.Lock()
		canRefresh := dh.fromCommand
		dh.sessionMu.Unlock()
		if attempt == 0 && canRefresh && (slackErr == "invalid_auth" || slackErr == "not_authed" || slackErr == "token_revoked") {
			continue // the desktop session rotated; read it again once
		}
		return nil, fmt.Errorf("%s failed: %s", method, slackErr)
	}
	return nil, fmt.Errorf("%s failed: session rejected", method)
}

// uploadFilePrivately uploads exactly size bytes of f with no channel, so the
// file is not shared until a draft that references it is sent.
func (dh *DraftsHandler) uploadFilePrivately(ctx context.Context, name string, f *os.File, size int64) (string, error) {
	ticket, err := dh.sessionAPICall(ctx, "files.getUploadURLExternal", url.Values{
		"filename": {name},
		"length":   {strconv.FormatInt(size, 10)},
	})
	if err != nil {
		return "", err
	}
	uploadURL, _ := ticket["upload_url"].(string)
	fileID, _ := ticket["file_id"].(string)
	if uploadURL == "" || fileID == "" {
		return "", errors.New("files.getUploadURLExternal returned no upload URL")
	}
	// Exactly the size that was checked and approved, even if the file grows.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, io.NewSectionReader(f, 0, size))
	if err != nil {
		return "", err
	}
	req.ContentLength = size
	client, _ := dh.apiProvider.UploadHTTP()
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("uploading %s: %w", name, err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("uploading %s: HTTP %d", name, resp.StatusCode)
	}
	files, _ := json.Marshal([]map[string]string{{"id": fileID, "title": name}})
	if _, err := dh.sessionAPICall(ctx, "files.completeUploadExternal", url.Values{"files": {string(files)}}); err != nil {
		return "", err
	}
	return fileID, nil
}

// ---------- markdown to Slack rich_text ----------

var inlinePattern = regexp.MustCompile(`\*\*(.+?)\*\*|` + "`([^`]+)`" + `|\[([^\]]+)\]\((https?://[^)\s]+)\)`)

func inlineElements(line string) []map[string]any {
	var elements []map[string]any
	last := 0
	for _, m := range inlinePattern.FindAllStringSubmatchIndex(line, -1) {
		if m[0] > last {
			elements = append(elements, map[string]any{"type": "text", "text": line[last:m[0]]})
		}
		switch {
		case m[2] >= 0:
			elements = append(elements, map[string]any{"type": "text", "text": line[m[2]:m[3]], "style": map[string]any{"bold": true}})
		case m[4] >= 0:
			elements = append(elements, map[string]any{"type": "text", "text": line[m[4]:m[5]], "style": map[string]any{"code": true}})
		default:
			elements = append(elements, map[string]any{"type": "link", "text": line[m[6]:m[7]], "url": line[m[8]:m[9]]})
		}
		last = m[1]
	}
	if last < len(line) {
		elements = append(elements, map[string]any{"type": "text", "text": line[last:]})
	}
	return elements
}

var bulletPattern = regexp.MustCompile(`^(\s*)[-*•]\s+(.*)$`)

// markdownToRichText converts a small markdown subset (paragraphs, "- " bullets
// with two-space indents, **bold**, `code`, [text](url)) to one rich_text block.
func markdownToRichText(markdown string) []map[string]any {
	var blocks []map[string]any
	var section []map[string]any
	var list []map[string]any
	listIndent := -1

	appendText := func(text string) {
		if n := len(section); n > 0 {
			if prev, ok := section[n-1]["text"].(string); ok && section[n-1]["type"] == "text" && section[n-1]["style"] == nil {
				section[n-1]["text"] = prev + text
				return
			}
		}
		section = append(section, map[string]any{"type": "text", "text": text})
	}
	flushSection := func() {
		if len(section) == 0 {
			return
		}
		n := len(section) - 1
		if text, ok := section[n]["text"].(string); ok && section[n]["type"] == "text" {
			trimmed := strings.TrimRight(text, "\n")
			if trimmed == "" {
				section = section[:n]
			} else {
				section[n]["text"] = trimmed
			}
		}
		if len(section) > 0 {
			blocks = append(blocks, map[string]any{"type": "rich_text_section", "elements": section})
		}
		section = nil
	}
	flushList := func() {
		if len(list) > 0 {
			blocks = append(blocks, map[string]any{"type": "rich_text_list", "style": "bullet", "indent": listIndent, "elements": list})
		}
		list = nil
		listIndent = -1
	}

	for _, line := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
		if m := bulletPattern.FindStringSubmatch(line); m != nil {
			flushSection()
			indent := len(strings.ReplaceAll(m[1], "\t", "  ")) / 2
			if indent != listIndent {
				flushList()
				listIndent = indent
			}
			list = append(list, map[string]any{"type": "rich_text_section", "elements": inlineElements(m[2])})
			continue
		}
		if strings.TrimSpace(line) == "" {
			if len(list) > 0 {
				flushList()
				continue
			}
			if len(section) > 0 {
				appendText("\n")
			}
			continue
		}
		flushList()
		if len(section) > 0 {
			appendText("\n")
		}
		for _, element := range inlineElements(line) {
			if element["type"] == "text" && element["style"] == nil {
				appendText(element["text"].(string))
			} else {
				section = append(section, element)
			}
		}
	}
	flushList()
	flushSection()
	return []map[string]any{{"type": "rich_text", "elements": blocks}}
}

func richTextPreview(blocks any, limit int) string {
	var b strings.Builder
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			if text, ok := v["text"].(string); ok && (v["type"] == "text" || v["type"] == "link") {
				b.WriteString(text)
			}
			if elements, ok := v["elements"]; ok {
				walk(elements)
				if v["type"] == "rich_text_section" {
					b.WriteString(" ")
				}
			}
		}
	}
	walk(blocks)
	preview := strings.Join(strings.Fields(b.String()), " ")
	if len([]rune(preview)) > limit {
		preview = string([]rune(preview)[:limit]) + "…"
	}
	return preview
}

// ---------- tool handlers ----------

func draftsToolConfig() (string, error) {
	config := normaliseToolConfig(os.Getenv(envDraftsTool))
	if config == "" {
		for _, name := range strings.Split(os.Getenv("SLACK_MCP_ENABLED_TOOLS"), ",") {
			if strings.HasPrefix(strings.TrimSpace(name), "drafts_") {
				return "true", nil
			}
		}
		return "", errors.New("draft tools are disabled; set SLACK_MCP_DRAFTS_TOOL to true, 1, or a comma separated list of channels (prefix the first with ! to block them)")
	}
	return config, nil
}

func splitList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// DraftsCreateHandler saves an unsent draft (text plus optional private file
// uploads) for the signed-in user. Nothing is posted.
func (dh *DraftsHandler) DraftsCreateHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Deliberately not logging request.Params: they carry the draft text.
	if ready, err := dh.apiProvider.IsReady(); !ready {
		dh.logger.Error("API provider not ready", zap.Error(err))
		return nil, err
	}
	config, err := draftsToolConfig()
	if err != nil {
		return nil, err
	}
	if _, old := request.GetArguments()["broadcast"]; old {
		return nil, errors.New("broadcast was renamed to reply_broadcast")
	}
	channel := strings.TrimSpace(request.GetString("channel_id", ""))
	if channel == "" {
		return nil, errors.New("channel_id is required")
	}
	if channel, err = dh.conv.resolveStartChannel(ctx, channel); err != nil {
		return nil, err
	}
	if !channelIDRe.MatchString(channel) {
		return nil, fmt.Errorf("%q is not a Slack channel ID (like C0123456789, D0123456789 or G0123456789)", printable(channel))
	}
	if !isChannelAllowedForConfig(channel, config) {
		return nil, fmt.Errorf("drafts_create is not allowed for channel %q by SLACK_MCP_DRAFTS_TOOL", channel)
	}
	text := request.GetString("text", "")
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("text is required")
	}
	threadTS, err := parseTimestampArg(request, "thread_ts")
	if err != nil {
		return nil, err
	}
	broadcast, err := parseReplyBroadcastArg(request, threadTS)
	if err != nil {
		return nil, err
	}

	// Check every local file before anything else: a refused file stops the
	// call before the dialog, the draft list or any upload.
	guard, err := newUploadGuard()
	if err != nil {
		return nil, err
	}
	files, err := openDraftFiles(guard, splitList(request.GetString("file_paths", "")))
	if err != nil {
		// The error names files: show it to the model, keep it out of the log.
		return mcp.NewToolResultError(err.Error()), nil
	}
	defer closeDraftFiles(files)

	// Slack keeps one unsent draft per channel (attached_draft_exists). Check
	// before uploading anything, and replace only the draft named explicitly.
	replaceID := strings.TrimSpace(request.GetString("replace_draft_id", ""))
	existing, err := dh.listActiveDrafts(ctx)
	if err != nil {
		return nil, err
	}
	var replace map[string]any
	for _, draft := range existing {
		channelID, draftThread := draftDestination(draft)
		if channelID != channel {
			continue
		}
		if replaceID != "" && draft["id"] == replaceID {
			replace = draft
			continue
		}
		if threadTS == "" && draftThread == "" && replaceID == "" {
			// The preview is the user's private text: the model sees it, the
			// log (which records handler errors) does not.
			return mcp.NewToolResultError(fmt.Sprintf("channel %s already has an unsent draft %v (%q); pass replace_draft_id to replace it", channel, draft["id"], richTextPreview(draft["blocks"], 80))), nil
		}
	}
	if replaceID != "" && replace == nil {
		return nil, fmt.Errorf("replace_draft_id %q is not an unsent draft in channel %s", replaceID, channel)
	}

	// Local files need the user's approval, unless every one is already approved.
	if err := dh.authoriseFiles(ctx, files, channel, guard); err != nil {
		return nil, err
	}

	// Replacing deletes the old draft for good: ask first, before any upload.
	if replace != nil {
		if err := dh.confirmDraftChange(ctx, draftReplace, replace); err != nil {
			return nil, err
		}
	}

	fileIDs := splitList(request.GetString("file_ids", ""))
	type uploaded struct {
		ID   string `json:"file_id"`
		Name string `json:"filename"`
		Size int64  `json:"size"`
	}
	var uploads []uploaded
	for _, f := range files {
		name := filepath.Base(f.resolved)
		fileID, err := dh.uploadFilePrivately(ctx, name, f.file, f.size)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("uploading %q: %v", name, err)), nil
		}
		uploads = append(uploads, uploaded{ID: fileID, Name: name, Size: f.size})
		fileIDs = append(fileIDs, fileID)
	}

	// Check every attachment before touching the existing draft, so a failed
	// create never leaves the channel without its draft.
	for _, id := range fileIDs {
		if _, err := dh.sessionAPICall(ctx, "files.info", url.Values{"file": {id}}); err != nil {
			return nil, fmt.Errorf("file %s is not available (%v); nothing was changed", id, err)
		}
	}

	if replace != nil {
		if err := dh.deleteDraft(ctx, replaceID); err != nil {
			return nil, fmt.Errorf("replacing draft %s: %w (uploaded file IDs, reusable via file_ids: %s)", replaceID, err, strings.Join(fileIDs, ","))
		}
	}

	destination := map[string]any{"channel_id": channel}
	if threadTS != "" {
		destination["thread_ts"] = threadTS
		destination["broadcast"] = broadcast
	}
	blocksJSON, _ := json.Marshal(markdownToRichText(text))
	if fileIDs == nil {
		fileIDs = []string{}
	}
	fileIDsJSON, _ := json.Marshal(fileIDs)
	destinationsJSON, _ := json.Marshal([]map[string]any{destination})

	result, err := dh.sessionAPICall(ctx, "drafts.create", url.Values{
		"client_msg_id":    {uuid.NewString()},
		"blocks":           {string(blocksJSON)},
		"file_ids":         {string(fileIDsJSON)},
		"destinations":     {string(destinationsJSON)},
		"is_from_composer": {"false"},
		"date_scheduled":   {"0"},
	})
	if err != nil {
		dh.logger.Error("drafts.create failed", zap.String("channel", channel), zap.Error(err))
		if len(fileIDs) > 0 {
			return nil, fmt.Errorf("%w (file IDs, reusable via file_ids: %s)", err, strings.Join(fileIDs, ","))
		}
		return nil, err
	}
	draft, _ := result["draft"].(map[string]any)
	out, err := json.Marshal(map[string]any{
		"replaced_draft": replaceID,
		"draft_id":       draft["id"],
		"channel_id":     channel,
		"thread_ts":      threadTS,
		"file_ids":       fileIDs,
		"uploaded_files": uploads,
		"preview":        richTextPreview(draft["blocks"], 160),
		"status":         "Saved as an unsent draft. Review and send it from Slack's Drafts & sent.",
	})
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(string(out)), nil
}

func (dh *DraftsHandler) listActiveDrafts(ctx context.Context) ([]map[string]any, error) {
	result, err := dh.sessionAPICall(ctx, "drafts.list", url.Values{"is_active": {"true"}})
	if err != nil {
		return nil, err
	}
	items, _ := result["drafts"].([]any)
	var drafts []map[string]any
	for _, item := range items {
		draft, _ := item.(map[string]any)
		if draft == nil || draft["is_sent"] == true || draft["is_deleted"] == true {
			continue
		}
		drafts = append(drafts, draft)
	}
	return drafts, nil
}

func draftDestination(draft map[string]any) (channelID, threadTS string) {
	destinations, _ := draft["destinations"].([]any)
	if len(destinations) > 0 {
		if dest, ok := destinations[0].(map[string]any); ok {
			channelID, _ = dest["channel_id"].(string)
			threadTS, _ = dest["thread_ts"].(string)
		}
	}
	return channelID, threadTS
}

func (dh *DraftsHandler) deleteDraft(ctx context.Context, draftID string) error {
	// Slack rejects deletes whose client timestamp is older than the draft's
	// last update (draft_has_conflict), so send the current time.
	now := strconv.FormatFloat(float64(time.Now().UnixMicro())/1e6, 'f', 6, 64)
	_, err := dh.sessionAPICall(ctx, "drafts.delete", url.Values{
		"draft_id":               {draftID},
		"client_last_updated_ts": {now},
	})
	return err
}

// DraftsListHandler lists the signed-in user's unsent drafts.
func (dh *DraftsHandler) DraftsListHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if _, err := draftsToolConfig(); err != nil {
		return nil, err
	}
	filter := strings.TrimSpace(request.GetString("channel_id", ""))
	if filter != "" {
		var err error
		if filter, err = dh.conv.resolveChannelID(ctx, filter); err != nil {
			return nil, err
		}
	}
	drafts, err := dh.listActiveDrafts(ctx)
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	for _, draft := range drafts {
		channelID, threadTS := draftDestination(draft)
		if filter != "" && channelID != filter {
			continue
		}
		updated := ""
		if ts, ok := draft["last_updated_ts"].(string); ok {
			if secs, err := strconv.ParseFloat(ts, 64); err == nil {
				updated = time.Unix(int64(secs), 0).UTC().Format(time.RFC3339)
			}
		}
		rows = append(rows, map[string]any{
			"draft_id":     draft["id"],
			"channel_id":   channelID,
			"thread_ts":    threadTS,
			"preview":      richTextPreview(draft["blocks"], 160),
			"file_ids":     draft["file_ids"],
			"last_updated": updated,
		})
	}
	out, err := json.Marshal(map[string]any{"drafts": rows, "count": len(rows)})
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(string(out)), nil
}

// DraftsDeleteHandler deletes one unsent draft. Files attached to it are kept.
func (dh *DraftsHandler) DraftsDeleteHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	config, err := draftsToolConfig()
	if err != nil {
		return nil, err
	}
	draftID := strings.TrimSpace(request.GetString("draft_id", ""))
	if !strings.HasPrefix(draftID, "Dr") {
		return nil, errors.New("draft_id is required (from drafts_list)")
	}
	// Look the draft up first: its channel must pass the channel policy, and
	// the user is shown what is deleted.
	drafts, err := dh.listActiveDrafts(ctx)
	if err != nil {
		return nil, err
	}
	var draft map[string]any
	for _, d := range drafts {
		if d["id"] == draftID {
			draft = d
			break
		}
	}
	if draft == nil {
		return nil, fmt.Errorf("draft_id %q is not an unsent draft (use drafts_list)", draftID)
	}
	channelID, _ := draftDestination(draft)
	if !isChannelAllowedForConfig(channelID, config) {
		return nil, fmt.Errorf("drafts_delete is not allowed for channel %q by SLACK_MCP_DRAFTS_TOOL", channelID)
	}
	if err := dh.confirmDraftChange(ctx, draftDelete, draft); err != nil {
		return nil, err
	}
	if err := dh.deleteDraft(ctx, draftID); err != nil {
		return nil, err
	}
	out, _ := json.Marshal(map[string]any{"draft_id": draftID, "deleted": true})
	return mcp.NewToolResultText(string(out)), nil
}

var errNoBrowserSession = errors.New("this workspace has no browser session (xoxc token and xoxd cookie), which drafts need: add xoxc_token and xoxd_token for it, or in single-workspace mode set SLACK_MCP_SESSION_CREDS_COMMAND")

// draftChange describes what the confirmation of a draft change says and
// what each outcome is called.
type draftChange struct {
	verb      string // "Delete" or "Replace", the dialog's first word
	yes       string // the decision that goes ahead
	notDone   string // "deleted" or "replaced", for the no-answer message
	yesOption string
}

var (
	draftDelete  = draftChange{verb: "Delete", yes: "delete", notDone: "deleted", yesOption: "delete: delete the draft for good."}
	draftReplace = draftChange{verb: "Replace", yes: "replace", notDone: "replaced", yesOption: "replace: delete the draft and save the new one."}
)

const errDraftKept = "The user kept the draft. Do not retry."

// confirmDraftChange asks the user before an unsent draft is deleted or
// replaced. A client that cannot ask is not asked: the env opt-in is the
// consent, like for conversations_delete_message. The draft text is shown in
// the dialog and never logged.
func (dh *DraftsHandler) confirmDraftChange(ctx context.Context, c draftChange, draft map[string]any) error {
	if !dh.ui.SupportsElicitation(ctx) {
		return nil
	}
	res, err := askHuman(ctx, dh.ui, dh.buildDraftChangeElicitation(ctx, c, draft))
	if err != nil {
		dh.logger.Warn("draft confirmation dialog failed", zap.Error(err))
		return fmt.Errorf("No confirmation was given; the draft was not %s. Do not retry it now.", c.notDone)
	}
	switch yesNoDecision(res, c.yes) {
	case c.yes:
		return nil
	case decisionNoAnswer:
		return fmt.Errorf("No confirmation was given; the draft was not %s. Do not retry it now.", c.notDone)
	default:
		return errors.New(errDraftKept)
	}
}

// yesNoDecision turns a dialog answer into yes or deleteDecisionKeep. Only an
// explicit accept with the yes decision goes ahead; a cancel, or no answer,
// is decisionNoAnswer because nobody said no.
func yesNoDecision(res *mcp.ElicitationResult, yes string) string {
	if res == nil || res.Action == mcp.ElicitationResponseActionCancel {
		return decisionNoAnswer
	}
	if res.Action != mcp.ElicitationResponseActionAccept {
		return deleteDecisionKeep
	}
	if content, ok := res.Content.(map[string]any); ok {
		if d, _ := content["decision"].(string); d == yes {
			return yes
		}
	}
	return deleteDecisionKeep
}

// buildDraftChangeElicitation writes the dialog. Claude Code shows only the
// first three lines: what happens and where, and the start of the draft.
func (dh *DraftsHandler) buildDraftChangeElicitation(ctx context.Context, c draftChange, draft map[string]any) mcp.ElicitationRequest {
	channelID, threadTS := draftDestination(draft)
	line1 := c.verb + " your draft in " + channelLabelFor(dh.apiProvider, channelID)
	if threadTS != "" {
		line1 += " (thread " + printable(threadTS) + ")"
	}
	if _, teamName := dh.teamInfo.get(ctx, dh.apiProvider, dh.logger); teamName != "" {
		line1 += " in " + printable(teamName)
	}

	var b strings.Builder
	b.WriteString(line1 + "?\n")
	fmt.Fprintf(&b, "Text: %q\n", printable(richTextPreview(draft["blocks"], 120)))
	if ids, _ := draft["file_ids"].([]any); len(ids) > 0 {
		fmt.Fprintf(&b, "Attached files: %d (kept in Slack)\n", len(ids))
	} else {
		b.WriteString("Attached files: none\n")
	}
	b.WriteString("\nOptions for decision:\n")
	b.WriteString("- " + c.yesOption + "\n")
	b.WriteString("- keep: do not change it.\n")

	return mcp.ElicitationRequest{Params: mcp.ElicitationParams{
		Message: b.String(),
		RequestedSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"decision": map[string]any{
					"type":        "string",
					"title":       "Decision",
					"description": c.yes + " or keep",
					"enum":        []string{c.yes, deleteDecisionKeep},
					"default":     deleteDecisionKeep,
				},
			},
			"required": []string{"decision"},
		},
	}}
}
