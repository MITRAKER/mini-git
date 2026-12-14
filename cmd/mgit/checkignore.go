package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/MITRAKER/mini-git/internal/ignore"
	"github.com/MITRAKER/mini-git/internal/index"
	"github.com/MITRAKER/mini-git/internal/quote"
	"github.com/MITRAKER/mini-git/internal/repo"
	"github.com/MITRAKER/mini-git/internal/wildmatch"
)

const checkIgnoreUsage = "mgit check-ignore [-q] [-v [-n]] [--no-index] (<path>... | --stdin [-z])"

// maxStdinPaths bounds how many paths check-ignore --stdin reads (coding
// standard, rule 2), and maxStdinPath how long one of them may be (rule 3).
const (
	maxStdinPaths = 1 << 24
	maxStdinPath  = 1 << 16
)

// checkIgnoreArgs are the options and paths of mgit check-ignore.
type checkIgnoreArgs struct {
	quiet, verbose, nonMatching bool
	stdin, nul, noIndex         bool
	paths                       []string
}

// mgit check-ignore [-q] [-v [-n]] [--no-index] (<path>... | --stdin [-z])
//
// For each path, it tells whether the ignore rules hide it, and with -v,
// which pattern decides: "source:line:pattern<TAB>path", where a pattern
// that starts with "!" means the path is not ignored after all. Like Git, a
// path that the index tracks is never ignored, and is not even looked at
// (unless --no-index). The exit status is 0 if a path matched, 1 if none
// did, and 128 for an error.
func runCheckIgnore(args []string, out *output) error {
	a, err := parseCheckIgnoreArgs(args)
	if err != nil {
		return err
	}
	c, err := newIgnoreChecker(a, out)
	if err != nil {
		return fatalError{err}
	}
	if a.stdin {
		err = c.checkStdin(os.Stdin)
	} else {
		err = c.checkPaths(a.paths)
	}
	c.printWarnings()
	switch {
	case err != nil:
		return fatalError{err}
	case c.matched == 0:
		return exitError(exitFail)
	}
	return nil
}

