package handler

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// guardHome points HOME at a temp folder and returns it with a guard.
func guardHome(t *testing.T) (string, *uploadGuard) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	g, err := newUploadGuard()
	require.NoError(t, err)
	return home, g
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestUnitUploadGuardProtectedFolders(t *testing.T) {
	home, g := guardHome(t)

	for _, rel := range protectedHomeFolders {
		t.Run(rel, func(t *testing.T) {
			p := filepath.Join(home, filepath.FromSlash(rel))
			if !strings.HasSuffix(rel, ".json") {
				p = filepath.Join(p, "notes.txt")
			}
			writeFile(t, p, "x")
			_, err := g.resolveFile(p)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "protected location")
		})
	}
}

func TestUnitUploadGuardSymlinkIntoProtectedFolder(t *testing.T) {
	home, g := guardHome(t)
	secret := filepath.Join(home, ".ssh", "config")
	writeFile(t, secret, "Host *")

	outside := t.TempDir()
	link := filepath.Join(outside, "innocent.txt")
	require.NoError(t, os.Symlink(secret, link))

	_, err := g.resolveFile(link)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "protected location")

	// A symlinked folder pointing into a protected folder.
	dirLink := filepath.Join(outside, "dir")
	require.NoError(t, os.Symlink(filepath.Join(home, ".ssh"), dirLink))
	_, err = g.resolveFile(filepath.Join(dirLink, "config"))
	require.Error(t, err)
}

func TestUnitUploadGuardGitFolder(t *testing.T) {
	home, g := guardHome(t)
	p := filepath.Join(home, "proj", ".git", "config")
	writeFile(t, p, "x")
	_, err := g.resolveFile(p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), ".git")

	ok := filepath.Join(home, "proj", ".github", "workflow.txt")
	writeFile(t, ok, "x")
	_, err = g.resolveFile(ok)
	assert.NoError(t, err, ".github is not .git")
}

func TestUnitUploadGuardProtectedNamesAndExtensions(t *testing.T) {
	home, g := guardHome(t)
	t.Setenv(envFilesUploadDenyExtension, ".sqlite, DB")
	g, err := newUploadGuard()
	require.NoError(t, err)

	denied := []string{
		"a.pem", "a.KEY", "a.p12", "a.pfx", "a.jks", "a.keystore", "a.kdbx", "a.kdb", "a.ppk",
		"a.gpg", "a.pgp", "a.asc", "a.ovpn", "a.mobileprovision", "a.tfstate",
		".env", ".ENV", ".env.local", ".env.production", ".envrc", ".netrc", ".npmrc", ".pypirc",
		".git-credentials", ".htpasswd", "id_rsa", "ID_RSA", "id_dsa", "id_ecdsa", "id_ed25519",
		"credentials", ".bash_history", ".zsh_history",
		"data.sqlite", "data.DB",
	}
	for _, name := range denied {
		t.Run("denied "+name, func(t *testing.T) {
			p := filepath.Join(home, "work", name)
			writeFile(t, p, "x")
			_, err := g.resolveFile(p)
			assert.Error(t, err)
		})
	}

	allowed := []string{"id_rsa.pub", "id_ed25519.pub", "notes.txt", "environment.md", ".environment", "credentials.md", "report.pdf", "keys.txt"}
	for _, name := range allowed {
		t.Run("allowed "+name, func(t *testing.T) {
			p := filepath.Join(home, "work", name)
			writeFile(t, p, "x")
			_, err := g.resolveFile(p)
			assert.NoError(t, err)
		})
	}
}

func TestUnitUploadGuardExtraExtensionsCannotRemoveDefaults(t *testing.T) {
	_, g := guardHome(t)
	t.Setenv(envFilesUploadDenyExtension, ".sqlite")
	g, err := newUploadGuard()
	require.NoError(t, err)
	assert.Error(t, g.checkName("x.pem"))
	assert.Error(t, g.checkName("x.sqlite"))
	assert.NoError(t, g.checkName("x.txt"))
}

