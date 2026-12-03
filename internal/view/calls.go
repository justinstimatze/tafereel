package view

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// Call is one tool call an agent made: which tool, on which task, how long
// it took, how much it answered and whether it was refused. It holds no
// text, so it can be counted anywhere.
type Call struct {
	At      int64  `json:"at"`
	Tool    string `json:"tool"`
	Task    string `json:"task,omitempty"`
	MS      int64  `json:"ms"`
	Bytes   int    `json:"bytes"`
	Refused bool   `json:"refused,omitempty"`
}

// MaxCallLog is the size at which the call log is set aside, as
// calls.jsonl.1 in place of the one set aside before, so the log never
// grows past twice this.
const MaxCallLog = 8 << 20

// maxCallTask bounds the task a call names, as the caller sent it: a task
// id or short name is far shorter, and anything longer is not one.
const maxCallTask = 64

// LogCall appends c to the agent's call log. Each line is written in one
// append, so a reader never sees half of one. The task is cut to 64 bytes
// of printable text, since it is whatever the caller sent.
func (s Store) LogCall(c Call) error {
	c.Task = clipTask(c.Task)
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(s.dir, "calls.jsonl")
	if fi, err := os.Stat(path); err == nil && fi.Size() >= MaxCallLog {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

func clipTask(t string) string {
	t = strings.ToValidUTF8(Printable(t), "")
	if len(t) <= maxCallTask {
		return t
	}
	t = t[:maxCallTask]
	for !utf8.ValidString(t) {
		t = t[:len(t)-1]
	}
	return t
}

// ToolCalls totals one tool's calls.
type ToolCalls struct {
	Calls   int `json:"calls"`
	Refused int `json:"refused"`
	Bytes   int `json:"bytes"` // answered, about 2.8 to a token
}

// CallsSince totals the calls on this clone from since, by tool: every
// agent's, or only agent's when it is not empty.
func CallsSince(gitDir string, since int64, agent string) (map[string]ToolCalls, error) {
	logs, err := filepath.Glob(filepath.Join(gitDir, "tafereel", "agents", "*", "calls.jsonl*"))
	if err != nil {
		return nil, err
	}
	if agent != "" {
		s, err := OpenStore(gitDir, agent)
		if err != nil {
			return nil, err
		}
		logs = []string{filepath.Join(s.dir, "calls.jsonl.1"), filepath.Join(s.dir, "calls.jsonl")}
	}
	out := map[string]ToolCalls{}
	for _, p := range logs {
		f, err := os.Open(p)
		if errors.Is(err, os.ErrNotExist) {
			continue // an agent that never called from this clone
		}
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var c Call
			if json.Unmarshal(sc.Bytes(), &c) != nil || c.At < since {
				continue // a line cut by a crash counts for nothing
			}
			t := out[c.Tool]
			t.Calls++
			t.Bytes += c.Bytes
			if c.Refused {
				t.Refused++
			}
			out[c.Tool] = t
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// callsText is the tool-call line of the stats.
func callsText(m map[string]ToolCalls) string {
	if len(m) == 0 {
		return "tool calls: none logged on this clone\n"
	}
	var n, refused int
	var per []string
	for tool, t := range m {
		n += t.Calls
		refused += t.Refused
		per = append(per, fmt.Sprintf("%s %d (%d refused, %d bytes)", strings.TrimPrefix(tool, "tafereel_"), t.Calls, t.Refused, t.Bytes))
	}
	sort.Strings(per)
	return fmt.Sprintf("tool calls %d, refused %d: %s\n", n, refused, strings.Join(per, ", "))
}
