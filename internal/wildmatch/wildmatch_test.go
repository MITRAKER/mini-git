package wildmatch

import (
	"strings"
	"testing"
)

// The cases below are mgit's own. Each answer was checked against Git, and
// e2e/ignore_test.go keeps comparing mgit with Git for random patterns.

// sameForAllFlags lists cases whose answer does not depend on the flags:
// no "/" in the text, and no letter whose case matters.
var sameForAllFlags = []struct {
	pattern, text string
	want          bool
}{
	// Plain characters match themselves.
	{"foo", "foo", true},
	{"foo", "fo", false},
	{"foo", "fooo", false},
	{"", "", true},
	{"", "a", false},
	{"a", "", false},

	// "?" is one character, "*" any run of them.
	{"?", "a", true},
	{"?", "", false},
	{"??", "a", false},
	{"a?c", "abc", true},
	{"*", "", true},
	{"*", "anything", true},
	{"*.go", "main.go", true},
	{"*.go", "main.go.orig", false},
	{"a*b*c", "a1b2c", true},
	{"a*b*c", "abc", true},
	{"a*b*c", "acb", false},
	{"*a", "banana", true}, // the star must give back the last "a"
	{"*an*", "banana", true},
	{"a*", "b", false},
	{"*?", "", false},
	{"?*?", "ab", true},
	{"?*?", "a", false},
	{"a*?b", "ab", false},
	{"a*?b", "axb", true},
	{"*[0-9].log", "app7.log", true},
	{"*[0-9].log", "app.log", false},

	// Sets.
	{"[abc]", "b", true},
	{"[abc]", "d", false},
	{"[a-c]", "b", true},
	{"[a-c]", "d", false},
	{"[!a-c]", "d", true},
	{"[!a-c]", "b", false},
	{"[^a-c]", "d", true},
	{"[]]", "]", true}, // the first character of a set is taken as it is
	{"[]a]", "a", true},
	{"[!]]", "]", false},
	{"[!]]", "x", true},
	{"[a-]", "-", true}, // a "-" that ends a set is itself
	{"[-a]", "-", true}, // so is one that starts it
	{"[a\\]]", "]", true},
	{"[a\\-c]", "-", true}, // an escaped "-" makes no range
	{"[a\\-c]", "b", false},
	{"[a-c-e]", "-", true}, // a range cannot start right after a range
	{"[a-c-e]", "d", false},
	{"[a-\\z]", "m", true},
	{"[ab", "a", false}, // a set that never ends matches nothing
	{"x[", "x[", false},

	// Classes inside sets.
	{"[[:digit:]]", "5", true},
	{"[[:digit:]]", "a", false},
	{"[[:alpha:]]", "q", true},
	{"[[:alnum:]_]", "_", true},
	{"[[:space:]]", "\t", true},
	{"[[:space:]]", "\v", false}, // Git's own table leaves out \v and \f
	{"[[:blank:]]", " ", true},
	{"[[:punct:]]", "!", true},
	{"[[:punct:]]", "a", false},
	{"[[:xdigit:]]", "f", true},
	{"[[:xdigit:]]", "g", false},
	{"[[:cntrl:]]", "\x01", true},
	{"[[:graph:]]", " ", false},
	{"[[:print:]]", " ", true},
	{"[![:digit:]]", "a", true},
	{"[[:bogus:]]", "a", false}, // an unknown class stops the whole match
	{"*[[:bogus:]]", "aaaa", false},
	{"[[:digit:]", "1", false},
	{"[[:x]", ":", true}, // no ":]": a plain "[" and the characters after it
	{"[[:x]", "[", true},
	{"[[:]]", ":]", true},

	// Escapes.
	{"\\*", "*", true},
	{"\\*", "a", false},
	{"\\?", "?", true},
	{"\\[a]", "[a]", true},
	{"\\a", "a", true},
	{"a\\", "a", false}, // a "\" at the end matches nothing
	{"a\\", "a\\", false},

	// Long texts take no time.
	{"*a*a*a*a*a*a*a*b", strings.Repeat("a", 2000), false},
	{"*?*?*?*?*?*?x", strings.Repeat("ab", 2000), false},
}

