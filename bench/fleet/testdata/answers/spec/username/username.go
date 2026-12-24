package username

import (
	"regexp"
	"strings"
)

var shape = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{2,19}$`)

func Valid(name string) bool {
	switch strings.ToLower(name) {
	case "admin", "root", "support":
		return false
	}
	return shape.MatchString(name)
}
