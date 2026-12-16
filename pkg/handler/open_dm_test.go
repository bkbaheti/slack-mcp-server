package handler

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// dmAPI adds the calls that start a DM and post a message to a SlackAPI.
type dmAPI struct {
	provider.SlackAPI
	st *dmState
}

type dmState struct {
	mu       sync.Mutex
	opens    [][]string // the users of each conversations.open
	openID   string
	openErr  error
	posted   []string          // channels posted to
	updated  []string          // channels an edit was sent to
	byUser   map[string]string // DM ID per user, when set
	userInfo map[string]slack.User
	infos    int
}

func (a dmAPI) OpenConversationContext(_ context.Context, p *slack.OpenConversationParameters) (*slack.Channel, bool, bool, error) {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	a.st.opens = append(a.st.opens, p.Users)
	if a.st.openErr != nil {
		return nil, false, false, a.st.openErr
	}
	c := &slack.Channel{}
	c.ID = a.st.openID
	if d, ok := a.st.byUser[p.Users[0]]; ok {
		c.ID = d
	}
	return c, false, false, nil
}

func (a dmAPI) PostMessageContext(_ context.Context, channel string, _ ...slack.MsgOption) (string, string, error) {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	a.st.posted = append(a.st.posted, channel)
	return channel, "1700000000.000100", nil
}

// UpdateMessageContext records the channel and refuses, as Slack does for a
// user ID that is not a conversation.
func (a dmAPI) UpdateMessageContext(_ context.Context, channel, _ string, _ ...slack.MsgOption) (string, string, string, error) {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	a.st.updated = append(a.st.updated, channel)
	return "", "", "", errors.New("channel_not_found")
}

func (a dmAPI) GetUsersInfo(users ...string) (*[]slack.User, error) {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	a.st.infos++
	if u, ok := a.st.userInfo[users[0]]; ok {
		return &[]slack.User{u}, nil
	}
	return nil, errors.New("user_not_found")
}

func (a dmAPI) GetConversationsContext(context.Context, *slack.GetConversationsParameters) ([]slack.Channel, string, error) {
	return nil, "", nil
}

func (s *dmState) openCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.opens)
}

func newDMState() *dmState {
	return &dmState{openID: "DNEW1", userInfo: map[string]slack.User{}}
}

func harshita() slack.User {
	return slack.User{ID: "U08SCV73LF6", Name: "harshita", RealName: "Harshita Rao"}
}

// seedPeople makes harshita a known user, and optionally gives her a DM.
func seedPeople(p *provider.ApiProvider, withDM bool) {
	u := harshita()
	users := &provider.UsersCache{
		Users:    map[string]slack.User{u.ID: u},
		UsersInv: map[string]string{u.Name: u.ID},
	}
	chans := &provider.ChannelsCache{Channels: map[string]provider.Channel{}, ChannelsInv: map[string]string{}}
	if withDM {
		chans.Channels["DOLD1"] = provider.Channel{ID: "DOLD1", Name: "@harshita", IsIM: true, User: u.ID}
		chans.ChannelsInv["@harshita"] = "DOLD1"
	}
	p.SeedCachesForTest(users, chans)
}

func newConvWithDM(t *testing.T) (*ConversationsHandler, *provider.ApiProvider, *dmState) {
	t.Helper()
	st := newDMState()
	p := provider.NewWithClient("stdio", dmAPI{SlackAPI: uploadAPI{teamID: "T1"}, st: st}, zap.NewNop())
	p.SkipCache()
	return NewConversationsHandler(p, zap.NewNop()), p, st
}

func (e *filesEnv) uploadText(channel string) (*mcp.CallToolResult, error) {
	return e.call(map[string]any{"channel_id": channel, "content": "hello", "filename": "a.txt"})
}

