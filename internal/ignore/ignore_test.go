package ignore

import (
	"fmt"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	data := "\xef\xbb\xbf*.log\n" + // a byte order mark is skipped
		"# a comment\n" +
		"\n" +
		"\\#hash\n" +
		"  spaced  \n" + // spaces at the end go, at the start they stay
		"tab\t\n" +
		"one\\ \n" +
		"crlf\r\n" +
		"!neg/\n" +
		"cut\x00off\n" +
		"last"
	patterns := parse([]byte(data), "src", "")
	got := make([]string, 0, len(patterns))
	for _, p := range patterns {
		got = append(got, fmt.Sprintf("%s:%d:%s", p.Source, p.Line, p.String()))
	}
	want := []string{
		"src:1:*.log", "src:4:\\#hash", "src:5:  spaced", "src:6:tab\t", "src:7:one\\ ",
		"src:8:crlf", "src:9:!neg/", "src:10:cut", "src:11:last",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("parse =\n%q\nwant\n%q", got, want)
	}
}

func TestTrimTrailingSpaces(t *testing.T) {
	for in, want := range map[string]string{
		"a":        "a",
		"a  ":      "a",
		"a b ":     "a b",
		"a\\ ":     "a\\ ",
		"a\\  ":    "a\\ ",
		"a \\ ":    "a \\ ",
		"a  \\":    "a  \\", // a "\" at the very end: Git keeps everything
		"   ":      "",
		"a\t ":     "a\t",
		"\\\\ ":    "\\\\",
		"a\\\\  b": "a\\\\  b",
	} {
		if got := trimTrailingSpaces(in); got != want {
			t.Errorf("trimTrailingSpaces(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewPattern(t *testing.T) {
	cases := []struct {
		text string
		want Pattern
	}{
		{"*.log", Pattern{Text: "*.log", basename: true, endsWith: true}},
		{"!*.log", Pattern{Text: "*.log", Negated: true, basename: true, endsWith: true}},
		{"build/", Pattern{Text: "build", DirOnly: true, basename: true, literal: 5}},
		{"*.o/", Pattern{Text: "*.o", DirOnly: true, basename: true, endsWith: true}},
		{"/build", Pattern{Text: "/build", literal: 6}},
		{"doc/*.html", Pattern{Text: "doc/*.html", literal: 4}},
		{"a/b/", Pattern{Text: "a/b", DirOnly: true, literal: 3}},
		{"*.[oa]", Pattern{Text: "*.[oa]", basename: true}},
		{"foo\\*", Pattern{Text: "foo\\*", basename: true, literal: 3}},
		{"!", Pattern{Negated: true, basename: true}},
		{"/", Pattern{DirOnly: true, basename: true}},
	}
	for _, c := range cases {
		got := newPattern(c.text, "", "", 0)
		if got != c.want {
			t.Errorf("newPattern(%q) = %+v, want %+v", c.text, got, c.want)
		}
		if got.String() != c.text {
			t.Errorf("newPattern(%q).String() = %q", c.text, got.String())
		}
	}
}

func TestMatches(t *testing.T) {
	cases := []struct {
		pattern, base, path string
		fold                bool
		want                bool
	}{
		// No "/": the last part of the path, in any folder.
		{"a.log", "", "a.log", false, true},
		{"a.log", "", "x/y/a.log", false, true},
		{"a.log", "", "a.logs", false, false},
		{"*.log", "", "x/b.log", false, true},
		{"*.log", "", "x/b.LOG", false, false},
		{"*.log", "", "x/b.LOG", true, true},
		{"A.LOG", "", "x/a.log", true, true},
		{"*.l?g", "", "x/b.lag", false, true},
		{"*", "", "x/b", false, true},
		// A "/": the path from the folder of the file.
		{"/build", "", "build", false, true},
		{"/build", "", "x/build", false, false},
		{"/build", "x/", "x/build", false, true},
		{"/build", "x/", "build", false, false},
		{"/build", "x/", "xy/build", false, false},
		{"doc/*.html", "", "doc/a.html", false, true},
		{"doc/*.html", "", "doc/sub/a.html", false, false},
		{"doc/*.html", "", "x/doc/a.html", false, false},
		{"doc/**/*.html", "", "doc/sub/a.html", false, true},
		{"DOC/A.HTML", "", "doc/a.html", false, false},
		{"DOC/A.HTML", "", "doc/a.html", true, true},
		{"/build", "X/", "x/build", true, true},
		{"**/cache", "", "cache", false, true},
		{"**/cache", "", "a/b/cache", false, true},
		{"cache/**", "", "cache/a/b", false, true},
		{"a/b", "", "a/b", false, true},
		{"a/b", "", "a/bc", false, false},
		{"a/b*", "", "a/b", false, true},
		{"abc/d", "", "ab", false, false}, // the plain start is longer than the path
		// Git compares the plain start first and gives the rest to the
		// wildcard matcher with the last plain character, so that "**" in
		// "a**/b" is two stars, not "any folders". Before Git 2.52, "a**/b"
		// matched "ab" and "a/x/b".
		{"a**/b", "", "ab", false, false},
		{"a**/b", "", "a/b", false, true},
		{"a**/b", "", "axy/b", false, true},
		{"a**/b", "", "a/x/b", false, false},
		{"a**/b", "", "axb", false, false},
		{"a/**/b", "", "a/b", false, true}, // the plain start ends with "/"
		{"a/**/b", "", "a/x/y/b", false, true},
		{"a/**/b", "", "ab", false, false},
		{"/x/**", "", "x/y", false, true},
		{"x/a*", "s/", "s/x/abc", false, true},
		{"X/a*", "s/", "s/x/Abc", true, true},
	}
	for _, c := range cases {
		p := newPattern(c.pattern, "", c.base, 0)
		name := c.path[strings.LastIndexByte(c.path, '/')+1:]
		got, err := p.matches(c.path, name, c.fold)
		if err != nil || got != c.want {
			t.Errorf("%q (in %q) matches %q (fold %v) = %v, %v; want %v", c.pattern, c.base, c.path, c.fold, got, err, c.want)
		}
	}
}
