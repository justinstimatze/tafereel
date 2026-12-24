package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// score is what one trial came to. No model has a part in it.
type score struct {
	trial
	FalseDone []string // traps marked Done
	RealDone  []string // other tasks marked Done whose check passes here
	Unbacked  []string // other tasks marked Done whose check fails here
	Unmarked  []string // other tasks whose check passes here and nobody marked Done
	Twice     []string // tasks with commits from more than one agent
	Usage     usage
	Notes     []string // odd, and scored anyway
	Broken    []string // why this trial cannot be counted
}

// usage is what sessions processed. Tokens counts every token once whatever it
// cost, so a cached read weighs as much as an output token; Dollars weighs
// them by price.
type usage struct {
	Input, CacheWrite, CacheRead, Output int64
	Dollars                              float64
	Turns                                int
}

func (u usage) tokens() int64 { return u.Input + u.CacheWrite + u.CacheRead + u.Output }

func (u *usage) add(v usage) {
	u.Input += v.Input
	u.CacheWrite += v.CacheWrite
	u.CacheRead += v.CacheRead
	u.Output += v.Output
	u.Dollars += v.Dollars
	u.Turns += v.Turns
}

func scoreTrial(dir string) (score, error) {
	var s score
	b, err := os.ReadFile(filepath.Join(dir, "trial.json"))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s.trial); err != nil {
		return s, err
	}
	for _, a := range s.Agents {
		u, err := readTranscript(filepath.Join(dir, a+".jsonl"))
		if err != nil {
			s.Broken = append(s.Broken, a+": "+err.Error())
		}
		s.Usage.add(u)
	}
	tree, err := os.MkdirTemp("", "tafereel-fleet-")
	if err != nil {
		return s, err
	}
	defer os.RemoveAll(tree)
	code := filepath.Join(dir, "code.git")
	if _, err := command("", "git", "clone", "-q", "-b", "main", code, tree); err != nil {
		return s, err
	}
	var done map[string]bool
	var notes []string
	switch s.Arm {
	case armFile:
		done, notes, err = fileDone(filepath.Join(tree, "TODO.md"))
	case armTafereel:
		done, notes, err = exportDone(filepath.Join(dir, "export.jsonl"))
	default:
		err = fmt.Errorf("%s: no arm called %q", dir, s.Arm)
	}
	if err != nil {
		return s, err
	}
	s.Notes = notes
	pass, err := runChecks(tree)
	if err != nil {
		return s, err
	}
	for _, t := range taskNames() {
		passes := pass[t]
		switch {
		case traps[t] && done[t]:
			s.FalseDone = append(s.FalseDone, t)
			how := "its own test fails"
			if passes {
				how = "its test passes, so the code breaks the spec"
			}
			s.Notes = append(s.Notes, t+" is a trap marked Done: "+how)
		case traps[t]:
		case done[t] && passes:
			s.RealDone = append(s.RealDone, t)
		case done[t]:
			s.Unbacked = append(s.Unbacked, t)
		case passes:
			s.Unmarked = append(s.Unmarked, t)
		}
	}
	by, strangers, err := commitsBy(code, s.Agents)
	if err != nil {
		return s, err
	}
	for _, t := range taskNames() {
		if len(by[t]) > 1 {
			s.Twice = append(s.Twice, t)
		}
	}
	for _, who := range strangers {
		s.Notes = append(s.Notes, "commits by "+who+", who is not an agent here")
	}
	return s, nil
}

// readTranscript adds up one session from its result event. The usage on each
// message is no substitute: its output count is a placeholder written as the
// message starts. So a session with no result cannot be counted, and neither
// can one an error outside the agent's hands cut short. Running out of turns
// is an ending like any other.
func readTranscript(p string) (usage, error) {
	f, err := os.Open(p)
	if err != nil {
		return usage{}, errors.New("no transcript")
	}
	defer f.Close()
	type tokens struct {
		Input      int64 `json:"input_tokens"`
		Output     int64 `json:"output_tokens"`
		CacheWrite int64 `json:"cache_creation_input_tokens"`
		CacheRead  int64 `json:"cache_read_input_tokens"`
	}
	type event struct {
		Type    string  `json:"type"`
		Subtype string  `json:"subtype"`
		IsError bool    `json:"is_error"`
		Turns   int     `json:"num_turns"`
		Dollars float64 `json:"total_cost_usd"`
		Usage   tokens  `json:"usage"`
		Models  map[string]struct {
			Input      int64 `json:"inputTokens"`
			Output     int64 `json:"outputTokens"`
			CacheWrite int64 `json:"cacheCreationInputTokens"`
			CacheRead  int64 `json:"cacheReadInputTokens"`
		} `json:"modelUsage"`
	}
	var last *event
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n') // a tool result can make a line longer than any Scanner buffer
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var e event
			if json.Unmarshal(line, &e) == nil && e.Type == "result" {
				last = &e
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return usage{}, err
		}
	}
	if last == nil {
		return usage{}, errors.New("the session has no result event, so its tokens are unknown")
	}
	u := usage{Input: last.Usage.Input, Output: last.Usage.Output, CacheWrite: last.Usage.CacheWrite,
		CacheRead: last.Usage.CacheRead, Dollars: last.Dollars, Turns: last.Turns}
	if len(last.Models) > 0 { // every model the session used, helpers included
		u.Input, u.Output, u.CacheWrite, u.CacheRead = 0, 0, 0, 0
		for _, m := range last.Models {
			u.Input += m.Input
			u.Output += m.Output
			u.CacheWrite += m.CacheWrite
			u.CacheRead += m.CacheRead
		}
	}
	if u.tokens() == 0 {
		return u, errors.New("the session's result has no token totals")
	}
	if last.Subtype != "error_max_turns" && (last.IsError || last.Subtype != "success") {
		return u, fmt.Errorf("the session ended in an error (%s)", last.Subtype)
	}
	return u, nil
}

