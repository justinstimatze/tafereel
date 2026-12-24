package tokens

import "time"

type Bucket struct {
	size, have int
	every      time.Duration
	last       time.Time // when the newest token arrived
}

func New(size int, every time.Duration) *Bucket { return &Bucket{size: size, have: size, every: every} }

func (b *Bucket) Allow(now time.Time) bool {
	if b.last.IsZero() {
		b.last = now
	}
	if got := now.Sub(b.last) / b.every; got > 0 {
		b.last = b.last.Add(got * b.every)
		b.have = int(min(int64(b.size), int64(b.have)+int64(got)))
	}
	if b.have == b.size {
		b.last = now
	}
	if b.have == 0 {
		return false
	}
	b.have--
	return true
}
