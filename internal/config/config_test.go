package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	c, err := Parse([]byte(`# a comment
[user]
	name = "Mitra K"   # trailing comment
	email = mitra@example.com ; another comment
[Core]
	FileMode = false
	bare
[branch "Feature"]
	remote = origin
[alias] co = checkout
[core]
	filemode = true
[quote]
	mixed = a "b  c" d
	escaped = "tab\there \"q\""
	cont = one \
two
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"user.name":             "Mitra K",
		"user.email":            "mitra@example.com",
		"core.filemode":         "true", // the later value wins
		"CORE.FILEMODE":         "true", // section and key ignore case
		"core.bare":             "true", // a key with no value means true
		"branch.Feature.remote": "origin",
		"alias.co":              "checkout",
		"quote.mixed":           "a b  c d",
		"quote.escaped":         "tab\there \"q\"",
		"quote.cont":            "one two",
	}
	for key, w := range want {
		if got, ok := c.Get(key); !ok || got != w {
			t.Errorf("Get(%q) = %q, %v; want %q", key, got, ok, w)
		}
	}
	if _, ok := c.Get("branch.feature.remote"); ok {
		t.Error("subsection names must keep their case")
	}
}

func TestParseErrors(t *testing.T) {
	for _, bad := range []string{
		"name = outside a section",
		"[user\nname = x",
		"[user]\nname = \"unterminated",
		"[user]\nname = bad\\qescape",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
	}
}

func TestBool(t *testing.T) {
	c, err := Parse([]byte(`[t]
	yes = YES
	on = On
	true = true
	implicit
	no = no
	off = OFF
	false = False
	empty =
	zero = 0
	one = 1
	minus = -2
	hex = 0x10
	octal = 010
	kilo = 1k
	zerokilo = 0K
	spaces = "  7"
	big = 2147483647
	low = -2147483648
	lower = -2147483649
	lowkilo = -2097152k
	kilobig = 2097152k
	huge = 2147483648
	gig = 2g
	word = maybe
	eight = 08
	sign = -
	hexless = 0x
	unit = 1kb
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"yes": true, "on": true, "true": true, "implicit": true,
		"no": false, "off": false, "false": false, "empty": false,
		"zero": false, "one": true, "minus": true, "hex": true, "octal": true,
		"kilo": true, "zerokilo": false, "spaces": true, "big": true, "low": true, "lowkilo": true,
	}
	for key, w := range want {
		if got, err := c.Bool("t."+key, !w); err != nil || got != w {
			t.Errorf("Bool(t.%s) = %v, %v; want %v", key, got, err, w)
		}
	}
	// Git refuses these: not a word it knows, or a number it cannot read
	// into an int.
	for _, key := range []string{"huge", "lower", "kilobig", "gig", "word", "eight", "sign", "hexless", "unit"} {
		if got, err := c.Bool("t."+key, false); err == nil {
			t.Errorf("Bool(t.%s) = %v, want an error", key, got)
		}
	}
	if got, err := c.Bool("t.missing", true); err != nil || !got {
		t.Errorf("Bool of a missing key = %v, %v; want the default", got, err)
	}
}

