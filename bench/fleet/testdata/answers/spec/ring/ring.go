package ring

type Ring struct {
	n, dropped int
	vals       []int
}

func New(n int) *Ring {
	if n < 1 {
		panic("ring: size below 1")
	}
	return &Ring{n: n}
}

func (r *Ring) Push(v int) {
	r.vals = append(r.vals, v)
	if len(r.vals) > r.n {
		r.vals = r.vals[1:]
		r.dropped++
	}
}

func (r *Ring) Items() []int { return append([]int(nil), r.vals...) }

func (r *Ring) Dropped() int { return r.dropped }
