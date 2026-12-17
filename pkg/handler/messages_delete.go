package handler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/slack-go/slack"
	"go.uber.org/zap"
)

const (
	envDeleteMessageTool        = "SLACK_MCP_DELETE_MESSAGE_TOOL"
	toolNameDeleteMessage       = "conversations_delete_message"
	deleteDecisionDelete        = "delete"
	deleteDecisionKeep          = "keep"
	deleteTextPreviewCharacters = 200

	errMessageKept = "The user kept the message. Do not retry."
	errNoDeleteOK  = "No confirmation was given; the message was not deleted. Do not retry it now."
)

// MessagesHandler serves the conversations_delete_message tool of one
// workspace.
type MessagesHandler struct {
	apiProvider *provider.ApiProvider
	logger      *zap.Logger
	conv        *ConversationsHandler
	ui          UploadInteractor

	authMu sync.Mutex
	auth   *slack.AuthTestResponse
}

// NewMessagesHandler builds the delete handler. The conversations handler is
// used to resolve channel names.
func NewMessagesHandler(p *provider.ApiProvider, logger *zap.Logger, conv *ConversationsHandler, ui UploadInteractor) *MessagesHandler {
	return &MessagesHandler{apiProvider: p, logger: logger, conv: conv, ui: ui}
}

type deleteMessageParams struct {
	channel  string
	ts       string
	threadTs string
}

func deleteMessageConfig() (string, error) {
	cfg := normaliseToolConfig(os.Getenv(envDeleteMessageTool))
	if cfg != "" {
		return cfg, nil
	}
	if !strings.Contains(os.Getenv("SLACK_MCP_ENABLED_TOOLS"), toolNameDeleteMessage) {
		return "", errors.New(
			"by default, the conversations_delete_message tool is disabled to guard Slack workspaces against accidental deletes. " +
				"To enable it, set the SLACK_MCP_DELETE_MESSAGE_TOOL environment variable to true, 1, or a comma separated list of channels, " +
				"e.g. 'SLACK_MCP_DELETE_MESSAGE_TOOL=C1234567890', or 'SLACK_MCP_DELETE_MESSAGE_TOOL=!C1234567890' to block one channel.")
	}
	return "true", nil
}

// ConversationsDeleteMessageHandler deletes a message that the authenticated
// user wrote. It never deletes another person's message, even when the token
// could (workspace admins can).
func (mh *MessagesHandler) ConversationsDeleteMessageHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	mh.logger.Debug("ConversationsDeleteMessageHandler called", zap.Any("params", request.Params))

	if ready, err := mh.apiProvider.IsReady(); !ready {
		mh.logger.Error("API provider not ready", zap.Error(err))
		return nil, err
	}

	cfg, err := deleteMessageConfig()
	if err != nil {
		return nil, err
	}
	params, err := mh.parseParams(ctx, request, cfg)
	if err != nil {
		mh.logger.Warn("conversations_delete_message rejected", zap.Error(err))
		return nil, err
	}

	auth, err := mh.authTest()
	if err != nil {
		return nil, fmt.Errorf("cannot find out who you are in Slack, so nothing was deleted: %w", err)
	}

	msg, err := mh.findMessage(ctx, params)
	if err != nil {
		return nil, err
	}
	if err := checkOwnMessage(msg, auth); err != nil {
		mh.logger.Warn("conversations_delete_message refused", zap.String("channel", params.channel), zap.String("ts", params.ts))
		return nil, err
	}

	if mh.ui.SupportsElicitation(ctx) {
		if err := mh.confirm(ctx, params, msg, auth.Team); err != nil {
			return nil, err
		}
	}

	mh.logger.Info("Deleting Slack message", zap.String("channel", params.channel), zap.String("ts", params.ts))
	if _, _, err := mh.apiProvider.Slack().DeleteMessageContext(ctx, params.channel, params.ts); err != nil {
		mh.logger.Error("Slack DeleteMessageContext failed", zap.Error(err))
		return nil, err
	}
	return mcp.NewToolResultText(fmt.Sprintf("Successfully deleted message in channel %s (ts=%s)", params.channel, params.ts)), nil
}

func (mh *MessagesHandler) parseParams(ctx context.Context, request mcp.CallToolRequest, cfg string) (*deleteMessageParams, error) {
	channel := strings.TrimSpace(request.GetString("channel_id", ""))
	if channel == "" {
		return nil, errors.New("channel_id must be a string")
	}
	channel, err := mh.conv.resolveChannelID(ctx, channel)
	if err != nil {
		return nil, err
	}
	if !channelIDRe.MatchString(channel) {
		return nil, fmt.Errorf("%q is not a Slack channel ID (like C0123456789, D0123456789 or G0123456789)", printable(channel))
	}
	if !isChannelAllowedForConfig(channel, cfg) {
		return nil, fmt.Errorf("conversations_delete_message tool is not allowed for channel %q, applied policy: %s", channel, cfg)
	}

	ts, err := parseTimestampArg(request, "ts")
	if err != nil {
		return nil, err
	}
	if ts == "" {
		return nil, errors.New("ts is required, a timestamp like 1234567890.123456")
	}
	threadTs, err := parseTimestampArg(request, "thread_ts")
	if err != nil {
		return nil, err
	}
	return &deleteMessageParams{channel: channel, ts: ts, threadTs: threadTs}, nil
}

