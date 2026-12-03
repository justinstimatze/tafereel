// Package derive holds adapters that turn what a system can see into gaps
// for kernel.Derive. Each reads through a Runner, the gh CLI by default, so
// tests feed recorded output and tafereel itself makes no API calls.
package derive

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Runner runs a command and returns its stdout.
type Runner func(name string, args ...string) ([]byte, error)

// Exec is the real Runner.
func Exec(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = kernel.Environ()
	out, err := cmd.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		return out, fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

// failing is every check-run conclusion that means the check is red.
var failing = map[string]bool{"failure": true, "timed_out": true, "action_required": true, "startup_failure": true}

// Checks reports each red check run on a commit as a gap
// "check:<name>@<sha>". A check that is still running, skipped or neutral
// is not a gap. sha is used as given, so callers pass the full or the short
// form consistently and every fleet derives the same id.
func Checks(run Runner, repo, sha string) ([]kernel.Gap, error) {
	out, err := run("gh", "api", "--paginate", "repos/"+repo+"/commits/"+sha+"/check-runs",
		"--jq", ".check_runs[] | {name, conclusion, html_url}")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var gaps []kernel.Gap
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for dec.More() {
		var c struct {
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
		}
		if err := dec.Decode(&c); err != nil {
			return nil, fmt.Errorf("check runs: %w", err)
		}
		if !failing[c.Conclusion] { // GitHub sets a conclusion only once a run completes
			continue
		}
		src := "check:" + c.Name + "@" + sha
		if seen[src] {
			continue // a re-run reports the same check twice
		}
		seen[src] = true
		gaps = append(gaps, kernel.Gap{Source: src, Title: c.Name + " is " + c.Conclusion + " on " + sha, Body: c.HTMLURL})
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Source < gaps[j].Source })
	return gaps, nil
}

// StalePRs reports each open pull request with no update for maxAge as a gap
// "pr-stale:<number>". Drafts are left alone.
func StalePRs(run Runner, repo string, now time.Time, maxAge time.Duration) ([]kernel.Gap, error) {
	out, err := run("gh", "pr", "list", "-R", repo, "--state", "open", "--limit", "500",
		"--json", "number,title,updatedAt,isDraft,url")
	if err != nil {
		return nil, err
	}
	var prs []struct {
		Number    int       `json:"number"`
		Title     string    `json:"title"`
		UpdatedAt time.Time `json:"updatedAt"`
		IsDraft   bool      `json:"isDraft"`
		URL       string    `json:"url"`
	}
	if err := json.Unmarshal(out, &prs); err != nil {
		return nil, fmt.Errorf("pr list: %w", err)
	}
	var gaps []kernel.Gap
	for _, p := range prs {
		if p.IsDraft || now.Sub(p.UpdatedAt) < maxAge {
			continue
		}
		gaps = append(gaps, kernel.Gap{Source: fmt.Sprintf("pr-stale:%d", p.Number),
			Title: fmt.Sprintf("PR #%d has had no update for %d days: %s", p.Number, int(now.Sub(p.UpdatedAt).Hours()/24), p.Title),
			Body:  p.URL})
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Source < gaps[j].Source })
	return gaps, nil
}

// taskLine is a commit message's line citing the task it is for.
var taskLine = regexp.MustCompile(`(?m)^Task: *(\S+)`)

// StrandedBranches reports each branch of code's origin that holds commits
// citing a task (a "Task: <id>" line) not yet on origin's default branch
// (origin/HEAD, so the default branch itself never qualifies), has had no
// commit for maxAge, and is the head of no open pull request, as a gap
// "branch-stranded:<branch>": work pushed and then left where no reviewer
// or tracker sees it. A pull request opening, or the branch merging or
// going, ends the gap.
func StrandedBranches(run Runner, code, repo string, now time.Time, maxAge time.Duration) ([]kernel.Gap, error) {
	refs, err := run("git", "-C", code, "for-each-ref", "--format=%(refname:strip=3) %(committerdate:unix)", "refs/remotes/origin/")
	if err != nil {
		return nil, err
	}
	out, err := run("gh", "pr", "list", "-R", repo, "--state", "open", "--limit", "500", "--json", "headRefName")
	if err != nil {
		return nil, err
	}
	var prs []struct {
		Head string `json:"headRefName"`
	}
	if err := json.Unmarshal(out, &prs); err != nil {
		return nil, fmt.Errorf("pr list: %w", err)
	}
	open := map[string]bool{}
	for _, p := range prs {
		open[p.Head] = true
	}
	var gaps []kernel.Gap
	for _, line := range strings.Split(strings.TrimSpace(string(refs)), "\n") {
		branch, unix, ok := strings.Cut(line, " ")
		at, err := strconv.ParseInt(unix, 10, 64)
		if !ok || err != nil || open[branch] || now.Sub(time.Unix(at, 0)) < maxAge {
			continue
		}
		msgs, err := run("git", "-C", code, "log", "--format=%B", "origin/HEAD..origin/"+branch)
		if err != nil {
			return nil, err
		}
		var tasks []string
		for _, m := range taskLine.FindAllStringSubmatch(string(msgs), -1) {
			if !slices.Contains(tasks, m[1]) {
				tasks = append(tasks, m[1])
			}
		}
		if len(tasks) == 0 {
			continue
		}
		gaps = append(gaps, kernel.Gap{Source: "branch-stranded:" + branch,
			Title: fmt.Sprintf("Branch %s has commits for %s, no pull request, and no commit for %d days", branch, strings.Join(tasks, ", "), int(now.Sub(time.Unix(at, 0)).Hours()/24)),
			Body:  "Open a pull request for it, or delete the branch if the work is abandoned."})
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].Source < gaps[j].Source })
	return gaps, nil
}

// File reads gaps written by anything else (a CI step, a script) as a JSON
// array of {"source", "title", "body", "objective", "priority"}.
func File(b []byte) ([]kernel.Gap, error) {
	var in []struct {
		Source    string `json:"source"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		Objective string `json:"objective"`
		Priority  int    `json:"priority"`
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("gaps: %w", err)
	}
	gaps := make([]kernel.Gap, 0, len(in))
	for _, g := range in {
		gaps = append(gaps, kernel.Gap{Source: g.Source, Title: g.Title, Body: g.Body, Objective: g.Objective, Priority: g.Priority})
	}
	return gaps, nil
}