// parseCheckIgnoreArgs reads the options of mgit check-ignore. They may
// come before or after the paths, and short ones may go together ("-vn"),
// as in Git; everything after "--" is a path.
func parseCheckIgnoreArgs(args []string) (checkIgnoreArgs, error) {
	var a checkIgnoreArgs
	for i, arg := range args {
		if arg == "--" {
			a.paths = append(a.paths, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			a.paths = append(a.paths, arg)
			continue
		}
		if err := a.option(arg); err != nil {
			return a, err
		}
	}
	err := a.check()
	return a, err
}

// option reads one option, or a group of short ones.
func (a *checkIgnoreArgs) option(arg string) error {
	switch arg {
	case "--quiet":
		a.quiet = true
	case "--verbose":
		a.verbose = true
	case "--non-matching":
		a.nonMatching = true
	case "--stdin":
		a.stdin = true
	case "--no-index":
		a.noIndex = true
	case "-h", "--help":
		return usageError(checkIgnoreUsage)
	default:
		if strings.HasPrefix(arg, "--") || !a.shortOptions(arg[1:]) {
			return fmt.Errorf("unknown option %q\n%w", arg, usageError(checkIgnoreUsage))
		}
	}
	return nil
}

// shortOptions reads the letters of a group of short options, and reports
// whether they are all options.
func (a *checkIgnoreArgs) shortOptions(letters string) bool {
	for _, c := range letters {
		switch c {
		case 'q':
			a.quiet = true
		case 'v':
			a.verbose = true
		case 'n':
			a.nonMatching = true
		case 'z':
			a.nul = true
		default:
			return false
		}
	}
	return true
}

// check applies Git's rules about which options go together.
func (a *checkIgnoreArgs) check() error {
	msg := a.inputMistake()
	if msg == "" {
		msg = a.outputMistake()
	}
	if msg == "" {
		return nil
	}
	return fatalError{errors.New(msg)}
}

// inputMistake returns what is wrong with the way the paths are given, in
// Git's words, or "".
func (a *checkIgnoreArgs) inputMistake() string {
	switch {
	case a.stdin && len(a.paths) > 0:
		return "cannot specify pathnames with --stdin"
	case !a.stdin && a.nul:
		return "-z only makes sense with --stdin"
	case !a.stdin && len(a.paths) == 0:
		return "no path specified"
	}
	return ""
}

// outputMistake returns what is wrong with the options that choose what
// to print, in Git's words, or "".
func (a *checkIgnoreArgs) outputMistake() string {
	switch {
	case a.quiet && len(a.paths) > 1:
		return "--quiet is only valid with a single pathname"
	case a.quiet && a.verbose:
		return "cannot have both --quiet and --verbose"
	case a.nonMatching && !a.verbose:
		return "--non-matching is only valid with --verbose"
	}
	return ""
}

// ignoreChecker answers for the paths of one mgit check-ignore.
type ignoreChecker struct {
	a       checkIgnoreArgs
	out     *output
	r       *repo.Repo
	prefix  string       // the folder the command runs in (see repo.Repo.Prefix)
	ix      *index.Index // empty with --no-index
	rules   *ignore.Rules
	matched int // the paths that a pattern matched
	warned  int // how many of the rules' warnings are printed
}

// newIgnoreChecker reads what check-ignore needs: the repository, the index
// and the ignore rules.
func newIgnoreChecker(a checkIgnoreArgs, out *output) (*ignoreChecker, error) {
	r, err := findWorkTree()
	if err != nil {
		return nil, err
	}
	prefix, _, err := r.Prefix()
	if err != nil {
		return nil, err
	}
	ix := &index.Index{}
	if !a.noIndex {
		if ix, err = index.Read(r.IndexPath()); err != nil {
			return nil, err
		}
	}
	rules, err := ignore.Load(r, ix)
	if err != nil {
		return nil, err
	}
	return &ignoreChecker{a: a, out: out, r: r, prefix: prefix, ix: ix, rules: rules}, nil
}

// checkPaths answers for the paths given as arguments. Like Git, it reads
// them all before it answers for any, so a wrong one stops it before it
// prints anything.
func (c *ignoreChecker) checkPaths(args []string) error {
	specs := make([]typedPath, len(args))
	for i, arg := range args {
		ps, err := c.readPath(arg)
		if err != nil {
			return err
		}
		specs[i] = ps
	}
	for _, ps := range specs {
		if err := c.check(ps); err != nil {
			return err
		}
	}
	return nil
}

// checkStdin answers for the paths on standard input, one per line, or
// each ended by a NUL with -z. Without -z, a line that starts with '"' is a
// quoted path (see quote.Unquote). Like Git, it prints each answer as soon
// as it has it, so a program can ask one path at a time and read the
// answer before it asks the next.
func (c *ignoreChecker) checkStdin(in io.Reader) error {
	end := byte('\n')
	if c.a.nul {
		end = 0
	}
	br := bufio.NewReaderSize(in, maxStdinPath)
	for range maxStdinPaths + 1 {
		line, err := br.ReadSlice(end)
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			return fmt.Errorf("a path on standard input is longer than %d bytes", maxStdinPath)
		case errors.Is(err, io.EOF) && len(line) == 0:
			return nil
		case err != nil && !errors.Is(err, io.EOF):
			return err
		}
		if err := c.checkLine(strings.TrimSuffix(string(line), string(end))); err != nil {
			return err
		}
		if err := c.out.flush(); err != nil {
			return err
		}
	}
	return fmt.Errorf("more than %d paths on standard input", maxStdinPaths)
}

// checkLine answers for one path read from standard input.
func (c *ignoreChecker) checkLine(line string) error {
	if !c.a.nul && strings.HasPrefix(line, `"`) {
		unquoted, err := quote.Unquote(line)
		if err != nil {
			return err
		}
		line = unquoted
	}
	ps, err := c.readPath(line)
	if err != nil {
		return err
	}
	return c.check(ps)
}

// typedPath is a path given to check-ignore.
type typedPath struct {
	arg   string // as typed, which is how check-ignore prints it
	path  string // the repository path ("" for the whole tree); a "/" at the end means a folder
	plain int    // how many bytes at the start of path have no wildcard (see inIndex)
}

// readPath reads a path as typed in the folder the command runs in, the way
// Git reads a pathspec for check-ignore. Of Git's pathspec magic, only
// ":/" and ":(top)" (the path starts at the top) are allowed, as in Git.
// Like Git, it refuses a path behind a symbolic link, or inside a
// submodule.
func (c *ignoreChecker) readPath(arg string) (typedPath, error) {
	rest, prefix, err := c.magic(arg)
	if err != nil {
		return typedPath{}, err
	}
	p, err := c.r.PrefixPath(prefix, rest)
	if err != nil {
		return typedPath{}, err
	}
	behind, err := c.r.BehindSymlink(p)
	switch {
	case err != nil:
		return typedPath{}, err
	case behind:
		return typedPath{}, fmt.Errorf("pathspec '%s' is beyond a symbolic link", arg)
	}
	for _, e := range c.ix.Entries {
		if e.Mode == index.ModeSubmodule && len(p) > len(e.Path)+1 && strings.HasPrefix(p, e.Path+"/") {
			return typedPath{}, fmt.Errorf("pathspec '%s' is in submodule '%s'", arg, e.Path)
		}
	}
	plain := wildmatch.PlainPrefix(p)
	if prefix != "" && strings.HasPrefix(p, prefix) {
		plain = max(plain, len(prefix)) // the folder the command runs in has no wildcards
	}
	return typedPath{arg: arg, path: p, plain: plain}, nil
}

