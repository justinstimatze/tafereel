package mask

import "strings"

func Email(addr string) string {
	at := strings.LastIndex(addr, "@")
	if at < 1 {
		return "***"
	}
	return addr[:1] + strings.Repeat("*", max(3, at-1)) + addr[at:]
}
