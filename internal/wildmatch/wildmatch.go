// Package wildmatch matches a text, usually a path, against a pattern with
// wildcards, exactly the way Git does (Git's wildmatch.c). Git uses it for
// the patterns in .gitignore files, and for the patterns that `git tag -l`
// and `git branch --list` take.
//
//	?        any one character
//	*        any run of characters, even none
//	**       the same; with Pathname, see below
//	[a-z]    one character of a set: [abc], a range [a-z], a class
//	         [[:digit:]]; [!a-z] or [^a-z] is one character not in it
//	\x       the character x itself, so \* is a star
//
// With the flag Pathname, "/" is special: "?", "*" and a set never match
// it. Only "**" does, and only when it stands for whole folders: "**/x"
// (x in any folder), "x/**" (everything inside x) and "a/**/b" (a/b, a/x/b,
// a/x/y/b ...). Any other "**" is a plain "*".
//
// Git's code calls itself once for each star of the pattern. mgit keeps no
// recursion (coding standard, rule 1), so a stack holds the stars that are
// still trying positions in the text, innermost last; it does exactly what
// the recursive calls do, step for step, so that every answer is Git's.
package wildmatch

import (
	"fmt"
	"strings"
)

// Flags change how a pattern matches.
type Flags uint8

const (
	// CaseFold ignores the case of the letters A to Z, as Git does when
	// core.ignorecase is true.
	CaseFold Flags = 1 << iota
	// Pathname makes "/" special (Git's WM_PATHNAME): see the package
	// comment.
	Pathname
)

// maxSteps bounds the work of one match (coding standard, rule 2). Each
// star tries at most every position of the text, and the stack holds at
// most one frame per star of the pattern, but stars inside stars multiply
// their tries: a pattern made to be slow could keep Git busy for years. A
// real pattern takes a few hundred steps.
const maxSteps = 1 << 22

// result is how a part of the pattern ended, one of Git's four answers.
type result uint8

const (
	matched           result = iota // WM_MATCH
	noMatch                         // WM_NOMATCH: the star before may try further on
	abortAll                        // WM_ABORT_ALL: no star can help any more
	abortToDoubleStar               // WM_ABORT_TO_STARSTAR: only a "**" further back can
)

