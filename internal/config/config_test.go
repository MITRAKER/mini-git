package config

import "testing"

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
		"kilo": true, "zerokilo": false, "spaces": true, "big": true,
	}
	for key, w := range want {
		if got, err := c.Bool("t."+key, !w); err != nil || got != w {
			t.Errorf("Bool(t.%s) = %v, %v; want %v", key, got, err, w)
		}
	}
	// Git refuses these: not a word it knows, or a number it cannot read
	// into an int.
	for _, key := range []string{"huge", "gig", "word", "eight", "sign", "hexless", "unit"} {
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
	c, err := Parse([]byte("[core]\n\ta = ~/x/../y\n\tb = ~\n\tc = rel/~/z\n\td = ~other/w\n"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"core.a": "/home/you/x/../y", // like Git, the path is not cleaned
		"core.b": "/home/you",
		"core.c": "rel/~/z",
		"core.d": "~other/w", // another user's home folder is not looked up
	} {
		if got, found, err := c.Path(key); err != nil || !found || got != want {
			t.Errorf("Path(%s) = %q, %v, %v; want %q", key, got, found, err, want)
		}
	}
	if _, found, err := c.Path("core.missing"); found || err != nil {
		t.Errorf("Path of a missing key: found %v, %v", found, err)
	}
	t.Setenv("HOME", "")
	if _, _, err := c.Path("core.a"); err == nil {
		t.Error("Path with no home folder: no error")
	}
}
