package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/approvals"
	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/slack-go/slack"
	"go.uber.org/zap"
)

const (
	envFilesUploadTool  = "SLACK_MCP_FILES_UPLOAD_TOOL"
	envApprovalsFile    = "SLACK_MCP_APPROVALS_FILE"
	toolNameFilesUpload = "files_upload"

	decisionAllowOnce   = "allow_once"
	decisionAllowAlways = "allow_always"
	decisionDeny        = "deny"

	pathScopeFile    = "file"
	pathScopeFolder  = "folder"
	pathScopeProject = "project"

	errNoApproval = "No approval was given (the approval request was cancelled or could not be shown, e.g. a non-interactive session). " +
		"Ask the user to approve it in an interactive Claude Code session. Do not retry it now."
	errUserDenied = "The user denied this upload. Do not retry it."

	decisionNoAnswer = "no_answer"
)

// Time limits for talking to the client. A client that never answers must not
// hold the tool call for ever. They are variables so tests can shorten them.
var (
	rootsTimeout       = 10 * time.Second
	elicitationTimeout = 10 * time.Minute
)

var channelIDRe = regexp.MustCompile(`^[CDG][A-Z0-9]+$`)

// UploadInteractor is how the upload tool talks to the human through the MCP
// client: elicitation for the approval dialog and roots for the project. The
// server package implements it over the live session; tests fake it.
type UploadInteractor interface {
	// SupportsElicitation reports whether the client of the current session
	// declared elicitation support when it initialised.
	SupportsElicitation(ctx context.Context) bool
	// Elicit sends the form to the client and waits for the human's answer.
	Elicit(ctx context.Context, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error)
	// Roots returns the client's roots, or none when it has none.
	Roots(ctx context.Context) ([]mcp.Root, error)
}

// FilesHandler serves the files_upload tool of one workspace.
type FilesHandler struct {
	apiProvider *provider.ApiProvider
	logger      *zap.Logger
	conv        *ConversationsHandler
	store       *approvals.Store
	ui          UploadInteractor

	teamInfo teamLookup
}

// teamLookup remembers the team ID and name of one workspace, so the approval
// check does not call Slack on every request.
type teamLookup struct {
	mu   sync.Mutex
	id   string
	name string
}

// get returns the team ID and name of the workspace of p, or empty strings
// when Slack does not answer. Only a successful answer is kept.
func (t *teamLookup) get(ctx context.Context, p *provider.ApiProvider, logger *zap.Logger) (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.id != "" {
		return t.id, t.name
	}
	ar, err := p.Slack().AuthTestContext(ctx)
	if err != nil || ar == nil {
		logger.Debug("auth.test unavailable for the approval check", zap.Error(err))
		return "", ""
	}
	t.id, t.name = ar.TeamID, ar.Team
	return t.id, t.name
}

// NewFilesHandler builds the upload handler. The conversations handler is used
// to resolve channel names. store is shared by all workspaces.
func NewFilesHandler(p *provider.ApiProvider, logger *zap.Logger, conv *ConversationsHandler, store *approvals.Store, ui UploadInteractor) *FilesHandler {
	return &FilesHandler{apiProvider: p, logger: logger, conv: conv, store: store, ui: ui}
}

type uploadRequest struct {
	channel        string
	threadTs       string
	filename       string
	title          string
	initialComment string

	// Exactly one of data and file is set. file is an open descriptor that the
	// caller must close; resolvedPath is its resolved path.
	data         []byte
	file         *os.File
	resolvedPath string
	size         int64
}

// normaliseToolConfig reads the value of SLACK_MCP_FILES_UPLOAD_TOOL or
// SLACK_MCP_DELETE_MESSAGE_TOOL with the same meaning as
// SLACK_MCP_ADD_MESSAGE_TOOL, plus "yes" for true.
func normaliseToolConfig(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.EqualFold(raw, "yes") || strings.EqualFold(raw, "true") {
		return "true"
	}
	return raw
}

