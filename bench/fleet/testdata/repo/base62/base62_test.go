package base62

import (
	"math"
	"testing"
)

func TestBase62(t *testing.T) {
	for n, want := range map[uint64]string{0: "0", 9: "9", 10: "A", 35: "Z", 36: "a", 61: "z", 62: "10", 3843: "zz"} {
		if got := Encode(n); got != want {
			t.Errorf("Encode(%d) = %q, want %q", n, got, want)
		}
	}
	for _, n := range []uint64{0, 61, 62, 1 << 40, math.MaxUint64} {
		if got, err := Decode(Encode(n)); err != nil || got != n {
			t.Errorf("round trip of %d gave %d, %v", n, got, err)
		}
	}
	for _, s := range []string{"", "a-b", Encode(math.MaxUint64) + "0"} {
		if got, err := Decode(s); err == nil {
			t.Errorf("Decode(%q) = %d, want an error", s, got)
		}
	}
}
