// Package approvals keeps the channels and file locations a human has
// approved for file uploads, per project.
//
// There is deliberately no tool that adds an approval: the server saves one
// only after the human answers an elicitation dialog. To remove an approval,
// edit the file.
package approvals

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	// FileVersion is the value of the "version" field the store writes.
	FileVersion = 1

	// ScopeFile approves exactly one file.
	ScopeFile = "file"
	// ScopeFolder approves a folder and everything below it.
	ScopeFolder = "folder"

	fileMode = 0o600
	dirMode  = 0o700
)

// PathGrant is one approved file or folder.
type PathGrant struct {
	Path  string `json:"path"`
	Scope string `json:"scope"`
}

// Project is what is approved for one project folder.
type Project struct {
	// Channels maps a Slack team ID to approved channel IDs.
	Channels map[string][]string `json:"channels,omitempty"`
	Paths    []PathGrant         `json:"paths,omitempty"`
}

// File is the JSON document on disk.
type File struct {
	Version  int                 `json:"version"`
	Projects map[string]*Project `json:"projects"`
}

// Store reads and writes the approvals file. Every read goes to the disk, so
// an approval removed by editing the file takes effect on the next upload.
type Store struct {
	path string
	mu   sync.Mutex
}

// New returns a store for the file at path. The file is not touched until the
// first read or write.
func New(path string) *Store { return &Store{path: path} }

// DefaultPath is ~/.config/slack-mcp/approvals.json.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot find the home folder for the approvals file: %w", err)
	}
	return filepath.Join(home, ".config", "slack-mcp", "approvals.json"), nil
}

// ResolvePath returns the approvals file to use: configured (the value of
// SLACK_MCP_APPROVALS_FILE, with a leading ~ expanded) or the default.
func ResolvePath(configured string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return DefaultPath()
	}
	if configured == "~" || strings.HasPrefix(configured, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot expand ~ in the approvals file path: %w", err)
		}
		return filepath.Join(home, strings.TrimPrefix(configured, "~")), nil
	}
	return filepath.Clean(configured), nil
}

// Path returns the file the store uses.
func (s *Store) Path() string { return s.path }

func (s *Store) load() (*File, error) {
	if s.path == "" {
		return nil, errors.New("no approvals file is configured")
	}
	if info, err := os.Stat(s.path); err == nil {
		// Anyone who can write this file can approve uploads: refuse it.
		if info.Mode().Perm()&0o022 != 0 {
			return nil, fmt.Errorf("the approvals file %s can be written by other users (mode %o): run chmod 600 on it", s.path, info.Mode().Perm())
		}
		if !ownedByCurrentUser(info) {
			return nil, fmt.Errorf("the approvals file %s belongs to another user", s.path)
		}
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return &File{Version: FileVersion, Projects: map[string]*Project{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the approvals file %s: %w", s.path, err)
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		// Never overwrite a file we cannot read: the human may be mid-edit.
		return nil, fmt.Errorf("the approvals file %s is not valid JSON, fix or delete it: %w", s.path, err)
	}
	if f.Version != FileVersion {
		return nil, fmt.Errorf("the approvals file %s has version %d, this server understands version %d", s.path, f.Version, FileVersion)
	}
	if f.Projects == nil {
		f.Projects = map[string]*Project{}
	}
	return &f, nil
}

// ChannelApproved reports whether channelID is approved for the project and team.
func (s *Store) ChannelApproved(project, teamID, channelID string) (bool, error) {
	if project == "" || teamID == "" || channelID == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return false, err
	}
	p := f.Projects[project]
	return p != nil && slices.Contains(p.Channels[teamID], channelID), nil
}

// PathApproved reports whether the resolved absolute path equals an approved
// file or is inside an approved folder of the project.
func (s *Store) PathApproved(project, resolvedPath string) (bool, error) {
	if project == "" || resolvedPath == "" {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return false, err
	}
	p := f.Projects[project]
	if p == nil {
		return false, nil
	}
	for _, g := range p.Paths {
		if GrantCovers(g, resolvedPath) {
			return true, nil
		}
	}
	return false, nil
}

// GrantCovers reports whether the grant covers the resolved absolute path.
// Folders match on whole path parts: /a/b does not cover /a/bc. The grant's
// own path is resolved through symlinks first, so a grant saved through a
// symlinked folder still matches the real file path.
func GrantCovers(g PathGrant, resolvedPath string) bool {
	base := filepath.Clean(g.Path)
	if !filepath.IsAbs(base) {
		return false
	}
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	target := filepath.Clean(resolvedPath)
	switch g.Scope {
	case ScopeFile:
		return base == target
	case ScopeFolder:
		return PathInside(base, target)
	default:
		return false
	}
}

// PathInside reports whether target is dir itself or below it, comparing whole
// path parts.
func PathInside(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !startsWithParent(rel)
}

func startsWithParent(rel string) bool {
	return len(rel) > 2 && rel[:2] == ".." && rel[2] == filepath.Separator
}

// Save records approvals for a project: channelID under teamID (skipped when
// either is empty) and the path grant (skipped when nil). Duplicates are not
// added. The file is replaced atomically.
func (s *Store) Save(project, teamID, channelID string, grant *PathGrant) error {
	if project == "" {
		return errors.New("cannot save an approval without a project")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := s.load()
	if err != nil {
		return err
	}
	p := f.Projects[project]
	if p == nil {
		p = &Project{}
		f.Projects[project] = p
	}
	if channelID != "" && teamID != "" {
		if p.Channels == nil {
			p.Channels = map[string][]string{}
		}
		if !slices.Contains(p.Channels[teamID], channelID) {
			p.Channels[teamID] = append(p.Channels[teamID], channelID)
		}
	}
	if grant != nil && !slices.Contains(p.Paths, *grant) {
		p.Paths = append(p.Paths, *grant)
	}
	return s.write(f)
}

func (s *Store) write(f *File) error {
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	// An older, looser folder is tightened. Not ours to change? Then the
	// chmod fails and the file mode (0600) still protects the content.
	if info, err := os.Stat(dir); err == nil && info.Mode().Perm() != dirMode && ownedByCurrentUser(info) {
		_ = os.Chmod(dir, dirMode)
	}
	tmp, err := os.CreateTemp(dir, ".approvals-*.tmp")
	if err != nil {
		return fmt.Errorf("cannot write the approvals file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(fileMode); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		cleanup()
		return fmt.Errorf("cannot replace the approvals file: %w", err)
	}
	return nil
}