func filesUploadConfig() (string, error) {
	cfg := normaliseToolConfig(os.Getenv(envFilesUploadTool))
	if cfg != "" {
		return cfg, nil
	}
	if !strings.Contains(os.Getenv("SLACK_MCP_ENABLED_TOOLS"), toolNameFilesUpload) {
		return "", errors.New(
			"by default, the files_upload tool is disabled to guard Slack workspaces against unwanted uploads. " +
				"To enable it, set the SLACK_MCP_FILES_UPLOAD_TOOL environment variable to true, 1, or a comma separated list of channels " +
				"that need no approval, e.g. 'SLACK_MCP_FILES_UPLOAD_TOOL=C1234567890', or 'SLACK_MCP_FILES_UPLOAD_TOOL=!C1234567890' " +
				"to block one channel. Other channels are approved by the user in the session.")
	}
	return "true", nil
}

func configIsNegated(cfg string) bool {
	return strings.HasPrefix(strings.TrimSpace(strings.Split(cfg, ",")[0]), "!")
}

// channelDeniedByConfig is true for a channel named in a "!C..." list.
func channelDeniedByConfig(cfg, channel string) bool {
	return configIsNegated(cfg) && !isChannelAllowedForConfig(channel, cfg)
}

// channelListedInConfig is true only for a channel that a plain list names.
// "true" and "1" turn the tool on for everything but approve nothing.
func channelListedInConfig(cfg, channel string) bool {
	if cfg == "" || cfg == "true" || cfg == "1" || configIsNegated(cfg) {
		return false
	}
	return isChannelAllowedForConfig(channel, cfg)
}

// FilesUploadHandler uploads a file or text to a channel after the checks and
// the human approval described in docs/designs/file-uploads-and-approvals.md.
func (fh *FilesHandler) FilesUploadHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Deliberately not logging request.Params: they carry the file content
	// and the initial comment.
	fh.logger.Debug("FilesUploadHandler called")

	if ready, err := fh.apiProvider.IsReady(); !ready {
		fh.logger.Error("API provider not ready", zap.Error(err))
		return nil, err
	}

	cfg, err := filesUploadConfig()
	if err != nil {
		return nil, err
	}
	guard, err := newUploadGuard()
	if err != nil {
		return nil, err
	}

	up, err := fh.parseUpload(ctx, request, cfg, guard)
	if err != nil {
		fh.logger.Warn("files_upload rejected", zap.Error(err))
		return nil, err
	}
	if up.file != nil {
		defer up.file.Close()
	}

	if err := fh.authorise(ctx, up, cfg, guard); err != nil {
		return nil, err
	}

	return fh.upload(ctx, up)
}

func (fh *FilesHandler) parseUpload(ctx context.Context, request mcp.CallToolRequest, cfg string, guard *uploadGuard) (*uploadRequest, error) {
	channel := strings.TrimSpace(request.GetString("channel_id", ""))
	if channel == "" {
		return nil, errors.New("channel_id must be a string")
	}
	channel, err := fh.conv.resolveChannelID(ctx, channel)
	if err != nil {
		return nil, err
	}
	if !channelIDRe.MatchString(channel) {
		return nil, fmt.Errorf("%q is not a Slack channel ID (like C0123456789, D0123456789 or G0123456789)", printable(channel))
	}
	if channelDeniedByConfig(cfg, channel) {
		fh.logger.Warn("files_upload denied for channel", zap.String("channel", channel))
		return nil, fmt.Errorf("files_upload is not allowed for channel %q, applied policy: %s", channel, cfg)
	}

	threadTs, err := parseTimestampArg(request, "thread_ts")
	if err != nil {
		return nil, err
	}

	filePath := strings.TrimSpace(request.GetString("file_path", ""))
	content := request.GetString("content", "")
	if (filePath == "") == (content == "") {
		return nil, errors.New("exactly one of file_path or content must be provided")
	}

	filename := strings.TrimSpace(request.GetString("filename", ""))
	if filename != "" {
		filename = filepath.Base(filepath.Clean(filename))
	}

	up := &uploadRequest{
		channel:        channel,
		threadTs:       threadTs,
		title:          request.GetString("title", ""),
		initialComment: request.GetString("initial_comment", ""),
	}

	if filePath != "" {
		resolved, err := guard.resolveFile(filePath)
		if err != nil {
			return nil, err
		}
		if filename == "" {
			filename = filepath.Base(resolved)
		}
		if err := guard.checkName(filename); err != nil {
			return nil, err
		}
		f, size, real, err := guard.openChecked(resolved)
		if err != nil {
			return nil, err
		}
		// The descriptor's own path is the one that is approved and shown.
		up.file, up.resolvedPath, up.size = f, real, size
	} else {
		if filename == "" || filename == "." || filename == string(filepath.Separator) {
			return nil, errors.New("filename is required when uploading content")
		}
		if err := guard.checkName(filename); err != nil {
			return nil, err
		}
		if err := guard.checkSize(int64(len(content))); err != nil {
			return nil, err
		}
		up.data, up.size = []byte(content), int64(len(content))
	}

	up.filename = filename
	if up.title == "" {
		up.title = filename
	}
	return up, nil
}

