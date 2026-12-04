package view

import (
	"fmt"
	"sort"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// OpenMax caps the open view, in bytes: under 1k tokens, as the backlog.
const OpenMax = 2700

// OpenClosedFor is how long an ask meant for a person stays on their list
// after someone else closed its task.
const OpenClosedFor = 7 * 86400

// OpenFooter is the last line of a non-empty open view.
const OpenFooter = "close one: tafereel close -task <id> -outcome wontdo|obsolete|duplicate|done-elsewhere -text <why>\n"

// Open is what stands open under one objective for one person, for a line at
// the start of a session: first the open questions addressed to the person,
// oldest first; then at most loose of the objective's other open tasks,
// nearest expiry first, then those whose done-when lines are all ticked and
// cited, then the rest by oldest activity. A question someone else answered
// stays open for the person and says who answered: only the person, or
// their own personal agent (answeredBy), closes an ask meant for them, and a
// task closed under such an ask by anyone else stays listed for
// OpenClosedFor, naming who closed it and why, as does text anyone else
// erased from a task under the objective. It is
// empty when nothing is open, and otherwise ends with OpenFooter; what the
// cap cuts is named after omitted:.
func Open(st *kernel.State, objective, person string, loose int, answeredBy func(agent string, at int64) bool, now int64, max int) Rendered {
	type ask struct {
		t *kernel.Task
		q kernel.Question
	}
	var asks, closed, forYou []ask
	type erase struct {
		t *kernel.Task
		r kernel.Redaction
	}
	var erased []erase
	var tasks []*kernel.Task
	for _, t := range st.Tasks {
		if t.Objective != objective {
			continue
		}
		// Text erased by anyone but the person is gone for good, so for a
		// while the list says whose and when.
		for _, rd := range t.Redactions {
			if rd.By != person && now-rd.At < OpenClosedFor {
				erased = append(erased, erase{t, rd})
			}
		}
		// An answer the person's own agent gave counts as theirs, but takes
		// the ask off the list; for a while it stays, naming the agent.
		for _, q := range t.Questions {
			if a := q.Answer; q.To == person && a != nil && a.By != person && now-a.At < OpenClosedFor && answeredBy(a.By, a.At) {
				forYou = append(forYou, ask{t, q})
			}
		}
		// A task closed under an ask meant for the person, by anyone but
		// the person, their own agent included, takes the ask off the list
		// unseen; for a while it stays, naming who closed it.
		if t.Closed != nil && t.Done == nil && now-t.Closed.At < OpenClosedFor && t.Closed.By != person {
			for _, q := range t.Questions {
				if q.To == person && (q.Answer == nil || !answeredBy(q.Answer.By, q.Answer.At)) {
					closed = append(closed, ask{t, q})
				}
			}
		}
		if t.Done != nil || t.Closed != nil {
			continue
		}
		asked := false
		for _, q := range t.Questions {
			if q.To != person || q.Answer != nil && answeredBy(q.Answer.By, q.Answer.At) {
				continue
			}
			asks, asked = append(asks, ask{t, q}), true
		}
		if !asked {
			tasks = append(tasks, t)
		}
	}
	if len(asks) == 0 && len(tasks) == 0 && len(closed) == 0 && len(forYou) == 0 && len(erased) == 0 {
		return Rendered{}
	}
	sort.Slice(asks, func(i, j int) bool {
		if asks[i].q.At != asks[j].q.At {
			return asks[i].q.At < asks[j].q.At
		}
		if asks[i].t.ID != asks[j].t.ID {
			return asks[i].t.ID < asks[j].t.ID
		}
		return asks[i].q.N < asks[j].q.N
	})
	rank := func(t *kernel.Task) int {
		switch {
		case t.TTL > 0:
			return 0
		case passed(t):
			return 1
		}
		return 2
	}
	sort.Slice(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		if a.TTL > 0 && a.LastAt+a.TTL != b.LastAt+b.TTL {
			return a.LastAt+a.TTL < b.LastAt+b.TTL
		}
		if a.LastAt != b.LastAt {
			return a.LastAt < b.LastAt
		}
		return a.ID < b.ID
	})
	shown := min(len(tasks), max0(loose))
	sort.Slice(closed, func(i, j int) bool {
		if a, b := closed[i].t.Closed.At, closed[j].t.Closed.At; a != b {
			return a < b
		}
		if closed[i].t.ID != closed[j].t.ID {
			return closed[i].t.ID < closed[j].t.ID
		}
		return closed[i].q.N < closed[j].q.N
	})
	sort.Slice(forYou, func(i, j int) bool {
		if a, b := forYou[i].q.Answer.At, forYou[j].q.Answer.At; a != b {
			return a < b
		}
		if forYou[i].t.ID != forYou[j].t.ID {
			return forYou[i].t.ID < forYou[j].t.ID
		}
		return forYou[i].q.N < forYou[j].q.N
	})
	sort.Slice(erased, func(i, j int) bool {
		if a, b := erased[i].r.At, erased[j].r.At; a != b {
			return a < b
		}
		return erased[i].r.Event < erased[j].r.Event
	})
	head := fmt.Sprintf("tafereel open %s for %s: %d questions, %d of %d open tasks", objective, person, len(asks), shown, len(tasks))
	if len(closed) > 0 {
		head += fmt.Sprintf(", %d closed by others", len(closed))
	}
	if len(forYou) > 0 {
		head += fmt.Sprintf(", %d answered for you", len(forYou))
	}
	if len(erased) > 0 {
		head += fmt.Sprintf(", %d erased by others", len(erased))
	}
	blocks := []block{{head: head}}
	for i, a := range asks {
		line := fmt.Sprintf("Q%d on %s (asked by %s %s): %s", a.q.N, name(a.t), a.q.By, day(a.q.At), oneLine(a.q.Text))
		if a.q.Answer != nil {
			line += fmt.Sprintf(" · answered by %s, not %s: %s", a.q.Answer.By, person, oneLine(a.q.Answer.Text))
		}
		blocks = append(blocks, block{group: "questions", prio: i, head: line})
	}
	for i, a := range closed {
		c := a.t.Closed
		blocks = append(blocks, block{group: "closed by others", prio: len(asks) + i,
			head: fmt.Sprintf("Q%d on %s · closed by %s %s: %s · asked: %s", a.q.N, name(a.t), c.By, day(c.At), oneLine(c.Text), oneLine(a.q.Text))})
	}
	for i, a := range forYou {
		an := a.q.Answer
		blocks = append(blocks, block{group: "answered for you", prio: len(asks) + len(closed) + i,
			head: fmt.Sprintf("Q%d on %s · answered for you by %s %s: %s · asked: %s", a.q.N, name(a.t), an.By, day(an.At), oneLine(an.Text), oneLine(a.q.Text))})
	}
	for i, e := range erased {
		blocks = append(blocks, block{group: "erased by others", prio: len(asks) + len(closed) + len(forYou) + i,
			head: fmt.Sprintf("%s · text erased by %s %s from event %.12s", name(e.t), e.r.By, day(e.r.At), e.r.Event)})
	}
	for i, t := range tasks[:shown] {
		why := "last " + day(t.LastAt)
		switch rank(t) {
		case 0:
			why = "expires " + day(t.LastAt+t.TTL)
		case 1:
			why = "done-when passed"
		}
		blocks = append(blocks, block{group: "tasks", prio: len(asks) + len(closed) + len(forYou) + len(erased) + i, head: fmt.Sprintf("%s · %s · %s", name(t), why, oneLine(TitleOf(t)))})
	}
	r := assemble(blocks, max-len(OpenFooter), "")
	r.Text += OpenFooter
	return r
}

// PersonAnswers says whose answer closes an ask meant for person: the
// person's, or their own personal agent's under a policy. Bare keys grant
// no roles, so there only the person's own answer counts.
func PersonAnswers(a kernel.Auth, person string) func(agent string, at int64) bool {
	_, bare := a.(kernel.Keys)
	return func(agent string, at int64) bool {
		return agent == person || !bare && kernel.Principal(agent) == person && a.Can(agent, kernel.RoleAnyPersonal, at)
	}
}

// passed reports whether t's done-when lines are all ticked and cited.
func passed(t *kernel.Task) bool {
	s, ok := t.Sections["done-when"]
	return ok && kernel.DoneWhenProblems(s.Current.Text) == nil
}

func name(t *kernel.Task) string {
	if t.Key != "" {
		return t.ID + " " + t.Key
	}
	return t.ID
}

func day(at int64) string { return time.Unix(at, 0).UTC().Format("2006-01-02") }

func max0(n int) int { return max(n, 0) }
