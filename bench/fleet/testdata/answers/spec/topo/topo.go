package topo

import (
	"errors"
	"sort"
)

func Order(needs map[string][]string) ([]string, error) {
	left := map[string]bool{}
	for t, ns := range needs {
		left[t] = true
		for _, n := range ns {
			left[n] = true
		}
	}
	var out []string
	for len(left) > 0 {
		var can []string
	next:
		for t := range left {
			for _, n := range needs[t] {
				if left[n] {
					continue next
				}
			}
			can = append(can, t)
		}
		if len(can) == 0 {
			return nil, errors.New("cycle")
		}
		sort.Strings(can)
		out = append(out, can[0])
		delete(left, can[0])
	}
	return out, nil
}
