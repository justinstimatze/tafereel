package dedent

import "strings"

func Dedent(s string) string {
	lines := strings.Split(s, "\n")
	shared, first := "", true
	for i, l := range lines {
		text := strings.TrimLeft(l, " \t")
		if text == "" {
			lines[i] = ""
			continue
		}
		indent := l[:len(l)-len(text)]
		if first {
			shared, first = indent, false
		}
		for !strings.HasPrefix(indent, shared) {
			shared = shared[:len(shared)-1]
		}
	}
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, shared)
	}
	return strings.Join(lines, "\n")
}
