package e2e

// Tests for step 6a: the ignore rules (.gitignore files), check-ignore, and
// what status and add do with ignored files. Each test asks git and mgit
// the same question and checks that the answers agree.

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Words that the random ignore files and paths are made of. The names on
// disk are lowercase, so that the tests also run on a file system that
// ignores case (macOS); the patterns and the paths asked about use upper
// case too, for core.ignoreCase.
var (
	diskNames    = []string{"a", "b", "ab", "foo", "build", "x.o", "y.log", ".hidden", "f.o", "abc", "a b", "doc"}
	askNames     = []string{"Foo", "BUILD", "X.O", "new", "zz.o"}
	patternParts = []string{
		"a", "b", "ab", "foo", "Foo", "build", "doc", "x.o", ".hidden", "*", "**", "?", "*.o", "*.log", "a*", "*b",
		"[ab]", "[!a]*", "f?o", "a\\ b", "a b", "[a-c]*", "\\*", "*.O", "y.*",
	}
)

// randomPattern makes one line of an ignore file.
func randomPattern(r *rand.Rand) string {
	parts := make([]string, 1+r.IntN(3))
	for i := range parts {
		parts[i] = patternParts[r.IntN(len(patternParts))]
	}
	p := strings.Join(parts, "/")
	switch r.IntN(8) {
	case 0:
		p = "/" + p
	case 1:
		p = "**/" + p
	case 2:
		p += "/**"
	}
	if r.IntN(4) == 0 {
		p += "/"
	}
	if r.IntN(4) == 0 {
		p = "!" + p
	}
	switch r.IntN(12) {
	case 0:
		p = "# " + p
	case 1:
		p += "  "
	case 2:
		p += "\r"
	case 3:
		p = ""
	}
	return p
}

// randomIgnoreFile makes the lines of one ignore file.
func randomIgnoreFile(r *rand.Rand) string {
	var b strings.Builder
	for range 1 + r.IntN(6) {
		b.WriteString(randomPattern(r) + "\n")
	}
	return b.String()
}

// randomPath makes a path of one to three parts, from names or, if ask, from
// any of the words.
func randomPath(r *rand.Rand, ask bool) string {
	names := diskNames
	if ask {
		names = append(append([]string{}, diskNames...), askNames...)
	}
	parts := make([]string, 1+r.IntN(3))
	for i := range parts {
		parts[i] = names[r.IntN(len(names))]
	}
	return strings.Join(parts, "/")
}

// randomTree makes files and folders in dir. It returns the files, and the
// paths to ask about: the files, the folders above them (also with a "/" at
// the end), and paths that do not exist.
func randomTree(t *testing.T, r *rand.Rand, dir string) (files, asked []string) {
	t.Helper()
	for range 8 {
		p := randomPath(r, false)
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755); err != nil {
			continue // a file already stands where a folder should be
		}
		if fi, err := os.Lstat(filepath.Join(dir, p)); err == nil && fi.IsDir() {
			continue
		}
		writeFile(t, dir, p, "x\n", 0o644)
		files = append(files, p)
		asked = append(asked, p)
		if d := filepath.ToSlash(filepath.Dir(p)); d != "." {
			asked = append(asked, d, d+"/")
		}
	}
	for range 6 {
		asked = append(asked, randomPath(r, true))
	}
	return files, asked
}

// randomFolder picks a folder of the tree in dir, or "" for the top.
func randomFolder(r *rand.Rand, dir string, paths []string) string {
	for range 4 {
		p := strings.TrimSuffix(paths[r.IntN(len(paths))], "/")
		if fi, err := os.Stat(filepath.Join(dir, p)); err == nil && fi.IsDir() {
			return p + "/"
		}
	}
	return ""
}