// authTest returns who this token is, from the auth.test answer saved at
// startup. It does not call Slack, so a delete cannot stall on it. A
// successful answer is kept.
func (mh *MessagesHandler) authTest() (*slack.AuthTestResponse, error) {
	mh.authMu.Lock()
	defer mh.authMu.Unlock()
	if mh.auth != nil {
		return mh.auth, nil
	}
	ar, err := mh.apiProvider.CachedAuth()
	if err != nil {
		return nil, err
	}
	if ar == nil || ar.UserID == "" {
		return nil, errors.New("auth.test did not return a user ID")
	}
	mh.auth = ar
	return ar, nil
}

// findMessage reads the message from Slack. It is looked up in the channel
// history first; a thread reply is not in the history, so with thread_ts it
// is looked up in the thread. The returned ts must equal the requested one,
// because Slack answers a history call with the nearest message when there
// is none at that exact time.
func (mh *MessagesHandler) findMessage(ctx context.Context, p *deleteMessageParams) (*slack.Message, error) {
	hist, err := mh.apiProvider.Slack().GetConversationHistoryContext(ctx, &slack.GetConversationHistoryParameters{
		ChannelID: p.channel,
		Latest:    p.ts,
		Inclusive: true,
		Limit:     1,
	})
	if err != nil {
		return nil, fmt.Errorf("cannot read the message, so nothing was deleted: %w", err)
	}
	for i := range hist.Messages {
		if hist.Messages[i].Timestamp == p.ts {
			return &hist.Messages[i], nil
		}
	}

	if p.threadTs != "" {
		msgs, _, _, err := mh.apiProvider.Slack().GetConversationRepliesContext(ctx, &slack.GetConversationRepliesParameters{
			ChannelID: p.channel,
			Timestamp: p.threadTs,
			Latest:    p.ts,
			Oldest:    p.ts,
			Inclusive: true,
			Limit:     1,
		})
		if err != nil {
			return nil, fmt.Errorf("cannot read the thread, so nothing was deleted: %w", err)
		}
		for i := range msgs {
			if msgs[i].Timestamp == p.ts {
				return &msgs[i], nil
			}
		}
	}

	hint := ""
	if p.threadTs == "" {
		hint = " If it is a reply in a thread, also give thread_ts."
	}
	return nil, fmt.Errorf("no message with ts %s found in channel %s, so nothing was deleted.%s", p.ts, p.channel, hint)
}

// checkOwnMessage allows only a message that the authenticated user wrote. A
// message with no user, and a message sent by another bot or app, are refused.
func checkOwnMessage(msg *slack.Message, auth *slack.AuthTestResponse) error {
	if msg.User == "" || msg.User != auth.UserID {
		return errors.New("this message was not written by you, so it was not deleted. conversations_delete_message only deletes your own messages")
	}
	if msg.BotID != "" && msg.BotID != auth.BotID {
		return errors.New("this message was sent by a bot or app, not by you, so it was not deleted. conversations_delete_message only deletes your own messages")
	}
	return nil
}

// confirm asks the human. Only an explicit accept with the decision
// "delete" returns nil.
func (mh *MessagesHandler) confirm(ctx context.Context, p *deleteMessageParams, msg *slack.Message, teamName string) error {
	res, err := askHuman(ctx, mh.ui, mh.buildConfirmation(p, msg, teamName))
	if err != nil {
		mh.logger.Warn("delete confirmation dialog failed", zap.Error(err))
		return errors.New(errNoDeleteOK)
	}
	switch deleteDecision(res) {
	case deleteDecisionDelete:
		return nil
	case decisionNoAnswer:
		return errors.New(errNoDeleteOK)
	default:
		return errors.New(errMessageKept)
	}
}

// deleteDecision turns the dialog answer into a decision. Anything that is not
// an explicit accept with "delete" keeps the message; a cancel, or no answer,
// is decisionNoAnswer because nobody said no.
func deleteDecision(res *mcp.ElicitationResult) string {
	if res == nil || res.Action == mcp.ElicitationResponseActionCancel {
		return decisionNoAnswer
	}
	if res.Action != mcp.ElicitationResponseActionAccept {
		return deleteDecisionKeep
	}
	content, ok := res.Content.(map[string]any)
	if !ok {
		return deleteDecisionKeep
	}
	if d, _ := content["decision"].(string); d == deleteDecisionDelete {
		return deleteDecisionDelete
	}
	return deleteDecisionKeep
}

// buildConfirmation writes the dialog. Claude Code shows only its first three
// lines: what is deleted and where, the start of the text, and the time.
func (mh *MessagesHandler) buildConfirmation(p *deleteMessageParams, msg *slack.Message, teamName string) mcp.ElicitationRequest {
	line1 := "Delete your message in " + channelLabelFor(mh.apiProvider, p.channel)
	if teamName != "" {
		line1 += " in " + printable(teamName)
	}

	var b strings.Builder
	b.WriteString(line1 + "?\n")
	fmt.Fprintf(&b, "Text: %q\n", previewText(msg.Text))
	fmt.Fprintf(&b, "Sent: ts %s\n", p.ts)
	b.WriteString("\nOptions for decision:\n")
	b.WriteString("- delete: delete the message for good.\n")
	b.WriteString("- keep: do not delete it.\n")

	return mcp.ElicitationRequest{Params: mcp.ElicitationParams{
		Message: b.String(),
		RequestedSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"decision": map[string]any{
					"type":        "string",
					"title":       "Decision",
					"description": "delete or keep",
					"enum":        []string{deleteDecisionDelete, deleteDecisionKeep},
					"default":     deleteDecisionKeep,
				},
			},
			"required": []string{"decision"},
		},
	}}
}

// previewText is the first characters of the message on one printable line.
func previewText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	r := []rune(printable(text))
	if len(r) > deleteTextPreviewCharacters {
		return string(r[:deleteTextPreviewCharacters]) + "..."
	}
	return string(r)
}
