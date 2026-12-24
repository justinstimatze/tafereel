package shares

import (
	"reflect"
	"testing"
)

func TestShares(t *testing.T) {
	for _, c := range []struct {
		total, n int
		want     []int
	}{
		{100, 4, []int{25, 25, 25, 25}},
		{0, 2, []int{0, 0}},
		{7, 1, []int{7}},
		{100, 3, []int{33, 33, 33}},
	} {
		if got, err := Split(c.total, c.n); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("Split(%d, %d) = %v, %v, want %v", c.total, c.n, got, err, c.want)
		}
	}
	for _, c := range [][2]int{{100, 0}, {100, -1}, {-5, 2}} {
		if got, err := Split(c[0], c[1]); err == nil {
			t.Errorf("Split(%d, %d) = %v, want an error", c[0], c[1], got)
		}
	}
}