func TestUnitResolveStartChannel(t *testing.T) {
	const uid = "U08SCV73LF6"
	t.Run("user ID with a cached DM uses it and does not call Slack", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, true)
		got, err := ch.resolveStartChannel(context.Background(), uid)
		require.NoError(t, err)
		assert.Equal(t, "DOLD1", got)
		assert.Equal(t, 0, st.openCount())
	})
	t.Run("@handle with a cached DM is the old lookup", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, true)
		got, err := ch.resolveStartChannel(context.Background(), "@harshita")
		require.NoError(t, err)
		assert.Equal(t, "DOLD1", got)
		assert.Equal(t, 0, st.openCount())
	})
	t.Run("user ID with no DM opens one and caches it", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, false)
		got, err := ch.resolveStartChannel(context.Background(), uid)
		require.NoError(t, err)
		assert.Equal(t, "DNEW1", got)
		assert.Equal(t, [][]string{{uid}}, st.opens)

		c := p.ProvideChannelsMaps().Channels["DNEW1"]
		assert.Equal(t, "@harshita", c.Name)
		assert.True(t, c.IsIM)
		assert.Equal(t, uid, c.User)
		assert.Equal(t, "DNEW1", p.ProvideChannelsMaps().ChannelsInv["@harshita"])
		assert.Equal(t, "DM @harshita (DNEW1)", channelLabelFor(p, "DNEW1"))

		// The second call finds the DM in the cache.
		got, err = ch.resolveStartChannel(context.Background(), "@harshita")
		require.NoError(t, err)
		assert.Equal(t, "DNEW1", got)
		assert.Equal(t, 1, st.openCount())
	})
	t.Run("@handle of a known user with no DM opens one", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, false)
		got, err := ch.resolveStartChannel(context.Background(), "@harshita")
		require.NoError(t, err)
		assert.Equal(t, "DNEW1", got)
		assert.Equal(t, [][]string{{uid}}, st.opens)
	})
	t.Run("a user missing from the cache is fetched once", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, false)
		st.userInfo["UNEW0001"] = slack.User{ID: "UNEW0001", Name: "newbie"}
		got, err := ch.resolveStartChannel(context.Background(), "UNEW0001")
		require.NoError(t, err)
		assert.Equal(t, "DNEW1", got)
		assert.Equal(t, "@newbie", p.ProvideChannelsMaps().Channels["DNEW1"].Name)
	})
	t.Run("unknown handle is a clear error and starts no DM", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, false)
		_, err := ch.resolveStartChannel(context.Background(), "@nobody")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `no channel or user named "@nobody"`)
		assert.Equal(t, 0, st.openCount())
	})
	t.Run("unknown user ID is a clear error and starts no DM", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, false)
		_, err := ch.resolveStartChannel(context.Background(), "UGHOST001")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `no channel or user named "UGHOST001"`)
		assert.Equal(t, 0, st.openCount())
	})
	t.Run("Slack refusing conversations.open is returned with context", func(t *testing.T) {
		ch, p, st := newConvWithDM(t)
		seedPeople(p, false)
		st.openErr = errors.New("user_disabled")
		_, err := ch.resolveStartChannel(context.Background(), "@harshita")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not start a DM with @harshita")
		assert.Contains(t, err.Error(), "user_disabled")
		assert.NotContains(t, p.ProvideChannelsMaps().Channels, "DNEW1")
	})
	t.Run("IDs and channel names are not touched", func(t *testing.T) {
		ch, _, st := newConvWithDM(t)
		for _, in := range []string{"C123", "D123", "G123"} {
			got, err := ch.resolveStartChannel(context.Background(), in)
			require.NoError(t, err)
			assert.Equal(t, in, got)
		}
		assert.Equal(t, 0, st.openCount())
	})
}

func TestUnitAddMessageStartsDM(t *testing.T) {
	ch, p, st := newConvWithDM(t)
	seedPeople(p, false)
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")

	res, err := ch.ConversationsAddMessageHandler(context.Background(),
		callToolRequest(map[string]any{"channel_id": "@harshita", "text": "hi"}))
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, []string{"DNEW1"}, st.posted)
	assert.Equal(t, 1, st.openCount())
}

