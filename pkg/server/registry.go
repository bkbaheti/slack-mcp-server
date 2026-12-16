package server

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/gocarina/gocsv"
	"github.com/korotovsky/slack-mcp-server/pkg/approvals"
	"github.com/korotovsky/slack-mcp-server/pkg/handler"
	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/korotovsky/slack-mcp-server/pkg/text"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"go.uber.org/zap"
)

// ToolWorkspacesList is registered only in multi-workspace mode.
const ToolWorkspacesList = "workspaces_list"

// Workspace is one configured workspace handed to the server. The tools the
// server lists and the workspace enum come from this configuration alone, so a
// workspace that fails to start now and comes up later (ActivateWorkspace) is
// usable without a restart.
type Workspace struct {
	// Name is empty in single-workspace mode.
	Name string
	// Tokens say what the workspace's token type supports (bot tokens have
	// no search, browser tokens are needed for saved items) before it starts.
	Tokens provider.Tokens
	// Provider is set when the workspace is already started.
	Provider *provider.ApiProvider
	// Err is set when the workspace already failed for good.
	Err error
}

// handlerSet is the handlers of one workspace. Each keeps its own provider.
type handlerSet struct {
	conv   *handler.ConversationsHandler
	chans  *handler.ChannelsHandler
	ugs    *handler.UsergroupsHandler
	saved  *handler.SavedHandler // nil unless the token supports saved items
	files  *handler.FilesHandler
	msgs   *handler.MessagesHandler
	drafts *handler.DraftsHandler
}

// handlerPicker selects one handler method of a workspace's handlerSet.
type handlerPicker func(*handlerSet) server.ToolHandlerFunc

type toolMethod[H any] func(H, context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)

func bindMethod[H any](get func(*handlerSet) H, m toolMethod[H]) handlerPicker {
	return func(hs *handlerSet) server.ToolHandlerFunc {
		h := get(hs)
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return m(h, ctx, req)
		}
	}
}

func bindConversations(m toolMethod[*handler.ConversationsHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.ConversationsHandler { return hs.conv }, m)
}

func bindChannels(m toolMethod[*handler.ChannelsHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.ChannelsHandler { return hs.chans }, m)
}

func bindUsergroups(m toolMethod[*handler.UsergroupsHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.UsergroupsHandler { return hs.ugs }, m)
}

func bindFiles(m toolMethod[*handler.FilesHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.FilesHandler { return hs.files }, m)
}

func bindMessages(m toolMethod[*handler.MessagesHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.MessagesHandler { return hs.msgs }, m)
}

func bindDrafts(m toolMethod[*handler.DraftsHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.DraftsHandler { return hs.drafts }, m)
}

func bindSaved(m toolMethod[*handler.SavedHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.SavedHandler { return hs.saved }, m)
}

// tokenKind is what a workspace's token type allows.
type tokenKind struct{ bot, oauth bool }

// requirement says whether a workspace's token type can use a tool.
type requirement func(tokenKind) bool

// requireUserToken excludes bot tokens (no search or unread tracking).
func requireUserToken(k tokenKind) bool { return !k.bot }

// requireBrowserToken keeps only xoxc/xoxd session tokens (saved items).
func requireBrowserToken(k tokenKind) bool { return !k.bot && !k.oauth }

// registry registers tools on the MCP server. In single-workspace mode it
// registers each tool exactly as before; in multi-workspace mode it registers
// each tool once, behind the router, with a workspace argument.
type registry struct {
	s      *server.MCPServer
	logger *zap.Logger
	multi  bool

	entries     []*wsEntry
	router      *router
	defaultName string

	// approvals and ui serve the upload tool of every workspace.
	approvals *approvals.Store
	ui        handler.UploadInteractor

	// actMu serialises activations, so the duplicate-team rule is decided
	// the same way whatever order the workspaces come up in.
	actMu sync.Mutex
}

