package semver

import "testing"

func TestSemver(t *testing.T) {
	inOrder := []string{"0.9.9", "v1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta.2",
		"1.0.0-beta.11", "1.0.0", "1.2.0", "v1.10.0"}
	for i, a := range inOrder {
		for j, b := range inOrder {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got, err := Compare(a, b); err != nil || got != want {
				t.Errorf("Compare(%q, %q) = %d, %v, want %d", a, b, got, err, want)
			}
		}
	}
	for _, bad := range []string{"", "1.2", "1.2.x", "1.2.3.4", "1.2.3-"} {
		if _, err := Compare(bad, "1.0.0"); err == nil {
			t.Errorf("Compare(%q, ...) gave no error", bad)
		}
	}
}
