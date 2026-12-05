package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIgnoreMatchesGit(t *testing.T) {
	w := newTwins(t, func(dir string) {
		git(t, dir, "init", "-q", "-b", "main")
		writeFile(t, dir, "locked/tracked.log", "original\n", 0o644)
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-q", "-m", "Track before ignoring")
		writeFile(t, dir, ".gitignore", "*.log\n!keep.log\n/root.tmp\nlocked/\n!locked/new.txt\n"+
			"tree/**/generated?.txt\nonly-cache/*\nvendor/\n\\#private\n\\!literal\nspace\\ \n"+
			"class[!x].txt\nnumber[[:digit:]].txt\n", 0o644)
		writeFile(t, dir, ".git/info/exclude", "local-only\n", 0o644)
		writeFile(t, dir, "dir/.gitignore", "*.tmp\n!needed.tmp\n", 0o644)
		for _, name := range []string{"root.tmp", "keep.log", "locked/new.txt", "locked/tracked.log", "dir/dropped.tmp",
			"dir/needed.tmp", "elsewhere/root.tmp", "tree/generated1.txt", "tree/a/b/generated2.txt", "tree/show.txt",
			"only-cache/a", "#private", "!literal", "space ", "classa.txt", "classx.txt", "number3.txt", "local-only"} {
			writeFile(t, dir, name, "present\n", 0o644)
		}
		mkdir(t, filepath.Join(dir, "vendor"))
		git(t, filepath.Join(dir, "vendor"), "init", "-q", "-b", "main")
	})
	w.run("status", "--short")
	m := w.run("add", "root.tmp", "keep.log")
	if !strings.Contains(m.stderr, "ignored") {
		t.Fatalf("explicit ignored file was reported as %q", m.stderr)
	}
	w.run("add", ".")
	w.run("ls-files", "-s")
	w.run("status", "--short")
}