func TestUnitUploadGuardSize(t *testing.T) {
	home, _ := guardHome(t)
	t.Setenv(envFilesUploadMaxBytes, "10")
	g, err := newUploadGuard()
	require.NoError(t, err)

	small := filepath.Join(home, "w", "small.txt")
	writeFile(t, small, "0123456789")
	_, err = g.resolveFile(small)
	assert.NoError(t, err)

	big := filepath.Join(home, "w", "big.txt")
	writeFile(t, big, "01234567890")
	_, err = g.resolveFile(big)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "over the limit")

	assert.Error(t, g.checkSize(11), "applies to content too")
	assert.NoError(t, g.checkSize(10))
}

func TestUnitUploadGuardDefaultAndBadMaxBytes(t *testing.T) {
	guardHome(t)
	g, err := newUploadGuard()
	require.NoError(t, err)
	assert.Equal(t, int64(25*1024*1024), g.maxBytes)

	t.Setenv(envFilesUploadMaxBytes, "lots")
	_, err = newUploadGuard()
	assert.Error(t, err)
}

func TestUnitUploadGuardDirectoryAndMissingAndRelative(t *testing.T) {
	home, g := guardHome(t)
	dir := filepath.Join(home, "w")
	require.NoError(t, os.MkdirAll(dir, 0o755))

	_, err := g.resolveFile(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "folder")

	_, err = g.resolveFile(filepath.Join(dir, "missing.txt"))
	assert.Error(t, err)

	_, err = g.resolveFile("relative/file.txt")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absolute")
}

func TestUnitUploadGuardOpenCheckedRejectsEmptyAndNonRegular(t *testing.T) {
	home, g := guardHome(t)

	empty := filepath.Join(home, "w", "empty.txt")
	writeFile(t, empty, "")
	_, _, _, err := g.openChecked(empty)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")

	_, _, _, err = g.openChecked(filepath.Join(home, "w"))
	require.Error(t, err)

	ok := filepath.Join(home, "w", "ok.txt")
	writeFile(t, ok, "hello")
	f, size, _, err := g.openChecked(ok)
	require.NoError(t, err)
	defer f.Close()
	assert.Equal(t, int64(5), size)
}

func TestUnitUploadGuardOpenCheckedRechecksSizeOnDescriptor(t *testing.T) {
	home, g := guardHome(t)
	t.Setenv(envFilesUploadMaxBytes, "4")
	g, err := newUploadGuard()
	require.NoError(t, err)

	p := filepath.Join(home, "w", "grew.txt")
	writeFile(t, p, "ab")
	resolved, err := g.resolveFile(p)
	require.NoError(t, err)
	writeFile(t, p, "abcdefgh") // grows after the path check

	_, _, _, err = g.openChecked(resolved)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "over the limit")
}

func TestUnitUploadGuardOpenCheckedRefusesSymlinkSwap(t *testing.T) {
	home, g := guardHome(t)
	target := filepath.Join(home, "w", "real.txt")
	writeFile(t, target, "data")
	link := filepath.Join(home, "w", "link.txt")
	require.NoError(t, os.Symlink(target, link))

	// O_NOFOLLOW makes the open of a symlink fail on unix.
	if openUploadExtraFlags != 0 {
		_, _, _, err := g.openChecked(link)
		assert.Error(t, err)
	}
}

func withCaseInsensitiveFS(t *testing.T) {
	t.Helper()
	old := caseInsensitiveFS
	caseInsensitiveFS = true
	t.Cleanup(func() { caseInsensitiveFS = old })
}