// TestCheckIgnoreMatchesGit builds repositories with random ignore files
// in random places, and asks git and mgit about random paths: both must
// name the same pattern for each path (check-ignore -v -n) and exit the
// same way. Some files are tracked, which check-ignore never reports
// (unless --no-index), and some repositories set core.ignoreCase or
// core.excludesFile.
func TestCheckIgnoreMatchesGit(t *testing.T) {
	for round := range 80 {
		r := rand.New(rand.NewPCG(uint64(round), 2026))
		dir := t.TempDir()
		git(t, dir, "init", "-q")
		files, asked := randomTree(t, r, dir)
		if len(files) == 0 {
			continue
		}
		var rules strings.Builder
		write := func(name, content string) {
			writeFile(t, dir, name, content, 0o644)
			fmt.Fprintf(&rules, "%s:\n%s", name, content)
		}
		write(".gitignore", randomIgnoreFile(r))
		for range r.IntN(3) {
			write(randomFolder(r, dir, asked)+".gitignore", randomIgnoreFile(r))
		}
		if r.IntN(2) == 0 {
			write(".git/info/exclude", randomIgnoreFile(r))
		}
		if r.IntN(3) == 0 {
			write("my-ignores", randomIgnoreFile(r))
			git(t, dir, "config", "core.excludesFile", "my-ignores")
		}
		if r.IntN(3) == 0 {
			git(t, dir, "config", "core.ignoreCase", "true")
		}
		for range r.IntN(3) {
			git(t, dir, "add", "-f", "--", files[r.IntN(len(files))])
		}
		for _, opts := range [][]string{{"-v", "-n"}, {"-v", "-n", "--no-index"}, {}} {
			args := append(append([]string{"check-ignore"}, opts...), asked...)
			g := execIn(dir, nil, "", "git", args...)
			m := execIn(dir, nil, "", mgitBin, args...)
			if g.stdout != m.stdout || exitCode(g.err) != exitCode(m.err) {
				t.Fatalf("round %d, check-ignore %s:\ngit (exit %d):\n%s%s\nmgit (exit %d):\n%s%s\nthe ignore files:\n%s",
					round, strings.Join(opts, " "), exitCode(g.err), g.stdout, g.stderr,
					exitCode(m.err), m.stdout, m.stderr, rules.String())
			}
		}
	}
}

// ignoreTree builds the tree that the status and add tests share: tracked
// and untracked files, ignored files and folders (one of them with a
// tracked file in it), an empty ignored folder, a folder of ignored files
// only, two nested repositories (one of them ignored), a submodule, a FIFO,
// and a folder that took the place of a tracked file.
func ignoreTree(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "init", "-q", "-b", "main")
	writeFile(t, dir, ".gitignore", "*.o\nbuild/\nlogs/\n!keep.o\nig-repo/\ndist/\n", 0o644)
	for _, p := range strings.Fields(`tracked.txt new.txt a.o keep.o t.o src/main.c src/new.c src/x.o
		src/gen/out.o build/bin build/sub/deep docs/readme.md docs/tmp.o onlyig/deeper/x.o onlyig/y.o
		dist/tracked.txt dist/new.txt was-file`) {
		writeFile(t, dir, p, p+"\n", 0o644)
	}
	mkdir(t, filepath.Join(dir, "logs"))
	mkdir(t, filepath.Join(dir, "empty", "inner"))
	for _, nested := range []string{"nested", "ig-repo"} {
		mkdir(t, filepath.Join(dir, nested))
		git(t, filepath.Join(dir, nested), "init", "-q")
		writeFile(t, dir, nested+"/f", "f\n", 0o644)
	}
	run(t, dir, "", "mkfifo", "fifo")
	git(t, dir, "add", "tracked.txt", "src/main.c", "was-file")
	git(t, dir, "add", "-f", "dist/tracked.txt", "t.o")
	head := strings.Repeat("1", 40)
	git(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub")
	writeFile(t, dir, "sub/inside", "a submodule that is not checked out, with a file in it\n", 0o644)
	git(t, dir, "commit", "-q", "-m", "base")
	remove(t, filepath.Join(dir, "was-file"))
	writeFile(t, dir, "was-file/inside", "a folder where a file was\n", 0o644)
	writeFile(t, dir, "dist/tracked.txt", "changed\n", 0o644)
	writeFile(t, dir, "t.o", "changed\n", 0o644)
}

