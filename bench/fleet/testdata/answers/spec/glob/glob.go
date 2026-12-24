package glob

import "strings"

func Match(pattern, path string) bool {
	switch {
	case pattern == "":
		return path == ""
	case strings.HasPrefix(pattern, "**"):
		for i := 0; i <= len(path); i++ {
			if Match(pattern[2:], path[i:]) {
				return true
			}
		}
		return false
	case pattern[0] == '*':
		for i := 0; i <= len(path); i++ {
			if Match(pattern[1:], path[i:]) {
				return true
			}
			if i < len(path) && path[i] == '/' {
				return false
			}
		}
		return false
	case path == "":
		return false
	case pattern[0] == '?':
		return path[0] != '/' && Match(pattern[1:], path[1:])
	}
	return pattern[0] == path[0] && Match(pattern[1:], path[1:])
}
