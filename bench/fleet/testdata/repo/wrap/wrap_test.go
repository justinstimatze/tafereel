package wrap

import "testing"

func TestWrap(t *testing.T) {
	for _, c := range []struct {
		in    string
		width int
		want  string
	}{
		{"", 10, ""},
		{"the quick  brown\nfox jumps", 10, "the quick\nbrown fox\njumps"},
		{"a incomprehensible b", 5, "a\nincomprehensible\nb"},
		{"one two\n\n\n\nthree four", 20, "one two\n\nthree four"},
		{"\u00e9\u00e9\u00e9 \u00e9\u00e9 x", 6, "\u00e9\u00e9\u00e9 \u00e9\u00e9\nx"},
		{"  lead and trail  ", 9, "lead and\ntrail"},
	} {
		if got := Text(c.in, c.width); got != c.want {
			t.Errorf("Text(%q, %d) = %q, want %q", c.in, c.width, got, c.want)
		}
	}
}
