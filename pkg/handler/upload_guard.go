package handler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/korotovsky/slack-mcp-server/pkg/approvals"
)

// The checks in this file are the hard deny of the upload tools: nothing here
// can be approved by the human. They run before any approval dialog.

const (
	envFilesUploadMaxBytes      = "SLACK_MCP_FILES_UPLOAD_MAX_BYTES"
	envFilesUploadDenyExtension = "SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS"

	defaultFilesUploadMaxBytes int64 = 25 * 1024 * 1024
)

// protectedHomeFolders are folders under the home folder that hold secrets or
// this server's own configuration, as slash-separated paths.
var protectedHomeFolders = []string{
	".ssh",
	".gnupg",
	".aws",
	".azure",
	".kube",
	".docker",
	".config/gcloud",
	".config/gh",
	".password-store",
	".config/slack-mcp",
	".claude",
	".claude.json",
	"Library/Keychains",
	"Library/Cookies",
	"Library/LaunchAgents",
	"Library/Application Support/Google/Chrome",
	"Library/Application Support/Firefox",
}

// protectedAbsoluteFolders are protected as they are. /dev and /proc also
// close the door on /dev/fd/N, which is a regular file on macOS.
var protectedAbsoluteFolders = []string{"/etc", "/private/etc", "/dev", "/proc"}

// caseInsensitiveFS says that paths are compared without case, as on the
// default macOS and Windows file systems. EvalSymlinks keeps the case the
// caller gave, so $HOME/.SSH would otherwise slip past a case-sensitive check.
// It is a variable so tests can switch it.
var caseInsensitiveFS = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

func pathParts(p string) []string {
	var parts []string
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(p)), "/") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func samePart(a, b string) bool {
	if caseInsensitiveFS {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// insideFold reports whether target is dir or below it, comparing whole path
// parts, without case where the file system ignores it.
func insideFold(dir, target string) bool {
	d, t := pathParts(dir), pathParts(target)
	if len(t) < len(d) {
		return false
	}
	for i := range d {
		if !samePart(d[i], t[i]) {
			return false
		}
	}
	return true
}

var prohibitedExtensions = []string{
	".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".kdb",
	".ppk", ".gpg", ".pgp", ".asc", ".ovpn", ".mobileprovision", ".tfstate",
}

// prohibitedNames are matched on the whole lower-cased file name, so
// id_rsa.pub is not caught by id_rsa.
var prohibitedNames = []string{
	".env", ".envrc", ".netrc", ".npmrc", ".pypirc", ".git-credentials",
	".htpasswd", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials",
	".bash_history", ".zsh_history",
}

// uploadGuard holds the hard-deny settings read from the environment.
type uploadGuard struct {
	home          string
	maxBytes      int64
	extraDenyExts []string
	// extraProtected are this server's own files outside ~/.config/slack-mcp:
	// the workspaces file (it holds tokens) and the approvals file.
	extraProtected []string
}

// newUploadGuard reads the upload limits from the environment. The home
// folder comes from os.UserHomeDir, so tests set HOME.
func newUploadGuard() (*uploadGuard, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, errors.New("cannot find the home folder, so the protected locations cannot be checked: refusing to upload files")
	}
	g := &uploadGuard{home: filepath.Clean(home), maxBytes: defaultFilesUploadMaxBytes}

	if raw := strings.TrimSpace(os.Getenv(envFilesUploadMaxBytes)); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("%s must be a positive number of bytes, got %q", envFilesUploadMaxBytes, raw)
		}
		g.maxBytes = n
	}
	if wf := strings.TrimSpace(os.Getenv("SLACK_MCP_WORKSPACES_FILE")); wf != "" {
		if abs, err := filepath.Abs(wf); err == nil {
			g.extraProtected = append(g.extraProtected, abs)
		}
	}
	if af, err := approvals.ResolvePath(os.Getenv("SLACK_MCP_APPROVALS_FILE")); err == nil {
		if abs, err := filepath.Abs(af); err == nil {
			g.extraProtected = append(g.extraProtected, abs)
		}
	}
	for _, e := range strings.Split(os.Getenv(envFilesUploadDenyExtension), ",") {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		g.extraDenyExts = append(g.extraDenyExts, e)
	}
	return g, nil
}

// checkName refuses prohibited file names and extensions (case-insensitive).
func (g *uploadGuard) checkName(name string) error {
	lower := strings.ToLower(filepath.Base(name))
	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		return fmt.Errorf("files named %q are never uploaded: they usually hold secrets", filepath.Base(name))
	}
	for _, n := range prohibitedNames {
		if lower == n {
			return fmt.Errorf("files named %q are never uploaded: they usually hold secrets", filepath.Base(name))
		}
	}
	ext := filepath.Ext(lower)
	if ext == "" {
		return nil
	}
	for _, e := range prohibitedExtensions {
		if ext == e {
			return fmt.Errorf("files with the extension %s are never uploaded: they usually hold keys or secrets", ext)
		}
	}
	for _, e := range g.extraDenyExts {
		if ext == e {
			return fmt.Errorf("files with the extension %s are blocked by %s", ext, envFilesUploadDenyExtension)
		}
	}
	return nil
}

