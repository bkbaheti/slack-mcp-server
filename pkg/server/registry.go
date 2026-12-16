package server

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/gocarina/gocsv"
	"github.com/korotovsky/slack-mcp-server/pkg/handler"
	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/korotovsky/slack-mcp-server/pkg/text"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"go.uber.org/zap"
)

// ToolWorkspacesList is registered only in multi-workspace mode.
const ToolWorkspacesList = "workspaces_list"

// Workspace is one workspace handed to the server. Provider is nil and Err is
// set when the workspace failed to start. In single-workspace mode Name is empty.
type Workspace struct {
	Name     string
	Provider *provider.ApiProvider
	Err      error
}

// handlerSet is the handlers of one workspace. Each keeps its own provider.
type handlerSet struct {
	conv  *handler.ConversationsHandler
	chans *handler.ChannelsHandler
	ugs   *handler.UsergroupsHandler
	saved *handler.SavedHandler // nil unless the token supports saved items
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

func bindSaved(m toolMethod[*handler.SavedHandler]) handlerPicker {
	return bindMethod(func(hs *handlerSet) *handler.SavedHandler { return hs.saved }, m)
}

// requirement says whether a workspace's token can use a tool.
type requirement func(*provider.ApiProvider) bool

// requireUserToken excludes bot tokens (no search or unread tracking).
func requireUserToken(p *provider.ApiProvider) bool { return !p.IsBotToken() }

// requireBrowserToken keeps only xoxc/xoxd session tokens (saved items).
func requireBrowserToken(p *provider.ApiProvider) bool { return !p.IsBotToken() && !p.IsOAuth() }

// workspaceState is a started workspace: its entry for the router plus what
// the server needs to register tools and resources.
type workspaceState struct {
	*wsEntry
	prov     *provider.ApiProvider
	handlers *handlerSet
	team     string
	teamID   string
	user     string
	userID   string
}

// registry registers tools on the MCP server. In single-workspace mode it
// registers each tool exactly as before; in multi-workspace mode it registers
// each tool once, behind the router, with a workspace argument.
type registry struct {
	s      *server.MCPServer
	logger *zap.Logger
	multi  bool

	states      []*workspaceState
	router      *router
	defaultName string
}

func newRegistry(s *server.MCPServer, workspaces []Workspace, defaultName string, multi bool, logger *zap.Logger) *registry {
	reg := &registry{s: s, logger: logger, multi: multi, defaultName: defaultName}

	entries := make([]*wsEntry, 0, len(workspaces))
	for _, w := range workspaces {
		st := &workspaceState{wsEntry: &wsEntry{name: w.Name, err: w.Err, tools: map[string]server.ToolHandlerFunc{}}}
		if w.Err == nil && w.Provider != nil {
			p := w.Provider
			st.prov = p
			st.channels = p.ProvideChannelsMaps
			st.handlers = newHandlerSet(p, logger)
			if ar, err := p.Slack().AuthTest(); err == nil && ar != nil {
				st.team, st.teamID, st.user, st.userID = ar.Team, ar.TeamID, ar.User, ar.UserID
			}
		} else if w.Err == nil {
			st.err = fmt.Errorf("no provider")
		}
		reg.states = append(reg.states, st)
		entries = append(entries, st.wsEntry)
	}
	reg.router = &router{entries: entries, defaultName: defaultName}
	return reg
}

func newHandlerSet(p *provider.ApiProvider, logger *zap.Logger) *handlerSet {
	hs := &handlerSet{
		conv:  handler.NewConversationsHandler(p, logger),
		chans: handler.NewChannelsHandler(p, logger),
		ugs:   handler.NewUsergroupsHandler(p, logger),
	}
	if requireBrowserToken(p) {
		hs.saved = handler.NewSavedHandler(p, logger, hs.conv)
	}
	return hs
}

func (r *registry) started() []*workspaceState {
	var out []*workspaceState
	for _, st := range r.states {
		if st.err == nil && st.prov != nil {
			out = append(out, st)
		}
	}
	return out
}

// add registers a tool. A workspace whose token fails a requirement does not
// get the tool; if no workspace can use it, the tool is not listed at all.
func (r *registry) add(tool mcp.Tool, pick handlerPicker, reqs ...requirement) {
	var supporting []*workspaceState
	for _, st := range r.started() {
		ok := true
		for _, req := range reqs {
			ok = ok && req(st.prov)
		}
		if ok {
			supporting = append(supporting, st)
		}
	}
	if len(supporting) == 0 {
		return
	}

	if !r.multi {
		r.s.AddTool(tool, pick(supporting[0].handlers))
		return
	}

	for _, st := range supporting {
		st.tools[tool.Name] = pick(st.handlers)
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
	parts := make([]string, len(r.states))
	for i, st := range r.states {
		if st.team != "" {
			parts[i] = st.name + " = " + st.team
		} else {
			parts[i] = st.name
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

func (st *workspaceState) status() string {
	if st.err != nil {
		return "error: " + st.err.Error()
	}
	if ready, _ := st.prov.IsReady(); ready {
		return "ready"
	}
	return "starting"
}

// addWorkspacesList registers the workspaces_list tool (multi-workspace mode only).
func (r *registry) addWorkspacesList() {
	tool := mcp.NewTool(ToolWorkspacesList,
		mcp.WithDescription("List the configured Slack workspaces: name (use it as the workspace argument), Slack team, user, whether it is the default, and its status (ready, starting, or error: <reason>)."),
		mcp.WithTitleAnnotation("List Workspaces"),
		mcp.WithReadOnlyHintAnnotation(true),
	)
	r.s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		rows := make([]workspacesListRow, 0, len(r.states))
		for _, st := range r.states {
			rows = append(rows, workspacesListRow{
				Name:    st.name,
				Team:    st.team,
				TeamID:  st.teamID,
				User:    st.user,
				UserID:  st.userID,
				Default: strconv.FormatBool(st.name == r.defaultName),
				Status:  st.status(),
			})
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
// unique.
func (r *registry) addResources() {
	if !r.multi {
		r.addSingleWorkspaceResources(r.started()[0])
		return
	}

	for _, st := range r.started() {
		r.s.AddResource(mcp.NewResource(
			"slack://"+st.name+"/channels",
			"Directory of Slack channels ("+st.name+")",
			mcp.WithResourceDescription("This resource provides a directory of Slack channels in workspace "+st.name+"."),
			mcp.WithMIMEType("text/csv"),
		), st.handlers.chans.ChannelsResource)

		r.s.AddResource(mcp.NewResource(
			"slack://"+st.name+"/users",
			"Directory of Slack users ("+st.name+")",
			mcp.WithResourceDescription("This resource provides a directory of Slack users in workspace "+st.name+"."),
			mcp.WithMIMEType("text/csv"),
		), st.handlers.conv.UsersResource)
	}
}

func (r *registry) addSingleWorkspaceResources(st *workspaceState) {
	logger := r.logger
	logger.Info("Authenticating with Slack API...",
		zap.String("context", "console"),
	)
	ar, err := st.prov.Slack().AuthTest()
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
	), st.handlers.chans.ChannelsResource)

	r.s.AddResource(mcp.NewResource(
		"slack://"+ws+"/users",
		"Directory of Slack users",
		mcp.WithResourceDescription("This resource provides a directory of Slack users."),
		mcp.WithMIMEType("text/csv"),
	), st.handlers.conv.UsersResource)
}
