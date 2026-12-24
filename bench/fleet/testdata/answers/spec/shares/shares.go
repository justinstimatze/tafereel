package shares

import "errors"

func Split(total, n int) ([]int, error) {
	if total < 0 || n < 1 {
		return nil, errors.New("bad split")
	}
	out := make([]int, n)
	for i := range out {
		out[i] = total / n
		if i < total%n {
			out[i]++
		}
	}
	return out, nil
}