// checkSize refuses sizes over the limit.
func (g *uploadGuard) checkSize(size int64) error {
	if size > g.maxBytes {
		return fmt.Errorf("the upload is %d bytes, over the limit of %d bytes (%s)", size, g.maxBytes, envFilesUploadMaxBytes)
	}
	return nil
}

// protectedRoots lists each protected location in its plain form and with
// symlinks resolved, because a temp or home folder can itself sit behind a
// symlink (/etc is /private/etc on macOS).
func (g *uploadGuard) protectedRoots() []string {
	var roots []string
	add := func(p string) {
		p = filepath.Clean(p)
		roots = append(roots, p)
		if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
			roots = append(roots, real)
		}
	}
	homes := []string{g.home}
	if real, err := filepath.EvalSymlinks(g.home); err == nil && real != g.home {
		homes = append(homes, real)
	}
	for _, h := range homes {
		for _, rel := range protectedHomeFolders {
			add(filepath.Join(h, filepath.FromSlash(rel)))
		}
	}
	for _, a := range protectedAbsoluteFolders {
		add(a)
	}
	for _, x := range g.extraProtected {
		add(x)
	}
	return roots
}

func hasGitComponent(p string) bool {
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if samePart(part, ".git") {
			return true
		}
	}
	return false
}

// checkLocation refuses protected folders and any path inside a .git folder.
func (g *uploadGuard) checkLocation(p string) error {
	p = filepath.Clean(p)
	if hasGitComponent(p) {
		return fmt.Errorf("files inside a .git folder are never uploaded: %s", p)
	}
	for _, root := range g.protectedRoots() {
		if insideFold(root, p) {
			return fmt.Errorf("files in %s are never uploaded: it is a protected location", root)
		}
	}
	return nil
}

// resolveFile turns a model-supplied path into a resolved absolute path of a
// regular file and applies the location, name and size checks to it. The
// given path is checked as well as the resolved one.
func (g *uploadGuard) resolveFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("file_path must be an absolute path, got %q", path)
	}
	clean := filepath.Clean(path)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("cannot access file_path %q: %w", path, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("cannot stat file_path %q: %w", path, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("file_path %q is a folder: upload one file at a time", path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("file_path %q is not a regular file", path)
	}
	if err := g.checkLocation(clean); err != nil {
		return "", err
	}
	if err := g.checkLocation(resolved); err != nil {
		return "", err
	}
	if err := g.checkName(filepath.Base(clean)); err != nil {
		return "", err
	}
	if err := g.checkName(filepath.Base(resolved)); err != nil {
		return "", err
	}
	if err := g.checkSize(info.Size()); err != nil {
		return "", err
	}
	return resolved, nil
}

// descriptorPathFn is a variable so tests can make it fail.
var descriptorPathFn = descriptorPath

// openChecked opens an already-resolved file and checks it again on the open
// descriptor: a path swapped after resolveFile cannot slip through, because
// everything after this works off the descriptor. It returns the descriptor,
// its size and the descriptor's own real path, which has passed the location
// and name checks again: a parent folder swapped for a symlink between the
// first check and the open shows up there. Adapted from upstream
// korotovsky/slack-mcp-server#334.
func (g *uploadGuard) openChecked(resolved string) (*os.File, int64, string, error) {
	f, err := os.OpenFile(resolved, os.O_RDONLY|openUploadExtraFlags, 0)
	if err != nil {
		return nil, 0, "", fmt.Errorf("cannot open %q: %w", resolved, err)
	}
	fail := func(err error) (*os.File, int64, string, error) {
		_ = f.Close()
		return nil, 0, "", err
	}

	info, err := f.Stat()
	if err != nil {
		return fail(fmt.Errorf("cannot stat %q: %w", resolved, err))
	}
	if !info.Mode().IsRegular() {
		return fail(fmt.Errorf("%q is not a regular file", resolved))
	}
	if n, ok := linkCount(info); ok && n > 1 {
		return fail(fmt.Errorf("%q has %d hard links and is refused: a hard link can hide a protected file behind another name", resolved, n))
	}
	if err := g.checkSize(info.Size()); err != nil {
		return fail(err)
	}
	if info.Size() == 0 {
		return fail(fmt.Errorf("file %q is empty, Slack rejects zero-length uploads", resolved))
	}

	real, err := descriptorPathFn(f, resolved)
	if err != nil {
		return fail(fmt.Errorf("cannot confirm where %q really is, refusing to upload it: %w", resolved, err))
	}
	if err := g.checkLocation(real); err != nil {
		return fail(err)
	}
	if err := g.checkName(filepath.Base(real)); err != nil {
		return fail(err)
	}
	return f, info.Size(), real, nil
}