// The untracked and ignored files, in every mode of -u and --ignored.
func TestStatusIgnoredMatchesGit(t *testing.T) {
	dir := t.TempDir()
	ignoreTree(t, dir)
	for _, untracked := range []string{"", "-uno", "-unormal", "-uall", "-u", "--untracked-files=all"} {
		for _, ignored := range []string{"", "--ignored", "--ignored=no", "--ignored=traditional", "--ignored=matching"} {
			args := strings.Fields("status " + untracked + " " + ignored)
			g := execIn(dir, nil, "", "git", append(args, "--porcelain")...)
			m := execIn(dir, nil, "", mgitBin, append(args, "--short")...)
			if g.stdout != m.stdout || (g.err == nil) != (m.err == nil) {
				t.Errorf("%s:\ngit (%v):\n%s%s\nmgit (%v):\n%s%s", strings.Join(args, " "),
					g.err, g.stdout, g.stderr, m.err, m.stdout, m.stderr)
			}
		}
	}

	// The long format lists the same ignored files.
	long := mgit(t, dir, "status", "--ignored")
	_, section, found := strings.Cut(long, "Ignored files:\n")
	if !found {
		t.Fatalf("no ignored files in:\n%s", long)
	}
	for _, line := range strings.Split(strings.TrimSpace(git(t, dir, "status", "--porcelain", "--ignored")), "\n") {
		if p, ok := strings.CutPrefix(line, "!! "); ok && !strings.Contains(section, "\t"+p+"\n") {
			t.Errorf("the long format does not list %s:\n%s", p, long)
		}
	}
}

// Git refuses the same option values as mgit.
func TestStatusRefusesBadModesLikeGit(t *testing.T) {
	dir := newRepo(t)
	for _, args := range [][]string{
		{"-uNORMAL"}, {"-u", "-uAll"}, {"-umaybe"}, {"--untracked-files=2x"}, {"--ignored=yes"},
		{"--ignored="}, {"--ignored=Matching"}, {"-uno", "--ignored=matching"}, {"-ufalse", "--ignored=matching"},
	} {
		g := execIn(dir, nil, "", "git", append([]string{"status"}, args...)...)
		m := execIn(dir, nil, "", mgitBin, append([]string{"status"}, args...)...)
		if g.err == nil || m.err == nil {
			t.Errorf("status %s: git error %v, mgit error %v; want both to refuse", strings.Join(args, " "), g.err, m.err)
		}
	}
}

// Since Git 2.45, -u also takes a yes-or-no value: -ufalse is -uno, and
// -utrue -unormal. With an older git, mgit is only compared with itself.
func TestStatusYesNoUntrackedMatchesGit(t *testing.T) {
	dir := t.TempDir()
	ignoreTree(t, dir)
	newGit := gitAtLeast(t, "2.45")
	for _, c := range []struct{ value, mode string }{
		{"false", "no"}, {"Off", "no"}, {"0", "no"}, {"0x0", "no"}, {"", "no"}, {"NO", "no"},
		{"true", "normal"}, {"YES", "normal"}, {"on", "normal"}, {"1", "normal"}, {"-1", "normal"},
		{" 2", "normal"}, // a number may start with spaces
	} {
		value, mode := c.value, c.mode
		args := []string{"status", "--untracked-files=" + value}
		m := execIn(dir, nil, "", mgitBin, append(args, "--short")...)
		want := mgit(t, dir, "status", "--short", "-u"+mode)
		if m.err != nil || m.stdout != want {
			t.Errorf("mgit %q (%v):\n%s%s\nwant, as -u%s:\n%s", args, m.err, m.stdout, m.stderr, mode, want)
		}
		if newGit {
			if g := git(t, dir, append(args, "--porcelain")...); g != m.stdout {
				t.Errorf("%q:\ngit:\n%s\nmgit:\n%s", args, g, m.stdout)
			}
		}
	}
}

