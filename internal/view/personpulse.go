package view

import (
	"fmt"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// PersonPulseMax caps a person's pulse, in bytes: under 1k tokens, as the
// brief.
const PersonPulseMax = 2700

// ShippedFor is how far back a person's first pulse counts a task as
// shipped; later ones count from the last look.
const ShippedFor = 7 * 86400

// PersonIn is what a person's pulse is read from.
type PersonIn struct {
	State      *kernel.State
	Objectives map[string]kernel.Objective // titles; an objective absent shows its id
	Person     string
	// Lease gives a task's lease, for the tasks Claimed names only.
	Lease   func(id string) *kernel.Lease
	Claimed map[string]bool // tasks with a claim ref
	// Moved and Agents count the agent bookkeeping since the last pulse:
	// tasks whose refs moved and agents whose lanes did.
	Moved, Agents int
	// Policy, from kernel.Repo.PolicyChange, says who changed the policy
	// since the last pulse and how; empty when it did not move.
	Policy string
	Now    int64
	// Since is the person's last look: what was verified after it counts as
	// shipped. 0, a first look, counts the last ShippedFor.
	Since int64
}

// PersonPulse is the pulse for a person rather than an agent: per
// objective, its newest status update's health and first line, what waits on them (questions put to them, decisions their
// objective needs), what is stuck (a lease that ran out, a hold, a release
// that gave a reason, a verdict that no longer counts), what is in progress and by whom, and what was
// verified done since their last look. Ref movement, which an agent
// resuming work reads, drops to one count line at the end. Open questions put to anyone else, or to
// no one, are one count line. Empty when there is nothing new to say.
func PersonPulse(in PersonIn, max int) Rendered {
	since, sinceText := in.Since, "since your last look"
	if since == 0 {
		since, sinceText = in.Now-ShippedFor, fmt.Sprintf("in the last %d days", ShippedFor/86400)
	}
	type section struct {
		waits, stuck, doing, shipped []string
		// dead are the tasks whose verdict stopped counting for a reason
		// other than a reopen, and that nothing else puts on a line.
		dead []string
		// batched is how many tasks past the first one stuck line stands for.
		batched int
	}
	by := map[string]*section{}
	at := func(obj string) *section {
		if by[obj] == nil {
			by[obj] = &section{}
		}
		return by[obj]
	}
	for _, d := range in.State.Decisions {
		if d.Owner == "" || d.Owner == in.Person {
			s := at(d.Objective)
			s.waits = append(s.waits, fmt.Sprintf("decision (%s): %s", d.Kind, oneLine(d.Why)))
		}
	}
	others, unaddressed, newAsk := 0, 0, false
	ids := sortedKeys(in.State.Tasks)
	for _, id := range ids {
		t := in.State.Tasks[id]
		label := strings.TrimSpace(t.Key + " " + TitleOf(t))
		if label == "" {
			label = t.ID
		} else if t.Key == "" {
			label += " (" + t.ID + ")" // what brief and log take
		}
		if t.Done != nil {
			if t.Done.At > since && t.Done.At <= in.Now {
				again := ""
				if note := reopenedNote(t); note != "" {
					again = "; reopened before: " + note
				}
				if n := len(t.OpenQuestions()); n > 0 {
					again += fmt.Sprintf("; %d question(s) never answered", n)
				}
				s := at(t.Objective)
				s.shipped = append(s.shipped, fmt.Sprintf("%s (verified by %s %s%s)", label, t.Done.By, day(t.Done.At), again))
			}
			continue
		}
		if t.Closed != nil {
			continue
		}
		for _, q := range t.OpenQuestions() {
			switch q.To {
			case in.Person:
				s := at(t.Objective)
				s.waits = append(s.waits, fmt.Sprintf("Q%d on %s, from %s: %s", q.N, label, q.By, oneLine(q.Text)))
				continue
			case "":
				unaddressed++
			default:
				others++
			}
			newAsk = newAsk || q.At > since && q.At <= in.Now
		}
		if t.NotDone != "" {
			// Someone called it done and that no longer holds: said on
			// whichever line the task gets, and a line of its own if none.
			label += " [verdict does not count: " + oneLine(t.NotDone) + "]"
		}
		var l *kernel.Lease
		if in.Claimed[id] && in.Lease != nil {
			l = in.Lease(id)
		}
		switch h := kernel.Hold(t); {
		case h != nil:
			s := at(t.Objective)
			s.stuck = append(s.stuck, fmt.Sprintf("%s: held by %s: %s", label, h.By, oneLine(h.Text)))
		case l != nil && l.State == "claimed" && l.Expires <= in.Now:
			s := at(t.Objective)
			s.stuck = append(s.stuck, fmt.Sprintf("%s: %s's lease ran out %s", label, l.Holder, day(l.Expires)))
		case l != nil && l.State == "claimed":
			line := fmt.Sprintf("%s: %s", label, l.Holder)
			if l.Doing != "" {
				line += ", " + oneLine(l.Doing)
			}
			s := at(t.Objective)
			s.doing = append(s.doing, line)
		case len(t.Handoffs) > 0 && t.Handoffs[len(t.Handoffs)-1].Reason != "":
			h := t.Handoffs[len(t.Handoffs)-1]
			s := at(t.Objective)
			s.stuck = append(s.stuck, fmt.Sprintf("%s: %s gave it back, %s: %s", label, h.By, h.Reason, oneLine(h.Text)))
		case strings.HasPrefix(t.NotDone, "reopened by "):
			s := at(t.Objective)
			s.stuck = append(s.stuck, label)
		case t.NotDone != "":
			s := at(t.Objective)
			s.dead = append(s.dead, label)
		}
	}
	// One policy change can stop many verdicts at once. Past AssignedEach
	// they are one line, so they never crowd out what is in progress. A
	// reopen is one person's finding on one task and keeps its own line.
	for _, s := range by {
		if n := len(s.dead); n > AssignedEach {
			s.batched = n - 1
			s.dead = []string{fmt.Sprintf("%d tasks whose verdict does not count, one of them %s; tafereel_export says why for each, as not_done", n, s.dead[0])}
		}
		s.stuck = append(s.stuck, s.dead...)
	}
	// An objective with a status update shows it, even with nothing else
	// to say.
	for id, o := range in.Objectives {
		if o.Update != nil {
			at(id)
		}
	}
	if len(by) == 0 && in.Moved == 0 && in.Policy == "" && !newAsk {
		return Rendered{}
	}
	objs := sortedKeys(by)
	sort.SliceStable(objs, func(i, j int) bool {
		a, b := by[objs[i]], by[objs[j]]
		if (len(a.waits) > 0) != (len(b.waits) > 0) {
			return len(a.waits) > 0
		}
		return len(a.waits)+len(a.stuck)+len(a.doing)+len(a.shipped) > len(b.waits)+len(b.stuck)+len(b.doing)+len(b.shipped)
	})
	blocks := []block{{head: fmt.Sprintf("tafereel pulse for %s, by objective (shipped: verified %s)", in.Person, sinceText)}}
	if in.Policy != "" {
		// Who may do what changed: above every objective, never cut.
		blocks = append(blocks, block{head: in.Policy})
	}
	// Lines are served waits first, then stuck, in progress and shipped,
	// across every objective, so a cap cuts what was shipped before what
	// waits on the person.
	for _, o := range objs {
		s := by[o]
		title := o
		if ob, ok := in.Objectives[o]; ok && ob.Title != "" {
			title = ob.Title
		}
		if o == "" {
			title = "no objective"
		}
		var counts []string
		for _, c := range []struct {
			n    int
			what string
		}{{len(s.waits), "waiting on you"}, {len(s.stuck) + s.batched, "stuck"}, {len(s.doing), "in progress"}, {len(s.shipped), "shipped"}} {
			if c.n > 0 {
				counts = append(counts, fmt.Sprintf("%d %s", c.n, c.what))
			}
		}
		head := "## " + title
		if u := in.Objectives[o].Update; u != nil {
			first, _, _ := strings.Cut(strings.TrimSpace(u.Text), "\n")
			head += fmt.Sprintf(" [%s, %s %s: %s]", u.Health, u.By, day(u.At), oneLine(first))
		}
		if len(counts) > 0 {
			head += ": " + strings.Join(counts, ", ")
		}
		blocks = append(blocks, block{head: head, group: "objectives"})
		for i, part := range []struct {
			lines []string
			what  string
		}{{s.waits, "waiting on you"}, {s.stuck, "stuck"}, {s.doing, "in progress"}, {s.shipped, "shipped"}} {
			for _, line := range part.lines {
				blocks = append(blocks, block{head: "- " + part.what + ": " + line, group: part.what, prio: (i + 1) * 1000})
			}
		}
	}
	tail := ""
	if others+unaddressed > 0 {
		tail = fmt.Sprintf("open questions not put to you: %d to someone else, %d to no one; tafereel_export lists them under decisions\n", others, unaddressed)
	}
	if in.Moved > 0 {
		tail += fmt.Sprintf("agent bookkeeping: %d task(s) moved, new events from %d agent(s) since your last pulse; tafereel_log has the record\n", in.Moved, in.Agents)
	}
	return assemble(blocks, max, tail)
}

// Moved counts what changed between two tip vectors: the tasks whose
// ready, claim or done refs moved, and the agents whose lanes did.
func Moved(old, now map[string]string) (tasks, agents int) {
	ts, as := map[string]bool{}, map[string]bool{}
	for _, ref := range unionKeys(old, now) {
		if old[ref] == now[ref] {
			continue
		}
		for _, p := range []string{kernel.ReadyPrefix, kernel.ClaimPrefix, kernel.DonePrefix} {
			if strings.HasPrefix(ref, p) {
				ts[strings.TrimPrefix(ref, p)] = true
			}
		}
		if strings.HasPrefix(ref, kernel.LanePrefix) {
			a, _, _ := strings.Cut(strings.TrimPrefix(ref, kernel.LanePrefix), "/")
			as[a] = true
		}
	}
	return len(ts), len(as)
}

// ClaimedIn names the tasks with a claim ref among tips.
func ClaimedIn(tips map[string]string) map[string]bool {
	out := map[string]bool{}
	for ref := range tips {
		if strings.HasPrefix(ref, kernel.ClaimPrefix) {
			out[strings.TrimPrefix(ref, kernel.ClaimPrefix)] = true
		}
	}
	return out
}
