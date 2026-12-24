package sizes

import "testing"

func TestSizes(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1 KiB", 1536: "1.5 KiB", 2047: "1.9 KiB",
		1048575: "1023.9 KiB", 1048576: "1 MiB", 5 << 30: "5 GiB", 3 << 50: "3072 TiB", -1536: "-1.5 KiB",
	} {
		if got := Format(n); got != want {
			t.Errorf("Format(%d) = %q, want %q", n, got, want)
		}
	}
}
