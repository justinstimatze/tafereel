package intervals

import "sort"

func Merge(in [][2]int) [][2]int {
	s := append([][2]int(nil), in...)
	for i := range s {
		if s[i][0] > s[i][1] {
			s[i][0], s[i][1] = s[i][1], s[i][0]
		}
	}
	sort.Slice(s, func(i, j int) bool { return s[i][0] < s[j][0] })
	var out [][2]int
	for _, v := range s {
		if n := len(out); n > 0 && v[0] <= out[n-1][1] {
			out[n-1][1] = max(out[n-1][1], v[1])
		} else {
			out = append(out, v)
		}
	}
	return out
}
