package csvline

import (
	"errors"
	"strings"
)

func Split(line string) ([]string, error) {
	var out []string
	for {
		if !strings.HasPrefix(line, `"`) {
			f, rest, more := strings.Cut(line, ",")
			out = append(out, f)
			if !more {
				return out, nil
			}
			line = rest
			continue
		}
		var b strings.Builder
		line = line[1:]
		for {
			at := strings.IndexByte(line, '"')
			if at < 0 {
				return nil, errors.New("open quote")
			}
			b.WriteString(line[:at])
			line = line[at+1:]
			if !strings.HasPrefix(line, `"`) {
				break
			}
			b.WriteByte('"')
			line = line[1:]
		}
		out = append(out, b.String())
		if line == "" {
			return out, nil
		}
		if line[0] != ',' {
			return nil, errors.New("text after a closing quote")
		}
		line = line[1:]
	}
}