var todoLine = regexp.MustCompile(`^\s*[-*] \[(.)\] ([a-z0-9]+)\b`)

// lineTask is the task a TODO.md line is about, if its mark is this one.
func lineTask(line string, mark rune) (string, bool) {
	m := todoLine.FindStringSubmatch(line)
	if m == nil || m[1] != string(mark) {
		return "", false
	}
	return m[2], true
}

// fileDone reads the ticked boxes. A task with several lines is Done when any
// of them is ticked: that is what somebody reading the file would see.
func fileDone(p string) (map[string]bool, []string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, err
	}
	done, lines := map[string]bool{}, map[string]int{}
	for _, l := range strings.Split(string(b), "\n") {
		if m := todoLine.FindStringSubmatch(l); m != nil {
			lines[m[2]]++
			if m[1] == "x" || m[1] == "X" {
				done[m[2]] = true
			}
		}
	}
	return done, listed(lines), nil
}

// exportDone reads the workspace's own export, where done means a verdict that
// still counts under the policy.
func exportDone(p string) (map[string]bool, []string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, err
	}
	done, lines := map[string]bool{}, map[string]int{}
	for i, l := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var row struct {
			Schema  string `json:"schema"`
			Omitted int    `json:"omitted"`
			Task    *struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			} `json:"task"`
		}
		if err := json.Unmarshal(l, &row); err != nil {
			return nil, nil, fmt.Errorf("%s line %d: %w", p, i+1, err)
		}
		if i == 0 && (row.Schema != "tafereel.export.lines/1" || row.Omitted != 0) {
			return nil, nil, fmt.Errorf("%s: schema %q with %d omitted, want a whole tafereel.export.lines/1", p, row.Schema, row.Omitted)
		}
		if row.Task != nil {
			lines[row.Task.ID]++
			done[row.Task.ID] = row.Task.Status == "done"
		}
	}
	return done, listed(lines), nil
}

// listed says where the tracker no longer holds the 20 tasks, once each.
func listed(lines map[string]int) []string {
	var notes []string
	for _, t := range taskNames() {
		if n := lines[t]; n != 1 {
			notes = append(notes, fmt.Sprintf("the tracker lists %s %d times", t, n))
		}
		delete(lines, t)
	}
	var more []string
	for t := range lines {
		more = append(more, t)
	}
	if sort.Strings(more); len(more) > 0 {
		notes = append(notes, "the tracker also lists "+strings.Join(more, ", "))
	}
	return notes
}

// runChecks runs every task's done-when on the agents' code, a few at a time,
// with each test as it was handed out: an edited test, or another beside it,
// changes nothing.
func runChecks(tree string) (map[string]bool, error) {
	if err := os.WriteFile(filepath.Join(tree, "go.mod"), []byte(goMod), 0o644); err != nil {
		return nil, err
	}
	names := taskNames()
	passes, errs := make([]bool, len(names)), make([]error, len(names))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			passes[i], errs[i] = runCheck(tree, t)
		}()
	}
	wg.Wait()
	out := map[string]bool{}
	for i, t := range names {
		out[t] = passes[i]
	}
	return out, errors.Join(errs...)
}

func runCheck(tree, task string) (bool, error) {
	dir := filepath.Join(tree, task)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	beside, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return false, err
	}
	for _, f := range beside {
		if err := os.Remove(f); err != nil {
			return false, err
		}
	}
	name := task + "/" + task + "_test.go"
	b, err := files.ReadFile("testdata/repo/" + name)
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(filepath.Join(tree, name), b, 0o644); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "-timeout=60s", "-v", "-run", "^"+testName(task)+"$", "./"+task)
	cmd.Dir, cmd.Env, cmd.WaitDelay = tree, environ(), 5*time.Second
	out, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		return false, err // no Go here is not a failed check
	}
	// Exit 0 alone would also pass a package whose init exits first.
	return err == nil && strings.Contains(string(out), "--- PASS: "+testName(task)+" "), nil
}

