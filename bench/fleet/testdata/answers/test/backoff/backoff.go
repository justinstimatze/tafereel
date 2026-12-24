package backoff

import "time"

func Delay(attempt int) time.Duration {
	if attempt < 1 {
		return 0
	}
	return time.Second << (attempt - 1)
}
