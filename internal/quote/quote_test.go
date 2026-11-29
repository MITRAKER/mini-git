package quote

import "testing"

func TestPath(t *testing.T) {
	for name, want := range map[string]string{
		"plain.txt":         "plain.txt",
		"with space":        "with space",
		"dir/file":          "dir/file",
		"a\"b":              `"a\"b"`,
		`back\slash`:        `"back\\slash"`,
		"tab\tx":            `"tab\tx"`,
		"new\nline":         `"new\nline"`,
		"bell\a\b\v\f\r":    `"bell\a\b\v\f\r"`,
		"esc\x1b":           `"esc\033"`,
		"del\x7f":           `"del\177"`,
		"é.txt":             `"\303\251.txt"`,
		"ü/":                `"\303\274/"`,
		"\xff not utf-8":    `"\377 not utf-8"`,
		"~!@#$%^&*()_+{}|:": "~!@#$%^&*()_+{}|:",
	} {
		if got := Path(name); got != want {
			t.Errorf("Path(%q) = %s, want %s", name, got, want)
		}
	}
}

func TestPathWithSpaces(t *testing.T) {
	for name, want := range map[string]string{
		"plain":       "plain",
		"with space":  `"with space"`,
		"é space":     `"\303\251 space"`,
		"tab\t space": `"tab\t space"`,
	} {
		if got := PathWithSpaces(name); got != want {
			t.Errorf("PathWithSpaces(%q) = %s, want %s", name, got, want)
		}
	}
}

func TestUnquote(t *testing.T) {
	// Unquote reads back what Path writes.
	for _, name := range []string{"a\"b", `back\slash`, "tab\tx", "bell\a\b\v\f\r\n", "esc\x1b", "é.txt", "\xff\x00"} {
		if got, err := Unquote(Path(name)); err != nil || got != name {
			t.Errorf("Unquote(%s) = %q, %v; want %q", Path(name), got, err, name)
		}
	}
	if got, err := Unquote(`"a"b`); err != nil || got != "a" {
		t.Errorf(`Unquote("a"b) = %q, %v; want "a": Git ignores what follows the quotes`, got, err)
	}
	for _, bad := range []string{``, `plain`, `"no end`, `"ends with \`, `"\x"`, `"\4"`, `"\08"`, `"\1"`, `"\12"`} {
		if got, err := Unquote(bad); err == nil {
			t.Errorf("Unquote(%s) = %q, want an error", bad, got)
		}
	}
}