func newRegistry(s *server.MCPServer, workspaces []Workspace, defaultName string, multi bool, logger *zap.Logger) *registry {
	reg := &registry{s: s, logger: logger, multi: multi, defaultName: defaultName}
	if multi && strings.TrimSpace(os.Getenv("SLACK_MCP_SESSION_CREDS_COMMAND")) != "" {
		logger.Warn("SLACK_MCP_SESSION_CREDS_COMMAND is ignored in many-workspaces mode: the drafts tools need each workspace's own xoxc_token and xoxd_token")
	}
	reg.ui = newSessionInteractor(s)
	reg.approvals = newApprovalsStore(logger)

	for i, w := range workspaces {
		kind := tokenKind{bot: w.Tokens.IsBotToken(), oauth: w.Tokens.IsOAuth()}
		if w.Provider != nil {
			kind = tokenKind{bot: w.Provider.IsBotToken(), oauth: w.Provider.IsOAuth()}
		}
		reg.entries = append(reg.entries, newEntry(w.Name, i, kind))
	}
	reg.router = &router{entries: reg.entries, defaultName: defaultName}

	for i, w := range workspaces {
		e := reg.entries[i]
		switch {
		case w.Provider != nil:
			_ = reg.activate(e, w.Provider) // a duplicate team is recorded on the entry
		case w.Err != nil:
			e.setFailed(w.Err, false)
		}
	}
	return reg
}

// newApprovalsStore opens the approvals file named by SLACK_MCP_APPROVALS_FILE
// (default ~/.config/slack-mcp/approvals.json). If the path cannot be worked
// out the store has no path, and every approval check fails closed.
func newApprovalsStore(logger *zap.Logger) *approvals.Store {
	path, err := approvals.ResolvePath(os.Getenv("SLACK_MCP_APPROVALS_FILE"))
	if err != nil {
		logger.Error("cannot work out the approvals file path", zap.Error(err))
		return approvals.New("")
	}
	return approvals.New(path)
}

func (r *registry) newHandlerSet(p *provider.ApiProvider) *handlerSet {
	hs := &handlerSet{
		conv:  handler.NewConversationsHandler(p, r.logger),
		chans: handler.NewChannelsHandler(p, r.logger),
		ugs:   handler.NewUsergroupsHandler(p, r.logger),
	}
	hs.files = handler.NewFilesHandler(p, r.logger, hs.conv, r.approvals, r.ui)
	hs.msgs = handler.NewMessagesHandler(p, r.logger, hs.conv, r.ui)
	hs.drafts = handler.NewDraftsHandler(p, r.logger, hs.conv, r.approvals, r.ui, !r.multi)
	logger := r.logger
	if requireBrowserToken(tokenKind{bot: p.IsBotToken(), oauth: p.IsOAuth()}) {
		hs.saved = handler.NewSavedHandler(p, logger, hs.conv)
	}
	return hs
}

func (r *registry) byName(name string) *wsEntry { return r.router.byName(name) }

// activate makes a started workspace usable. If another workspace
// authenticates to the same Slack team, the one that comes later in the
// config is marked as a duplicate and not used.
func (r *registry) activate(e *wsEntry, p *provider.ApiProvider) error {
	r.actMu.Lock()
	defer r.actMu.Unlock()

	var team, teamID, user, userID string
	// The answer the provider already has: no network call under actMu.
	if ar, err := p.CachedAuth(); err != nil {
		r.logger.Debug("auth.test answer unavailable for workspace info", zap.String("workspace", e.name), zap.Error(err))
	} else if ar != nil {
		team, teamID, user, userID = ar.Team, ar.TeamID, ar.User, ar.UserID
	}

	if teamID != "" {
		for _, o := range r.entries {
			if o == e {
				continue
			}
			o.mu.RLock()
			same := o.active && o.teamID == teamID
			o.mu.RUnlock()
			if !same {
				continue
			}
			if o.index < e.index {
				err := fmt.Errorf("duplicate of %s (same team)", o.name)
				e.setFailed(err, false)
				return err
			}
			o.deactivate(fmt.Errorf("duplicate of %s (same team)", e.name))
		}
	}

	hs := r.newHandlerSet(p)
	e.mu.Lock()
	e.active = true
	e.err, e.retrying, e.warmErr, e.warmRetrying = nil, false, nil, false
	e.channels, e.users = p.ProvideChannelsMaps, p.ProvideUsersMap
	e.ready = func() bool { ok, _ := p.IsReady(); return ok }
	e.handlers, e.prov = hs, p
	e.team, e.teamID, e.user, e.userID = team, teamID, user, userID
	for name, pick := range e.pickers {
		e.tools[name] = pick(hs)
	}
	e.mu.Unlock()
	return nil
}

