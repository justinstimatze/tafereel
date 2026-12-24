package view

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// ExportSchema is the version of Export's shape. A change that removes or renames
// a field, or changes what one means, bumps the number; adding a field does
// not. docs/export.schema.json is the published schema for this version.
const ExportSchema = "tafereel.export/1"

// Export is the folded workspace as data, for an agent building an
// interface for a person: everything a view needs, nothing it must join
// itself. It is deterministic in the state it is built from.
type Export struct {
	Schema     string         `json:"schema"`
	Detail     string         `json:"detail"`                    // summary or full: what each task carries
	Tip        string         `json:"tip"`                       // the ref tips this was folded from; equal tips, equal export
	Omitted    int            `json:"omitted"`                   // tasks matching the filter but left out by the limit
	Held       int            `json:"held_for_others,omitempty"` // with a claimable filter: tasks matching the rest of it that are assigned or delegated to someone else
	Totals     map[string]int `json:"totals"`                    // every task in the workspace by status, not narrowed by the filter
	Tasks      []ExportTask   `json:"tasks"`
	Objectives []ExportObj    `json:"objectives"` // every objective; a filtered export lists only those with a task it matched
	Decisions  []ExportAsk    `json:"decisions"`
	// WaitingOnMain is every task waiting to be checked whose cited commits
	// the code checkout's main branch lacks (kernel.WaitingOnMain): one
	// promotion releases them all. Set by the caller, which has the checkout.
	WaitingOnMain []string `json:"waiting_on_main,omitempty"`
}

// ExportTask is one task with its exclusive state joined in.
type ExportTask struct {
	ID        string              `json:"id"`
	Key       string              `json:"key,omitempty"`           // short name, such as ACME-4132
	Status    string              `json:"status"`                  // open, untriaged, ready, claimed, done or closed
	Named     string              `json:"status_name"`             // the workflow's name for where it stands, such as In Review
	Overdue   int64               `json:"overdue_hours,omitempty"` // hours past its status's wait limit, rounded up
	Objective string              `json:"objective,omitempty"`
	Priority  int                 `json:"priority,omitempty"` // higher first; set while ready or claimed
	Holder    string              `json:"holder,omitempty"`   // claimed: the agent holding the lease
	Expires   int64               `json:"expires,omitempty"`  // claimed: when the lease runs out, unix seconds
	Doing     string              `json:"doing,omitempty"`    // claimed: the holder's current step, from its last renewal that named one
	DoingAt   int64               `json:"doing_at,omitempty"` // when that step was written, unix seconds
	FiledBy   string              `json:"filed_by"`
	LastAt    int64               `json:"last_at,omitempty"` // newest event, unix seconds
	Source    string              `json:"source,omitempty"`  // the gap a derived task came from
	Title     string              `json:"title"`             // the spec's first line
	Questions []kernel.Question   `json:"questions"`         // asks with their answers, Q1 first
	Fields    map[string]string   `json:"fields,omitempty"`  // scalar fields: assignee, priority, ...
	Lists     map[string][]string `json:"lists,omitempty"`   // list fields: labels, links, ...
	DoneAt    int64               `json:"done_at,omitempty"` // when the verifier passed it
	Counts    Counts              `json:"counts"`            // what full detail holds, in either detail

	Sections  []ExportSection  `json:"sections"` // in reading order: spec, done-when, then the rest by name
	Contested []kernel.Contest `json:"contested"`
	Evidence  []kernel.Entry   `json:"evidence"`
	Handoffs  []kernel.Entry   `json:"handoffs"`
	Comments  []kernel.Comment `json:"comments"` // plain discussion, oldest first; empty in summary detail
	Done      *kernel.Verdict  `json:"done,omitempty"`
	NotDone   string           `json:"not_done,omitempty"` // why a recorded verdict does not count
	Reopened  []ExportReopen   `json:"reopened,omitempty"` // every time it was reopened, oldest first, in either detail: a done task may carry earlier misses
	Closed    *kernel.Entry    `json:"closed,omitempty"`
	ClosedAs  string           `json:"closed_as,omitempty"`
	Held      *kernel.Entry    `json:"held,omitempty"` // a person's hold standing on it: who, when and why

	moved int64 // newest activity, the verdict included: orders finished work
}