// authorise decides whether the upload needs the human, and asks. It returns
// nil when the upload may go ahead.
func (fh *FilesHandler) authorise(ctx context.Context, up *uploadRequest, cfg string, guard *uploadGuard) error {
	needChannel := !channelListedInConfig(cfg, up.channel)
	needPath := up.file != nil

	var project, teamID, teamName string
	if needChannel || needPath {
		project = fh.project(ctx)
		teamID, teamName = fh.team(ctx)
	}
	// Channel approvals are saved per team, so without a team ID they cannot
	// be saved or matched.
	canPersist := project != "" && (!needChannel || teamID != "")

	if project != "" {
		if needChannel && teamID != "" {
			ok, err := fh.store.ChannelApproved(project, teamID, up.channel)
			if err != nil {
				return err
			}
			needChannel = !ok
		}
		if needPath {
			ok, err := fh.store.PathApproved(project, up.resolvedPath)
			if err != nil {
				return err
			}
			needPath = !ok
		}
	}
	if !needChannel && !needPath {
		fh.logger.Info("files_upload approved by saved or configured approvals",
			zap.String("channel", up.channel), zap.String("project", project))
		return nil
	}

	if !fh.ui.SupportsElicitation(ctx) {
		fh.logger.Warn("files_upload needs approval but the client cannot be asked", zap.String("channel", up.channel))
		return errors.New(errNoApproval + " Or add the channel to SLACK_MCP_FILES_UPLOAD_TOOL.")
	}

	scopes := fh.offeredScopes(guard, project, up, needPath, canPersist)
	req := fh.buildElicitation(up, project, teamName, needChannel, needPath, canPersist, scopes)

	res, err := askHuman(ctx, fh.ui, req)
	if err != nil {
		fh.logger.Warn("files_upload approval dialog failed", zap.Error(err))
		return errors.New(errNoApproval)
	}
	decision, scope := parseAnswer(res, canPersist, scopes)
	fh.logger.Info("files_upload approval answered",
		zap.String("decision", decision), zap.String("channel", up.channel),
		zap.String("path", up.resolvedPath), zap.Int64("size", up.size))

	switch decision {
	case decisionAllowOnce:
		return nil
	case decisionAllowAlways:
		var grant *approvals.PathGrant
		if needPath {
			grant = grantFor(scope, project, up.resolvedPath)
		}
		channelID := ""
		if needChannel {
			channelID = up.channel
		}
		if err := fh.store.Save(project, teamID, channelID, grant); err != nil {
			fh.logger.Error("cannot save the approval", zap.Error(err))
			return fmt.Errorf("the upload was approved but the approval could not be saved, so nothing was uploaded: %w", err)
		}
		return nil
	case decisionNoAnswer:
		return errors.New(errNoApproval)
	default:
		return errors.New(errUserDenied)
	}
}

func (fh *FilesHandler) team(ctx context.Context) (string, string) {
	return fh.teamInfo.get(ctx, fh.apiProvider, fh.logger)
}

