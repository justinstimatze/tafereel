package linear

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Fill is what an import needs to give tasks their fields and status.
type Fill struct {
	// Who finds the member or agent in the workspace's policy that a
	// Linear user is, by email then name, through their aliases
	// (kernel.PolicyDoc.ByAlias); "" leaves the field unset, counted. Nil
	// finds no one.
	Who func(names ...string) string
	// Directory is the workspace's directory: an assignee Who does not
	// find is found here by Linear user id, so an assignee a push wrote
	// reads back as the same entry. Nil finds no one.
	Directory *kernel.Directory
	// Statuses is the workspace's workflow.
	Statuses []kernel.StatusDef
	// Can answers whether the importer holds a role, for exits that name
	// roles; nil holds every role.
	Can func(role string) bool
	// Pushed is the section versions pushes wrote into descriptions
	// (LoadPushed): what Linear holds for a section, when newer than what
	// the import last read.
	Pushed map[string]string
	// Imported is, by objective id, what the import last set on each date
	// field (kernel.Repo.ObjectiveFrom): a date still equal to it was never
	// edited in tafereel, so Linear's change to it is taken.
	Imported map[string]Imported
	// Routes files the issues a Linear user created, by user id, into an
	// objective of the workspace's own, ahead of their project's. A task
	// the import filed into the project's objective, or into none, moves
	// there; one a planner moved elsewhere stays.
	Routes map[string]string
}

// who is the policy name for a Linear user, or "".
func (f Fill) who(r *Ref) string {
	if r == nil || f.Who == nil {
		return ""
	}
	return f.Who(r.Email, r.Name)
}

// listed is the directory entry whose Linear user r is, or "".
func (f Fill) listed(r *Ref) string {
	if r == nil || r.ID == "" || f.Directory == nil {
		return ""
	}
	for _, e := range f.Directory.Entries {
		if e.LinearID == r.ID {
			return e.ID
		}
	}
	return ""
}

var priorityNames = [...]string{"", "urgent", "high", "medium", "low"}

// issueFields is what an issue says of each field tafereel models, and the
// fields it has that cannot be carried, by why.
func (f Fill) issueFields(is Issue) (set map[string]string, add map[string][]string, missed []string) {
	set, add = map[string]string{}, map[string][]string{}
	if p := int(is.Priority); p >= 1 && p <= 4 {
		set["priority"] = priorityNames[p]
	}
	if is.Assignee != nil {
		if v := f.who(is.Assignee); v != "" {
			set["assignee"] = v
		} else if v := f.listed(is.Assignee); v != "" {
			set["assignee"] = v
		} else {
			set["assignee"] = kernel.Outsider // still held: no agent may take it
			missed = append(missed, "assignee (no member with that alias)")
		}
	}
	if is.Delegate != nil {
		if v := f.who(is.Delegate); v != "" {
			set["delegate"] = v
		} else if a := set["assignee"]; a != "" && a != kernel.Outsider {
			// A tracker's agent app working for someone the workspace knows:
			// left unset, so that person's own agents may take the ticket.
			missed = append(missed, "delegate (no agent with that alias; the assignee's agents may take it)")
		} else {
			set["delegate"] = kernel.Outsider
			missed = append(missed, "delegate (no agent with that alias)")
		}
	}
	if is.Cycle != nil && is.Cycle.Number > 0 {
		set["cycle"] = strconv.Itoa(is.Cycle.Number)
	}
	if is.Parent != nil && kernel.ValidKey(is.Parent.Identifier) {
		set["parent"] = is.Parent.Identifier
	}
	if is.DueDate != "" {
		set["due"] = is.DueDate
	}
	if is.Milestone != nil && is.Milestone.Name != "" {
		set["milestone"] = is.Milestone.Name
	}
	if e := is.Estimate; e != nil && *e > 0 {
		if *e == math.Trunc(*e) && *e < 10000 {
			set["estimate"] = strconv.Itoa(int(*e))
		} else {
			missed = append(missed, "estimate (not a whole number)")
		}
	}
	for name, v := range set {
		if kernel.ValidField(name, v) != nil {
			delete(set, name)
			missed = append(missed, name+" (not a value tafereel takes)")
		}
	}
	if names := labelNames(is); len(names) > 0 {
		for _, n := range names {
			if kernel.ValidField("labels", n) == nil {
				add["labels"] = append(add["labels"], n)
			} else {
				missed = append(missed, "labels (not a value tafereel takes)")
			}
		}
	}
	for _, r := range is.Relations.Nodes {
		if r.RelatedIssue == nil || !kernel.ValidKey(r.RelatedIssue.Identifier) {
			continue
		}
		list := map[string]string{"related": "related", "duplicate": "related", "blocks": "blocks"}[r.Type]
		if list == "" {
			missed = append(missed, "relation "+r.Type)
			continue
		}
		add[list] = append(add[list], r.RelatedIssue.Identifier)
	}
	for k, vs := range add {
		sort.Strings(vs)
		add[k] = compact(vs)
	}
	return set, add, missed
}

