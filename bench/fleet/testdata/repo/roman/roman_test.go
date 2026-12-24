package roman

import "testing"

func TestRoman(t *testing.T) {
	for n, want := range map[int]string{1: "I", 4: "IV", 9: "IX", 14: "XIV", 40: "XL", 90: "XC",
		400: "CD", 900: "CM", 1994: "MCMXCIV", 2026: "MMXXVI", 3999: "MMMCMXCIX"} {
		if got, err := Format(n); err != nil || got != want {
			t.Errorf("Format(%d) = %q, %v, want %q", n, got, err, want)
		}
	}
	for _, n := range []int{0, -1, 4000} {
		if got, err := Format(n); err == nil {
			t.Errorf("Format(%d) = %q, want an error", n, got)
		}
	}
}