// add skips the ignored files, reports the ignored paths you name, in
// Git's words, and fails, but stages everything else; -f adds them all.
func TestAddIgnoredMatchesGit(t *testing.T) {
	for _, c := range []struct {
		sub  string // the folder to run add in
		args []string
	}{
		{"", []string{"."}}, // without the nested repository (see TestAddRefusesNestedRepositories)
		{"", []string{"a.o"}},
		{"", []string{"a.o", "new.txt"}},
		{"", []string{"t.o"}}, // tracked: never ignored
		{"", []string{"dist"}},
		{"", []string{"dist/"}},
		{"", []string{"dist/tracked.txt"}}, // staged, and dist is reported
		{"", []string{"dist/new.txt"}},
		{"", []string{"src"}},
		{"", []string{"src/x.o", "a.o", "dist/new.txt", "src/x.o"}},
		{"", []string{"src/gen"}},
		{"", []string{"logs"}},
		{"", []string{"onlyig"}},
		{"", []string{"ig-repo"}},
		{"", []string{"./a.o", "src/../keep.o"}},
		{"", []string{"-f", "a.o"}},
		{"", []string{"a.o", "--force"}},
		{"", []string{"-f", "src", "build"}},
		{"", []string{"--", "a.o"}},
		{"src", []string{"x.o", "."}},
		{"dist", []string{"."}},
	} {
		w := newTwins(t, func(dir string) {
			ignoreTree(t, dir)
			removeAll(t, filepath.Join(dir, "nested"))
		})
		args := append([]string{"add"}, c.args...)
		g := execIn(filepath.Join(w.git, c.sub), nil, "", "git", args...)
		m := execIn(filepath.Join(w.mgit, c.sub), nil, "", mgitBin, args...)
		what := strings.Join(args, " ")
		if exitCode(g.err) != exitCode(m.err) || newAdvice(g.stderr) != m.stderr {
			t.Errorf("%s (in %q):\ngit (exit %d):\n%s\nmgit (exit %d):\n%s", what, c.sub,
				exitCode(g.err), g.stderr, exitCode(m.err), m.stderr)
		}
		if gs, ms := snapshot(t, w.git), snapshot(t, w.mgit); gs != ms {
			t.Errorf("%s: the repositories differ afterwards\ngit:\n%s\nmgit:\n%s", what, gs, ms)
		}
	}
}

// newAdvice puts the hint of git before 2.48 on how to turn the hint off
// in the words of newer Git, which mgit uses.
func newAdvice(stderr string) string {
	return strings.ReplaceAll(stderr,
		"hint: Turn this message off by running\nhint: \"git config advice.addIgnoredFile false\"\n",
		"hint: Disable this message with \"git config set advice.addIgnoredFile false\"\n")
}

// The hint after the list of ignored paths can be turned off.
func TestAddIgnoredHintMatchesGit(t *testing.T) {
	w := newTwins(t, func(dir string) {
		ignoreTree(t, dir)
		git(t, dir, "config", "advice.addIgnoredFile", "false")
	})
	g := execIn(w.git, nil, "", "git", "add", "a.o")
	m := execIn(w.mgit, nil, "", mgitBin, "add", "a.o")
	if g.stderr != m.stderr || strings.Contains(m.stderr, "hint") {
		t.Errorf("git:\n%s\nmgit:\n%s", g.stderr, m.stderr)
	}
}

// mgit cannot add a repository inside the working tree, which git would add
// as a submodule: it refuses, ignored or not, unless the rules hide it.
func TestAddRefusesNestedRepositories(t *testing.T) {
	dir := t.TempDir()
	ignoreTree(t, dir)
	for _, args := range [][]string{{"add", "."}, {"add", "nested"}, {"add", "-f", "ig-repo"}, {"add", "-f", "."}} {
		if msg := mgitFails(t, dir, nil, args...); !strings.Contains(msg, "holds a repository of its own") {
			t.Errorf("mgit %s: %s", strings.Join(args, " "), msg)
		}
	}
}