// magic reads the pathspec magic at the start of arg, if any. It returns
// the path after it, and the folder that path starts in.
func (c *ignoreChecker) magic(arg string) (rest, prefix string, err error) {
	switch {
	case arg == "":
		return "", "", errors.New("empty string is not a valid pathspec. please use . instead if you meant to match all paths")
	case strings.HasPrefix(arg, ":(top)"):
		return arg[len(":(top)"):], "", nil
	case strings.HasPrefix(arg, ":/"):
		rest = strings.TrimLeft(arg[1:], "/")
		return strings.TrimPrefix(rest, ":"), "", nil
	case strings.HasPrefix(arg, ":"):
		return "", "", fmt.Errorf("%s: pathspec magic not supported by this command (only ':/' and ':(top)' are)", arg)
	}
	return arg, c.prefix, nil
}

// check answers for one path (Git's check_ignore, for one pathspec).
func (c *ignoreChecker) check(ps typedPath) error {
	var pt *ignore.Pattern
	tracked, err := c.inIndex(ps)
	if err == nil && !tracked {
		pt, err = c.rules.Match(ps.path, ignore.Unknown)
	}
	if err != nil {
		return err
	}
	if pt != nil && pt.Negated && !c.a.verbose {
		pt = nil // without -v, a "!" pattern is no match
	}
	if pt != nil {
		c.matched++
	}
	if !c.a.quiet && (pt != nil || c.a.nonMatching) {
		c.print(ps.arg, pt)
	}
	c.printWarnings()
	return nil
}

// inIndex reports whether the path matches an entry of the index, the way
// Git matches a pathspec (match_pathspec_item): the entry's own path, a
// path inside the folder it names, or, when it has wildcards, a path they
// match. Those wildcards are not the ignore rules': "*" matches "/" too.
func (c *ignoreChecker) inIndex(ps typedPath) (bool, error) {
	for _, e := range c.ix.Entries {
		ok, err := pathspecMatches(ps, e.Path, e.Mode == index.ModeSubmodule)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// pathspecMatches reports whether the pathspec ps matches the index path
// name. isDir tells that name is a submodule, which a path ending in "/"
// matches.
func pathspecMatches(ps typedPath, name string, isDir bool) (bool, error) {
	p := ps.path
	switch {
	case p == "":
		return true, nil
	case strings.HasPrefix(name, p):
		if len(name) == len(p) || p[len(p)-1] == '/' || name[len(p)] == '/' {
			return true, nil
		}
	case isDir && strings.HasSuffix(p, "/") && name == p[:len(p)-1]:
		return true, nil
	}
	if ps.plain == len(p) || len(name) < ps.plain || name[:ps.plain] != p[:ps.plain] {
		return false, nil
	}
	return wildmatch.Match(p[ps.plain:], name[ps.plain:], 0)
}

// print writes the answer for one path as Git's check-ignore does: the path
// as typed, after the pattern with -v ("::" when none matched), quoted
// unless -z, where NULs end the fields.
func (c *ignoreChecker) print(arg string, pt *ignore.Pattern) {
	switch {
	case c.a.nul && !c.a.verbose:
		c.out.printf("%s\x00", arg)
	case c.a.nul && pt == nil:
		c.out.printf("\x00\x00\x00%s\x00", arg)
	case c.a.nul:
		c.out.printf("%s\x00%d\x00%s\x00%s\x00", pt.Source, pt.Line, pt, arg)
	case !c.a.verbose:
		c.out.printf("%s\n", quote.Path(arg))
	case pt == nil:
		c.out.printf("::\t%s\n", quote.Path(arg))
	default:
		c.out.printf("%s:%d:%s\t%s\n", quote.Path(pt.Source), pt.Line, pt, quote.Path(arg))
	}
}

// printWarnings prints the warnings about ignore files that could not be
// read, as they come.
func (c *ignoreChecker) printWarnings() {
	warnings := c.rules.Warnings()
	for ; c.warned < len(warnings); c.warned++ {
		fmt.Fprintf(os.Stderr, "warning: %s\n", warnings[c.warned])
	}
}