// project returns the first root of the client as a resolved absolute folder,
// or "" when there is none.
func (fh *FilesHandler) project(ctx context.Context) string {
	return projectFromRoots(ctx, fh.ui, fh.logger)
}

// projectFromRoots is the project of a session: the first root of the client
// as a resolved absolute folder, or "" when there is none.
func projectFromRoots(ctx context.Context, ui UploadInteractor, logger *zap.Logger) string {
	rctx, cancel := context.WithTimeout(ctx, rootsTimeout)
	defer cancel()
	roots, err := ui.Roots(rctx)
	if err != nil {
		logger.Debug("roots/list failed, no project", zap.Error(err))
		return ""
	}
	if len(roots) == 0 {
		return ""
	}
	p, err := rootToPath(roots[0].URI)
	if err != nil {
		logger.Debug("first root is not usable, no project", zap.Error(err))
		return ""
	}
	return p
}

// rootToPath converts a file:// root URI to a cleaned absolute path with
// symlinks resolved.
func rootToPath(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", err
	}
	if u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", fmt.Errorf("root %q is not a local file:// URI", uri)
	}
	p := filepath.Clean(filepath.FromSlash(u.Path))
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("root %q is not an absolute path", uri)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return real, nil
}

// broadFolder is true for folders that are too wide to approve as a whole: the
// file system root and the home folder or anything above it.
func broadFolder(guard *uploadGuard, dir string) bool {
	if dir == filepath.Dir(dir) {
		return true
	}
	homes := []string{guard.home}
	if real, err := filepath.EvalSymlinks(guard.home); err == nil {
		homes = append(homes, real)
	}
	for _, h := range homes {
		if approvals.PathInside(dir, h) {
			return true
		}
	}
	return false
}

// offeredScopes lists the path_scope values the dialog offers.
func (fh *FilesHandler) offeredScopes(guard *uploadGuard, project string, up *uploadRequest, needPath, canPersist bool) []string {
	if !needPath || !canPersist {
		return nil
	}
	return offeredPathScopes(guard, project, []string{up.resolvedPath})
}

// offeredPathScopes lists the path_scope values for a set of resolved file
// paths: a single file always; their folders unless one is too broad; the
// whole project when every file is inside it and it is not itself too broad.
func offeredPathScopes(guard *uploadGuard, project string, resolved []string) []string {
	scopes := []string{pathScopeFile}
	folderOK := true
	for _, p := range resolved {
		if broadFolder(guard, filepath.Dir(p)) {
			folderOK = false
		}
	}
	if folderOK {
		scopes = append(scopes, pathScopeFolder)
	}
	projectOK, anyDeeper := project != "" && !broadFolder(guard, project), false
	for _, p := range resolved {
		if !approvals.PathInside(project, p) {
			projectOK = false
		}
		if project != filepath.Dir(p) {
			anyDeeper = true
		}
	}
	if projectOK && anyDeeper {
		scopes = append(scopes, pathScopeProject)
	}
	return scopes
}

func grantFor(scope, project, resolved string) *approvals.PathGrant {
	return grantsFor(scope, project, []string{resolved})[0]
}

// grantsFor returns the grants that remember the chosen scope for the given
// resolved paths, one per distinct file or folder.
func grantsFor(scope, project string, resolved []string) []*approvals.PathGrant {
	var grants []*approvals.PathGrant
	seen := map[string]bool{}
	add := func(g *approvals.PathGrant) {
		if !seen[g.Path] {
			seen[g.Path] = true
			grants = append(grants, g)
		}
	}
	if scope == pathScopeProject {
		add(&approvals.PathGrant{Path: project, Scope: approvals.ScopeFolder})
		return grants
	}
	for _, p := range resolved {
		if scope == pathScopeFolder {
			add(&approvals.PathGrant{Path: filepath.Dir(p), Scope: approvals.ScopeFolder})
		} else {
			add(&approvals.PathGrant{Path: p, Scope: approvals.ScopeFile})
		}
	}
	return grants
}

