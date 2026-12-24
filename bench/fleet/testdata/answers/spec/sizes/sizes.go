package sizes

import "fmt"

func Format(n int64) string {
	if n < 0 {
		return "-" + Format(-n)
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	unit, i := int64(1024), 0
	for i < len(units)-1 && n/unit >= 1024 {
		unit *= 1024
		i++
	}
	if tenth := n % unit / (unit / 1024) * 10 / 1024; tenth > 0 {
		return fmt.Sprintf("%d.%d %s", n/unit, tenth, units[i])
	}
	return fmt.Sprintf("%d %s", n/unit, units[i])
}
