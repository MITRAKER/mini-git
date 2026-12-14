package ignore

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/object"
	"github.com/MITRAKER/mini-git/internal/repo"
)

// newRepo makes a repository whose config comes only from the files the
// test writes: home/gitconfig is your own config, home/xdg your own config
// folder.
func newRepo(t *testing.T) (r *repo.Repo, home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	r, _, err := repo.Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return r, home
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// load reads the rules of r with an empty index.
func load(t *testing.T, r *repo.Repo) *Rules {
	t.Helper()
	rs, err := Load(r, &index.Index{})
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// decides checks which pattern Match finds for each path: "" for none,
// otherwise "source:line:pattern".
func decides(t *testing.T, rs *Rules, kind Kind, want map[string]string) {
	t.Helper()
	for p, w := range want {
		pt, err := rs.Match(p, kind)
		if err != nil {
			t.Errorf("Match(%q): %v", p, err)
			continue
		}
		got := ""
		if pt != nil {
			got = pt.Source + ":" + strconv.Itoa(pt.Line) + ":" + pt.String()
		}
		if got != w {
			t.Errorf("Match(%q, %d) = %q, want %q", p, kind, got, w)
		}
	}
}

func TestMatchOrder(t *testing.T) {
	r, home := newRepo(t)
	writeFile(t, r.AbsPath(".gitignore"), "*.log\n!keep.log\nbuild/\n/top-only\n")
	writeFile(t, r.AbsPath("a/.gitignore"), "!a.log\nsecret\n")
	writeFile(t, r.AbsPath("a/b/.gitignore"), "*.tmp\n")
	writeFile(t, r.AbsPath("build/.gitignore"), "!x.o\n") // never read: build/ is ignored
	writeFile(t, filepath.Join(r.GitDir, "info", "exclude"), "local.txt\n*.tmp\n")
	mine := filepath.Join(home, "mine")
	writeFile(t, mine, "*.mine\nlocal.txt\n")
	writeFile(t, filepath.Join(home, "gitconfig"), "[core]\n\texcludesFile = "+mine+"\n")
	rs := load(t, r)

	decides(t, rs, File, map[string]string{
		"x.log":          ".gitignore:1:*.log",
		"keep.log":       ".gitignore:2:!keep.log",
		"a/a.log":        "a/.gitignore:1:!a.log", // the deeper file wins
		"a/b/c.log":      ".gitignore:1:*.log",
		"a/secret":       "a/.gitignore:2:secret",
		"secret":         "",
		"top-only":       ".gitignore:4:/top-only",
		"a/top-only":     "",
		"build":          "", // build/ matches folders only
		"build/x.o":      ".gitignore:3:build/",
		"build/sub/y.c":  ".gitignore:3:build/",
		"a/build/z":      ".gitignore:3:build/",
		"local.txt":      ".git/info/exclude:1:local.txt", // before your own file
		"a/b/x.tmp":      "a/b/.gitignore:1:*.tmp",        // before .git/info/exclude
		"x.tmp":          ".git/info/exclude:2:*.tmp",
		"d/e.mine":       mine + ":1:*.mine",
		"nothing/at.all": "",
	})
	decides(t, rs, Folder, map[string]string{
		"build":   ".gitignore:3:build/",
		"a/build": ".gitignore:3:build/",
	})
	if len(rs.Warnings()) != 0 {
		t.Errorf("warnings: %q", rs.Warnings())
	}
}

func TestMatchLooksAtTheWorkingTree(t *testing.T) {
	r, _ := newRepo(t)
	writeFile(t, r.AbsPath(".gitignore"), "out/\n")
	writeFile(t, r.AbsPath("out/f"), "")
	writeFile(t, r.AbsPath("sub/out"), "")
	rs := load(t, r)
	decides(t, rs, Unknown, map[string]string{
		"out":     ".gitignore:1:out/", // a folder on disk
		"sub/out": "",                  // a file on disk
		"new/out": "",                  // nothing there: not a folder
	})
	if ignored, err := rs.Ignored("out/f", Unknown); err != nil || !ignored {
		t.Errorf("Ignored(out/f) = %v, %v", ignored, err)
	}
}

func TestIgnoreCase(t *testing.T) {
	r, home := newRepo(t)
	writeFile(t, r.AbsPath(".gitignore"), "*.log\nDocs/\n")
	writeFile(t, filepath.Join(home, "gitconfig"), "[core]\n\tignoreCase = true\n")
	rs := load(t, r)
	decides(t, rs, Folder, map[string]string{
		"A.LOG":    ".gitignore:1:*.log",
		"docs":     ".gitignore:2:Docs/",
		"DOCS/x.c": ".gitignore:2:Docs/",
	})

	writeFile(t, filepath.Join(home, "gitconfig"), "[core]\n\tignoreCase = perhaps\n")
	if _, err := Load(r, &index.Index{}); err == nil {
		t.Error("Load accepted core.ignoreCase = perhaps")
	}
}

func TestOwnFile(t *testing.T) {
	r, home := newRepo(t)
	gitconfig := filepath.Join(home, "gitconfig")
	writeFile(t, filepath.Join(home, "xdg", "git", "ignore"), "*.xdg\n")
	decides(t, load(t, r), File, map[string]string{"a.xdg": filepath.Join(home, "xdg") + "/git/ignore:1:*.xdg"})

	// A relative core.excludesFile is taken from the top of the working tree.
	writeFile(t, r.AbsPath("my-ignores"), "*.rel\n")
	writeFile(t, gitconfig, "[core]\n\texcludesFile = my-ignores\n")
	decides(t, load(t, r), File, map[string]string{"a.rel": "my-ignores:1:*.rel", "a.xdg": ""})

	// "~/" is your home folder.
	writeFile(t, filepath.Join(home, "tilde"), "*.home\n")
	writeFile(t, gitconfig, "[core]\n\texcludesFile = ~/tilde\n")
	decides(t, load(t, r), File, map[string]string{"a.home": home + "/tilde:1:*.home"})

	// Empty: no file at all, not even the default one.
	writeFile(t, gitconfig, "[core]\n\texcludesFile =\n")
	decides(t, load(t, r), File, map[string]string{"a.xdg": ""})

	// ":(optional)" and nothing there: as if it were not set (Git 2.52).
	writeFile(t, gitconfig, "[core]\n\texcludesFile = :(optional)~/none\n")
	decides(t, load(t, r), File, map[string]string{"a.xdg": filepath.Join(home, "xdg") + "/git/ignore:1:*.xdg"})
	writeFile(t, gitconfig, "[core]\n\texcludesFile = :(optional)my-ignores\n")
	decides(t, load(t, r), File, map[string]string{"a.rel": "my-ignores:1:*.rel", "a.xdg": ""})

	// Missing: no patterns, no warning.
	writeFile(t, gitconfig, "[core]\n\texcludesFile = /no/such/file\n")
	if rs := load(t, r); len(rs.Warnings()) != 0 {
		t.Errorf("warnings for a missing file: %q", rs.Warnings())
	}

	// A folder: an error, as in Git.
	writeFile(t, gitconfig, "[core]\n\texcludesFile = "+home+"\n")
	if _, err := Load(r, &index.Index{}); err == nil || !strings.Contains(err.Error(), "cannot use") {
		t.Errorf("Load with a folder for core.excludesFile: %v", err)
	}
}

func TestUnreadableFiles(t *testing.T) {
	r, _ := newRepo(t)
	writeFile(t, r.AbsPath("real"), "*.x\n")
	if err := os.Mkdir(r.AbsPath("link"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../real", r.AbsPath("link/.gitignore")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if err := os.MkdirAll(r.AbsPath("folder/.gitignore"), 0o755); err != nil {
		t.Fatal(err)
	}
	rs := load(t, r)
	decides(t, rs, File, map[string]string{"link/a.x": "", "folder/a.x": ""})
	want := "unable to access 'link/.gitignore': too many levels of symbolic links"
	if w := rs.Warnings(); len(w) != 1 || w[0] != want {
		t.Errorf("warnings = %q, want [%q]", w, want)
	}

	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	writeFile(t, r.AbsPath("locked/.gitignore"), "*.x\n")
	if err := os.Chmod(r.AbsPath("locked/.gitignore"), 0); err != nil {
		t.Fatal(err)
	}
	decides(t, rs, File, map[string]string{"locked/a.x": ""})
	if w := rs.Warnings(); len(w) != 2 || !strings.HasPrefix(w[1], "unable to access 'locked/.gitignore': ") {
		t.Errorf("warnings = %q", w)
	}
	exclude := filepath.Join(r.GitDir, "info", "exclude")
	writeFile(t, exclude, "*.y\n")
	if err := os.Chmod(exclude, 0); err != nil {
		t.Fatal(err)
	}
	if rs := load(t, r); len(rs.Warnings()) != 1 || !strings.HasPrefix(rs.Warnings()[0], "unable to access '.git/info/exclude': ") {
		t.Errorf("warnings = %q", rs.Warnings())
	}
}

func TestInfoExcludeFolder(t *testing.T) {
	r, _ := newRepo(t)
	if err := os.MkdirAll(filepath.Join(r.GitDir, "info", "exclude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(r, &index.Index{}); err == nil {
		t.Error("Load accepted a folder as .git/info/exclude")
	}
}

// A .gitignore outside a sparse checkout is read from the index.
func TestSkipWorktreeFile(t *testing.T) {
	r, _ := newRepo(t)
	h, err := r.Objects.Write(object.Blob, []byte("*.skip\n"))
	if err != nil {
		t.Fatal(err)
	}
	ix := &index.Index{}
	if err = ix.Set(&index.Entry{Path: "sparse/.gitignore", Mode: index.ModeFile, Hash: h, SkipWorktree: true}); err != nil {
		t.Fatal(err)
	}
	if err = ix.Set(&index.Entry{Path: "plain/.gitignore", Mode: index.ModeFile, Hash: h}); err != nil {
		t.Fatal(err)
	}
	rs, err := Load(r, ix)
	if err != nil {
		t.Fatal(err)
	}
	decides(t, rs, File, map[string]string{"sparse/a.skip": "sparse/.gitignore:1:*.skip", "plain/a.skip": ""})

	// A file on disk wins over the index.
	writeFile(t, r.AbsPath("sparse2/.gitignore"), "*.disk\n")
	if err := ix.Set(&index.Entry{Path: "sparse2/.gitignore", Mode: index.ModeFile, Hash: h, SkipWorktree: true}); err != nil {
		t.Fatal(err)
	}
	decides(t, rs, File, map[string]string{"sparse2/a.disk": "sparse2/.gitignore:1:*.disk", "sparse2/a.skip": ""})

	// A broken object is an error.
	if err := ix.Set(&index.Entry{Path: "broken/.gitignore", Mode: index.ModeFile, SkipWorktree: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Match("broken/a", File); err == nil {
		t.Error("Match read a missing object without an error")
	}
}

// Like Git (2.46 and later), mgit does not take an ignore file of maxSize
// bytes or more, counting the newline Git adds after the last line: a
// .gitignore holds no patterns then, with a warning, and .git/info/exclude
// or your own file is an error.
func TestLargeFiles(t *testing.T) {
	const maxSize = 10
	r, home := newRepo(t)
	writeFile(t, r.AbsPath("fits/.gitignore"), "*.x\n#2345") // 9 bytes, and the newline
	writeFile(t, r.AbsPath("big/.gitignore"), "*.x\n#23456")
	ix := &index.Index{}
	skip := func(path, content string) {
		t.Helper()
		h, err := r.Objects.Write(object.Blob, []byte(content))
		if err != nil {
			t.Fatal(err)
		}
		if err := ix.Set(&index.Entry{Path: path, Mode: index.ModeFile, Hash: h, SkipWorktree: true}); err != nil {
			t.Fatal(err)
		}
	}
	skip("blob-fits/.gitignore", "*.x\n#2345\n") // 10 bytes with its newline: Git adds none
	skip("blob-big/.gitignore", "*.x\n#23456")   // 10 bytes, and the newline Git adds
	skip("big/.gitignore", "*.x\n")              // not read: Git did read the file on disk
	rs, err := loadWithLimit(r, ix, maxSize)
	if err != nil {
		t.Fatal(err)
	}
	decides(t, rs, File, map[string]string{
		"fits/a.x": "fits/.gitignore:1:*.x", "big/a.x": "",
		"blob-fits/a.x": "blob-fits/.gitignore:1:*.x", "blob-big/a.x": "",
	})
	warnings := slices.Sorted(slices.Values(rs.Warnings()))
	want := []string{
		"ignoring excessively large pattern file: big/.gitignore",
		"ignoring excessively large pattern file: blob-big/.gitignore",
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings = %q, want %q", warnings, want)
	}

	exclude := filepath.Join(r.GitDir, "info", "exclude")
	writeFile(t, exclude, "*.x\n#2345")
	if _, err := loadWithLimit(r, ix, maxSize); err != nil {
		t.Errorf("a .git/info/exclude that fits: %v", err)
	}
	writeFile(t, exclude, "*.x\n#23456")
	want1 := "cannot use .git/info/exclude as an exclude file: it is 10 bytes or more"
	if _, err := loadWithLimit(r, ix, maxSize); err == nil || err.Error() != want1 {
		t.Errorf("a .git/info/exclude too large: %v, want %q", err, want1)
	}
	writeFile(t, exclude, "")
	writeFile(t, filepath.Join(home, "mine"), "*.x\n#23456")
	writeFile(t, filepath.Join(home, "gitconfig"), "[core]\n\texcludesFile = ~/mine\n")
	want1 = "cannot use " + home + "/mine as an exclude file: it is 10 bytes or more"
	if _, err := loadWithLimit(r, ix, maxSize); err == nil || err.Error() != want1 {
		t.Errorf("your own file too large: %v, want %q", err, want1)
	}
}

func TestParentFolder(t *testing.T) {
	for in, want := range map[string]string{"": "", "a/": "", "a/b/": "a/", "a/b/c/": "a/b/"} {
		if got := parentFolder(in); got != want {
			t.Errorf("parentFolder(%q) = %q, want %q", in, got, want)
		}
	}
}
