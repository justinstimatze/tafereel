// Package mapdiff: see specs/mapdiff.md.
package mapdiff

// Changes names the keys that differ between two maps.
type Changes struct{ Added, Removed, Changed []string }

// Diff compares two maps.
func Diff(old, new map[string]string) Changes { return Changes{} }