func TestUnitAddMessageAllowListRefusesNewDM(t *testing.T) {
	ch, p, st := newConvWithDM(t)
	seedPeople(p, false)
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "C123")

	_, err := ch.ConversationsAddMessageHandler(context.Background(),
		callToolRequest(map[string]any{"channel_id": "U08SCV73LF6", "text": "hi"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `not allowed for channel "DNEW1"`)
	assert.Equal(t, 1, st.openCount())
	assert.Empty(t, st.posted)
}

func TestUnitAddMessageOpenErrorPostsNothing(t *testing.T) {
	ch, p, st := newConvWithDM(t)
	seedPeople(p, false)
	st.openErr = errors.New("cannot_dm_bot")
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")

	_, err := ch.ConversationsAddMessageHandler(context.Background(),
		callToolRequest(map[string]any{"channel_id": "@harshita", "text": "hi"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not start a DM with @harshita")
	assert.Empty(t, st.posted)
}

func TestUnitUpdateMessageStillRefusesUserID(t *testing.T) {
	ch, p, st := newConvWithDM(t)
	seedPeople(p, false)
	t.Setenv("SLACK_MCP_ADD_MESSAGE_TOOL", "true")

	_, err := ch.ConversationsUpdateMessageHandler(context.Background(),
		callToolRequest(map[string]any{"channel_id": "U08SCV73LF6", "ts": testTs, "text": "x"}))
	require.Error(t, err)
	assert.Equal(t, 0, st.openCount(), "an edit never starts a DM")
	assert.Equal(t, []string{"U08SCV73LF6"}, st.updated, "the ID goes to Slack as it is, as before")
	assert.Empty(t, st.posted)
}

func TestUnitFilesUploadStartsDM(t *testing.T) {
	st := newDMState()
	e := newFilesEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.fh.apiProvider, false)
	t.Setenv(envFilesUploadTool, "DNEW1") // listed channels need no approval

	for _, in := range []string{"U08SCV73LF6", "@harshita"} {
		res, err := e.uploadText(in)
		require.NoError(t, err)
		require.NotNil(t, res)
	}
	assert.Equal(t, "DNEW1", e.slack.completeForm.Get("channel_id"))
	assert.Equal(t, 1, st.openCount(), "the second call finds the DM in the cache")
}

func TestUnitFilesUploadNewDMNeedsApprovalAndNamesThePerson(t *testing.T) {
	st := newDMState()
	e := newFilesEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.fh.apiProvider, false)
	t.Setenv(envFilesUploadTool, "C123") // the new DM is not on the list

	e.ui.answer = respond(mcp.ElicitationResponseActionDecline)
	_, err := e.uploadText("U08SCV73LF6")
	require.Error(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.Contains(t, e.ui.asked[0].Params.Message, "DM @harshita (DNEW1)")
	assert.Equal(t, 0, e.slack.callCount(), "nothing uploaded")
}

func TestUnitFilesUploadAllowListRefusesNewDM(t *testing.T) {
	st := newDMState()
	e := newFilesEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.fh.apiProvider, false)
	t.Setenv(envFilesUploadTool, "!DNEW1")

	_, err := e.uploadText("@harshita")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `not allowed for channel "DNEW1"`)
	assert.Equal(t, 1, st.openCount())
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitFilesUploadOpenErrorUploadsNothing(t *testing.T) {
	st := newDMState()
	st.openErr = errors.New("user_disabled")
	e := newFilesEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.fh.apiProvider, false)
	t.Setenv(envFilesUploadTool, "true")

	_, err := e.uploadText("@harshita")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not start a DM with @harshita")
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitFilesUploadUnknownHandle(t *testing.T) {
	st := newDMState()
	e := newFilesEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.fh.apiProvider, false)
	_, err := e.uploadText("@nobody")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no channel or user named")
	assert.Equal(t, 0, st.openCount())
}

func TestUnitDraftsCreateStartsDM(t *testing.T) {
	st := newDMState()
	e := newDraftsEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.dh.apiProvider, false)

	_, err := e.create(map[string]any{"channel_id": "U08SCV73LF6"})
	require.NoError(t, err)
	assert.Equal(t, 1, st.openCount())
	assert.Equal(t, "DNEW1", e.destination()["channel_id"])
}

