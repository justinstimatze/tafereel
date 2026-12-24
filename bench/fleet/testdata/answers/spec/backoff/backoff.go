package backoff

import "time"

func Delay(attempt int) time.Duration {
	if attempt < 1 {
		return 0
	}
	if attempt > 5 {
		return 30 * time.Second
	}
	return time.Second << (attempt - 1)
}