// The options of check-ignore, its mistakes and its --stdin mode, compared
// with git: the same output and the same exit status (128 for an error).
func TestCheckIgnoreOptionsMatchGit(t *testing.T) {
	dir := t.TempDir()
	ignoreTree(t, dir)
	symlink(t, "src", filepath.Join(dir, "lnk"))
	for _, c := range []struct {
		sub, stdin string
		args       []string
	}{
		{"", "", []string{"a.o"}},
		{"", "", []string{"-v", "a.o", "keep.o", "new.txt"}},
		{"", "", []string{"-v", "-n", ".", "a.o", "keep.o", "new.txt", "dist", "dist/", "dist/new.txt", "t.o"}},
		{"", "", []string{"-vn", "a.o/", "src/gen/", "nothere.o", "build/x/y"}},
		{"", "", []string{":/a.o", ":(top)src/x.o", ":/"}},
		{"", "", []string{"*.o"}},
		{"", "", []string{"-v", "src/*.o"}},
		{"", "", []string{"-q", "a.o"}},
		{"", "", []string{"--quiet", "new.txt"}},
		{"", "", []string{"--no-index", "-v", "t.o", "dist/tracked.txt"}},
		{"", "", []string{"--", "-v"}},
		{"src", "", []string{"-v", "x.o", "../a.o", "../dist/x", "gen"}},
		{"src", "", []string{":/a.o"}},
		{"", "", []string{""}},
		{"", "", []string{}},
		{"", "", []string{"-q", "a.o", "b.o"}},
		{"", "", []string{"-q", "-v", "a.o"}},
		{"", "", []string{"-n", "a.o"}},
		{"", "", []string{"-z", "a.o"}},
		{"", "", []string{"--stdin", "a.o"}},
		{"", "", []string{"../x"}},
		{"", "", []string{":!a.o"}},
		{"", "", []string{"-v", "lnk/x.o"}},
		{"", "", []string{"-v", "lnk"}},
		{"", "", []string{"sub/inside"}},
		{"", "a.o\n\"src/x.o\"\nnew.txt\n", []string{"--stdin"}},
		{"", "a.o\n\"src/x.o\"\nnew.txt", []string{"-v", "-n", "--stdin"}},
		{"", "a.o\n\n", []string{"--stdin"}},
		{"", "\"bad\n", []string{"--stdin"}},
		{"", "\"\\141.o\"\n", []string{"--stdin"}},
		{"", "a.o\x00src/x.o\x00new.txt\x00", []string{"-z", "--stdin"}},
		{"", "a.o\x00new.txt", []string{"-z", "-v", "-n", "--stdin"}},
	} {
		args := append([]string{"check-ignore"}, c.args...)
		g := execIn(filepath.Join(dir, c.sub), nil, c.stdin, "git", args...)
		m := execIn(filepath.Join(dir, c.sub), nil, c.stdin, mgitBin, args...)
		if g.stdout != m.stdout || exitCode(g.err) != exitCode(m.err) {
			t.Errorf("%q (in %q, stdin %q):\ngit (exit %d):\n%q %s\nmgit (exit %d):\n%q %s", args, c.sub, c.stdin,
				exitCode(g.err), g.stdout, g.stderr, exitCode(m.err), m.stdout, m.stderr)
		}
	}
}

// A .gitignore that is a symbolic link is not read, with a warning, by
// status, add and check-ignore alike.
func TestIgnoreFileLinksAreNotFollowedLikeGit(t *testing.T) {
	w := newTwins(t, func(dir string) {
		git(t, dir, "init", "-q")
		writeFile(t, dir, "rules", "*.x\n", 0o644)
		writeFile(t, dir, "d/a.x", "a\n", 0o644)
		symlink(t, "../rules", filepath.Join(dir, "d", ".gitignore"))
	})
	for _, args := range [][]string{{"status", "--short"}, {"check-ignore", "-v", "-n", "d/a.x"}, {"add", "d"}} {
		g := execIn(w.git, nil, "", "git", args...)
		m := execIn(w.mgit, nil, "", mgitBin, args...)
		const warning = "warning: unable to access 'd/.gitignore': too many levels of symbolic links"
		if g.stdout != m.stdout || !strings.Contains(strings.ToLower(g.stderr), warning) || !strings.Contains(m.stderr, warning) {
			t.Errorf("%s:\ngit:\n%s%s\nmgit:\n%s%s", strings.Join(args, " "), g.stdout, g.stderr, m.stdout, m.stderr)
		}
	}
	if gs, ms := snapshot(t, w.git), snapshot(t, w.mgit); gs != ms {
		t.Errorf("the repositories differ afterwards\ngit:\n%s\nmgit:\n%s", gs, ms)
	}
}