func TestMatchSameForAllFlags(t *testing.T) {
	for _, c := range sameForAllFlags {
		for _, flags := range []Flags{0, CaseFold, Pathname, Pathname | CaseFold} {
			got, err := Match(c.pattern, c.text, flags)
			if err != nil || got != c.want {
				t.Errorf("Match(%q, %q, %d) = %v, %v; want %v", c.pattern, short(c.text), flags, got, err, c.want)
			}
		}
	}
}

// flagged lists cases whose answer depends on the flags.
var flagged = []struct {
	pattern, text string
	flags         Flags
	want          bool
}{
	// CaseFold ignores the case of the letters.
	{"foo", "FOO", 0, false},
	{"foo", "FOO", CaseFold, true},
	{"FoO", "fOo", 0, false},
	{"FoO", "fOo", CaseFold, true},
	{"[A-Z]", "q", 0, false},
	{"[A-Z]", "q", CaseFold, true},
	{"[a-z]", "Q", CaseFold, true},
	{"[[:upper:]]", "q", 0, false},
	{"[[:upper:]]", "q", CaseFold, true},
	{"[[:lower:]]", "Q", CaseFold, true},
	{"[b]", "B", CaseFold, true},

	// Git's quirks: ignoring case, it turns the text into lowercase, but
	// not the letters of a set or an escaped letter. So these uppercase
	// letters match nothing at all.
	{"[B]", "b", CaseFold, false},
	{"[B]", "B", CaseFold, false},
	{"\\A", "a", CaseFold, false},
	{"\\A", "A", CaseFold, false},
	{"\\A", "A", 0, true},
	{"\\a", "A", CaseFold, true},

	// With Pathname, "?", "*" and sets never match "/".
	{"a?c", "a/c", 0, true},
	{"a?c", "a/c", Pathname, false},
	{"*", "a/b", 0, true},
	{"*", "a/b", Pathname, false},
	{"*.go", "cmd/main.go", 0, true},
	{"*.go", "cmd/main.go", Pathname, false},
	{"[/]", "/", 0, true},
	{"[/]", "/", Pathname, false},
	{"[!x]", "/", 0, true},
	{"[!x]", "/", Pathname, false},
	{"[--0]", ".", 0, true}, // the range from "-" to "0" holds "/"
	{"[--0]", "/", 0, true},
	{"[--0]", "/", Pathname, false},

	// A single star stays in its folder.
	{"src/*", "src/a.go", Pathname, true},
	{"src/*", "src/lib/a.go", Pathname, false},
	{"src/*", "src/lib/a.go", 0, true},
	{"*/a.go", "src/a.go", Pathname, true},
	{"*/a.go", "a.go", Pathname, false},
	{"*/a.go", "x/src/a.go", Pathname, false},
	{"*/a.go", "x/src/a.go", 0, true},
	{"*/*/a.go", "x/src/a.go", Pathname, true},
	{"*/*", "a/b/c", Pathname, false},
	{"*/*", "a", Pathname, false},
	{"*/", "a/", Pathname, true},
	{"SRC/*.GO", "src/main.go", Pathname | CaseFold, true},
	{"SRC/*.GO", "src/lib/main.go", Pathname | CaseFold, false},

	// "**" between slashes, or at an end, is any number of folders.
	{"**", "a/b/c", Pathname, true},
	{"**", "", Pathname, true},
	{"**/a.go", "a.go", Pathname, true},
	{"**/a.go", "src/lib/a.go", Pathname, true},
	{"**/a.go", "src/lib/b.go", Pathname, false},
	{"src/**", "src/lib/a.go", Pathname, true},
	{"src/**", "src/", Pathname, true},
	{"src/**", "src", Pathname, false},
	{"src/**", "srcx/a.go", Pathname, false},
	{"a/**/b", "a/b", Pathname, true},
	{"a/**/b", "a/x/b", Pathname, true},
	{"a/**/b", "a/x/y/z/b", Pathname, true},
	{"a/**/b", "a/xb", Pathname, false},
	{"a/**/b", "a/x/b/c", Pathname, false},
	{"a/**/b", "a/b", 0, false}, // without Pathname, "**" is "*": "a/", then "/b"
	{"a/**/b/**/c", "a/1/b/2/3/c", Pathname, true},
	{"**/b/**", "a/b/c", Pathname, true},

	// Any other "**" is a plain "*".
	{"a**b", "a/b", Pathname, false},
	{"a**b", "a/b", 0, true},
	{"a**b", "axxb", Pathname, true},
	{"**b", "a/b", Pathname, false},
	{"a/**b", "a/x/b", Pathname, false},
	{"a/**b", "a/xb", Pathname, true},

	// "**\/" is "**" before a slash, but only a plain "/" gets the
	// shortcut that matches no folder at all.
	{"a/**\\/b", "a/x/b", Pathname, true},
	{"a/**\\/b", "a/b", Pathname, false},

	{"**/*.go", strings.Repeat("d/", 1000) + "x.go", Pathname, true},
	{"**/*.go", strings.Repeat("d/", 1000) + "x.c", Pathname, false},
}

