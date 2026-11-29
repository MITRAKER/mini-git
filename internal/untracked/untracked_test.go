package untracked

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/MITRAKER/mini-git/internal/ignore"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/repo"
)

// newRepo makes a repository whose config comes only from the files the
// test writes.
func newRepo(t *testing.T) *repo.Repo {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	r, _, err := repo.Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func writeFile(t *testing.T, r *repo.Repo, rel, content string) {
	t.Helper()
	p := r.AbsPath(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func track(t *testing.T, ix *index.Index, mode uint32, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := ix.Set(&index.Entry{Path: p, Mode: mode}); err != nil {
			t.Fatal(err)
		}
	}
}

// sample builds the working tree that TestList walks: tracked and
// untracked files, ignored files and folders, empty folders, two nested
// repositories (one of them ignored), a submodule, a FIFO, and a folder
// that took the place of a tracked file.
func sample(t *testing.T) (*repo.Repo, *index.Index, *ignore.Rules) {
	t.Helper()
	r := newRepo(t)
	writeFile(t, r, ".gitignore", "*.o\nbuild/\nlogs/\n!keep.o\nig-repo/\ndist/\n")
	for _, p := range strings.Fields(`tracked.txt new.txt a.o keep.o
		src/main.c src/new.c src/x.o src/gen/out.o build/bin build/sub/deep
		docs/readme.md docs/tmp.o nested/.git/HEAD nested/f ig-repo/.git/HEAD ig-repo/f
		onlyig/deeper/x.o onlyig/y.o sub/inside dist/tracked.txt dist/new.txt was-file/inside`) {
		writeFile(t, r, p, "x\n")
	}
	for _, d := range []string{"logs", "empty/inner"} {
		if err := os.MkdirAll(r.AbsPath(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(r.AbsPath("fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	ix := &index.Index{}
	track(t, ix, index.ModeFile, "tracked.txt", "src/main.c", "was-file", "dist/tracked.txt")
	track(t, ix, index.ModeSubmodule, "sub")
	rules, err := ignore.Load(r, ix)
	if err != nil {
		t.Fatal(err)
	}
	return r, ix, rules
}

// The lists that `git status --porcelain` shows for the same tree, as its
// "??" and "!!" lines, with -unormal or -uall and with --ignored=no,
// traditional or matching.
const (
	normalUntracked   = ".gitignore docs/ keep.o nested/ new.txt src/new.c"
	allUntracked      = ".gitignore docs/readme.md keep.o nested/ new.txt src/new.c was-file/inside"
	normalIgnored     = "a.o build/ dist/new.txt docs/tmp.o ig-repo/ onlyig/ src/gen/ src/x.o"
	allIgnored        = "a.o build/bin build/sub/deep dist/new.txt docs/tmp.o ig-repo/ onlyig/deeper/x.o onlyig/y.o src/gen/out.o src/x.o"
	matchingIgnored   = "a.o build/ dist/new.txt docs/tmp.o ig-repo/ logs/ onlyig/deeper/x.o onlyig/y.o src/gen/out.o src/x.o"
	everythingUnknown = ".gitignore a.o build/bin build/sub/deep dist/new.txt docs/readme.md docs/tmp.o ig-repo/ keep.o " +
		"nested/ new.txt onlyig/deeper/x.o onlyig/y.o src/gen/out.o src/new.c src/x.o was-file/inside"
)

func TestList(t *testing.T) {
	r, ix, rules := sample(t)
	cases := []struct {
		name               string
		opts               Options
		untracked, ignored string
	}{
		{"status", Options{Folders: true, Rules: rules}, normalUntracked, ""},
		{"status --ignored", Options{Folders: true, Ignored: ShowIgnored, Rules: rules}, normalUntracked, normalIgnored},
		{"status --ignored=matching", Options{Folders: true, Ignored: MatchIgnored, Rules: rules}, normalUntracked, matchingIgnored},
		{"status -uall", Options{Rules: rules}, allUntracked, ""},
		{"status -uall --ignored", Options{Ignored: ShowIgnored, Rules: rules}, allUntracked, allIgnored},
		{"status -uall --ignored=matching", Options{Ignored: MatchIgnored, Rules: rules}, allUntracked, matchingIgnored},
		{"add -f", Options{}, everythingUnknown, ""},
	}
	for _, c := range cases {
		res, err := List(r, ix, "", c.opts)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := strings.Join(res.Untracked, " "); got != c.untracked {
			t.Errorf("%s: untracked\n%s\nwant\n%s", c.name, got, c.untracked)
		}
		if got := strings.Join(res.Ignored, " "); got != c.ignored {
			t.Errorf("%s: ignored\n%s\nwant\n%s", c.name, got, c.ignored)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("%s: warnings %q", c.name, res.Warnings)
		}
	}
}

// `git add src` walks one folder only.
func TestListFolder(t *testing.T) {
	r, ix, rules := sample(t)
	for _, c := range []struct {
		cmd, start, want string
		opts             Options
	}{
		{"add", "src/", "src/new.c", Options{Rules: rules}},
		{"add -f", "src/", "src/gen/out.o src/new.c src/x.o", Options{}},
		{"add", "onlyig/", "", Options{Rules: rules}},
		{"add -f", "dist/", "dist/new.txt", Options{}},
	} {
		res, err := List(r, ix, c.start, c.opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(res.Untracked, " "); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.cmd, c.start, got, c.want)
		}
	}
}

// Like Git, a folder that cannot be read is reported with a warning, and
// counts as empty.
func TestUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any folder")
	}
	r := newRepo(t)
	writeFile(t, r, "locked/f", "x\n")
	writeFile(t, r, "open/f", "x\n")
	if err := os.Chmod(r.AbsPath("locked"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(r.AbsPath("locked"), 0o755) }) // so that the test's folder can be removed
	res, err := List(r, &index.Index{}, "", Options{Folders: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(res.Untracked, " "); got != "open/" {
		t.Errorf("untracked = %q, want open/", got)
	}
	want := "could not open directory 'locked/': permission denied"
	if len(res.Warnings) != 1 || res.Warnings[0] != want {
		t.Errorf("warnings = %q, want [%q]", res.Warnings, want)
	}
}

func TestFolderLimit(t *testing.T) {
	r := newRepo(t)
	writeFile(t, r, "a/b/f", "x\n")
	if _, err := list(r, &index.Index{}, "", Options{}, 2); err == nil {
		t.Error("list read three folders with a limit of two")
	}
	if _, err := list(r, &index.Index{}, "", Options{}, 3); err != nil {
		t.Error(err)
	}
}

func TestTrackedDirs(t *testing.T) {
	ix := &index.Index{}
	track(t, ix, index.ModeFile, "top.txt", "a/b/c.txt", "a/d.txt")
	dirs := trackedDirs(ix)
	if len(dirs) != 2 || !dirs["a"] || !dirs["a/b"] {
		t.Errorf("trackedDirs = %v, want a and a/b", dirs)
	}
}