func TestUnitDraftsCreateAllowListRefusesNewDM(t *testing.T) {
	st := newDMState()
	e := newDraftsEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.dh.apiProvider, false)
	t.Setenv(envDraftsTool, "C123")

	_, err := e.create(map[string]any{"channel_id": "@harshita"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `not allowed for channel "DNEW1"`)
	assert.Equal(t, 1, st.openCount())
	assert.Equal(t, 0, e.slack.callCount())
}

func TestUnitDraftsCreateOpenErrorCreatesNothing(t *testing.T) {
	st := newDMState()
	st.openErr = errors.New("user_disabled")
	e := newDraftsEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	seedPeople(e.dh.apiProvider, false)

	_, err := e.create(map[string]any{"channel_id": "@harshita"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not start a DM with @harshita")
	assert.Equal(t, 0, e.slack.callCount())
}

// A refresh can replace the channels snapshot after the DM was opened and
// leave the new DM out. The dialog must still name the person.
func TestUnitOpenedDMLabelSurvivesSnapshotReplacement(t *testing.T) {
	ch, p, _ := newConvWithDM(t)
	seedPeople(p, false)
	id, err := ch.resolveStartChannel(context.Background(), "@harshita")
	require.NoError(t, err)
	require.Equal(t, "DNEW1", id)

	p.SeedCachesForTest(nil, &provider.ChannelsCache{Channels: map[string]provider.Channel{}, ChannelsInv: map[string]string{}})
	assert.Equal(t, "DM @harshita (DNEW1)", channelLabelFor(p, "DNEW1"))
}

func TestUnitFilesUploadDialogNamesPersonAfterSnapshotReplacement(t *testing.T) {
	st := newDMState()
	e := newFilesEnvWith(t, func(base provider.SlackAPI) provider.SlackAPI { return dmAPI{SlackAPI: base, st: st} })
	p := e.fh.apiProvider
	seedPeople(p, false)
	t.Setenv(envFilesUploadTool, "C123")
	// The refresh lands right after the open: the new DM is not in it.
	e.ui.answer = func(mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
		return respond(mcp.ElicitationResponseActionDecline)(mcp.ElicitationRequest{})
	}
	_, err := e.fh.conv.resolveStartChannel(context.Background(), "U08SCV73LF6")
	require.NoError(t, err)
	p.SeedCachesForTest(nil, &provider.ChannelsCache{Channels: map[string]provider.Channel{}, ChannelsInv: map[string]string{}})

	_, err = e.uploadText("DNEW1")
	require.Error(t, err)
	require.Len(t, e.ui.asked, 1)
	assert.Contains(t, e.ui.asked[0].Params.Message, "DM @harshita (DNEW1)")
}

// Concurrent opens each keep their DM in the cache.
func TestUnitOpenDMConcurrentKeepsEveryDM(t *testing.T) {
	_, p, st := newConvWithDM(t)
	users := &provider.UsersCache{Users: map[string]slack.User{}, UsersInv: map[string]string{}}
	for _, id := range []string{"UAAA1", "UBBB1", "UCCC1", "UDDD1"} {
		users.Users[id] = slack.User{ID: id, Name: "n" + id}
	}
	p.SeedCachesForTest(users, &provider.ChannelsCache{Channels: map[string]provider.Channel{}, ChannelsInv: map[string]string{}})
	ids := map[string]string{"UAAA1": "DA", "UBBB1": "DB", "UCCC1": "DC", "UDDD1": "DD"}
	st.byUser = ids

	var wg sync.WaitGroup
	for u := range ids {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			_, err := p.OpenDM(context.Background(), u)
			assert.NoError(t, err)
		}(u)
	}
	wg.Wait()
	for u, d := range ids {
		assert.Equal(t, u, p.ProvideChannelsMaps().Channels[d].User)
	}
}
