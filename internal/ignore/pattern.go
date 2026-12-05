package ignore

import (
	"regexp"
	"strings"
)

// maxPattern is larger than real filesystem path limits. It bounds the
// size of a regular expression made from a single ignore rule.
const maxPattern = 1 << 16

type rule struct {
	pattern  *regexp.Regexp
	anchored bool
	onlyDir  bool
	negated  bool
}

func parseRules(content string, ignoreCase bool) []rule {
	var rules []rule
	content = strings.TrimPrefix(content, "\xef\xbb\xbf") // UTF-8 BOM
	for line := range strings.SplitSeq(content, "\n") {
		if r, ok := parseRule(line, ignoreCase); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

func parseRule(line string, ignoreCase bool) (rule, bool) {
	line = trimSpaces(strings.TrimSuffix(line, "\r"))
	if len(line) > maxPattern || line == "" || line[0] == '#' {
		return rule{}, false
	}
	line, negated := strings.CutPrefix(line, "!")
	line, onlyDir := strings.CutSuffix(line, "/")
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	if line == "" {
		return rule{}, false
	}
	pattern, err := regexp.Compile(expression(line, ignoreCase))
	return rule{pattern: pattern, anchored: anchored, onlyDir: onlyDir, negated: negated}, err == nil
}

func trimSpaces(line string) string {
	for len(line) > 0 && line[len(line)-1] == ' ' { // removes at least one byte each time
		end := len(line) - 1
		backslashes := 0
		for i := end - 1; i >= 0 && line[i] == '\\'; i-- {
			backslashes++
		}
		if backslashes%2 != 0 {
			break
		}
		line = line[:end]
	}
	return line
}

func expression(pattern string, ignoreCase bool) string {
	var re strings.Builder
	if ignoreCase {
		re.WriteString("(?i)")
	}
	re.WriteByte('^')
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
			if i == len(pattern) {
				return "[" // a trailing escape cannot match
			}
			writeLiteral(&re, pattern[i])
		case '*':
			i = writeStars(&re, pattern, i)
		case '?':
			re.WriteString("[^/]")
		case '[':
			i = writeClass(&re, pattern, i)
		default:
			writeLiteral(&re, pattern[i])
		}
	}
	re.WriteByte('$')
	return re.String()
}

func writeLiteral(re *strings.Builder, char byte) {
	if strings.ContainsRune(`\.+*?()|[]{}^$`, rune(char)) {
		re.WriteByte('\\')
	}
	re.WriteByte(char)
}

func writeStars(re *strings.Builder, pattern string, start int) int {
	end := start
	for end < len(pattern) && pattern[end] == '*' {
		end++
	}
	if end-start >= 2 && (start == 0 || pattern[start-1] == '/') {
		switch {
		case end == len(pattern) && start > 0:
			re.WriteString("(?s:.+)") // directory/**, including nested children
			return end - 1
		case end < len(pattern) && pattern[end] == '/':
			re.WriteString("(?:[^/]+/)*") // zero or more whole directories
			return end
		}
	}
	re.WriteString("[^/]*")
	return end - 1
}

func writeClass(re *strings.Builder, pattern string, start int) int {
	end := classEnd(pattern, start+1)
	if end == -1 {
		re.WriteByte('[') // an unclosed class makes an invalid regexp
		return len(pattern)
	}
	content := pattern[start+1 : end]
	re.WriteByte('[')
	if content[0] == '!' || content[0] == '^' {
		re.WriteString("^/") // a negated class still cannot match a slash
		content = content[1:]
	}
	re.WriteString(content)
	re.WriteByte(']')
	return end
}

func classEnd(pattern string, start int) int {
	if start < len(pattern) && (pattern[start] == '!' || pattern[start] == '^') {
		start++
	}
	for i := start; i < len(pattern); i++ {
		switch {
		case pattern[i] == '\\':
			i++
		case strings.HasPrefix(pattern[i:], "[:"):
			if end := strings.Index(pattern[i:], ":]"); end != -1 {
				i += end + 1
			}
		case pattern[i] == ']' && i > start:
			return i
		}
	}
	return -1
}