// ExportReopen is one time a task was reopened: a verdict revoked by a
// failed re-check, or a close taken back.
type ExportReopen struct {
	ID   string `json:"id"`
	By   string `json:"by"`
	At   int64  `json:"at"`
	Text string `json:"text"` // why
	Was  string `json:"was"`  // what it undid: done or closed
	Of   string `json:"of"`   // whose verdict or close that was
}

func reopened(t *kernel.Task) []ExportReopen {
	var out []ExportReopen
	for _, r := range t.Reopens {
		out = append(out, ExportReopen{ID: r.ID, By: r.By, At: r.At, Text: r.Text, Was: "done", Of: r.Verifier})
	}
	for _, u := range t.Uncloses {
		out = append(out, ExportReopen{ID: u.ID, By: u.By, At: u.At, Text: u.Text, Was: "closed", Of: u.Closed.By})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// Counts says how much a task holds, so a summary can say "3 pieces of
// evidence" and a view knows when full detail is worth asking for.
type Counts struct {
	Sections  int `json:"sections"`
	Contested int `json:"contested"`
	Evidence  int `json:"evidence"`
	Handoffs  int `json:"handoffs"`
	Comments  int `json:"comments"`
}

// Detail levels. A summary carries every task field but leaves sections,
// contests, evidence, handoffs and comments empty (Counts says how many there are);
// full carries them all. A view lists in summary and opens tasks in full.
const (
	TitleMax = 120 // runes; a longer first line is cut with an ellipsis
	Summary  = "summary"
	Full     = "full"
)

// ExportSection is a section's current version.
type ExportSection struct {
	Name     string `json:"name"`
	Text     string `json:"text"`
	By       string `json:"by"`
	At       int64  `json:"at"`
	ID       string `json:"id"`       // the event that wrote it; a patch names it as its base
	Versions int    `json:"versions"` // how many versions it has had, this one included
}

// ExportObj is an objective with what its tasks have spent.
type ExportObj struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Intent string `json:"intent,omitempty"`
	Owner  string `json:"owner,omitempty"`  // the person who set it (kernel.Objective.Owner)
	Open   bool   `json:"open,omitempty"`   // other fleets' next may offer its tasks
	Budget int    `json:"budget,omitempty"` // debits allowed; 0 is no limit
	// Refs names the record it mirrors in each other system, by that
	// system's id (notion, linear).
	Refs map[string]string `json:"refs,omitempty"`
	// Target is the day it aims to land by and Milestones its dated stops,
	// which tasks name in their milestone field: what a timeline needs.
	Target     string             `json:"target,omitempty"`
	Milestones []kernel.Milestone `json:"milestones,omitempty"`
	// Rank is its place in the fleet's focus: next offers rank 1's tasks
	// first; 0 is unranked, after every ranked objective.
	Rank int `json:"rank,omitempty"`
	// WIP is how many of its tasks may be claimed at once before next
	// offers no more; 0 is no limit.
	WIP int `json:"wip,omitempty"`
	// Update is the newest status update a person or their agent wrote.
	Update *ExportUpdate `json:"update,omitempty"`
	Spent  int           `json:"spent"`
	Over   int           `json:"over,omitempty"` // debits refused for budget
	Tasks  int           `json:"tasks"`          // tasks filed under it
	Done   int           `json:"done"`
	// Matched is how many of its tasks a filtered export matched, before
	// the limit cut any: a count of what a window shipped, without listing
	// every task.
	Matched int `json:"matched,omitempty"`
}

// ExportAsk is a decision waiting on a person: an objective's, or an open
// question on an unfinished task (kind question), newest first after the
// objectives'.
type ExportAsk struct {
	Objective string `json:"objective"`
	Owner     string `json:"owner,omitempty"` // a budget decision's objective's owner, who alone is asked
	Kind      string `json:"kind"`
	Why       string `json:"why"`
	Task      string `json:"task,omitempty"` // a question's task
	Key       string `json:"key,omitempty"`  // its short name
	Q         string `json:"q,omitempty"`    // Q<n>, for tafereel_question's answers
	To        string `json:"to,omitempty"`   // who should answer
	By        string `json:"by,omitempty"`   // who asked
	At        int64  `json:"at,omitempty"`
}

// Filter narrows an export. Zero values match everything; Limit 0 is no limit.
// Since keeps tasks that moved at or after it (unix seconds): with Status
// "done", what shipped in a window, the raw material of release notes.
type Filter struct {
	Objective string
	Status    string
	Tasks     []string
	Since     int64
	Limit     int
	Detail    string // Summary or Full; "" is Full
	// Named keeps tasks whose status_name matches, ignoring case. Statuses
	// is the workflow names come from; nil is kernel.DefaultStatuses.
	Named    string
	Statuses []kernel.StatusDef
	// Now marks tasks past their status's wait limit (overdue_hours); at 0
	// nothing is past it, so an export with no clock stays the same bytes.
	Now int64
	// Labels keeps tasks carrying every one of these labels.
	Labels []string
	// Assignee keeps tasks whose assignee or delegate is this person or
	// agent; "none" keeps tasks with neither.
	Assignee string
	// For keeps tasks this agent may claim (kernel.MayTake).
	For string
	// Where keeps tasks whose scalar field (kernel.ScalarFields) has each
	// value, as a Linear view filters by priority, cycle or project; "none"
	// keeps tasks with that field unset. CheckWhere says whether it is valid.
	Where map[string]string
}

// CheckWhere refuses a Where naming a field that is not a scalar field, or
// an empty value, with every reason at once.
func CheckWhere(w map[string]string) error {
	var bad []string
	for _, k := range slices.Sorted(maps.Keys(w)) {
		switch {
		case kernel.ScalarFields[k] == "":
			bad = append(bad, fmt.Sprintf("%q is not a field one may filter by (%s)", k, strings.Join(slices.Sorted(maps.Keys(kernel.ScalarFields)), ", ")))
		case strings.TrimSpace(w[k]) == "":
			bad = append(bad, fmt.Sprintf("%s has no value; none keeps tasks with it unset", k))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("where: %s", strings.Join(bad, "; "))
	}
	return nil
}

// ParseWhere reads field=value pairs separated by commas, as the CLI's
// -where takes them, and checks them.
func ParseWhere(s string) (map[string]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	w := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("where: %q is not field=value", strings.TrimSpace(kv))
		}
		w[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return w, CheckWhere(w)
}

func (f Filter) keeps(t *kernel.Task) bool {
	for _, l := range f.Labels {
		if !slices.Contains(t.Lists["labels"], l) {
			return false
		}
	}
	for k, v := range f.Where {
		if v == "none" && t.Fields[k] != "" || v != "none" && !strings.EqualFold(t.Fields[k], v) {
			return false
		}
	}
	a, d := t.Fields["assignee"], t.Fields["delegate"]
	switch {
	case f.Assignee == "none" && (a != "" || d != ""):
		return false
	case f.Assignee != "" && f.Assignee != "none" && a != f.Assignee && d != f.Assignee:
		return false
	}
	return true
}

func (f Filter) narrows() bool {
	return f.Objective != "" || f.Status != "" || f.Named != "" || len(f.Tasks) > 0 || f.Since > 0 || len(f.Labels) > 0 || f.Assignee != "" || f.For != "" || len(f.Where) > 0
}

// ExportOf builds the export. An open-only state (kernel.State.OpenOnly)
// gives the same totals and objective counts, and every task a filter on
// open, untriaged, ready or claimed keeps. leases are the ready and claimed markers
// (kernel.Repo.List over both prefixes). Tasks come in a stable order:
// claimed, ready (higher priority first), untriaged, open, then done and closed newest
// first, ties by id. So a limit cuts the oldest finished work, never the
// latest: "what shipped lately" survives the cap.
func ExportOf(st *kernel.State, objs map[string]kernel.Objective, leases []kernel.Lease, f Filter) Export {
	if f.Detail == "" {
		f.Detail = Full
	}
	statuses := f.Statuses
	if len(statuses) == 0 {
		statuses = kernel.DefaultStatuses
	}
	ex := Export{Schema: ExportSchema, Detail: f.Detail, Tip: st.Tip, Tasks: []ExportTask{}, Objectives: []ExportObj{}, Decisions: []ExportAsk{},
		Totals: map[string]int{"open": 0, "ready": 0, "claimed": 0, "done": 0, "closed": 0}}
	byTask := map[string]kernel.Lease{}
	for _, l := range leases {
		if cur, ok := byTask[l.Task]; !ok || l.State == "claimed" && cur.State != "claimed" {
			byTask[l.Task] = l
		}
	}
	want := map[string]bool{}
	for _, id := range f.Tasks {
		want[id] = true
	}
	counts := map[string][2]int{}
	matched := map[string]int{}
	var all []ExportTask
	for id, t := range st.Tasks {
		et := exportTask(t, byTask)
		et.Named = kernel.StatusName(statuses, t, et.Status == "claimed")
		et.Overdue = (kernel.Overdue(statuses, t, f.Now) + 3599) / 3600
		ex.Totals[et.Status]++
		if t.Objective != "" {
			c := counts[t.Objective]
			c[0]++
			if et.Status == "done" {
				c[1]++
			}
			counts[t.Objective] = c
		}
		if f.Objective != "" && t.Objective != f.Objective || f.Status != "" && et.Status != f.Status || f.Named != "" && !strings.EqualFold(et.Named, f.Named) || len(want) > 0 && !want[id] || f.Since > 0 && movedAt(t) < f.Since || !f.keeps(t) {
			continue
		}
		if f.For != "" && kernel.MayTake(t, f.For) != nil {
			ex.Held++
			continue
		}
		all = append(all, et)
		matched[t.Objective]++
	}
	if f := st.Finished; st.OpenOnly && f != nil {
		// An open-only state left the finished tasks out; count them.
		ex.Totals["done"] += f.Done
		ex.Totals["closed"] += f.Closed
		for obj, n := range f.ByObj {
			c := counts[obj]
			c[0] += n[0]
			c[1] += n[1]
			counts[obj] = c
		}
	}
	rank := map[string]int{"claimed": 0, "ready": 1, "untriaged": 2, "open": 3, "done": 4, "closed": 5}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if rank[a.Status] != rank[b.Status] {
			return rank[a.Status] < rank[b.Status]
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if rank[a.Status] >= rank["done"] && a.moved != b.moved {
			return a.moved > b.moved
		}
		return a.ID < b.ID
	})
	if f.Limit > 0 && len(all) > f.Limit {
		ex.Omitted = len(all) - f.Limit
		all = all[:f.Limit]
	}
	if f.Detail == Summary {
		for i := range all {
			all[i].Sections, all[i].Contested, all[i].Evidence, all[i].Handoffs, all[i].Comments = []ExportSection{}, []kernel.Contest{}, []kernel.Entry{}, []kernel.Entry{}, []kernel.Comment{}
		}
	}
	if all != nil {
		ex.Tasks = all
	}
	ids := make([]string, 0, len(objs))
	for id := range objs {
		if !f.narrows() || matched[id] > 0 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		o, sp := objs[id], st.Spend[id]
		ex.Objectives = append(ex.Objectives, ExportObj{ID: id, Title: o.Title, Intent: o.Intent, Owner: o.Owner, Open: o.Open, Budget: o.Budget, Refs: o.Refs, Target: o.Target, Milestones: o.Milestones, Rank: o.Rank, WIP: o.WIP, Update: UpdateOf(o),
			Spent: sp.Spent, Over: sp.Over, Tasks: counts[id][0], Done: counts[id][1]})
		if f.narrows() {
			ex.Objectives[len(ex.Objectives)-1].Matched = matched[id]
		}
	}
	for _, d := range st.Decisions {
		ex.Decisions = append(ex.Decisions, ExportAsk{Objective: d.Objective, Owner: d.Owner, Kind: d.Kind, Why: d.Why})
	}
	// A verdict that stopped counting while some of the task's work was
	// fenced out is likely work dropped, not work undone: raised, so nobody
	// has to know to read that task's log.
	var fenced []ExportAsk
	var qs []ExportAsk
	for _, t := range st.Tasks {
		if t.Done != nil || t.Closed != nil {
			continue
		}
		if t.NotDone != "" && len(t.Fenced) > 0 {
			fenced = append(fenced, ExportAsk{Objective: t.Objective, Kind: "fenced", Task: t.ID, Key: t.Key,
				Why: fmt.Sprintf("its verdict does not count (%s) and %d of its events were fenced out, listed in its log: tick the done-when again and verify once more", t.NotDone, len(t.Fenced))})
		}
		for _, q := range t.Questions {
			if q.Answer == nil {
				qs = append(qs, ExportAsk{Objective: t.Objective, Kind: "question", Why: q.Text, Task: t.ID, Key: t.Key,
					Q: fmt.Sprintf("Q%d", q.N), To: q.To, By: q.By, At: q.At})
			}
		}
	}
	sort.Slice(qs, func(i, j int) bool {
		if qs[i].At != qs[j].At {
			return qs[i].At > qs[j].At
		}
		return qs[i].Task < qs[j].Task || qs[i].Task == qs[j].Task && qs[i].Q < qs[j].Q
	})
	sort.Slice(fenced, func(i, j int) bool { return fenced[i].Task < fenced[j].Task })
	ex.Decisions = append(append(ex.Decisions, fenced...), qs...)
	return ex
}

func exportTask(t *kernel.Task, leases map[string]kernel.Lease) ExportTask {
	et := ExportTask{moved: movedAt(t), ID: t.ID, Key: t.Key, Objective: t.Objective, FiledBy: t.FiledBy, LastAt: t.LastAt, Source: t.Source,
		Contested: nonNil(t.Contested), Evidence: nonNil(t.Evidence), Handoffs: nonNil(t.Handoffs), Comments: nonNil(t.Comments),
		Done: t.Done, NotDone: t.NotDone, Fields: t.Fields, Lists: t.Lists, Questions: nonNil(t.Questions), Reopened: reopened(t), Closed: t.Closed, ClosedAs: t.ClosedAs, Held: kernel.Hold(t), Sections: []ExportSection{}}
	l, held := leases[t.ID]
	switch {
	case t.Closed != nil:
		et.Status = "closed"
	case t.Done != nil:
		et.Status = "done"
	case held && l.State == "claimed":
		et.Status, et.Holder, et.Expires, et.Doing, et.DoingAt = "claimed", l.Holder, l.Expires, l.Doing, l.DoingAt
	case t.Untriaged:
		et.Status = "untriaged" // in a triage status: no agent takes it, ready or not, until it is sorted
	case held:
		et.Status = "ready"
	default:
		et.Status = "open"
	}
	if held && et.Status != "done" && et.Status != "closed" {
		et.Priority = l.Priority
		if et.Objective == "" {
			et.Objective = l.Objective
		}
	}
	if t.Done != nil {
		et.DoneAt = t.Done.At
	}
	et.Title = TitleOf(t)
	et.Counts = Counts{Sections: len(t.Sections), Contested: len(t.Contested), Evidence: len(t.Evidence), Handoffs: len(t.Handoffs), Comments: len(t.Comments)}
	for _, name := range sectionOrder(t) {
		s := t.Sections[name]
		et.Sections = append(et.Sections, ExportSection{Name: name, Text: s.Current.Text, By: s.Current.By,
			At: s.Current.At, ID: s.Current.ID, Versions: len(s.History) + 1})
	}
	return et
}

// movedAt is the newest thing that happened to a task, the verdict included.
func movedAt(t *kernel.Task) int64 {
	at := t.LastAt
	if t.Done != nil && t.Done.At > at {
		at = t.Done.At
	}
	return at
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// ParseSince reads a since value the way a person says it: a date
// (2026-11-07, UTC midnight), a number of days (14d), or a Go duration
// (36h). It returns unix seconds; "" is 0, no bound.
func ParseSince(s string, now time.Time) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if d, err := time.Parse("2006-01-02", s); err == nil {
		return d.Unix(), nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if days, err := strconv.Atoi(n); err == nil && days >= 0 {
			return now.Add(-time.Duration(days) * 24 * time.Hour).Unix(), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d).Unix(), nil
	}
	return 0, fmt.Errorf("since %q: want a date like 2026-11-07, days like 14d, or a duration like 36h", s)
}

// ExportUpdate is an objective's newest status update: its health (on-track,
// at-risk or off-track), its text, and who wrote it when.
type ExportUpdate struct {
	Health string `json:"health"`
	Text   string `json:"text"`
	By     string `json:"by"`
	At     int64  `json:"at"`
}

// UpdateOf is o's update as the export carries it, nil when it has none.
func UpdateOf(o kernel.Objective) *ExportUpdate {
	if o.Update == nil {
		return nil
	}
	return &ExportUpdate{Health: o.Update.Health, Text: o.Update.Text, By: o.Update.By, At: o.Update.At}
}

// ObjectivePreview is what a draft objective change would do, for a person
// to see before it is committed: each field current against proposed, and
// the tasks and spend already under it. Nothing is written.
func ObjectivePreview(id string, cur kernel.Objective, exists bool, next kernel.Objective, st *kernel.State) string {
	var b strings.Builder
	if exists {
		fmt.Fprintf(&b, "draft: change objective %s (nothing written yet)\n", id)
	} else {
		fmt.Fprintf(&b, "draft: new objective %s (nothing written yet)\n", id)
	}
	field := func(name, was, now string) {
		switch {
		case !exists:
			fmt.Fprintf(&b, "  %s: %s\n", name, now)
		case was == now:
			fmt.Fprintf(&b, "  %s: %s (unchanged)\n", name, now)
		default:
			fmt.Fprintf(&b, "  %s: %s -> %s\n", name, was, now)
		}
	}
	budget := func(n int) string {
		if n == 0 {
			return "no limit"
		}
		return strconv.Itoa(n)
	}
	field("title", strconv.Quote(cur.Title), strconv.Quote(next.Title))
	field("intent", strconv.Quote(cur.Intent), strconv.Quote(next.Intent))
	field("budget", budget(cur.Budget), budget(next.Budget))
	day := func(d string) string {
		if d == "" {
			return "none"
		}
		return d
	}
	field("target", day(cur.Target), day(next.Target))
	field("milestones", MilestonesText(cur.Milestones), MilestonesText(next.Milestones))
	rank := func(n int) string {
		if n == 0 {
			return "unranked"
		}
		return strconv.Itoa(n)
	}
	field("rank", rank(cur.Rank), rank(next.Rank))
	field("wip", budget(cur.WIP), budget(next.WIP))
	update := func(u *kernel.Update) string {
		if u == nil {
			return "none"
		}
		return u.Health + ": " + strconv.Quote(u.Text)
	}
	field("update", update(cur.Update), update(next.Update))
	tasks, done := 0, 0
	for _, t := range st.Tasks {
		if t.Objective == id {
			tasks++
			if t.Done != nil {
				done++
			}
		}
	}
	sp := st.Spend[id]
	fmt.Fprintf(&b, "under it now: %d task(s), %d done; %d spent", tasks, done, sp.Spent)
	if next.Budget > 0 && sp.Spent >= next.Budget {
		fmt.Fprintf(&b, "; at the proposed budget, new filings and patches would be refused")
	}
	b.WriteString("\nshow this to the person; commit it only once they agree\n")
	return b.String()
}

// TitleOf is a task's title: its spec's first line, cut to TitleMax.
func TitleOf(t *kernel.Task) string {
	spec := t.Sections["spec"]
	if spec == nil {
		return ""
	}
	title, _, _ := strings.Cut(strings.TrimSpace(spec.Current.Text), "\n")
	if r := []rune(title); len(r) > TitleMax {
		title = strings.TrimSpace(string(r[:TitleMax-1])) + "…"
	}
	return title
}

// MilestonesText writes milestones as name=date pairs joined by "; ", the
// form the CLI's -milestones flag reads, or "none".
func MilestonesText(ms []kernel.Milestone) string {
	if len(ms) == 0 {
		return "none"
	}
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m.Name + "=" + m.Date
	}
	return strings.Join(parts, "; ")
}

// ParseMilestones reads "name=date; name=date", the date optional, or
// "none" for no milestones.
func ParseMilestones(s string) ([]kernel.Milestone, error) {
	if strings.TrimSpace(s) == "none" {
		return nil, nil
	}
	var out []kernel.Milestone
	for _, part := range strings.Split(s, ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		name, date, _ := strings.Cut(part, "=")
		out = append(out, kernel.Milestone{Name: strings.TrimSpace(name), Date: strings.TrimSpace(date)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("milestones: none given; write name=YYYY-MM-DD; name=YYYY-MM-DD, or none")
	}
	return out, nil
}
