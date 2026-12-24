package wrap

import (
	"strings"
	"unicode/utf8"
)

func Text(s string, width int) string {
	var paras []string
	var words []string
	flush := func() {
		if len(words) == 0 {
			return
		}
		out, n := "", 0
		for i, w := range words {
			l := utf8.RuneCountInString(w)
			switch {
			case i == 0:
				n = l
			case n+1+l <= width:
				out += " "
				n += 1 + l
			default:
				out += "\n"
				n = l
			}
			out += w
		}
		paras, words = append(paras, out), nil
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
		}
		words = append(words, strings.Fields(line)...)
	}
	flush()
	return strings.Join(paras, "\n\n")
}