// PlainPrefix returns how many bytes at the start of pattern are plain:
// before the first wildcard ("*", "?" or "[") or backslash (Git's
// simple_length). Git compares them as they are, and gives only the rest of
// the pattern to Match.
func PlainPrefix(pattern string) int {
	if i := strings.IndexAny(pattern, `*?[\`); i >= 0 {
		return i
	}
	return len(pattern)
}

// Match reports whether text matches pattern. The error is for a pattern
// that needs more than maxSteps steps.
func Match(pattern, text string, flags Flags) (bool, error) {
	return match(pattern, text, flags, maxSteps)
}

// match is Match with a bound of its own on the steps, for the tests.
func match(pattern, text string, flags Flags, limit int) (bool, error) {
	m := &matcher{pat: pattern, text: text, flags: flags, limit: limit}
	r, err := m.run()
	return r == matched, err
}

// matcher is one match in progress.
type matcher struct {
	pat, text string
	flags     Flags
	limit     int     // the most steps run may take
	stack     []frame // the stars trying positions, innermost last
}

// frame is a star of the pattern trying the positions of the text one by
// one, where Git's code calls itself. A frame can also be the first try of
// a "**/": does the rest of the pattern match right here, as if "**/" stood
// for no folder at all?
type frame struct {
	p          int  // where the pattern goes on after the star: what each try matches
	t          int  // the position in the text being tried
	tc         byte // the character at t, as Git's loop last saw it
	matchSlash bool // the star can match a "/"
	zeroDirs   bool // the first try of "**/": the rest after the "/", at t
}

// step is what to do next: push a new star (push), try the innermost star
// at its position again (again), or give the answer res to the innermost
// star (or, with no star left, end the match with it).
type step struct {
	res   result
	push  *frame
	again bool
}

// run matches the whole pattern against the whole text. It scans from the
// start; each time a scan stops at a star, the star goes on the stack and
// tries the rest of the pattern at the positions of the text; each answer
// goes back to the innermost star, which tries its next position or gives
// its own answer to the star around it. The answer that comes out at the
// bottom of the stack is the match.
func (m *matcher) run() (result, error) {
	s := m.scan(0, 0)
	for steps := 0; ; steps++ {
		if steps >= m.limit {
			return noMatch, fmt.Errorf("the pattern %q takes too long to match against %q", m.pat, m.text)
		}
		switch {
		case s.push != nil:
			m.stack = append(m.stack, *s.push)
			s = m.enter(&m.stack[len(m.stack)-1])
		case s.again:
			s = m.try(&m.stack[len(m.stack)-1])
		case len(m.stack) == 0:
			return s.res, nil
		default:
			s = m.resume(s.res)
		}
	}
}

// enter starts a star that was just pushed: the first try of "**/" with no
// folder, or the loop over the positions of the text.
func (m *matcher) enter(f *frame) step {
	if f.zeroDirs {
		return m.try(f)
	}
	return m.loop(f)
}

// try scans what follows the star of f, at its position in the text.
func (m *matcher) try(f *frame) step {
	if f.zeroDirs {
		return m.scan(f.p+1, f.t) // past the "/" of "**/"
	}
	return m.scan(f.p, f.t)
}

// resume gives the answer res of a try back to the innermost star: it is
// Git's code right after its recursive call returns.
func (m *matcher) resume(res result) step {
	f := &m.stack[len(m.stack)-1]
	if f.zeroDirs {
		if res == matched {
			return m.pop(matched)
		}
		f.zeroDirs, f.matchSlash = false, true // now "**" tries every position
		return m.loop(f)
	}
	switch {
	case res != noMatch:
		if !f.matchSlash || res != abortToDoubleStar {
			return m.pop(res)
		}
	case !f.matchSlash && f.tc == '/':
		return m.pop(abortToDoubleStar) // a single star cannot go past a "/"
	}
	f.t++
	f.tc = m.at(f.t)
	return m.loop(f)
}

// pop ends the innermost star with the answer res, for the star around it.
func (m *matcher) pop(res result) step {
	m.stack = m.stack[:len(m.stack)-1]
	return step{res: res}
}

// loop is the top of a star's loop over the text: it finds the next
// position where the rest of the pattern can start, and asks for a try
// there. When the rest starts with a plain character, the text up to that
// character belongs to the star, so it skips there at once. When the star
// gives up, loop pops it.
func (m *matcher) loop(f *frame) step {
	if f.tc == 0 {
		return m.pop(abortAll) // the text ended before the pattern
	}
	if isGlobSpecial(m.pat[f.p]) {
		return step{again: true}
	}
	want := m.fold(m.pat[f.p])
	for ; f.t < len(m.text); f.t++ { // bounded by the length of the text
		f.tc = m.text[f.t]
		if !f.matchSlash && f.tc == '/' {
			break
		}
		if f.tc = m.fold(f.tc); f.tc == want {
			break
		}
	}
	if f.t >= len(m.text) {
		f.tc = 0
	}
	switch {
	case f.tc == want:
		return step{again: true}
	case f.matchSlash:
		return m.pop(abortAll)
	}
	return m.pop(abortToDoubleStar)
}

// scan matches the pattern from p against the text from t, one character
// at a time (the loop of Git's dowild), until it has an answer or comes to
// a star that must try positions.
func (m *matcher) scan(p, t int) step {
	for p < len(m.pat) { // p moves forward on every round: bounded by the pattern
		pc := m.pat[p]
		if t >= len(m.text) && pc != '*' {
			return step{res: abortAll}
		}
		tc := m.fold(m.at(t))
		if pc == '*' {
			s, np, nt, goOn := m.star(p, t, tc)
			if !goOn {
				return s
			}
			p, t = np, nt
			continue
		}
		end, res := m.one(p, tc)
		if res != matched {
			return step{res: res}
		}
		p = end + 1
		t++
	}
	if t < len(m.text) {
		return step{res: noMatch}
	}
	return step{res: matched}
}

// one matches the part of the pattern at p that stands for one character
// of the text (a set, "?", an escaped or a plain character) against the
// text character tc, already folded. It returns where that part ends.
func (m *matcher) one(p int, tc byte) (end int, res result) {
	switch m.pat[p] {
	case '[':
		return m.class(p, tc)
	case '?':
		if m.flags&Pathname != 0 && tc == '/' {
			return p, noMatch
		}
		return p, matched
	case '\\':
		p++
		if tc != m.atPattern(p) { // Git does not fold an escaped character
			return p, noMatch
		}
		return p, matched
	}
	if tc != m.fold(m.pat[p]) {
		return p, noMatch
	}
	return p, matched
}

// star handles the "*" or "**" at p, with the text at t (whose character,
// folded, is tc). Most stars end the scan: with an answer, or with a frame
// to push (s). One kind lets the scan go on (goOn) at np and nt: a single
// "*" followed by "/", with Pathname, matches the rest of a folder name.
func (m *matcher) star(p, t int, tc byte) (s step, np, nt int, goOn bool) {
	p++
	matchSlash := m.flags&Pathname == 0
	if p < len(m.pat) && m.pat[p] == '*' {
		second := p
		for p < len(m.pat) && m.pat[p] == '*' { // bounded by the pattern
			p++
		}
		var zeroDirs bool
		matchSlash, zeroDirs = m.doubleStar(second, p)
		if zeroDirs {
			return step{push: &frame{p: p, t: t, tc: tc, matchSlash: true, zeroDirs: true}}, 0, 0, false
		}
	}
	switch {
	case p == len(m.pat):
		// A star at the end matches the rest of the text, but a single one
		// (with Pathname) only if no "/" is left.
		if !matchSlash && strings.IndexByte(m.text[t:], '/') >= 0 {
			return step{res: abortToDoubleStar}, 0, 0, false
		}
		return step{res: matched}, 0, 0, false
	case !matchSlash && m.pat[p] == '/':
		slash := strings.IndexByte(m.text[t:], '/')
		if slash < 0 {
			return step{res: abortAll}, 0, 0, false
		}
		return step{}, p + 1, t + slash + 1, true // both "/" match
	}
	return step{push: &frame{p: p, t: t, tc: tc, matchSlash: matchSlash}}, 0, 0, false
}

// doubleStar tells what the "**" that starts at second-1 and ends before
// end stands for. Without Pathname, any star matches "/". With it, "**"
// matches "/" only between slashes or at an end of the pattern ("**/x",
// "x/**", "a/**/b"), and then, when a "/" follows, it first tries to match
// no folder at all (zeroDirs): Git's shortcut that makes a/**/b match a/b.
func (m *matcher) doubleStar(second, end int) (matchSlash, zeroDirs bool) {
	if m.flags&Pathname == 0 {
		return true, false
	}
	before := second < 2 || m.pat[second-2] == '/'
	after := end == len(m.pat) || m.pat[end] == '/' ||
		(m.pat[end] == '\\' && m.atPattern(end+1) == '/')
	if !before || !after {
		return false, false
	}
	return true, end < len(m.pat) && m.pat[end] == '/'
}

// at returns the character at i in the text, or 0 past its end (Git's
// texts end with a NUL).
func (m *matcher) at(i int) byte {
	if i < len(m.text) {
		return m.text[i]
	}
	return 0
}

// atPattern is at for the pattern.
func (m *matcher) atPattern(i int) byte {
	if i < len(m.pat) {
		return m.pat[i]
	}
	return 0
}

// fold turns an uppercase letter into lowercase when the match ignores
// case.
func (m *matcher) fold(c byte) byte {
	if m.flags&CaseFold != 0 && isUpper(c) {
		return c + 'a' - 'A'
	}
	return c
}

// isGlobSpecial reports the characters that start a wildcard or an
// escape.
func isGlobSpecial(c byte) bool { return c == '*' || c == '?' || c == '[' || c == '\\' }

// class matches the set that starts with the "[" at p against the text
// character tc (already folded). It returns where the set ends (its "]")
// and matched, or noMatch, or abortAll for a set that never ends: Git then
// gives up on the whole pattern.
//
// The first character of a set is taken as it is, so "[]]" is the set of
// "]" and "[]-]" the set of "]" and "-". A "-" between two characters makes
// a range, anywhere else it is itself. "[:name:]" inside a set is a class
// of characters, such as [:digit:].
func (m *matcher) class(p int, tc byte) (end int, res result) {
	p++
	pc := m.atPattern(p)
	if pc == '^' {
		pc = '!'
	}
	negated := pc == '!'
	if negated {
		p++
		pc = m.atPattern(p)
	}
	var prev byte
	found := false
	for { // p moves forward on every round: bounded by the pattern
		if pc == 0 {
			return p, abortAll
		}
		var hit bool
		hit, p, pc, res = m.member(p, pc, prev, tc)
		if res != matched {
			return p, res
		}
		found = found || hit
		prev = pc
		p++
		if pc = m.atPattern(p); pc == ']' {
			break
		}
	}
	if found == negated || (m.flags&Pathname != 0 && tc == '/') {
		return p, noMatch
	}
	return p, matched
}

// member reads one member of a set, which starts with pc at p, and tells
// whether tc is in it (hit). It returns where the member ends, and the
// character that counts as the one before the next member (Git's prev_ch):
// 0 after a range or a class, which cannot start a range. A broken member
// gives res abortAll.
func (m *matcher) member(p int, pc, prev, tc byte) (hit bool, end int, last byte, res result) {
	switch {
	case pc == '\\':
		p++
		if pc = m.atPattern(p); pc == 0 {
			return false, p, 0, abortAll
		}
		return tc == pc, p, pc, matched
	case pc == '-' && prev != 0 && m.atPattern(p+1) != 0 && m.atPattern(p+1) != ']':
		p++
		hi := m.atPattern(p)
		if hi == '\\' {
			p++
			if hi = m.atPattern(p); hi == 0 {
				return false, p, 0, abortAll
			}
		}
		return m.inRange(tc, prev, hi), p, 0, matched
	case pc == '[' && m.atPattern(p+1) == ':':
		return m.namedClass(p, tc)
	}
	return tc == pc, p, pc, matched
}

// inRange reports whether tc is between lo and hi. When the match ignores
// case, tc has been folded to lowercase, so an uppercase range such as
// [A-Z] is tried with tc in uppercase too.
func (m *matcher) inRange(tc, lo, hi byte) bool {
	if tc >= lo && tc <= hi {
		return true
	}
	if m.flags&CaseFold != 0 && isLower(tc) {
		up := tc - ('a' - 'A')
		return up >= lo && up <= hi
	}
	return false
}

// namedClass reads "[:name:]", which starts with the "[" at p. Without the
// ":]" that ends a name, the "[" is just a member of the set, and the
// characters after it are read as members too. An unknown name, or no "]"
// at all, gives abortAll.
func (m *matcher) namedClass(p int, tc byte) (hit bool, end int, last byte, res result) {
	start := p + 2
	end = strings.IndexByte(m.pat[start:], ']')
	if end < 0 {
		return false, len(m.pat), 0, abortAll
	}
	end += start
	if end-start-1 < 0 || m.pat[end-1] != ':' {
		return tc == '[', p, '[', matched // a plain "[": the scan goes on after it
	}
	in, known := classHas(m.pat[start:end-1], tc, m.flags&CaseFold != 0)
	if !known {
		return false, end, 0, abortAll
	}
	return in, end, 0, matched
}

// classHas reports whether c is in the class called name, and whether such
// a class exists. Ignoring case, [:upper:] takes lowercase letters too (c
// is already folded, so it is never uppercase then).
func classHas(name string, c byte, fold bool) (in, known bool) {
	test := classTest(name)
	switch {
	case test == nil:
		return false, false
	case name == "upper" && fold:
		return isAlpha(c), true
	}
	return test(c), true
}

// classTest returns the test for the class called name, or nil if there is
// no such class. The tests are Git's own character table: ASCII only,
// whatever the locale.
func classTest(name string) func(c byte) bool {
	classes := [...]struct {
		name string
		test func(c byte) bool
	}{
		{"alnum", isAlnum}, {"alpha", isAlpha}, {"blank", isBlank}, {"cntrl", isCntrl},
		{"digit", isDigit}, {"graph", isGraph}, {"lower", isLower}, {"print", isPrint},
		{"punct", isPunct}, {"space", isSpace}, {"upper", isUpper}, {"xdigit", isXdigit},
	}
	for _, c := range classes {
		if c.name == name {
			return c.test
		}
	}
	return nil
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }
func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
func isAlpha(c byte) bool { return isUpper(c) || isLower(c) }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isAlnum(c byte) bool { return isAlpha(c) || isDigit(c) }
func isBlank(c byte) bool { return c == ' ' || c == '\t' }
func isCntrl(c byte) bool { return c < ' ' || c == 0x7f }
func isPrint(c byte) bool { return c >= ' ' && c < 0x7f }
func isGraph(c byte) bool { return c > ' ' && c < 0x7f }
func isPunct(c byte) bool { return isGraph(c) && !isAlnum(c) }

// isSpace leaves out \v and \f, as Git's own table does.
func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func isXdigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
