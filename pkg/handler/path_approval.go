package handler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/korotovsky/slack-mcp-server/pkg/approvals"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
)

// Shared by files_upload and the drafts tools: opening a local file through
// the hard-deny checks, and asking the human to approve file locations. The
// tools add their own parts (files_upload also approves the channel).

// localFile is a local file that passed every hard-deny check and is open. The
// caller must close file.
type localFile struct {
	file     *os.File
	size     int64
	resolved string // the descriptor's own real path
}

// openLocal resolves path, applies the location, name and size checks, opens
// the file without following symlinks and checks the descriptor again.
func openLocal(guard *uploadGuard, path string) (*localFile, error) {
	resolved, err := guard.resolveFile(path)
	if err != nil {
		return nil, err
	}
	if err := guard.checkName(filepath.Base(resolved)); err != nil {
		return nil, err
	}
	f, size, real, err := guard.openChecked(resolved)
	if err != nil {
		return nil, err
	}
	return &localFile{file: f, size: size, resolved: real}, nil
}

// approverDeps is what the approval flow needs from a handler.
type approverDeps struct {
	ui     UploadInteractor
	store  *approvals.Store
	logger *zap.Logger
	tool   string // for log lines
	// fields are added to the log lines of an approval: channel, resolved
	// paths and sizes. Never content.
	fields []zap.Field
}

// pathsNeedingApproval returns, for each path, whether it is not yet approved
// for the project. With no project nothing can be approved.
func pathsNeedingApproval(store *approvals.Store, project string, paths []string) ([]bool, error) {
	needs := make([]bool, len(paths))
	for i, p := range paths {
		needs[i] = true
		if project != "" {
			ok, err := store.PathApproved(project, p)
			if err != nil {
				return nil, err
			}
			needs[i] = !ok
		}
	}
	return needs, nil
}

// approvalGrant says what allow_always saves.
type approvalGrant struct {
	project   string
	teamID    string   // with channelID: the channel to remember
	channelID string   // empty when no channel needs approval
	paths     []string // resolved paths needing approval; may be empty
}

// askApproval is the one place where a dialog is shown and its answer turned
// into an outcome: it checks that the client can be asked, sends the form,
// reads the decision and, for allow_always, saves the grants. It returns nil
// when the action may go ahead. cannotAsk is the error text for a client that
// cannot show a dialog; denied is the error text for a denial.
func (d approverDeps) askApproval(ctx context.Context, req mcp.ElicitationRequest, canPersist bool, scopes []string, g approvalGrant, cannotAsk, denied string) error {
	if !d.ui.SupportsElicitation(ctx) {
		d.logger.Warn(d.tool+" needs approval but the client cannot be asked", d.fields...)
		return errors.New(cannotAsk)
	}
	res, err := askHuman(ctx, d.ui, req)
	if err != nil {
		d.logger.Warn(d.tool+" approval dialog failed", append(d.fields, zap.Error(err))...)
		return errors.New(errNoApproval)
	}
	decision, scope := parseAnswer(res, canPersist, scopes)
	d.logger.Info(d.tool+" approval answered", append(d.fields, zap.String("decision", decision))...)

	switch decision {
	case decisionAllowOnce:
		return nil
	case decisionAllowAlways:
		grants := grantsFor(scope, g.project, g.paths)
		if len(g.paths) == 0 {
			grants = []*approvals.PathGrant{nil}
		}
		for i, grant := range grants {
			channelID := ""
			if i == 0 {
				channelID = g.channelID
			}
			if err := d.store.Save(g.project, g.teamID, channelID, grant); err != nil {
				d.logger.Error("cannot save the approval", zap.Error(err))
				return fmt.Errorf("the action was approved but the approval could not be saved, so nothing was done: %w", err)
			}
		}
		return nil
	case decisionNoAnswer:
		return errors.New(errNoApproval)
	default:
		return errors.New(denied)
	}
}

// decisionForm appends the decision and path_scope options to the dialog text
// b and returns the form. verb is "upload" or "attach"; remember describes
// what allow_always saves; scopeText describes one path_scope option.
func decisionForm(b *strings.Builder, verb, remember string, canPersist bool, scopes []string, scopeText func(scope string) string) mcp.ElicitationRequest {
	b.WriteString("\nOptions for decision:\n")
	fmt.Fprintf(b, "- allow_once: %s now and remember nothing.\n", verb)
	decisions := []string{decisionAllowOnce}
	if canPersist {
		decisions = append(decisions, decisionAllowAlways)
		fmt.Fprintf(b, "- allow_always: %s now and remember %s for this project, so you are not asked again.\n", verb, remember)
	}
	decisions = append(decisions, decisionDeny)
	fmt.Fprintf(b, "- deny: do not %s.\n", verb)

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
			b.WriteString(scopeText(s))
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
