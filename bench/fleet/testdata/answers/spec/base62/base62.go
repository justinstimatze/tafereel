package base62

import (
	"fmt"
	"math"
	"strings"
)

const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func Encode(n uint64) string {
	s := string(digits[n%62])
	for n /= 62; n > 0; n /= 62 {
		s = string(digits[n%62]) + s
	}
	return s
}

func Decode(s string) (uint64, error) {
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	var n uint64
	for _, r := range s {
		d := strings.IndexRune(digits, r)
		if d < 0 {
			return 0, fmt.Errorf("bad digit %q", r)
		}
		if n > (math.MaxUint64-uint64(d))/62 {
			return 0, fmt.Errorf("%q overflows", s)
		}
		n = n*62 + uint64(d)
	}
	return n, nil
}