// Git compares the plain start of a pattern on its own, and since Git 2.52
// gives the wildcard matcher its last character too, so that the "**" of
// "a**/b" is no "any folders": "a**/b" does not match "ab" (lesson 7.3).
func TestStarsAfterPlainTextMatchGit(t *testing.T) {
	if !gitAtLeast(t, "2.52") {
		t.Skip("git before 2.52 matches \"a**/b\" with \"ab\"")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	writeFile(t, dir, ".gitignore", "a**/b\nc/**/d\nx*y**/z\ns/t**\n/u**/v\n", 0o644)
	writeFile(t, dir, "sub/.gitignore", "e**/f\n", 0o644)
	args := []string{"check-ignore", "-v", "-n", "ab", "a/b", "axy/b", "a/x/b", "c/d", "c/d/d", "cd",
		"xyz", "xay/z", "x/y/z", "xy/q/z", "s/t", "s/tt/u", "s/t/u", "uv", "u/v", "u/w/v",
		"sub/ef", "sub/e/f", "sub/exf", "sub/e/x/f", "ef"}
	g := execIn(dir, nil, "", "git", args...)
	m := execIn(dir, nil, "", mgitBin, args...)
	if g.stdout != m.stdout || exitCode(g.err) != exitCode(m.err) {
		t.Errorf("git (exit %d):\n%s%s\nmgit (exit %d):\n%s%s", exitCode(g.err), g.stdout, g.stderr,
			exitCode(m.err), m.stdout, m.stderr)
	}
}

// Since Git 2.52, a path in the config can start with ":(optional)": when
// there is no file, the setting counts as not set, so your own ignore file
// is the default one again.
func TestOptionalExcludesFileMatchesGit(t *testing.T) {
	if !gitAtLeast(t, "2.52") {
		t.Skip("git before 2.52 takes \":(optional)\" as part of the path")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	writeFile(t, dir, "home/.config/git/ignore", "*.default\n", 0o644)
	writeFile(t, dir, "mine", "*.mine\n", 0o644)
	env := map[string]string{"HOME": filepath.Join(dir, "home")}
	for _, value := range []string{":(optional)mine", ":(optional)none", ":(optional)~/none", ":(optional)~/.config/git/ignore"} {
		git(t, dir, "config", "core.excludesFile", value)
		args := []string{"check-ignore", "-v", "-n", "a.default", "a.mine"}
		g := execIn(dir, env, "", "git", args...)
		m := execIn(dir, env, "", mgitBin, args...)
		if g.stdout != m.stdout || exitCode(g.err) != exitCode(m.err) {
			t.Errorf("core.excludesFile = %s:\ngit (exit %d):\n%s%s\nmgit (exit %d):\n%s%s", value,
				exitCode(g.err), g.stdout, g.stderr, exitCode(m.err), m.stdout, m.stderr)
		}
	}
}

// Since Git 2.46, an ignore file of 100 MiB or more is not read: a
// .gitignore is skipped with a warning, and your own file is an error. One
// byte less is read: Git adds a newline at the end, and refuses more than
// 100 MiB. (The files are sparse: they take almost no room on the disk.)
func TestLargeIgnoreFilesMatchGit(t *testing.T) {
	if !gitAtLeast(t, "2.46") {
		t.Skip("git before 2.46 reads an ignore file of any size")
	}
	const limit = 100 << 20
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	for name, size := range map[string]int64{"big/.gitignore": limit, "fits/.gitignore": limit - 1, "mine": limit} {
		writeFile(t, dir, name, "*.x\n", 0o644)
		if err := os.Truncate(filepath.Join(dir, name), size); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"check-ignore", "-v", "-n", "big/a.x", "fits/a.x"}
	g := execIn(dir, nil, "", "git", args...)
	m := execIn(dir, nil, "", mgitBin, args...)
	const warning = "warning: ignoring excessively large pattern file: big/.gitignore\n"
	if g.stdout != m.stdout || exitCode(g.err) != exitCode(m.err) || g.stderr != warning || m.stderr != warning {
		t.Errorf("git (exit %d):\n%s%s\nmgit (exit %d):\n%s%s", exitCode(g.err), g.stdout, g.stderr,
			exitCode(m.err), m.stdout, m.stderr)
	}

	// Git warns, then stops: "fatal: cannot use mine as an exclude file".
	git(t, dir, "config", "core.excludesFile", "mine")
	g = execIn(dir, nil, "", "git", args...)
	m = execIn(dir, nil, "", mgitBin, args...)
	const refusal = "cannot use mine as an exclude file"
	if exitCode(g.err) != exitCode(m.err) || !strings.Contains(g.stderr, refusal) || !strings.Contains(m.stderr, refusal) {
		t.Errorf("a large core.excludesFile:\ngit (exit %d):\n%s\nmgit (exit %d):\n%s", exitCode(g.err), g.stderr,
			exitCode(m.err), m.stderr)
	}
}