func (e *wsEntry) setFailed(err error, retrying bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.err, e.retrying = err, retrying
}

func (e *wsEntry) deactivate(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.active = false
	e.err, e.retrying = err, false
	e.handlers, e.prov = nil, nil
	e.channels, e.users, e.ready = nil, nil, nil
	e.team, e.teamID, e.user, e.userID = "", "", "", ""
	e.tools = map[string]server.ToolHandlerFunc{}
}

func (e *wsEntry) provider() *provider.ApiProvider {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.prov
}

func (e *wsEntry) handlerSet() *handlerSet {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.handlers
}

// add registers a tool. A workspace whose token type fails a requirement does
// not get the tool; if no configured workspace can use it, the tool is not
// listed at all. Which workspaces are running does not matter here.
func (r *registry) add(tool mcp.Tool, pick handlerPicker, reqs ...requirement) {
	var supporting []*wsEntry
	for _, e := range r.entries {
		ok := true
		for _, req := range reqs {
			ok = ok && req(e.kind)
		}
		if ok {
			supporting = append(supporting, e)
		}
	}
	if len(supporting) == 0 {
		return
	}

	if !r.multi {
		r.s.AddTool(tool, pick(supporting[0].handlerSet()))
		return
	}

	for _, e := range supporting {
		e.addPicker(tool.Name, pick)
	}
	r.s.AddTool(withWorkspaceArg(tool, r.workspaceArgDescription(tool), r.router.names()), r.router.route(tool.Name))
}

// withWorkspaceArg adds the optional workspace argument to a tool definition.
// It adds to the tool's own options, so nothing else in the schema changes.
func withWorkspaceArg(tool mcp.Tool, description string, names []string) mcp.Tool {
	mcp.WithString(workspaceArg,
		mcp.Enum(names...),
		mcp.Description(description),
	)(&tool)
	return tool
}

// workspaceList renders "hw = HouseWorks, pro = Procedure". A workspace that
// has not started shows its name only.
func (r *registry) workspaceList() string {
	parts := make([]string, len(r.entries))
	for i, e := range r.entries {
		e.mu.RLock()
		team := e.team
		e.mu.RUnlock()
		if team != "" {
			parts[i] = e.name + " = " + team
		} else {
			parts[i] = e.name
		}
	}
	return strings.Join(parts, ", ")
}

func (r *registry) workspaceArgDescription(tool mcp.Tool) string {
	_, hasChannel := tool.InputSchema.Properties[channelArg]

	var b strings.Builder
	fmt.Fprintf(&b, "Slack workspace to use (%s). ", r.workspaceList())
	switch {
	case IsWriteTool(tool.Name) && hasChannel:
		b.WriteString("Required unless channel_id exists in exactly one workspace. This tool never uses a default workspace.")
	case IsWriteTool(tool.Name):
		b.WriteString("Required. This tool never uses a default workspace.")
	case hasChannel && r.defaultName != "":
		fmt.Fprintf(&b, "Optional: when omitted it is taken from channel_id if that exists in exactly one workspace, otherwise the default workspace (%s) is used.", r.defaultName)
	case hasChannel:
		b.WriteString("Optional when channel_id exists in exactly one workspace, otherwise required.")
	case r.defaultName != "":
		fmt.Fprintf(&b, "Optional: the default workspace (%s) is used when omitted.", r.defaultName)
	default:
		b.WriteString("Required.")
	}
	return b.String()
}

// workspacesListRow is one row of the workspaces_list CSV.
type workspacesListRow struct {
	Name    string `csv:"name"`
	Team    string `csv:"team"`
	TeamID  string `csv:"team_id"`
	User    string `csv:"user"`
	UserID  string `csv:"user_id"`
	Default string `csv:"default"`
	Status  string `csv:"status"`
}