func TestMatchFlags(t *testing.T) {
	for _, c := range flagged {
		got, err := Match(c.pattern, c.text, c.flags)
		if err != nil || got != c.want {
			t.Errorf("Match(%q, %q, %d) = %v, %v; want %v", c.pattern, short(c.text), c.flags, got, err, c.want)
		}
	}
}

// short cuts a long text down for a test message.
func short(s string) string {
	if len(s) > 40 {
		return s[:20] + "..." + s[len(s)-17:]
	}
	return s
}

func TestMatchStepLimit(t *testing.T) {
	text := strings.Repeat("a", 100)
	// "*?x" tries every position of the text, a few steps each.
	if got, err := match("*?x", text, 0, 10); err == nil || got {
		t.Errorf("match with a limit of 10 steps = %v, %v; want an error", got, err)
	}
	if got, err := match("*?x", text, 0, maxSteps); err != nil || got {
		t.Errorf("match = %v, %v; want false, no error", got, err)
	}
}

// FuzzMatch checks two things that hold for any pattern and text: a
// pattern with no wildcard matches only its own text, and so does a text
// with every character escaped.
func FuzzMatch(f *testing.F) {
	f.Add("a/**/b", "a/x/b", uint8(Pathname))
	f.Add("[[:alpha:]-z]*", "Q-", uint8(CaseFold))
	f.Add("\\*?[!a]", "*b/", uint8(0))
	f.Add("**\\/*", "x//y", uint8(Pathname|CaseFold))
	f.Fuzz(func(t *testing.T, pattern, text string, flags uint8) {
		fl := Flags(flags) & (CaseFold | Pathname)
		if strings.IndexByte(pattern, 0) >= 0 || strings.IndexByte(text, 0) >= 0 {
			return // Git's patterns and texts are C strings: they hold no NUL
		}
		if _, err := Match(pattern, text, fl); err != nil {
			t.Fatalf("Match(%q, %q, %d): %v", pattern, text, fl, err)
		}
		if !strings.ContainsAny(pattern, "*?[\\") && fl&CaseFold == 0 {
			if got, _ := Match(pattern, text, fl); got != (pattern == text) {
				t.Fatalf("Match(%q, %q, %d) = %v for a pattern with no wildcard", pattern, text, fl, got)
			}
		}
		escaped := escape(pattern)
		if got, _ := Match(escaped, pattern, fl&^CaseFold); !got {
			t.Fatalf("Match(%q, %q, %d) = false for a text matched against itself, escaped", escaped, pattern, fl&^CaseFold)
		}
	})
}

// escape puts a "\" before every character of s, so that the pattern
// matches s and nothing else.
func escape(s string) string {
	var b strings.Builder
	for i := range len(s) {
		b.WriteByte('\\')
		b.WriteByte(s[i])
	}
	return b.String()
}

func TestPlainPrefix(t *testing.T) {
	for in, want := range map[string]int{"": 0, "abc": 3, "a*c": 1, "ab?": 2, "[ab]": 0, `a\*`: 1, "dir/x.o": 7} {
		if got := PlainPrefix(in); got != want {
			t.Errorf("PlainPrefix(%q) = %d, want %d", in, got, want)
		}
	}
}
