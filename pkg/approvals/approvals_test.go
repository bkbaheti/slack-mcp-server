package approvals

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnitStoreCreatesFileWithModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "conf")
	s := New(filepath.Join(dir, "approvals.json"))

	require.NoError(t, s.Save("/proj", "T1", "C1", &PathGrant{Path: "/proj", Scope: ScopeFolder}))

	fi, err := os.Stat(s.Path())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	di, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), di.Mode().Perm())

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp file may be left behind")
}

func TestUnitStoreReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	require.NoError(t, New(path).Save("/proj", "T1", "C1", &PathGrant{Path: "/proj/x.txt", Scope: ScopeFile}))

	s2 := New(path)
	ok, err := s2.ChannelApproved("/proj", "T1", "C1")
	require.NoError(t, err)
	assert.True(t, ok)

	for _, tc := range []struct{ project, team, ch string }{
		{"/other", "T1", "C1"}, {"/proj", "T2", "C1"}, {"/proj", "T1", "C2"}, {"", "T1", "C1"}, {"/proj", "", "C1"},
	} {
		ok, err := s2.ChannelApproved(tc.project, tc.team, tc.ch)
		require.NoError(t, err)
		assert.False(t, ok, "%+v", tc)
	}

	ok, err = s2.PathApproved("/proj", "/proj/x.txt")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = s2.PathApproved("/other", "/proj/x.txt")
	require.NoError(t, err)
	assert.False(t, ok, "approvals belong to one project")
}

func TestUnitStoreMissingFileApprovesNothing(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "none.json"))
	ok, err := s.ChannelApproved("/p", "T", "C")
	require.NoError(t, err)
	assert.False(t, ok)
	ok, err = s.PathApproved("/p", "/p/a")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestUnitStoreCorruptFileIsAnErrorAndNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0o600))
	s := New(path)

	_, err := s.ChannelApproved("/p", "T", "C")
	require.Error(t, err)
	require.Error(t, s.Save("/p", "T", "C", nil))

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{not json", string(raw))
}

func TestUnitStoreSaveDoesNotDuplicate(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "a.json"))
	g := &PathGrant{Path: "/p", Scope: ScopeFolder}
	require.NoError(t, s.Save("/p", "T", "C", g))
	require.NoError(t, s.Save("/p", "T", "C", g))

	f, err := s.load()
	require.NoError(t, err)
	assert.Equal(t, []string{"C"}, f.Projects["/p"].Channels["T"])
	assert.Len(t, f.Projects["/p"].Paths, 1)
}

func TestUnitStoreConcurrentSaves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	s := New(path)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			require.NoError(t, s.Save("/p", "T", "C"+strconv.Itoa(i), &PathGrant{Path: "/p/" + strconv.Itoa(i), Scope: ScopeFile}))
		}()
	}
	wg.Wait()

	f, err := s.load()
	require.NoError(t, err)
	assert.Len(t, f.Projects["/p"].Channels["T"], 20)
	assert.Len(t, f.Projects["/p"].Paths, 20)
}

func TestUnitGrantCovers(t *testing.T) {
	tests := []struct {
		name   string
		grant  PathGrant
		target string
		want   bool
	}{
		{"file equal", PathGrant{"/a/b.txt", ScopeFile}, "/a/b.txt", true},
		{"file other", PathGrant{"/a/b.txt", ScopeFile}, "/a/c.txt", false},
		{"file does not cover below", PathGrant{"/a/b", ScopeFile}, "/a/b/c", false},
		{"folder below", PathGrant{"/a/b", ScopeFolder}, "/a/b/c/d.txt", true},
		{"folder itself", PathGrant{"/a/b", ScopeFolder}, "/a/b", true},
		{"part boundary", PathGrant{"/a/b", ScopeFolder}, "/a/bc/d.txt", false},
		{"parent not covered", PathGrant{"/a/b", ScopeFolder}, "/a/x.txt", false},
		{"dotdot name", PathGrant{"/a/b", ScopeFolder}, "/a/b/..hidden", true},
		{"relative grant", PathGrant{"a/b", ScopeFolder}, "a/b/c", false},
		{"unknown scope", PathGrant{"/a", "project"}, "/a/b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, GrantCovers(tt.grant, tt.target))
		})
	}
}

func TestUnitGrantCoversThroughSymlinkedFolder(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	require.NoError(t, os.MkdirAll(real, 0o755))
	link := filepath.Join(root, "link")
	require.NoError(t, os.Symlink(real, link))
	realRoot, err := filepath.EvalSymlinks(real)
	require.NoError(t, err)

	g := PathGrant{Path: link, Scope: ScopeFolder}
	assert.True(t, GrantCovers(g, filepath.Join(realRoot, "f.txt")))
	assert.False(t, GrantCovers(g, filepath.Join(root, "realx", "f.txt")))
}

func TestUnitResolvePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	p, err := ResolvePath("")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".config", "slack-mcp", "approvals.json"), p)

	p, err = ResolvePath("~/x/a.json")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, "x", "a.json"), p)

	p, err = ResolvePath("/tmp/../tmp/a.json")
	require.NoError(t, err)
	assert.Equal(t, "/tmp/a.json", p)
}

func TestUnitStoreWithoutPathFailsClosed(t *testing.T) {
	s := New("")
	_, err := s.ChannelApproved("/p", "T", "C")
	assert.Error(t, err)
	assert.Error(t, s.Save("/p", "T", "C", nil))
}

func TestUnitStoreRefusesGroupOrOtherWritableFile(t *testing.T) {
	for _, mode := range []os.FileMode{0o620, 0o602, 0o666} {
		path := filepath.Join(t.TempDir(), "a.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"version":1,"projects":{"/p":{"channels":{"T":["C"]}}}}`), 0o600))
		require.NoError(t, os.Chmod(path, mode))
		s := New(path)

		ok, err := s.ChannelApproved("/p", "T", "C")
		require.Error(t, err, "mode %o", mode)
		assert.False(t, ok)
		assert.Contains(t, err.Error(), "chmod 600")
		require.Error(t, s.Save("/p", "T", "C2", nil))
	}

	// A file that only the owner can write, even if others can read, is fine.
	path := filepath.Join(t.TempDir(), "a.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"version":1,"projects":{"/p":{"channels":{"T":["C"]}}}}`), 0o600))
	require.NoError(t, os.Chmod(path, 0o644))
	ok, err := New(path).ChannelApproved("/p", "T", "C")
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestUnitStoreTightensExistingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "conf")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.Chmod(dir, 0o755))

	require.NoError(t, New(filepath.Join(dir, "a.json")).Save("/p", "T", "C", nil))

	di, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), di.Mode().Perm())
}
