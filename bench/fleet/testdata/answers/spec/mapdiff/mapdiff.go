package mapdiff

import "sort"

type Changes struct{ Added, Removed, Changed []string }

func Diff(old, new map[string]string) Changes {
	var c Changes
	for k, v := range new {
		if was, ok := old[k]; !ok {
			c.Added = append(c.Added, k)
		} else if was != v {
			c.Changed = append(c.Changed, k)
		}
	}
	for k := range old {
		if _, ok := new[k]; !ok {
			c.Removed = append(c.Removed, k)
		}
	}
	sort.Strings(c.Added)
	sort.Strings(c.Removed)
	sort.Strings(c.Changed)
	return c
}
