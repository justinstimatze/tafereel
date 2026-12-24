package semver

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

func parse(s string) (n [3]uint64, pre []string, err error) {
	core, p, has := strings.Cut(strings.TrimPrefix(s, "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 || has && p == "" {
		return n, nil, fmt.Errorf("bad version %q", s)
	}
	for i, x := range parts {
		if n[i], err = strconv.ParseUint(x, 10, 64); err != nil {
			return n, nil, err
		}
	}
	if has {
		pre = strings.Split(p, ".")
	}
	return n, pre, nil
}

func Compare(a, b string) (int, error) {
	an, ap, err := parse(a)
	if err != nil {
		return 0, err
	}
	bn, bp, err := parse(b)
	if err != nil {
		return 0, err
	}
	for i := range an {
		if c := cmp.Compare(an[i], bn[i]); c != 0 {
			return c, nil
		}
	}
	if len(ap) == 0 || len(bp) == 0 {
		return cmp.Compare(len(bp), len(ap)), nil
	}
	for i := 0; i < len(ap) && i < len(bp); i++ {
		x, xe := strconv.ParseUint(ap[i], 10, 64)
		y, ye := strconv.ParseUint(bp[i], 10, 64)
		c := strings.Compare(ap[i], bp[i])
		switch {
		case xe == nil && ye == nil:
			c = cmp.Compare(x, y)
		case xe == nil:
			c = -1
		case ye == nil:
			c = 1
		}
		if c != 0 {
			return c, nil
		}
	}
	return cmp.Compare(len(ap), len(bp)), nil
}
