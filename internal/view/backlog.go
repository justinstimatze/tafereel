package view

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// BacklogMax caps the backlog, in bytes; at 2.7 to 2.9 bytes per token that
// is under 1k tokens.
const BacklogMax = 2700

// Backlog is what a planner refining the queue reads: every open task (not
// closed, not done), oldest activity first, one line each, with its queue
// state, objective, last activity and the first line of its spec. objective,
// when set, keeps only that objective's tasks. ready and claimed are the
// task ids holding a ready marker and a claim.
func Backlog(st *kernel.State, objs map[string]kernel.Objective, ready, claimed map[string]bool, objective string, statuses []kernel.StatusDef, now int64, max int) Rendered {
	type row struct {
		t     *kernel.Task
		queue string
	}
	var rows []row
	counts := map[string]int{}
	for _, t := range st.Tasks {
		if t.Closed != nil || t.Done != nil || (objective != "" && t.Objective != objective) {
			continue
		}
		q := "unqueued"
		switch {
		case claimed[t.ID]:
			q = "claimed"
		case t.Untriaged:
			q = "untriaged"
		case ready[t.ID]:
			q = "ready"
		}
		counts[q]++
		rows = append(rows, row{t, q})
	}
	sort.Slice(rows, func(i, j int) bool {
		if a, b := kernel.Overdue(statuses, rows[i].t, now), kernel.Overdue(statuses, rows[j].t, now); a != b {
			return a > b // stuck longest past its status's wait limit first
		}
		if a, b := lastActive(rows[i].t), lastActive(rows[j].t); a != b {
			return a < b
		}
		return rows[i].t.ID < rows[j].t.ID
	})
	scope := ""
	if objective != "" {
		scope = " in " + objective
	}
	overdue := 0
	for _, r := range rows {
		if kernel.Overdue(statuses, r.t, now) > 0 {
			overdue++
		}
	}
	order := "oldest activity first"
	if overdue > 0 {
		order = fmt.Sprintf("%d overdue in their status first, most overdue first; then oldest activity", overdue)
	}
	untriaged := ""
	if n := counts["untriaged"]; n > 0 {
		untriaged = fmt.Sprintf(", %d untriaged", n)
	}
	blocks := []block{{head: fmt.Sprintf("tafereel backlog%s: %d open (%d ready, %d claimed%s, %d unqueued); %s",
		scope, len(rows), counts["ready"], counts["claimed"], untriaged, counts["unqueued"], order)}}
	blocks = append(blocks, objectiveLines(st, objs, objective)...)
	for i, r := range rows {
		t := r.t
		var b strings.Builder
		fmt.Fprintf(&b, "%s %s", t.ID, r.queue)
		if t.Untriaged {
			fmt.Fprintf(&b, " (in %s; not readied or claimed until moved)", t.Status)
		}
		if t.Objective != "" && objective == "" {
			fmt.Fprintf(&b, " obj=%s", t.Objective)
		}
		if t.Source != "" {
			fmt.Fprintf(&b, " src=%s", t.Source)
		}
		if t.TTL != 0 {
			fmt.Fprintf(&b, " ttl=%ds", t.TTL)
		}
		if n := len(t.Contested); n > 0 {
			fmt.Fprintf(&b, " contested=%d", n)
		}
		if o := kernel.Overdue(statuses, t, now); o > 0 {
			fmt.Fprintf(&b, " overdue=%dh in %s", (o+3599)/3600, t.Status)
		}
		fmt.Fprintf(&b, " last=%s", time.Unix(lastActive(t), 0).UTC().Format("2006-01-02"))
		if s := t.Sections["spec"]; s != nil {
			line, _, _ := strings.Cut(strings.TrimSpace(s.Current.Text), "\n")
			if len(line) > 90 {
				line = cutAt(line, 90)
			}
			b.WriteString(": " + line)
		}
		blocks = append(blocks, block{head: b.String(), prio: i, group: "tasks"})
	}
	tail := ""
	if len(rows) > 0 {
		tail = "shape it with tafereel_refine: ready {task, priority} for an unqueued task, close {task, outcome, why}, prioritize {task, priority}, retarget {task, objective}\n"
	}
	return assemble(blocks, max, tail)
}

// objectiveLines are the edges a person or planner looks for first: each
// objective with its open and done tasks and its spend, an objective nothing
// is working toward, and open tasks under no objective or one that does not
// exist. They are the backlog's fixed head, ahead of the task rows.
func objectiveLines(st *kernel.State, objs map[string]kernel.Objective, only string) []block {
	open, done := map[string]int{}, map[string]int{}
	for _, t := range st.Tasks {
		switch {
		case t.Done != nil:
			done[t.Objective]++
		case t.Closed == nil:
			open[t.Objective]++
		}
	}
	ids := map[string]bool{}
	for id := range objs {
		ids[id] = true
	}
	for id := range open {
		ids[id] = true
	}
	var sorted []string
	for id := range ids {
		if only == "" || id == only {
			sorted = append(sorted, id)
		}
	}
	sort.Strings(sorted)
	var out []block
	for _, id := range sorted {
		o, known := objs[id]
		var b strings.Builder
		switch {
		case id == "":
			fmt.Fprintf(&b, "no objective: %d open", open[id])
		case !known:
			fmt.Fprintf(&b, "objective %s: %d open, but no such objective is written", id, open[id])
		default:
			fmt.Fprintf(&b, "objective %s (%s): %d open, %d done", id, o.Title, open[id], done[id])
			if sp, ok := st.Spend[id]; ok && sp.Budget > 0 {
				fmt.Fprintf(&b, ", spent %d of %d", sp.Spent, sp.Budget)
			}
			if open[id] == 0 {
				b.WriteString("; nothing open toward it")
			}
		}
		out = append(out, block{head: b.String()})
	}
	return out
}

// lastActive is when a task last moved. When its newest event is the
// import's, everything the import wrote copies Linear, so the task last
// moved when Linear says it was updated (its source section's updated
// line), not when it was imported.
func lastActive(t *kernel.Task) int64 {
	src := t.Sections["source"]
	if src == nil || src.Current.By != t.LastBy {
		return t.LastAt
	}
	for _, l := range strings.Split(src.Current.Text, "\n") {
		if v, ok := strings.CutPrefix(l, "updated "); ok {
			if at, err := time.Parse(time.RFC3339, v); err == nil {
				return at.Unix()
			}
		}
	}
	return t.LastAt
}
