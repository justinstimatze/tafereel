package tokens

import (
	"testing"
	"time"
)

func TestTokens(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b := New(2, 10*time.Second)
	for i, step := range []struct {
		at   int
		want bool
	}{
		{0, true}, {0, true}, {0, false}, // full, then empty
		{9, false}, {15, true}, {15, false}, // one token at 10, and 5s kept
		{20, true}, {20, false}, // the kept 5s made this one
		{5, false}, {29, false}, {30, true}, // a clock going back changes nothing
		{500, true}, {500, true}, {500, false}, // never more than its size
	} {
		if got := b.Allow(start.Add(time.Duration(step.at) * time.Second)); got != step.want {
			t.Errorf("step %d, at %ds: Allow = %v", i, step.at, got)
		}
	}
}
