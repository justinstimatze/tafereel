package view

import (
	"cmp"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Stats is what the store records of a fleet's work since a moment: the
// numbers a team compares against the tracker the fleet came from. A refused write leaves nothing in the store; refusals are
// counted from the MCP tool-call logs on this clone (Calls).
type Stats struct {
	Since    int64          `json:"since"`
	Agent    string         `json:"agent,omitempty"`    // counts only this agent's part; empty for the fleet
	Filed    int            `json:"filed"`              // by agents; what an import filed is Imported
	Imported int            `json:"imported,omitempty"` // tasks an import filed, such as Linear issues brought over
	Done     int            `json:"done"`
	SelfDone int            `json:"done_by_a_holder"` // of Done, signed by an agent that once held a lease on the task
	Closed   map[string]int `json:"closed"`           // by outcome; duplicate is work done twice
	Reaped   int            `json:"reaped"`           // leases that ran out and were taken back
	// Stalls counts unfinished work given back, by kernel.StallReasons,
	// with each reaped lease as kernel.LeaseExpired.
	Stalls   map[string]int       `json:"stalls,omitempty"`
	Contests int                  `json:"contests"`              // edits built on a stale read, open or turned down
	Undone   int                  `json:"undone"`                // Done verdicts that no longer count, of any age: the window does not apply
	UndoneBy map[string]int       `json:"undone_why,omitempty"`  // those by reason
	Reopened map[string]int       `json:"reopened,omitempty"`    // Done verdicts a re-check revoked, per verifier
	Calls    map[string]ToolCalls `json:"calls,omitempty"`       // MCP tool calls by tool, from this clone's logs
	Idle     map[string]float64   `json:"idle_hours,omitempty"`  // per agent that has held a lease: hours holding none while a task it may take sat ready
	Stale    map[string]int       `json:"stale_ticks,omitempty"` // per agent that last wrote a done-when: its ticked lines resting on evidence older than the task's last change
	// Spent is the cost agents reported on their evidence in the window,
	// per objective ("" for a task with none): their own account.
	Spent map[string]kernel.Cost `json:"spent,omitempty"`
}

// IdleHours is, for each agent that has held a lease, the hours from since
// to now it held none while some task it may take (kernel.MayTake, judged
// on today's assignee and delegate) sat ready: the fleet's waste, read from
// the lease chains alone.
func IdleHours(st *kernel.State, fences map[string]map[int]kernel.Tenure, ready map[string][]kernel.Span, since, now int64) map[string]float64 {
	held := map[string][]kernel.Span{}
	for _, h := range fences {
		for _, ten := range h {
			end := ten.End
			if end == 0 {
				end = now
			}
			if ten.Holder != "" {
				held[ten.Holder] = append(held[ten.Holder], kernel.Span{Start: ten.Start, End: end})
			}
		}
	}
	out := map[string]float64{}
	for agent, mine := range held {
		var waiting []kernel.Span
		for task, spans := range ready {
			if t := st.Tasks[task]; t != nil && kernel.MayTake(t, agent) == nil {
				waiting = append(waiting, spans...)
			}
		}
		idle := int64(0)
		for _, s := range subtract(merge(waiting), merge(mine)) {
			idle += max(0, min(s.End, now)-max(s.Start, since))
		}
		out[agent] = float64(idle) / 3600
	}
	return out
}

// merge sorts spans and joins the ones that touch or overlap.
func merge(in []kernel.Span) []kernel.Span {
	sort.Slice(in, func(i, j int) bool { return in[i].Start < in[j].Start })
	var out []kernel.Span
	for _, s := range in {
		if n := len(out); n > 0 && s.Start <= out[n-1].End {
			out[n-1].End = max(out[n-1].End, s.End)
			continue
		}
		out = append(out, s)
	}
	return out
}

// subtract is the parts of a that no span of b covers; both merged.
func subtract(a, b []kernel.Span) []kernel.Span {
	var out []kernel.Span
	for _, s := range a {
		for _, c := range b {
			if c.End <= s.Start || c.Start >= s.End {
				continue
			}
			if c.Start > s.Start {
				out = append(out, kernel.Span{Start: s.Start, End: c.Start})
			}
			s.Start = c.End
			if s.Start >= s.End {
				break
			}
		}
		if s.Start < s.End {
			out = append(out, s)
		}
	}
	return out
}

// StatsOf counts st and the lease histories in fences from since (unix
// seconds; 0 for all time). A non-empty agent counts only its part: what it
// filed, closed, proposed and had reaped; Done, and Done that does not
// count, on the tasks it held last; and the re-checks that revoked its verdicts.
func StatsOf(st *kernel.State, fences map[string]map[int]kernel.Tenure, since int64, agent string) Stats {
	s := Stats{Since: since, Agent: agent, Closed: map[string]int{}}
	mine := func(by string) bool { return agent == "" || by == agent }
	for id, t := range st.Tasks {
		if filedAt(t) >= since && mine(t.FiledBy) {
			if imported(t) {
				s.Imported++
			} else {
				s.Filed++
			}
		}
		if t.Done != nil && t.Done.At >= since && mine(lastHolder(fences[id])) {
			s.Done++
			if heldBy(fences[id], t.Done.By) {
				s.SelfDone++
			}
		}
		if t.Closed != nil && t.Closed.At >= since && mine(t.Closed.By) {
			s.Closed[t.ClosedAs]++
		}
		if t.NotDone != "" && mine(lastHolder(fences[id])) {
			s.Undone++
			if s.UndoneBy == nil {
				s.UndoneBy = map[string]int{}
			}
			why, _, _ := strings.Cut(t.NotDone, ": ") // a reopen's reason, not its text
			s.UndoneBy[why]++
		}
		for _, ro := range t.Reopens {
			if ro.At >= since && mine(ro.Verifier) {
				if s.Reopened == nil {
					s.Reopened = map[string]int{}
				}
				s.Reopened[ro.Verifier]++
			}
		}
		if dw := t.Sections["done-when"]; dw != nil && dw.Current.At >= since && mine(dw.Current.By) {
			if n := len(kernel.StaleTicks(t)); n > 0 {
				if s.Stale == nil {
					s.Stale = map[string]int{}
				}
				s.Stale[dw.Current.By] += n
			}
		}
		for _, h := range t.Handoffs {
			if h.Reason != "" && h.At >= since && mine(h.By) {
				s.stall(h.Reason)
			}
		}
		for _, e := range t.Evidence {
			if e.Spent != nil && e.At >= since && mine(e.By) {
				if s.Spent == nil {
					s.Spent = map[string]kernel.Cost{}
				}
				s.Spent[t.Objective] = s.Spent[t.Objective].Add(*e.Spent)
			}
		}
		for _, c := range t.Contested {
			if c.Proposed.At >= since && mine(c.Proposed.By) {
				s.Contests++
			}
		}
		for _, v := range t.Rejected {
			if v.At >= since && mine(v.By) {
				s.Contests++
			}
		}
	}
	for _, h := range fences {
		for _, ten := range h {
			if ten.EndedBy == "reap" && ten.End >= since && mine(ten.Holder) {
				s.Reaped++
				s.stall(kernel.LeaseExpired)
			}
		}
	}
	return s
}

func (s *Stats) stall(reason string) {
	if s.Stalls == nil {
		s.Stalls = map[string]int{}
	}
	s.Stalls[reason]++
}

// heldBy says whether agent ever held a lease on the task.
func heldBy(tenures map[int]kernel.Tenure, agent string) bool {
	for _, t := range tenures {
		if t.Holder == agent {
			return true
		}
	}
	return false
}

// lastHolder is who held a task's latest lease: the worker its Done is
// credited to.
func lastHolder(h map[int]kernel.Tenure) string {
	top := -1
	for e := range h {
		top = max(top, e)
	}
	return h[top].Holder
}

// imported says an import filed t: its source section, where an import
// records what it copied from, was written by its filer when it was filed.
func imported(t *kernel.Task) bool {
	src := t.Sections["source"]
	if src == nil {
		return false
	}
	first := src.Current
	if len(src.History) > 0 {
		first = src.History[0]
	}
	return first.By == t.FiledBy && first.At == filedAt(t)
}

// filedAt is when t was filed: the oldest version of any of its sections.
func filedAt(t *kernel.Task) int64 {
	at := int64(-1)
	for _, sec := range t.Sections {
		v := sec.Current.At
		if len(sec.History) > 0 {
			v = sec.History[0].At
		}
		if at < 0 || v < at {
			at = v
		}
	}
	return at
}

// Text is s in a few lines for an agent or a person.
func (s Stats) Text() string {
	var b strings.Builder
	from := "all time"
	if s.Since > 0 {
		from = time.Unix(s.Since, 0).UTC().Format("2006-01-02")
	}
	per := "none done"
	if s.Done > 0 {
		per = fmt.Sprintf("%.2f filed per done; %d signed by an agent that held the task", float64(s.Filed)/float64(s.Done), s.SelfDone)
	}
	if s.Agent != "" {
		fmt.Fprintf(&b, "%s only, ", s.Agent)
	}
	imports := ""
	if s.Imported > 0 {
		imports = fmt.Sprintf(", imported %d", s.Imported)
	}
	fmt.Fprintf(&b, "since %s: filed %d%s, done %d (%s)\n", from, s.Filed, imports, s.Done, per)
	var outs []string
	for o, n := range s.Closed {
		outs = append(outs, fmt.Sprintf("%s %d", o, n))
	}
	sort.Strings(outs)
	if len(outs) == 0 {
		outs = []string{"none"}
	}
	fmt.Fprintf(&b, "closed: %s\n", strings.Join(outs, ", "))
	fmt.Fprintf(&b, "leases reaped %d, contests %d\n", s.Reaped, s.Contests)
	if len(s.Stalls) > 0 {
		var why []string
		for r, n := range s.Stalls {
			why = append(why, fmt.Sprintf("%s %d", r, n))
		}
		sort.Strings(why)
		fmt.Fprintf(&b, "stalls by reason: %s\n", strings.Join(why, ", "))
	}
	if s.Undone > 0 {
		var whys []string
		for w, n := range s.UndoneBy {
			whys = append(whys, fmt.Sprintf("%s %d", w, n))
		}
		sort.Strings(whys)
		fmt.Fprintf(&b, "done verdicts that no longer count, of any age: %d (%s)\n", s.Undone, strings.Join(whys, ", "))
	}
	if len(s.Reopened) > 0 {
		n := map[string]float64{}
		for v, k := range s.Reopened {
			n[v] = float64(k)
		}
		fmt.Fprintf(&b, "reopened by a re-check, per verifier: %s\n", largest(n, "%s %.0f"))
	}
	if len(s.Idle) > 0 {
		fmt.Fprintf(&b, "hours idle while work it could take was ready: %s\n", largest(s.Idle, "%s %.1f"))
	}
	if len(s.Spent) > 0 {
		var total kernel.Cost
		var per []string
		for _, o := range sortedKeys(s.Spent) {
			c := s.Spent[o]
			total = total.Add(c)
			per = append(per, fmt.Sprintf("%s %s", cmp.Or(o, "(none)"), costText(c)))
		}
		fmt.Fprintf(&b, "reported spend, the agents' own account: %s; by objective: %s\n", costText(total), strings.Join(per, ", "))
	}
	b.WriteString(callsText(s.Calls))
	return b.String()
}

// costText is a reported cost as "12000 tokens, $0.42".
func costText(c kernel.Cost) string {
	return fmt.Sprintf("%d tokens, $%.2f", c.Tokens, float64(c.MicroUSD)/1e6)
}

// perAgentMax is how many agents a per-agent line of Text names; the JSON
// keeps them all.
const perAgentMax = 8

// largest is the perAgentMax entries of m with the largest values, ties by
// name, then how many it left out, so the text stays small for any fleet.
func largest(m map[string]float64, format string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	var out []string
	for _, k := range keys[:min(len(keys), perAgentMax)] {
		out = append(out, fmt.Sprintf(format, k, m[k]))
	}
	if cut := len(keys) - perAgentMax; cut > 0 {
		out = append(out, fmt.Sprintf("omitted: %d more agents, in -json", cut))
	}
	return strings.Join(out, ", ")
}
