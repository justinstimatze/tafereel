package view

import (
	"fmt"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Pulse says what moved between two tip vectors, in terms of tasks and
// agents rather than refs, without reading a single object. Equal vectors
// render as the empty string: a hook that runs it every turn injects nothing
// when nothing moved. A caller that holds the folded state passes name, which
// gives a task its short name and title; nil leaves the bare id. policy,
// from kernel.Repo.PolicyChange, says who changed the policy and how; empty
// leaves a bare line.
func Pulse(old, now map[string]string, max int, name func(id string) string, policy string) Rendered {
	if equalTips(old, now) {
		return Rendered{}
	}
	tasks := map[string]bool{}
	lanes := map[string]bool{}
	var other, objectives []string
	for _, ref := range unionKeys(old, now) {
		if old[ref] == now[ref] {
			continue
		}
		switch {
		case strings.HasPrefix(ref, kernel.ReadyPrefix):
			tasks[strings.TrimPrefix(ref, kernel.ReadyPrefix)] = true
		case strings.HasPrefix(ref, kernel.ClaimPrefix):
			tasks[strings.TrimPrefix(ref, kernel.ClaimPrefix)] = true
		case strings.HasPrefix(ref, kernel.DonePrefix):
			tasks[strings.TrimPrefix(ref, kernel.DonePrefix)] = true
		case strings.HasPrefix(ref, kernel.LanePrefix):
			agent, _, _ := strings.Cut(strings.TrimPrefix(ref, kernel.LanePrefix), "/")
			lanes[agent] = true
		case strings.HasPrefix(ref, kernel.HeadPrefix), strings.HasPrefix(ref, kernel.KeyPrefix):
			// A head moves with the task's ready, claim or done ref, and a
			// short name with its filing, which the lane line reports.
		case strings.HasPrefix(ref, kernel.ObjectivePrefix):
			objectives = append(objectives, strings.TrimPrefix(ref, kernel.ObjectivePrefix))
		case ref == kernel.PolicyRef:
			if policy == "" {
				policy = "policy changed"
			}
			other = append(other, policy+" (roles are re-judged on the next read)")
		default:
			other = append(other, "moved: "+ref)
		}
	}
	var blocks []block
	if len(lanes) > 0 {
		blocks = append(blocks, block{head: "new events from: " + strings.Join(sortedKeys(lanes), ", ")})
	}
	for _, o := range other {
		blocks = append(blocks, block{head: o, group: "other refs moved"})
	}
	for _, o := range objectives {
		blocks = append(blocks, block{head: "objective changed: " + o, group: "objectives changed"})
	}
	for _, id := range sortedKeys(tasks) {
		was, is := taskState(old, id), taskState(now, id)
		label := id
		if name != nil {
			if n := name(id); n != "" {
				label = n
			}
		}
		line := fmt.Sprintf("%s: %s -> %s", label, was, is)
		if was == is {
			line = fmt.Sprintf("%s: %s (lease renewed or re-marked)", label, is)
		}
		blocks = append(blocks, block{head: line, group: "tasks moved"})
	}
	n := len(tasks)
	head := fmt.Sprintf("tafereel pulse: %d task(s) moved; `tafereel diff -task <id>` for what changed", n)
	return assemble(append([]block{{head: head}}, blocks...), max, "")
}

// taskState reads a task's exclusive state from ref names alone.
func taskState(tips map[string]string, task string) string {
	var s []string
	if tips[kernel.ClaimPrefix+task] != "" {
		s = append(s, "claimed")
	}
	if tips[kernel.ReadyPrefix+task] != "" {
		s = append(s, "ready")
	}
	if tips[kernel.DonePrefix+task] != "" {
		s = append(s, "done")
	}
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, "+")
}

func equalTips(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func unionKeys(a, b map[string]string) []string {
	m := map[string]bool{}
	for k := range a {
		m[k] = true
	}
	for k := range b {
		m[k] = true
	}
	return sortedKeys(m)
}

// Tangles renders the tangles a pulse raises for fleet, the reader's side
// first: one line each, naming the other holder and where to reply.
func Tangles(ts []kernel.Tangle, fleet string) string {
	var b strings.Builder
	for _, t := range ts {
		mine, theirs := t.A, t.B
		if kernel.Principal(mine.Holder) != fleet {
			mine, theirs = theirs, mine
		}
		fmt.Fprintf(&b, "tangle: %s (%s) and %s (%s) both declared %s:%s settle it with %s before either changes it; a comment on either task reaches both briefs\n",
			mine.Task, mine.Holder, theirs.Task, theirs.Holder, strings.Join(t.Scopes, ", "), ConflictNote(t.Conflict), theirs.Holder)
	}
	return b.String()
}

// ConflictNote names the files two tangled tasks' newest commits conflict
// in, at most five, as a clause; "" when there are none.
func ConflictNote(files []string) string {
	if len(files) == 0 {
		return ""
	}
	more := ""
	if n := len(files) - 5; n > 0 {
		files, more = files[:5], fmt.Sprintf(" and %d more", n)
	}
	return " their newest commits conflict in " + strings.Join(files, ", ") + more + " (git merge-tree);"
}

// TanglesSince is the tangles agent's fleet has not been shown since this
// store's last check; it saves the claim refs it read first, so a failed
// save shows nothing and the next check raises the same tangles.
func (s Store) TanglesSince(r kernel.Repo, auth kernel.Auth, agent string, at int64) ([]kernel.Tangle, error) {
	now, _, err := r.Tips(kernel.TangleRefs...)
	if err != nil {
		return nil, err
	}
	old, err := s.ClaimTips()
	if err != nil {
		return nil, err
	}
	ts, err := r.NewTangles(old, now, kernel.Principal(agent), auth, at)
	if err != nil {
		return nil, err
	}
	if err := s.SaveClaimTips(now); err != nil {
		return nil, err
	}
	return ts, nil
}

// TanglePrefix opens the note a tangle leaves on each side's task; the word
// after it is the other task.
const TanglePrefix = "tangle with "

// TangledWith is each task t's tangle notes name, with when the first such
// note was written.
func TangledWith(t *kernel.Task) map[string]int64 {
	m := map[string]int64{}
	for _, c := range t.Comments {
		rest, ok := strings.CutPrefix(c.Text, TanglePrefix)
		if !ok {
			continue
		}
		if id, _, _ := strings.Cut(rest, " "); id != "" && id != t.ID {
			if _, seen := m[id]; !seen {
				m[id] = c.At
			}
		}
	}
	return m
}

// TangleThreads renders, for each task t is tangled with, that task's newest
// comments since t's note, so a reply on either side reaches both briefs.
// task looks a task up; nil when it is unknown.
func TangleThreads(t *kernel.Task, task func(string) *kernel.Task) string {
	tw := TangledWith(t)
	var b strings.Builder
	for _, id := range sortedKeys(tw) {
		o := task(id)
		if o == nil {
			continue
		}
		var cs []kernel.Comment
		for _, c := range o.Comments {
			if c.At >= tw[id] && !strings.HasPrefix(c.Text, TanglePrefix+t.ID+" ") {
				cs = append(cs, c)
			}
		}
		if len(cs) > BriefComments {
			cs = cs[len(cs)-BriefComments:]
		}
		for i := len(cs) - 1; i >= 0; i-- {
			fmt.Fprintf(&b, "%s\n%s\n", commentHead(cs[i], "on "+id+", comment"), cs[i].Text)
		}
	}
	return b.String()
}