func TestUnitUploadGuardRecasedPathsAreStillProtected(t *testing.T) {
	withCaseInsensitiveFS(t)
	home, g := guardHome(t)
	upperHome := filepath.Join(filepath.Dir(home), strings.ToUpper(filepath.Base(home)))

	for _, p := range []string{
		filepath.Join(home, ".SSH", "id_ed25519_work"),
		filepath.Join(home, ".Ssh", "config"),
		filepath.Join(home, "proj", ".GIT", "config"),
		filepath.Join(home, ".AWS", "credentials.txt"),
		filepath.Join(home, "Library", "KEYCHAINS", "login.keychain-db"),
		filepath.Join(home, ".CLAUDE.JSON"),
		filepath.Join(upperHome, ".ssh", "config"),
		"/Private/etc/hosts",
		"/ETC/hosts",
		"/Dev/fd/3",
	} {
		assert.Error(t, g.checkLocation(p), p)
	}
	assert.NoError(t, g.checkLocation(filepath.Join(home, "proj", ".github", "x")))
	assert.NoError(t, g.checkLocation(filepath.Join(home, "ssh", "x")))
}

func TestUnitUploadGuardCaseSensitiveFSKeepsCaseRules(t *testing.T) {
	old := caseInsensitiveFS
	caseInsensitiveFS = false
	t.Cleanup(func() { caseInsensitiveFS = old })
	home, g := guardHome(t)
	assert.Error(t, g.checkLocation(filepath.Join(home, ".ssh", "x")))
	assert.NoError(t, g.checkLocation(filepath.Join(home, ".SSH", "x")), "a different folder on a case-sensitive file system")
}

func TestUnitUploadGuardRecasedRealFileOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a case-insensitive file system")
	}
	home, g := guardHome(t)
	p := filepath.Join(home, ".ssh", "id_work")
	writeFile(t, p, "key")
	_, err := g.resolveFile(filepath.Join(home, ".SSH", "id_work"))
	require.Error(t, err)
}

func TestUnitUploadGuardDevAndProcAreProtected(t *testing.T) {
	_, g := guardHome(t)
	for _, p := range []string{"/dev/fd/3", "/dev/null", "/proc/self/environ"} {
		assert.Error(t, g.checkLocation(p), p)
	}
}

func TestUnitUploadGuardOpenCheckedReturnsAndChecksDescriptorPath(t *testing.T) {
	home, g := guardHome(t)

	// A parent folder that turns out to be a symlink into ~/.ssh: the last
	// component is not a symlink, so O_NOFOLLOW does not help, but the
	// descriptor's real path is protected.
	secret := filepath.Join(home, ".ssh", "config")
	writeFile(t, secret, "Host *")
	swapped := filepath.Join(t.TempDir(), "dir")
	require.NoError(t, os.Symlink(filepath.Join(home, ".ssh"), swapped))
	_, _, _, err := g.openChecked(filepath.Join(swapped, "config"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "protected location")

	// A normal file comes back with its real path.
	ok := filepath.Join(home, "w", "ok.txt")
	writeFile(t, ok, "hello")
	f, _, real, err := g.openChecked(ok)
	require.NoError(t, err)
	defer f.Close()
	want, err := filepath.EvalSymlinks(ok)
	require.NoError(t, err)
	assert.Equal(t, want, real)
}

func TestUnitUploadGuardFailsClosedWithoutDescriptorPath(t *testing.T) {
	home, g := guardHome(t)
	old := descriptorPathFn
	descriptorPathFn = func(*os.File, string) (string, error) { return "", errors.New("no kernel answer") }
	t.Cleanup(func() { descriptorPathFn = old })

	ok := filepath.Join(home, "w", "ok.txt")
	writeFile(t, ok, "hello")
	_, _, _, err := g.openChecked(ok)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to upload")
}

func TestUnitUploadGuardHardLinkRefused(t *testing.T) {
	home, g := guardHome(t)
	a := filepath.Join(home, "w", "a.txt")
	writeFile(t, a, "x")
	require.NoError(t, os.Link(a, filepath.Join(home, "w", "b.txt")))
	_, _, _, err := g.openChecked(a)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hard link")
}
