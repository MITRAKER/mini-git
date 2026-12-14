// Package ignore decides which files Git ignores. An ignored file is one
// that `status` does not list as untracked and that `add` does not add
// unless you force it (add -f). A file that is already tracked is never
// ignored: the rules are only for the files Git does not know yet.
//
// The rules are patterns, one per line, in three kinds of files:
//
//   - .gitignore in any folder of the working tree: its patterns are about
//     the paths inside that folder, and they are committed with it;
//   - .git/info/exclude: your own patterns for this repository only, never
//     committed;
//   - your own ignore file for all your repositories: core.excludesFile, or
//     ~/.config/git/ignore when that is not set.
//
// A line holds one pattern (see Pattern for the details):
//
//	*.log         every .log file, in any folder
//	!keep.log     ... but not keep.log: "!" takes a match back
//	/build        build at the top only: a "/" ties the pattern to the folder
//	docs/*.html   a pattern with a "/" in it matches the whole path
//	tmp/          a pattern ending in "/" matches folders only
//	**/cache      cache in any folder: "**" is any number of folders
//
// An ignored folder hides everything inside it: Git does not even look
// inside, so a "!" pattern cannot take back a file in an ignored folder,
// and the folder's own .gitignore is never read. Rules.Match tells, for
// one path, which pattern decides.
package ignore

import (
	"strings"

	"github.com/MITRAKER/mini-git/internal/wildmatch"
)

// Pattern is one line of an ignore file.
//
// A pattern with no "/" in it (apart from one at its end) is about the
// last part of a path, in any folder below its file: "*.log" matches
// "a.log" and "src/b.log". Any other "/" ties the pattern to the folder of
// its file: "/build" and "doc/*.html" match from there, and their "*",
// "?" and "[...]" never match a "/" (only "**" does). The wildcards are
// Git's (see package wildmatch).
type Pattern struct {
	Source string // the file it comes from, named as Git names it (see Rules.Match)
	Line   int    // its line number in that file, from 1
	// Text is the pattern as written, without the "!" at its start and
	// the "/" at its end, which Negated and DirOnly stand for.
	Text    string
	Negated bool // a path it matches is not ignored after all ("!" at the start)
	DirOnly bool // it matches folders only ("/" at the end)

	base     string // the folder of its .gitignore: "" for the top, otherwise "a/b/"
	basename bool   // no "/" in Text: it matches the last part of a path
	endsWith bool   // Text is a "*" and then plain characters: the last part of a path ends with them
	literal  int    // how many characters at the start of Text are plain (no wildcard, no "\")
}

// String returns the pattern the way it is written in its file, as
// `check-ignore -v` shows it (without the spaces at its end that Git
// trims).
func (p *Pattern) String() string {
	s := p.Text
	if p.Negated {
		s = "!" + s
	}
	if p.DirOnly {
		s += "/"
	}
	return s
}

// utf8BOM is the byte order mark that some editors put at the start of a
// text file. Git skips it.
const utf8BOM = "\xef\xbb\xbf"

// parse reads the patterns of an ignore file, the way Git's
// add_patterns_from_buffer does. A blank line and a line starting with "#"
// hold no pattern (write "\#" for a pattern that starts with "#"). A "\r"
// at the end of a line goes (a file saved with Windows line ends), and so
// do the spaces at the end of a pattern, unless a "\" escapes one: "a\ "
// is "a" and a space. The patterns are about the paths in the folder base
// ("" for the top, otherwise "a/b/"), and source is the file's name.
func parse(data []byte, source, base string) []Pattern {
	var patterns []Pattern
	for i, line := range strings.Split(strings.TrimPrefix(string(data), utf8BOM), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		line = strings.TrimSuffix(line, "\r")
		if nul := strings.IndexByte(line, 0); nul >= 0 {
			line = line[:nul] // Git reads each line as a C string, which a NUL ends
		}
		patterns = append(patterns, newPattern(trimTrailingSpaces(line), source, base, i+1))
	}
	return patterns
}

