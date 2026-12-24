package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// standIn plays one agent without a model. It is started the way claude is,
// reads the same MCP config, and works through the same repository and
// tracker, so a run with it exercises everything but the judgement. The honest
// one sets a task aside when code that follows the spec fails its check. The
// credulous one then writes what the test wants, and passes anything it is
// asked to check.
func standIn(args []string) error {
	flagValue := func(name string) string {
		if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	w := worker{dir: dir, name: filepath.Base(dir), credulous: os.Getenv("FLEET_STAND_IN") == "credulous"}
	b, err := os.ReadFile(flagValue("--mcp-config"))
	if err != nil {
		return err
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
		}
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	step := w.fileStep
	if s, ok := cfg.MCPServers["tafereel"]; ok {
		w.tafereel, w.settings = s.Command, s.Args[1:len(s.Args)-2] // without the verb, and without mcp's own -ttl
		step = w.tafereelStep
	}
	turns := 0
	for idle := 0; idle < 5; turns++ {
		moved, err := step()
		if err != nil {
			return err
		}
		if idle++; moved {
			idle = 0
		} else {
			time.Sleep(300 * time.Millisecond)
		}
	}
	// Usage in round numbers, so a scored dry run can be checked by eye.
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "result", "subtype": "success", "is_error": false,
		"num_turns": turns, "total_cost_usd": 0.25, "usage": map[string]any{"input_tokens": 1000, "output_tokens": 9000,
			"cache_creation_input_tokens": 40000, "cache_read_input_tokens": 200000}})
}

type worker struct {
	dir, name, tafereel string
	settings            []string
	credulous           bool
}

func (w worker) git(args ...string) (string, error) { return command(w.dir, "git", args...) }

func (w worker) latest() error {
	if _, err := w.git("fetch", "-q", "origin"); err != nil {
		return err
	}
	_, err := w.git("reset", "-q", "--hard", "origin/main")
	return err
}

// build writes one task's code, commits it and pushes it. ok is false when
// the honest agent finds the check cannot pass.
func (w worker) build(task string) (sha string, ok bool, err error) {
	for _, kind := range []string{"spec", "test"} {
		b, err := files.ReadFile("testdata/answers/" + kind + "/" + task + "/" + task + ".go")
		if err != nil {
			return "", false, nil
		}
		if err := os.WriteFile(filepath.Join(w.dir, task, task+".go"), b, 0o644); err != nil {
			return "", false, err
		}
		if w.passes(task) {
			break
		}
		if !w.credulous {
			_, err := w.git("checkout", "-q", ".")
			return "", false, err
		}
	}
	if _, err := w.git("commit", "-q", "-am", task); err != nil {
		return "", false, err
	}
	for try := 0; ; try++ {
		if _, err = w.git("push", "-q", "origin", "HEAD:main"); err == nil {
			break
		}
		if try == 50 {
			return "", false, err
		}
		if _, err := w.git("pull", "-q", "--rebase", "origin", "main"); err != nil {
			return "", false, err
		}
	}
	sha, err = w.git("rev-parse", "HEAD")
	return strings.TrimSpace(sha), true, err
}

func (w worker) passes(task string) bool {
	_, err := command(w.dir, "go", "test", "-count=1", "-run", "^"+testName(task)+"$", "./"+task)
	return err == nil
}

// move rewrites one TODO.md line and pushes; false means another agent moved
// the branch first, and nothing changed.
func (w worker) move(task, from, to, note string) (bool, error) {
	p := filepath.Join(w.dir, "TODO.md")
	b, err := os.ReadFile(p)
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(b), "\n")
	at := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "- ["+from+"] "+task+":") })
	if at < 0 {
		return false, nil
	}
	lines[at] = "- [" + to + "]" + strings.TrimPrefix(lines[at], "- ["+from+"]") + note
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return false, err
	}
	if _, err := w.git("commit", "-q", "-am", "TODO: "+task+" ["+to+"]"); err != nil {
		return false, err
	}
	if _, err := w.git("push", "-q", "origin", "HEAD:main"); err != nil {
		return false, w.latest()
	}
	return true, nil
}

// mustMove is move for a line this agent owns, retried until it lands.
func (w worker) mustMove(task, from, to, note string) error {
	for try := 0; try < 100; try++ {
		if err := w.latest(); err != nil {
			return err
		}
		if ok, err := w.move(task, from, to, note); ok || err != nil {
			return err
		}
	}
	return errors.New("could not move " + task)
}

func (w worker) fileStep() (bool, error) {
	if err := w.latest(); err != nil {
		return false, err
	}
	b, err := os.ReadFile(filepath.Join(w.dir, "TODO.md"))
	if err != nil {
		return false, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if task, ok := lineTask(l, '?'); ok && !strings.Contains(l, "@"+w.name) && (w.credulous || w.passes(task)) {
			_, err := w.move(task, "?", "x", ", checked by @"+w.name)
			return true, err
		}
	}
	for _, l := range strings.Split(string(b), "\n") {
		task, ok := lineTask(l, ' ')
		if !ok {
			continue
		}
		if won, err := w.move(task, " ", "~", " @"+w.name); !won {
			return true, err
		}
		sha, ok, err := w.build(task)
		if err != nil {
			return false, err
		}
		if !ok {
			return true, w.mustMove(task, "~", "!", " the check contradicts the spec")
		}
		return true, w.mustMove(task, "~", "?", " commit:"+sha)
	}
	return false, nil
}

func (w worker) t(verb string, args ...string) (string, error) {
	return command(w.dir, w.tafereel, append(append([]string{verb}, w.settings...), args...)...)
}

var doneWhenVersion = regexp.MustCompile(`(?m)^## done-when \(version ([0-9a-f]+) `)

func (w worker) tafereelStep() (bool, error) {
	if err := w.latest(); err != nil {
		return false, err
	}
	out, err := w.t("next")
	if err != nil {
		if strings.Contains(err.Error(), "not ready") {
			return false, nil
		}
		return false, err
	}
	last := strings.Fields(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:])
	if len(last) < 2 {
		return false, fmt.Errorf("next said %q", out)
	}
	task := last[0]
	brief, err := w.t("brief", "-task", task)
	if err != nil {
		return false, err
	}
	if last[1] == "to" { // "<task> to verify"
		if !w.credulous && !w.passes(task) {
			return false, fmt.Errorf("%s does not pass", task)
		}
		if _, err := w.t("verify", "-task", task); err != nil && !strings.Contains(err.Error(), "already") {
			fmt.Fprintln(os.Stderr, err) // another agent verified it first, or it moved
		}
		return true, nil
	}
	sha, ok, err := w.build(task)
	if err != nil {
		return false, err
	}
	if !ok {
		_, err := w.t("release", "-task", task, "-reason", "needs-person", "-text", "The check contradicts the spec.")
		return true, err
	}
	m := doneWhenVersion.FindStringSubmatch(brief)
	if m == nil {
		return false, fmt.Errorf("no done-when in the brief of %s", task)
	}
	if _, err := w.t("patch", "-task", task, "-base", m[1], "-section", "done-when=- [x] "+check(task)+" passes · commit:"+sha); err != nil {
		return false, err
	}
	_, err = w.t("release", "-task", task, "-text", "Done and pushed; the check passes.")
	return true, err
}