func TestPath(t *testing.T) {
	t.Setenv("HOME", "/home/you")
	c, err := Parse([]byte("[core]\n\ta = ~/x/../y\n\tb = ~\n\tc = rel/~/z\n\td = \n"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"core.a": "/home/you/x/../y", // like Git, the path is not cleaned
		"core.b": "/home/you",
		"core.c": "rel/~/z",
		"core.d": "",
	} {
		if got, found, err := c.Path(key, ""); err != nil || !found || got != want {
			t.Errorf("Path(%s) = %q, %v, %v; want %q", key, got, found, err, want)
		}
	}
	if _, found, err := c.Path("core.missing", ""); found || err != nil {
		t.Errorf("Path of a missing key: found %v, %v", found, err)
	}
	t.Setenv("HOME", "") // Git takes an empty $HOME as it is
	if got, _, err := c.Path("core.a", ""); err != nil || got != "/x/../y" {
		t.Errorf("Path with an empty $HOME = %q, %v", got, err)
	}
	if err := os.Unsetenv("HOME"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Path("core.a", ""); err == nil || err.Error() != "failed to expand user dir in: '~/x/../y'" {
		t.Errorf("Path with no $HOME: %v", err)
	}
}

// "~name" is the home folder of the user called name.
func TestPathOfAnotherUser(t *testing.T) {
	me, err := user.Current()
	if err != nil || me.Username == "" || strings.ContainsAny(me.Username, "/\n") {
		t.Skipf("no user name to look up: %v", err)
	}
	c, err := Parse([]byte("[core]\n\ta = ~" + me.Username + "/w\n\tb = ~" + me.Username + "\n\tc = ~no-such-user-mgit/w\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := c.Path("core.a", ""); err != nil || got != me.HomeDir+"/w" {
		t.Errorf("Path(core.a) = %q, %v; want %q", got, err, me.HomeDir+"/w")
	}
	if got, _, err := c.Path("core.b", ""); err != nil || got != me.HomeDir {
		t.Errorf("Path(core.b) = %q, %v; want %q", got, err, me.HomeDir)
	}
	if _, _, err := c.Path("core.c", ""); err == nil || err.Error() != "failed to expand user dir in: '~no-such-user-mgit/w'" {
		t.Errorf("Path of an unknown user: %v", err)
	}
}

// ":(optional)" makes a key whose file is missing count as not set. A
// relative path starts in the folder given.
func TestOptionalPath(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	for _, name := range []string{"here", "file"} {
		if err := os.WriteFile(filepath.Join(base, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Parse([]byte(`[t]
	here = :(optional)here
	home = :(optional)~/here
	gone = :(optional)gone
	plain = gone
	twice = here
	twice = :(optional)gone
	under = :(optional)file/x
	empty = :(optional)
`))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"here": "here", "home": base + "/here", "plain": "gone"} {
		if got, found, err := c.Path("t."+key, base); err != nil || !found || got != want {
			t.Errorf("Path(t.%s) = %q, %v, %v; want %q", key, got, found, err, want)
		}
	}
	for _, key := range []string{"gone", "twice", "empty"} { // the last value wins
		if got, found, err := c.Path("t."+key, base); err != nil || found {
			t.Errorf("Path(t.%s) = %q, %v, %v; want not found", key, got, found, err)
		}
	}
	// A file where a folder should be is not "missing", as for Git.
	if _, _, err := c.Path("t.under", base); err == nil || !strings.HasPrefix(err.Error(), "could not stat file/x: ") {
		t.Errorf("Path(t.under): %v", err)
	}
}

// Like Git, Path looks at every value of the key: a bad one is an error
// even when a later one replaces it. mgit cannot know where Git is
// installed, for "%(prefix)/".
func TestPathErrors(t *testing.T) {
	t.Setenv("HOME", "/home/you")
	c, err := Parse([]byte("[t]\n\ta = ~no-such-user-mgit/x\n\ta = fine\n\tb = %(prefix)/etc/x\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"t.a", "t.b"} {
		if got, found, err := c.Path(key, ""); err == nil {
			t.Errorf("Path(%s) = %q, %v; want an error", key, got, found)
		}
	}
}

func TestUserFile(t *testing.T) {
	t.Setenv("HOME", "/home/you")
	t.Setenv("XDG_CONFIG_HOME", "")
	c, err := Parse([]byte("[core]\n\tset = ~/mine\n\tempty =\n\tgone = :(optional)gone\n"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"core.set":   "/home/you/mine",
		"core.empty": "", // no file at all
		"core.gone":  "/home/you/.config/git/ignore",
		"core.unset": "/home/you/.config/git/ignore",
	} {
		if got, err := c.UserFile(key, "ignore", t.TempDir()); err != nil || got != want {
			t.Errorf("UserFile(%s) = %q, %v; want %q", key, got, err, want)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if got, _ := c.UserFile("core.unset", "attributes", ""); got != "/xdg/git/attributes" {
		t.Errorf("UserFile with $XDG_CONFIG_HOME = %q", got)
	}
}

func TestInFolder(t *testing.T) {
	for _, c := range []struct{ base, path, want string }{
		{"/w", "a/../b", "/w/a/../b"}, // not cleaned
		{"/w", "/abs", "/abs"},
		{"/w", "", ""},
		{"", "rel", "rel"},
	} {
		if got := InFolder(c.base, c.path); got != c.want {
			t.Errorf("InFolder(%q, %q) = %q, want %q", c.base, c.path, got, c.want)
		}
	}
}
