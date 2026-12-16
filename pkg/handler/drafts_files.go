package handler

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
)

// A local file attached to a draft goes through the same hard-deny checks as
// files_upload (openLocal) and the same path approval (askApproval). No
// channel approval is asked: nothing is posted, the user sends the draft
// themselves.

// maxDraftFiles is the most local files one draft takes.
const maxDraftFiles = 10

// openDraftFiles checks and opens every path. Repeated paths (also when they
// resolve to the same file) count once. If any path is refused, nothing stays
// open and the error says which one.
func openDraftFiles(guard *uploadGuard, paths []string) ([]*localFile, error) {
	var files []*localFile
	given, opened := map[string]bool{}, map[string]bool{}
	for _, path := range paths {
		if given[path] {
			continue
		}
		given[path] = true
		if len(given) > maxDraftFiles {
			closeDraftFiles(files)
			return nil, fmt.Errorf("a draft takes at most %d local files", maxDraftFiles)
		}
		lf, err := openLocal(guard, path)
		if err != nil {
			closeDraftFiles(files)
			return nil, err
		}
		if opened[lf.resolved] {
			_ = lf.file.Close()
			continue
		}
		opened[lf.resolved] = true
		files = append(files, lf)
	}
	return files, nil
}

func closeDraftFiles(files []*localFile) {
	for _, f := range files {
		_ = f.file.Close()
	}
}

// authoriseFiles asks the human to approve the file locations that are not
// approved yet. It returns nil when the files may be uploaded.
func (dh *DraftsHandler) authoriseFiles(ctx context.Context, files []*localFile, channel string, guard *uploadGuard) error {
	if len(files) == 0 {
		return nil
	}
	project := projectFromRoots(ctx, dh.ui, dh.logger)

	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.resolved
	}
	needs, err := pathsNeedingApproval(dh.store, project, paths)
	if err != nil {
		return err
	}
	var needPaths []string
	for i, n := range needs {
		if n {
			needPaths = append(needPaths, paths[i])
		}
	}
	if len(needPaths) == 0 {
		dh.logger.Info("draft attachments approved by saved approvals",
			zap.Int("files", len(files)), zap.String("project", project))
		return nil
	}

	canPersist := project != ""
	var scopes []string
	if canPersist {
		scopes = offeredPathScopes(guard, project, needPaths)
	}
	_, teamName := dh.teamInfo.get(ctx, dh.apiProvider, dh.logger)
	req := buildDraftFilesElicitation(files, needs, needPaths, channelLabelFor(dh.apiProvider, channel), teamName, project, canPersist, scopes)

	var sizes []int64
	for _, f := range files {
		sizes = append(sizes, f.size)
	}
	deps := approverDeps{ui: dh.ui, store: dh.store, logger: dh.logger, tool: "drafts_create",
		fields: []zap.Field{zap.String("channel", channel), zap.Strings("paths", needPaths), zap.Int64s("sizes", sizes)}}
	return deps.askApproval(ctx, req, canPersist, scopes,
		approvalGrant{project: project, paths: needPaths}, errNoApproval, errDraftsAttachDenied)
}

// buildDraftFilesElicitation writes the dialog. Claude Code shows only the
// first three lines, so they say what matters: which files go to which draft,
// and what needs approval.
func buildDraftFilesElicitation(files []*localFile, needs []bool, needPaths []string, channelLabel, teamName, project string, canPersist bool, scopes []string) mcp.ElicitationRequest {
	var b strings.Builder

	var total int64
	names := make([]string, len(files))
	for i, f := range files {
		total += f.size
		names[i] = fmt.Sprintf("%s (%s)", printable(filepath.Base(f.resolved)), humanBytes(f.size))
	}
	line1 := "Attach " + names[0]
	if len(files) > 1 {
		line1 = fmt.Sprintf("Attach %d files (%s total)", len(files), humanBytes(total))
	}
	line1 += " to a draft in " + channelLabel
	if teamName != "" {
		line1 += " in " + printable(teamName)
	}
	b.WriteString(line1 + "?\n")

	if len(files) > 1 {
		fmt.Fprintf(&b, "Files: %s. Nothing is posted: they stay private until you send the draft.\n", strings.Join(names, ", "))
	} else {
		b.WriteString("Nothing is posted: the file stays private until you send the draft.\n")
	}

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

	return decisionForm(&b, "attach", "the file location chosen in path_scope", canPersist, scopes, func(scope string) string {
		switch scope {
		case pathScopeFile:
			return "- file: only the files that need approval, as listed above\n"
		case pathScopeFolder:
			var dirs []string
			for _, g := range grantsFor(pathScopeFolder, project, needPaths) {
				dirs = append(dirs, printable(g.Path))
			}
			return fmt.Sprintf("- folder: every file in %s and below\n", strings.Join(dirs, ", "))
		default:
			return fmt.Sprintf("- project: every file in %s and below\n", printable(project))
		}
	})
}