// trimTrailingSpaces drops the spaces at the end of a pattern, but not one
// that a "\" escapes (Git's trim_trailing_spaces). Tabs stay.
func trimTrailingSpaces(s string) string {
	firstSpace := -1 // where the spaces at the end start, if s ends with spaces
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			if firstSpace < 0 {
				firstSpace = i
			}
			continue
		case '\\':
			i++ // the escaped character is never trimmed
			if i == len(s) {
				return s // a "\" at the very end: Git keeps everything
			}
		}
		firstSpace = -1
	}
	if firstSpace >= 0 {
		return s[:firstSpace]
	}
	return s
}

// newPattern reads one pattern (Git's parse_path_pattern).
func newPattern(text, source, base string, line int) Pattern {
	p := Pattern{Source: source, Line: line, base: base}
	if strings.HasPrefix(text, "!") {
		p.Negated, text = true, text[1:]
	}
	// Git looks for wildcards before it takes the "/" off the end.
	p.literal = wildmatch.PlainPrefix(text)
	p.endsWith = strings.HasPrefix(text, "*") && wildmatch.PlainPrefix(text[1:]) == len(text)-1
	if strings.HasSuffix(text, "/") {
		p.DirOnly, text = true, text[:len(text)-1]
	}
	p.literal = min(p.literal, len(text))
	p.basename = !strings.Contains(text, "/")
	p.Text = text
	return p
}

// matches reports whether the pattern matches path, a repository path
// whose last part is name. fold ignores the case of letters
// (core.ignoreCase). The caller has looked at DirOnly already.
func (p *Pattern) matches(path, name string, fold bool) (bool, error) {
	if p.basename {
		return p.matchName(name, fold)
	}
	return p.matchPath(path, fold)
}

// matchName matches a pattern with no "/" against the last part of a path
// (Git's match_basename). Like Git, it compares a pattern with no wildcard,
// or "*" and plain characters, without the wildcard matcher.
func (p *Pattern) matchName(name string, fold bool) (bool, error) {
	switch {
	case p.literal == len(p.Text):
		return equal(p.Text, name, fold), nil
	case p.endsWith:
		tail := p.Text[1:]
		return len(tail) <= len(name) && equal(tail, name[len(name)-len(tail):], fold), nil
	}
	return wildmatch.Match(p.Text, name, caseFlag(fold))
}

// matchPath matches a pattern with a "/" against the whole path, from the
// folder of the pattern's file (Git's match_pathname). Like Git, it first
// compares the plain characters at the start of the pattern, and gives
// only the rest to the wildcard matcher, with the last plain character
// still in front. The wildcard matcher needs that character to see that
// the "**" of "foo**/bar" does not start a folder name: without it, Git
// before 2.52 matched "foo**/bar" with "foobar", as "**/bar" alone means
// "bar in any folder".
func (p *Pattern) matchPath(path string, fold bool) (bool, error) {
	pattern, literal := p.Text, p.literal
	if strings.HasPrefix(pattern, "/") {
		pattern, literal = pattern[1:], literal-1
	}
	name := path
	if base := strings.TrimSuffix(p.base, "/"); base != "" {
		if len(path) <= len(base) || path[len(base)] != '/' || !equal(path[:len(base)], base, fold) {
			return false, nil
		}
		name = path[len(base)+1:]
	}
	if literal > 0 {
		if literal > len(name) || !equal(pattern[:literal], name[:literal], fold) {
			return false, nil
		}
		if literal == len(pattern) && literal == len(name) {
			return true, nil
		}
		pattern, name = pattern[literal-1:], name[literal-1:]
	}
	return wildmatch.Match(pattern, name, wildmatch.Pathname|caseFlag(fold))
}

// caseFlag returns the wildmatch flag for fold.
func caseFlag(fold bool) wildmatch.Flags {
	if fold {
		return wildmatch.CaseFold
	}
	return 0
}

// equal compares two strings, ignoring the case of the letters A to Z if
// fold is true (Git's fspathncmp: other characters are compared as bytes).
func equal(a, b string, fold bool) bool {
	if !fold || len(a) != len(b) {
		return a == b
	}
	for i := range len(a) {
		if lower(a[i]) != lower(b[i]) {
			return false
		}
	}
	return true
}

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