func TestIgnoreGlobalAndWorktreeSymlink(t *testing.T) {
	dir := newRepo(t)
	ignoreFile := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(ignoreFile, []byte("*.priv\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "config", "core.excludesFile", ignoreFile)
	git(t, dir, "config", "core.ignorecase", "true")
	symlink(t, ignoreFile, filepath.Join(dir, ".gitignore"))
	writeFile(t, dir, "global.PRIV", "ignored case-insensitively\n", 0o644)
	writeFile(t, dir, "visible.txt", "shown\n", 0o644)
	if got, want := mgit(t, dir, "status", "-s"), git(t, dir, "status", "-s"); got != want {
		t.Fatalf("status got %q, git got %q", got, want)
	}
	git(t, dir, "config", "--unset", "core.excludesfile")
	if got := mgit(t, dir, "status", "-s"); !strings.Contains(got, "global.PRIV") {
		t.Fatalf("symlinked .gitignore should be skipped, status got %q", got)
	}
}

func TestTagsMatchGit(t *testing.T) {
	w := newTwins(t, func(dir string) {
		git(t, dir, "init", "-q", "-b", "main")
		writeFile(t, dir, "f", "test\n", 0o644)
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-q", "-m", "base")
	})
	w.run("tag", "release/quick")
	w.run("tag", "-a", "-m", "Release 1.0", "-m", "Interoperable object", "release/stable", "HEAD")
	w.run("tag", "-m", "A blob reference", "blob-note", "HEAD:f")
	w.run("tag", "--list")
	w.run("cat-file", "-p", "release/stable")
	w.run("rev-parse", "release/stable^{}")
	w.run("tag", "release/quick")
	w.both(func(dir string) { git(t, dir, "pack-refs", "--all") })
	w.run("tag", "-d", "release/stable", "release/quick", "blob-note")
	w.run("tag")
}

func TestMergeMatchesGit(t *testing.T) {
	w := newTwins(t, func(dir string) { stretchMergeFixture(t, dir, false) })
	git(t, w.git, "merge", "--no-edit", "-m", "Combine changes", "topic")
	mgit(t, w.mgit, "merge", "-m", "Combine changes", "topic")
	assertMergeTwins(t, w)
	if got := mgit(t, w.mgit, "merge", "topic"); got != "Already up to date.\n" {
		t.Fatalf("already-merged branch reported %q", got)
	}
}

func TestMergeFastForwardMatchesGit(t *testing.T) {
	w := newTwins(t, func(dir string) {
		stretchMergeFixture(t, dir, false)
		git(t, dir, "checkout", "-q", "-b", "fast", "main^")
	})
	git(t, w.git, "merge", "--ff-only", "topic")
	mgit(t, w.mgit, "merge", "--ff-only", "topic")
	assertMergeTwins(t, w)
}

func TestMergeNoFastForwardMatchesGit(t *testing.T) {
	w := newTwins(t, func(dir string) {
		stretchMergeFixture(t, dir, false)
		git(t, dir, "checkout", "-q", "-b", "fast", "main^")
	})
	git(t, w.git, "merge", "--no-ff", "--no-edit", "topic")
	mgit(t, w.mgit, "merge", "--no-ff", "topic")
	assertMergeTwins(t, w)
}

func TestMergeRefusesWithoutChangingFiles(t *testing.T) {
	cases := []struct {
		name     string
		conflict bool
		args     []string
		want     string
		prepare  func(t *testing.T, dir string)
	}{
		{name: "edit/edit", conflict: true, args: []string{"topic"}, want: "shared.txt"},
		{name: "ff-only", args: []string{"--ff-only", "topic"}, want: "not possible to fast-forward"},
		{name: "untracked", args: []string{"topic"}, want: "topic.txt", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeFile(t, dir, "topic.txt", "untracked work\n", 0o644)
		}},
		{name: "staged", args: []string{"topic"}, want: "index changes", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeFile(t, dir, "staged.txt", "staged work\n", 0o644)
			git(t, dir, "add", "staged.txt")
		}},
		{name: "competing ref lock", args: []string{"topic"}, want: "file exists", prepare: func(t *testing.T, dir string) {
			t.Helper()
			writeFile(t, dir, ".git/refs/heads/main.lock", "held\n", 0o644)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stretchMergeFixture(t, dir, tc.conflict)
			if tc.prepare != nil {
				tc.prepare(t, dir)
			}
			before := snapshot(t, dir)
			err := mgitFails(t, dir, nil, append([]string{"merge"}, tc.args...)...)
			if !strings.Contains(err, tc.want) {
				t.Errorf("merge reported %q, want %q", err, tc.want)
			}
			if after := snapshot(t, dir); before != after {
				t.Fatalf("failed merge changed the repository\nbefore:\n%s\nafter:\n%s", before, after)
			}
			for _, name := range []string{".git/index.lock", ".git/MERGE_HEAD"} {
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Errorf("merge left %s behind: %v", name, err)
				}
			}
		})
	}
}

func stretchMergeFixture(t *testing.T, dir string, conflict bool) {
	t.Helper()
	git(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, "shared.txt", "top\nsecond\nthird\nfourth\nbottom\n", 0o644)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "Base")
	git(t, dir, "checkout", "-q", "-b", "topic")
	topic := "top\nsecond\nthird\nfourth\ntopic bottom\n"
	if conflict {
		topic = "topic top\nsecond\nthird\nfourth\nbottom\n"
	}
	writeFile(t, dir, "shared.txt", topic, 0o644)
	writeFile(t, dir, "topic.txt", "topic only\n", 0o644)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "Topic changes")
	git(t, dir, "checkout", "-q", "main")
	writeFile(t, dir, "shared.txt", "main top\nsecond\nthird\nfourth\nbottom\n", 0o644)
	writeFile(t, dir, "main.txt", "main only\n", 0o644)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "Main changes")
}

func assertMergeTwins(t *testing.T, w *twins) {
	t.Helper()
	if got, want := snapshot(t, w.mgit), snapshot(t, w.git); got != want {
		t.Fatalf("merge differs\nmgit:\n%s\ngit:\n%s", got, want)
	}
	git(t, w.mgit, "fsck", "--no-dangling")
}