func compact(vs []string) []string {
	out := vs[:0]
	for i, v := range vs {
		if i == 0 || v != vs[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// fieldsEvent fills the fields t lacks from what the issue says: a field
// already set in tafereel, by anyone, is left alone, and a list only gains
// members. An import therefore fills the gaps once and then writes nothing,
// and never undoes a change made in tafereel. The one value it replaces is
// kernel.Outsider, once the person it stood for has been invited. It is nil
// when nothing is missing.
func fieldsEvent(t *kernel.Task, id string, set map[string]string, add map[string][]string) *kernel.Event {
	e := kernel.Event{V: 1, Kind: kernel.KindFields, Task: id, Set: map[string]string{}, Add: map[string][]string{}}
	for k, v := range set {
		switch {
		case t == nil || t.Fields[k] == "":
			e.Set[k] = v
		case t.Fields[k] == kernel.Outsider && v != kernel.Outsider:
			e.Set[k], e.TakeOver = v, true
		}
	}
	for k, vs := range add {
		for _, v := range vs {
			if t == nil || !contains(t.Lists[k], v) {
				e.Add[k] = append(e.Add[k], v)
			}
		}
	}
	if len(e.Set) == 0 && len(e.Add) == 0 {
		return nil
	}
	if len(e.Set) == 0 {
		e.Set = nil
	}
	if len(e.Add) == 0 {
		e.Add = nil
	}
	return &e
}

// linearStatus is the workflow status is's state stands for: the one of
// the same name, except that Linear's triage state, of which a team has one
// and may rename, is the workflow's triage status whatever it is called.
func (f Fill) linearStatus(is Issue) (kernel.StatusDef, bool) {
	if is.State.Type == "triage" {
		for _, d := range f.Statuses {
			if d.Stage == kernel.StageTriage {
				return d, true
			}
		}
	}
	return kernel.FindStatus(f.Statuses, is.State.Name)
}

// retriaged says is entered its state after at, by its state history; an
// issue without one is never taken as sent back.
func retriaged(is Issue, at int64) bool {
	n := is.StateHistory.Nodes
	return len(n) > 0 && n[len(n)-1].StartedAt != "" && parse(n[len(n)-1].StartedAt).Unix() > at
}

func contains(vs []string, v string) bool {
	for _, x := range vs {
		if x == v {
			return true
		}
	}
	return false
}

// statusEvents move a task that has no status yet to the one the issue
// has in Linear, when the workspace's workflow has a status by that name in
// an open or active stage. Under a state machine the task walks there along
// the exits, one status event a step, as it would have in Linear; a status
// no walk reaches is not carried. Done and closed come from verify and
// close, never from here. missed names the state when it is not carried.
func (f Fill) statusEvents(t *kernel.Task, id string, is Issue) (es []kernel.Event, missed string) {
	if t != nil && (t.Done != nil || t.Closed != nil) {
		return nil, ""
	}
	d, ok := f.linearStatus(is)
	// tafereel owns a task's status once it has one, except while the task
	// waits in triage: sorting it is Linear's, so a move out follows Linear.
	// A sorted task Linear sends back to triage after tafereel's last move
	// waits there again; a move tafereel made later, not yet pushed, stands.
	// An issue still in the state it was created in (Linear's default for a
	// new issue, for a task tafereel filed) was sent back by nobody.
	if t != nil && t.Status != "" && !t.Untriaged && !(ok && d.Stage == kernel.StageTriage && retriaged(is, t.StatusAt) && !createdState(is)) {
		return nil, ""
	}
	switch {
	case !ok:
		return nil, "status " + strings.TrimSpace(is.State.Name) + " (not in the workflow)"
	case d.Stage != kernel.StageTriage && d.Stage != kernel.StageOpen && d.Stage != kernel.StageActive:
		return nil, ""
	}
	from := kernel.CurrentStatus(f.Statuses, &kernel.Task{})
	if t != nil {
		from = kernel.CurrentStatus(f.Statuses, t)
	}
	if strings.EqualFold(from, d.Name) {
		return nil, ""
	}
	can := f.Can
	if can == nil {
		can = func(string) bool { return true }
	}
	path := kernel.PathTo(f.Statuses, from, d.Name, can)
	if path == nil {
		return nil, "status " + d.Name + " (no walk to it from " + from + ")"
	}
	for _, n := range path {
		es = append(es, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: id, Status: n})
	}
	return es, ""
}

// ReadBackup reads issues from a JSON-lines export of Linear, one issue per
// line, in the shape the API returns except that comments and labels may
// be plain lists. Nothing is fetched. Issues come back sorted by id, with
// comments oldest first, as Issues returns them.
func ReadBackup(path string) ([]Issue, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var out []Issue
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var b struct {
			Issue
			Comments json.RawMessage `json:"comments"`
		}
		if err := json.Unmarshal([]byte(line), &b); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		is := b.Issue
		if len(b.Comments) > 0 && b.Comments[0] == '[' {
			err = json.Unmarshal(b.Comments, &is.Comments)
		} else if len(b.Comments) > 0 && string(b.Comments) != "null" {
			var p page[Comment]
			err = json.Unmarshal(b.Comments, &p)
			is.Comments = p.Nodes
		}
		if err != nil {
			return nil, fmt.Errorf("%s:%d: comments: %w", path, n, err)
		}
		if is.ID == "" {
			return nil, fmt.Errorf("%s:%d: an issue with no id", path, n)
		}
		sort.SliceStable(is.Comments, func(i, j int) bool { return is.Comments[i].CreatedAt < is.Comments[j].CreatedAt })
		out = append(out, is)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Imported is what the import last set on an objective's date fields, and
// which of them it ever set.
type Imported struct {
	Last kernel.Objective
	Set  map[string]bool
}
