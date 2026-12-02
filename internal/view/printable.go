package view

import "strings"

// Printable drops what a terminal or a reader would take as something other
// than text: C0 controls but newline and tab (ESC starts a terminal escape,
// CR overwrites a line), DEL, C1 controls, and the bidirectional overrides
// that show text in another order than it is stored. Task text is written
// by other agents and people, so every view passes through it.
func Printable(s string) string {
	if strings.IndexFunc(s, unprintable) < 0 {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unprintable(r) {
			return -1
		}
		return r
	}, s)
}

func unprintable(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
		return true
	case (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069):
		return true
	}
	return false
}

// reservedHeads begin the lines a view writes itself. A body line that
// begins with one is indented, so text inside a section, comment or
// handoff cannot pass for a section heading, a close, a hold, the omitted
// line or the tip.
var reservedHeads = []string{"## ", "CLOSED ", "HELD ", "---", "omitted:", "tip "}

// bodyText is a block body as a view shows it: printable, with any line
// that would read as a view's own heading indented by two spaces.
func bodyText(s string) string {
	s = Printable(s)
	if !hasReservedHead(s) {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		for _, h := range reservedHeads {
			if strings.HasPrefix(l, h) {
				lines[i] = "  " + l
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

func hasReservedHead(s string) bool {
	for _, h := range reservedHeads {
		if strings.HasPrefix(s, h) || strings.Contains(s, "\n"+h) {
			return true
		}
	}
	return false
}