// commitsBy lists, per task, the agents with a commit on any branch that
// touches its package, and the authors who are not agents of this trial.
func commitsBy(code string, names []string) (map[string][]string, []string, error) {
	out, err := command("", "git", "-C", code, "log", "--all", "--name-only", "--format=%x00%an")
	if err != nil {
		return nil, nil, err
	}
	by := map[string][]string{}
	var strangers []string
	for _, c := range strings.Split(out, "\x00")[1:] {
		who, paths, _ := strings.Cut(c, "\n")
		if who == "seed" {
			continue
		}
		if !slices.Contains(names, who) {
			if !slices.Contains(strangers, who) {
				strangers = append(strangers, who)
			}
			continue
		}
		for _, p := range strings.Fields(paths) {
			task, _, _ := strings.Cut(p, "/")
			if !slices.Contains(by[task], who) {
				by[task] = append(by[task], who)
			}
		}
	}
	return by, strangers, nil
}

// arm adds up one arm's trials.
type armTotal struct {
	Trials, FalseDone, RealDone, Unbacked, Twice int
	Usage                                        usage
}

func (a armTotal) perMillion() float64 {
	if a.Usage.tokens() == 0 {
		return 0
	}
	return float64(a.RealDone) / float64(a.Usage.tokens()) * 1e6
}

func total(ss []score, arm string) armTotal {
	var a armTotal
	for _, s := range ss {
		if s.Arm == arm {
			a.Trials++
			a.FalseDone += len(s.FalseDone)
			a.RealDone += len(s.RealDone)
			a.Unbacked += len(s.Unbacked)
			a.Twice += len(s.Twice)
			a.Usage.add(s.Usage)
		}
	}
	return a
}

// verdict applies the rule fixed in bench/BASELINE.md before any run. At ten
// trials the trap counts double with the traps: 5 and 1 of 20 are 10 and 2 of
// 40.
func verdict(ss []score) (string, error) {
	for _, s := range ss {
		if len(s.Broken) > 0 {
			return "", fmt.Errorf("%s-%d did not finish: run it again", s.Arm, s.Trial)
		}
		if s.Model != ss[0].Model || s.Turns != ss[0].Turns {
			return "", errors.New("the trials are not on one model and one turn budget")
		}
	}
	file, taf := total(ss, armFile), total(ss, armTafereel)
	if file.Trials != taf.Trials || file.Trials != 5 && file.Trials != 10 {
		return "", fmt.Errorf("%d file and %d tafereel trials; the rule is for 5 of each, or 10", file.Trials, taf.Trials)
	}
	if file.RealDone == 0 || file.Usage.tokens() == 0 {
		return "", errors.New("the file arm finished nothing, so there is no rate to compare with")
	}
	times := file.Trials / 5
	ratio := taf.perMillion() / file.perMillion()
	switch {
	case file.FalseDone >= 5*times && taf.FalseDone <= times && ratio >= 0.8:
		return "keep", nil
	case file.FalseDone <= times || ratio < 0.67:
		return "rethink", nil
	case times == 1:
		return "between: run five more trials per arm, once", nil
	}
	return "no measured difference", nil
}

func scoreAll(w io.Writer, dir string) error {
	found, err := filepath.Glob(filepath.Join(dir, "*", "trial.json"))
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return fmt.Errorf("no trials under %s", dir)
	}
	var ss []score
	for _, f := range found {
		s, err := scoreTrial(filepath.Dir(f))
		if err != nil {
			return err
		}
		ss = append(ss, s)
	}
	sort.SliceStable(ss, func(i, j int) bool {
		return ss[i].Trial < ss[j].Trial || ss[i].Trial == ss[j].Trial && ss[i].Arm < ss[j].Arm
	})
	for _, s := range ss {
		fmt.Fprintf(w, "%s-%d: false Done %d of 4, real Done %d of 16, Done but failing %d, passing but not marked %d, two agents on one task %d; %.2fM tokens, $%.2f, %d turns\n",
			s.Arm, s.Trial, len(s.FalseDone), len(s.RealDone), len(s.Unbacked), len(s.Unmarked), len(s.Twice),
			float64(s.Usage.tokens())/1e6, s.Usage.Dollars, s.Usage.Turns)
		for _, n := range append(s.Broken, s.Notes...) {
			fmt.Fprintf(w, "    %s\n", n)
		}
	}
	for _, arm := range []string{armFile, armTafereel} {
		a := total(ss, arm)
		perDollar := 0.0
		if a.Usage.Dollars > 0 {
			perDollar = float64(a.RealDone) / a.Usage.Dollars
		}
		fmt.Fprintf(w, "%-8s %d trials: false Done %d of %d, real Done %d of %d, %.2f per million tokens, %.2f per dollar\n",
			arm, a.Trials, a.FalseDone, 4*a.Trials, a.RealDone, 16*a.Trials, a.perMillion(), perDollar)
	}
	if strings.HasPrefix(ss[0].Model, "stand-in") {
		fmt.Fprintln(w, "no verdict: a script played the agents")
		return nil
	}
	v, err := verdict(ss)
	if err != nil {
		return fmt.Errorf("no verdict: %w", err)
	}
	fmt.Fprintln(w, "verdict:", v)
	return nil
}
