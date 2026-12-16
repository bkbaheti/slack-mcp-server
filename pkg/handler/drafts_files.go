package handler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
)

// A local file attached to a draft goes through the same hard-deny checks as
// files_upload (upload_guard.go) and the same path approval (project from the
// client's roots, approvals file). No channel approval is asked: nothing is
// posted, the user sends the draft themselves.

// draftFile is one local attachment, already checked and opened. The caller
// must close file.
type draftFile struct {
	file     *os.File
	size     int64
	resolved string // the descriptor's own real path
}

// openDraftFiles checks and opens every path. If any path is refused, nothing
// stays open and the error says which one.
func openDraftFiles(guard *uploadGuard, paths []string) ([]draftFile, error) {
	var files []draftFile
	for _, path := range paths {
		resolved, err := guard.resolveFile(path)
		if err == nil {
			err = guard.checkName(filepath.Base(resolved))
		}
		if err != nil {
			closeDraftFiles(files)
			return nil, err
		}
		f, size, real, err := guard.openChecked(resolved)
		if err != nil {
			closeDraftFiles(files)
			return nil, err
		}
		files = append(files, draftFile{file: f, size: size, resolved: real})
	}
	return files, nil
}

func closeDraftFiles(files []draftFile) {
	for _, f := range files {
		_ = f.file.Close()
	}
}

// authoriseFiles asks the human to approve the file locations that are not
// approved yet. It returns nil when the files may be uploaded.
func (dh *DraftsHandler) authoriseFiles(ctx context.Context, files []draftFile, channel string, guard *uploadGuard) error {
	if len(files) == 0 {
		return nil
	}
	project := projectFromRoots(ctx, dh.ui, dh.logger)

	needs := make([]bool, len(files))
	var needPaths []string
	for i, f := range files {
		needs[i] = true
		if project != "" {
			ok, err := dh.store.PathApproved(project, f.resolved)
			if err != nil {
				return err
			}
			needs[i] = !ok
		}
		if needs[i] {
			needPaths = append(needPaths, f.resolved)
		}
	}
	if len(needPaths) == 0 {
		dh.logger.Info("draft attachments approved by saved approvals",
			zap.Int("files", len(files)), zap.String("project", project))
		return nil
	}

	if !dh.ui.SupportsElicitation(ctx) {
		dh.logger.Warn("draft attachments need approval but the client cannot be asked", zap.String("channel", channel))
		return errors.New(errNoApproval)
	}

	canPersist := project != ""
	var scopes []string
	if canPersist {
		scopes = offeredPathScopes(guard, project, needPaths)
	}
	_, teamName := dh.teamInfo.get(ctx, dh.apiProvider, dh.logger)
	req := buildDraftFilesElicitation(files, needs, channelLabelFor(dh.apiProvider, channel), teamName, project, canPersist, scopes)

	res, err := askHuman(ctx, dh.ui, req)
	if err != nil {
		dh.logger.Warn("draft attachments approval dialog failed", zap.Error(err))
		return errors.New(errNoApproval)
	}
	decision, scope := parseAnswer(res, canPersist, scopes)
	dh.logger.Info("draft attachments approval answered",
		zap.String("decision", decision), zap.String("channel", channel), zap.Int("files", len(files)))

	switch decision {
	case decisionAllowOnce:
		return nil
	case decisionAllowAlways:
		for _, grant := range grantsFor(scope, project, needPaths) {
			if err := dh.store.Save(project, "", "", grant); err != nil {
				dh.logger.Error("cannot save the approval", zap.Error(err))
				return fmt.Errorf("the files were approved but the approval could not be saved, so nothing was uploaded: %w", err)
			}
		}
		return nil
	case decisionNoAnswer:
		return errors.New(errNoApproval)
	default:
		return errors.New(errDraftsAttachDenied)
	}
}

// buildDraftFilesElicitation writes the dialog. Claude Code shows only the
// first three lines, so they say what matters: how many files go to which
// draft, which files, and what needs approval.
func buildDraftFilesElicitation(files []draftFile, needs []bool, channelLabel, teamName, project string, canPersist bool, scopes []string) mcp.ElicitationRequest {
	var b strings.Builder

	noun := "files"
	if len(files) == 1 {
		noun = "file"
	}
	line1 := fmt.Sprintf("Attach %d %s to a draft in %s", len(files), noun, channelLabel)
	if teamName != "" {
		line1 += " in " + printable(teamName)
	}
	b.WriteString(line1 + "?\n")

	names := make([]string, len(files))
	for i, f := range files {
		names[i] = fmt.Sprintf("%s (%s)", printable(filepath.Base(f.resolved)), humanBytes(f.size))
	}
	fmt.Fprintf(&b, "Files: %s. Nothing is posted: they stay private until you send the draft.\n", strings.Join(names, ", "))

	proj := "none (this client reported no folder, so approvals cannot be saved)"
	if project != "" {
		proj = printable(project)
	}
	fmt.Fprintf(&b, "Needs approval: file location. Project folder: %s\n", proj)

	b.WriteString("\nDetails\n")
	if teamName != "" {
		fmt.Fprintf(&b, "Workspace: %s\n", printable(teamName))
	}
	fmt.Fprintf(&b, "Draft in: %s\n", channelLabel)
	for i, f := range files {
		fmt.Fprintf(&b, "File %d: %s, %d bytes%s\n", i+1, printable(f.resolved), f.size, needsTag(needs[i]))
	}

	b.WriteString("\nOptions for decision:\n")
	b.WriteString("- allow_once: attach now and remember nothing.\n")
	decisions := []string{decisionAllowOnce}
	if canPersist {
		decisions = append(decisions, decisionAllowAlways)
		b.WriteString("- allow_always: attach now and remember the file location chosen in path_scope for this project, so you are not asked again.\n")
	}
	decisions = append(decisions, decisionDeny)
	b.WriteString("- deny: do not attach.\n")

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
				b.WriteString("- file: only the files listed above\n")
			case pathScopeFolder:
				b.WriteString("- folder: every file in the folders of the files listed above, and below\n")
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