// addWorkspacesList registers the workspaces_list tool (multi-workspace mode only).
func (r *registry) addWorkspacesList() {
	tool := mcp.NewTool(ToolWorkspacesList,
		mcp.WithDescription("List the configured Slack workspaces: name (use it as the workspace argument), Slack team, user, whether it is the default, and its status (ready, starting, or error: <reason>)."),
		mcp.WithTitleAnnotation("List Workspaces"),
		mcp.WithReadOnlyHintAnnotation(true),
	)
	r.s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		rows := make([]workspacesListRow, 0, len(r.entries))
		for _, e := range r.entries {
			e.mu.RLock()
			rows = append(rows, workspacesListRow{
				Name:    e.name,
				Team:    e.team,
				TeamID:  e.teamID,
				User:    e.user,
				UserID:  e.userID,
				Default: strconv.FormatBool(e.name == r.defaultName),
				Status:  e.statusLocked(),
			})
			e.mu.RUnlock()
		}
		csvBytes, err := gocsv.MarshalBytes(&rows)
		if err != nil {
			return nil, err
		}
		return mcp.NewToolResultText(string(csvBytes)), nil
	})
}

// addResources registers the channel and user directories. In
// single-workspace mode the URI uses the Slack subdomain, as it always did;
// in multi-workspace mode it uses the configured workspace name, which is
// unique, and the handlers look the workspace up when they are called.
func (r *registry) addResources() {
	if !r.multi {
		r.addSingleWorkspaceResources(r.entries[0])
		return
	}

	for _, e := range r.entries {
		r.s.AddResource(mcp.NewResource(
			"slack://"+e.name+"/channels",
			"Directory of Slack channels ("+e.name+")",
			mcp.WithResourceDescription("This resource provides a directory of Slack channels in workspace "+e.name+"."),
			mcp.WithMIMEType("text/csv"),
		), func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
			hs := e.handlerSet()
			if hs == nil {
				return nil, e.unavailableError()
			}
			return hs.chans.ChannelsResource(ctx, req)
		})

		r.s.AddResource(mcp.NewResource(
			"slack://"+e.name+"/users",
			"Directory of Slack users ("+e.name+")",
			mcp.WithResourceDescription("This resource provides a directory of Slack users in workspace "+e.name+"."),
			mcp.WithMIMEType("text/csv"),
		), func(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
			hs := e.handlerSet()
			if hs == nil {
				return nil, e.unavailableError()
			}
			return hs.conv.UsersResource(ctx, req)
		})
	}
}

func (r *registry) addSingleWorkspaceResources(st *wsEntry) {
	hs := st.handlerSet()
	p := st.provider()
	logger := r.logger
	logger.Info("Authenticating with Slack API...",
		zap.String("context", "console"),
	)
	ar, err := p.Slack().AuthTest()
	if err != nil {
		logger.Fatal("Failed to authenticate with Slack",
			zap.String("context", "console"),
			zap.Error(err),
		)
	}

	logger.Info("Successfully authenticated with Slack",
		zap.String("context", "console"),
		zap.String("team", ar.Team),
		zap.String("user", ar.User),
		zap.String("enterprise", ar.EnterpriseID),
		zap.String("url", ar.URL),
	)

	ws, err := text.Workspace(ar.URL)
	if err != nil {
		logger.Fatal("Failed to parse workspace from URL",
			zap.String("context", "console"),
			zap.String("url", ar.URL),
			zap.Error(err),
		)
	}

	r.s.AddResource(mcp.NewResource(
		"slack://"+ws+"/channels",
		"Directory of Slack channels",
		mcp.WithResourceDescription("This resource provides a directory of Slack channels."),
		mcp.WithMIMEType("text/csv"),
	), hs.chans.ChannelsResource)

	r.s.AddResource(mcp.NewResource(
		"slack://"+ws+"/users",
		"Directory of Slack users",
		mcp.WithResourceDescription("This resource provides a directory of Slack users."),
		mcp.WithMIMEType("text/csv"),
	), hs.conv.UsersResource)
}