// printable keeps text that came from the model from reshaping the dialog.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || r == 0x7f:
			return '?'
		case r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0xFEFF:
			return -1 // zero-width and bidi controls can disguise text
		}
		return r
	}, s)
}

// askHuman sends the form to the client and waits for the answer for at most
// elicitationTimeout, so a client that never answers cannot hold a tool call
// for ever. Both the upload and the delete confirmation use it.
func askHuman(ctx context.Context, ui UploadInteractor, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	ectx, cancel := context.WithTimeout(ctx, elicitationTimeout)
	defer cancel()
	return ui.Elicit(ectx, req)
}

func (fh *FilesHandler) channelLabel(channel string) string {
	return channelLabelFor(fh.apiProvider, channel)
}

// channelLabelFor describes a channel for a dialog, like "DM anna (D123)".
func channelLabelFor(p *provider.ApiProvider, channel string) string {
	if cm := p.ProvideChannelsMaps(); cm != nil {
		if c, ok := cm.Channels[channel]; ok && c.Name != "" {
			kind := "channel"
			switch {
			case c.IsIM:
				kind = "DM"
			case c.IsMpIM:
				kind = "group DM"
			}
			return fmt.Sprintf("%s %s (%s)", kind, printable(c.Name), channel)
		}
	}
	return printable(channel)
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// buildElicitation writes the dialog. Claude Code shows only the first three
// lines and collapses the rest, so those three say everything that matters:
// what is sent where, which file, and what needs approval.
func (fh *FilesHandler) buildElicitation(up *uploadRequest, project, teamName string, needChannel, needPath, canPersist bool, scopes []string) mcp.ElicitationRequest {
	var b strings.Builder

	what := fmt.Sprintf("text %q", printable(up.filename))
	if up.file != nil {
		what = printable(filepath.Base(up.resolvedPath))
	}
	line1 := fmt.Sprintf("Upload %s (%s)", what, humanBytes(up.size))
	if up.file != nil && up.filename != filepath.Base(up.resolvedPath) {
		line1 += fmt.Sprintf(" as %q", printable(up.filename))
	}
	line1 += " to " + fh.channelLabel(up.channel)
	if teamName != "" {
		line1 += " in " + printable(teamName)
	}
	b.WriteString(line1 + "?\n")

	if up.file != nil {
		fmt.Fprintf(&b, "File: %s\n", printable(up.resolvedPath))
	} else {
		b.WriteString("File: none, text content typed by the assistant\n")
	}

	var need []string
	if needChannel {
		need = append(need, "channel")
	}
	if needPath {
		need = append(need, "file location")
	}
	proj := "none (this client reported no folder, so approvals cannot be saved)"
	if project != "" {
		proj = printable(project)
	}
	fmt.Fprintf(&b, "Needs approval: %s. Project folder: %s\n", strings.Join(need, " and "), proj)

	b.WriteString("\nDetails\n")
	if teamName != "" {
		fmt.Fprintf(&b, "Workspace: %s\n", printable(teamName))
	}
	fmt.Fprintf(&b, "Channel: %s%s\n", fh.channelLabel(up.channel), needsTag(needChannel))
	fmt.Fprintf(&b, "Size: %d bytes\n", up.size)
	fmt.Fprintf(&b, "Name in Slack: %s\n", printable(up.filename))
	if up.title != up.filename {
		fmt.Fprintf(&b, "Title in Slack: %s\n", printable(up.title))
	}
	if up.file != nil {
		fmt.Fprintf(&b, "File location%s\n", needsTag(needPath))
	}

	b.WriteString("\nOptions for decision:\n")
	b.WriteString("- allow_once: upload now and remember nothing.\n")
	decisions := []string{decisionAllowOnce}
	if canPersist {
		decisions = append(decisions, decisionAllowAlways)
		var saved []string
		if needChannel {
			saved = append(saved, "this channel")
		}
		if needPath {
			saved = append(saved, "the file location chosen in path_scope")
		}
		fmt.Fprintf(&b, "- allow_always: upload now and remember %s for this project, so you are not asked again.\n", strings.Join(saved, " and "))
	}
	decisions = append(decisions, decisionDeny)
	b.WriteString("- deny: do not upload.\n")

	props := map[string]any{
		"decision": map[string]any{
			"type":        "string",
			"title":       "Decision",
			"description": "allow_once, allow_always or deny",
			"enum":        decisions,
			"default":     decisionDeny,
		},
	}
	required := []string{"decision"}

	if len(scopes) > 0 {
		b.WriteString("\nOptions for path_scope (used with allow_always):\n")
		for _, s := range scopes {
			switch s {
			case pathScopeFile:
				fmt.Fprintf(&b, "- file: only %s\n", printable(up.resolvedPath))
			case pathScopeFolder:
				fmt.Fprintf(&b, "- folder: every file in %s and below\n", printable(filepath.Dir(up.resolvedPath)))
			case pathScopeProject:
				fmt.Fprintf(&b, "- project: every file in %s and below\n", printable(project))
			}
		}
		props["path_scope"] = map[string]any{
			"type":        "string",
			"title":       "Path scope",
			"description": "Which file location to remember when you choose allow_always",
			"enum":        scopes,
			"default":     pathScopeFile,
		}
		required = append(required, "path_scope")
	}

	return mcp.ElicitationRequest{Params: mcp.ElicitationParams{
		Message: b.String(),
		RequestedSchema: map[string]any{
			"type":       "object",
			"properties": props,
			"required":   required,
		},
	}}
}

func needsTag(need bool) string {
	if need {
		return "  [needs approval]"
	}
	return "  [already approved]"
}

// parseAnswer turns the dialog answer into a decision. An explicit decline or
// deny, and any invalid answer, is a denial. A cancel, or no answer, is
// decisionNoAnswer: nobody said no.
func parseAnswer(res *mcp.ElicitationResult, canPersist bool, scopes []string) (decision, scope string) {
	if res == nil || res.Action == mcp.ElicitationResponseActionCancel {
		return decisionNoAnswer, ""
	}
	if res.Action != mcp.ElicitationResponseActionAccept {
		return decisionDeny, ""
	}
	content, ok := res.Content.(map[string]any)
	if !ok {
		return decisionDeny, ""
	}
	d, _ := content["decision"].(string)
	switch d {
	case decisionAllowOnce:
		return d, ""
	case decisionAllowAlways:
		if !canPersist {
			return decisionDeny, ""
		}
		if len(scopes) == 0 {
			return d, ""
		}
		s, _ := content["path_scope"].(string)
		for _, offered := range scopes {
			if s == offered {
				return d, s
			}
		}
		return decisionDeny, ""
	default:
		return decisionDeny, ""
	}
}

func (fh *FilesHandler) upload(ctx context.Context, up *uploadRequest) (*mcp.CallToolResult, error) {
	var reader io.Reader
	if up.file != nil {
		// Exactly the size that was checked and shown, even if the file grows.
		reader = io.NewSectionReader(up.file, 0, up.size)
	} else {
		reader = bytes.NewReader(up.data)
	}
	params := slack.UploadFileParameters{
		Filename:        up.filename,
		FileSize:        int(up.size),
		Title:           up.title,
		InitialComment:  up.initialComment,
		Channel:         up.channel,
		ThreadTimestamp: up.threadTs,
		Reader:          reader,
	}

	fh.logger.Info("Uploading file to Slack",
		zap.String("channel", up.channel), zap.String("thread_ts", up.threadTs),
		zap.String("filename", up.filename), zap.String("path", up.resolvedPath), zap.Int64("size", up.size))

	summary, err := fh.apiProvider.Slack().UploadFileContext(ctx, params)
	if err != nil {
		fh.logger.Error("Slack UploadFileContext failed", zap.Error(err))
		return nil, err
	}

	out, err := json.Marshal(map[string]any{
		"file_id":   summary.ID,
		"filename":  up.filename,
		"title":     summary.Title,
		"size":      up.size,
		"channel":   up.channel,
		"thread_ts": up.threadTs,
	})
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(string(out)), nil
}
