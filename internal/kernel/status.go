package kernel

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// KindStatus moves a task to a named status in an open or active stage.
// Done and closed are never set this way: a task is marked Done through
// Verify and closed through Close, so a name can label the lifecycle but
// never move it past its checks.
const KindStatus = "status"

// Stages a named status maps onto.
const (
	StageOpen = "open" // not started: Backlog, Todo
	// StageTriage is filed but not yet sorted: Linear's Triage. A task in a
	// triage status is not readied, claimed or offered by next until a move
	// takes it to another status (Task.Untriaged).
	StageTriage = "triage"
	StageActive = "active" // being worked or checked: In Progress, In Review, Verify
	StageDone   = "done"   // marked Done
	StageClosed = "closed" // ended without Done; Outcome says which close it records
)

// StatusDef is one named status in a workspace's workflow.
type StatusDef struct {
	Name    string `json:"name"`
	Stage   string `json:"stage"`
	Outcome string `json:"outcome,omitempty"` // closed stage: the close outcome it records
	// On is the status's exits, by event name, as in an XState machine.
	// When any status in a workflow has exits, the workflow is a state
	// machine: a task moves only along an exit of its current status. A
	// status with none is final.
	On map[string]Transition `json:"on,omitempty"`
	// WaitHours is how long a task may sit in this status before it is
	// overdue; 0 falls back to the shortest sla_hours on its exits.
	WaitHours int `json:"wait_hours,omitempty"`
}

// Transition is one exit. Roles, when set, are the roles that may take it;
// Owner, Trigger and SLAHours describe it for people and agents reasoning
// about the workflow, and are not enforced.
type Transition struct {
	Target   string   `json:"target"`
	Roles    []string `json:"roles,omitempty"`
	Owner    string   `json:"owner,omitempty"`     // who takes it, in words: "agent", "verify closer"
	Trigger  string   `json:"trigger,omitempty"`   // what has to happen first
	SLAHours int      `json:"sla_hours,omitempty"` // how long a task may wait for it; 0 is no clock
}

// DefaultStatuses are Linear's default workflow, used by a workspace whose
// policy names none.
var DefaultStatuses = []StatusDef{
	{Name: "Backlog", Stage: StageOpen},
	{Name: "Todo", Stage: StageOpen},
	{Name: "In Progress", Stage: StageActive},
	{Name: "In Review", Stage: StageActive},
	{Name: "Done", Stage: StageDone},
	{Name: "Canceled", Stage: StageClosed, Outcome: "wontdo"},
	{Name: "Duplicate", Stage: StageClosed, Outcome: "duplicate"},
}

// StatusesOf is the workflow a workspace's policy names, or the default.
func StatusesOf(a Auth) []StatusDef {
	if p, ok := a.(*Policy); ok && len(p.Doc.Statuses) > 0 {
		return p.Doc.Statuses
	}
	return DefaultStatuses
}

// WaitLimit is how long a task may sit in d, in hours: d's own wait_hours,
// else the shortest clock on its exits; 0 is no limit.
func WaitLimit(d StatusDef) int {
	if d.WaitHours > 0 {
		return d.WaitHours
	}
	h := 0
	for _, tr := range d.On {
		if tr.SLAHours > 0 && (h == 0 || tr.SLAHours < h) {
			h = tr.SLAHours
		}
	}
	return h
}

// Overdue is how many seconds t has sat in its status past that status's
// wait limit at now; 0 when it is within the limit or there is none.
func Overdue(defs []StatusDef, t *Task, now int64) int64 {
	if t == nil || t.Status == "" || t.StatusAt == 0 || t.Done != nil || t.Closed != nil {
		return 0
	}
	d, ok := FindStatus(defs, t.Status)
	if !ok || WaitLimit(d) == 0 {
		return 0
	}
	return max(0, now-t.StatusAt-int64(WaitLimit(d))*3600)
}

// FindStatus looks a status up by name, ignoring case, as an agent types it.
func FindStatus(defs []StatusDef, name string) (StatusDef, bool) {
	for _, d := range defs {
		if strings.EqualFold(d.Name, strings.TrimSpace(name)) {
			return d, true
		}
	}
	return StatusDef{}, false
}

// StatusNames lists the names, for a refusal that says what would do.
func StatusNames(defs []StatusDef) string {
	out := make([]string, len(defs))
	for i, d := range defs {
		out[i] = d.Name
	}
	return strings.Join(out, ", ")
}

func validateStatuses(defs []StatusDef) error {
	seen := map[string]bool{}
	stages := map[string]bool{}
	for _, d := range defs {
		key := strings.ToLower(d.Name)
		switch {
		case d.Name == "" || strings.TrimSpace(d.Name) != d.Name || len(d.Name) > 32 || strings.ContainsAny(d.Name, "\n\r,="):
			return fmt.Errorf("policy: status name %q is not 1 to 32 characters on one line without , or =", d.Name)
		case seen[key]:
			return fmt.Errorf("policy: status %q named twice", d.Name)
		case d.Stage != StageTriage && d.Stage != StageOpen && d.Stage != StageActive && d.Stage != StageDone && d.Stage != StageClosed:
			return fmt.Errorf("policy: status %q: stage %q is not triage, open, active, done or closed", d.Name, d.Stage)
		case d.Stage == StageClosed && CloseOutcomes[d.Outcome] == "":
			return fmt.Errorf("policy: closed status %q needs an outcome: duplicate, wontdo, obsolete or done-elsewhere", d.Name)
		case d.Stage != StageClosed && d.Outcome != "":
			return fmt.Errorf("policy: status %q: only a closed status records an outcome", d.Name)
		}
		seen[key], stages[d.Stage] = true, true
	}
	if len(defs) > 0 && !(stages[StageOpen] && stages[StageDone]) {
		return fmt.Errorf("policy: a workflow needs at least one open and one done status")
	}
	for _, d := range defs {
		if d.WaitHours < 0 {
			return fmt.Errorf("policy: status %q has a negative wait limit", d.Name)
		}
		for ev, tr := range d.On {
			if !eventRe.MatchString(ev) {
				return fmt.Errorf("policy: status %q: event name %q is not UPPER_SNAKE_CASE", d.Name, ev)
			}
			if !seen[strings.ToLower(tr.Target)] {
				return fmt.Errorf("policy: status %q: %s targets %q, which is not a status", d.Name, ev, tr.Target)
			}
			if tr.SLAHours < 0 {
				return fmt.Errorf("policy: status %q: %s has a negative SLA", d.Name, ev)
			}
			for _, r := range tr.Roles {
				if !knownRoles[r] && r != RolePersonal {
					return fmt.Errorf("policy: status %q: %s names unknown role %q", d.Name, ev, r)
				}
			}
		}
	}
	return nil
}

var eventRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,39}$`)

// IsMachine reports whether a workflow constrains moves: whether any of its
// statuses lists exits.
func IsMachine(defs []StatusDef) bool {
	for _, d := range defs {
		if len(d.On) > 0 {
			return true
		}
	}
	return false
}

// CurrentStatus is where a task stands for the machine: the last status
// set, else the workflow's first status that is not triage, its initial
// state. A task is untriaged only when a move put it there.
func CurrentStatus(defs []StatusDef, t *Task) string {
	if t.Status != "" {
		return t.Status
	}
	for _, d := range defs {
		if d.Stage != StageTriage {
			return d.Name
		}
	}
	return ""
}

// CheckMove refuses a move the workflow's machine does not allow: no exit
// of from leads to a status that ok accepts, or none that can (holding a
// role) may take. A workflow that is not a machine allows every move. The
// refusal lists the exits from from, so an agent learns the workflow by
// asking it.
func CheckMove(defs []StatusDef, from string, ok func(StatusDef) bool, can func(role string) bool) error {
	if !IsMachine(defs) {
		return nil
	}
	cur, found := FindStatus(defs, from)
	if !found {
		return fmt.Errorf("current status %q is not in the workflow", from)
	}
	evs := make([]string, 0, len(cur.On))
	for ev := range cur.On {
		evs = append(evs, ev)
	}
	sort.Strings(evs)
	var exits, barred []string
	for _, ev := range evs {
		tr := cur.On[ev]
		exits = append(exits, ev+" → "+tr.Target)
		to, _ := FindStatus(defs, tr.Target)
		if !ok(to) {
			continue
		}
		if len(tr.Roles) == 0 {
			return nil
		}
		for _, r := range tr.Roles {
			if can(r) {
				return nil
			}
		}
		barred = append(barred, fmt.Sprintf("%s needs one of %s", ev, strings.Join(tr.Roles, ", ")))
	}
	if len(barred) > 0 {
		return fmt.Errorf("from %s: %s", cur.Name, strings.Join(barred, "; "))
	}
	if len(exits) == 0 {
		return fmt.Errorf("%s is final: no move leaves it", cur.Name)
	}
	return fmt.Errorf("no move from %s leads there; from %s: %s", cur.Name, cur.Name, strings.Join(exits, ", "))
}

// Named and InStage pick the target statuses a move may reach.
func Named(name string) func(StatusDef) bool {
	return func(d StatusDef) bool { return strings.EqualFold(d.Name, name) }
}

func InStage(stage, outcome string) func(StatusDef) bool {
	return func(d StatusDef) bool { return d.Stage == stage && (outcome == "" || d.Outcome == outcome) }
}

// canFor answers role questions for one agent at one time; nil auth allows.
func canFor(a Auth, agent string, at int64) func(string) bool {
	return func(role string) bool { return a == nil || a.Can(agent, role, at) }
}

// CheckStatus refuses a status event whose name the workspace does not
// have, or whose stage only Verify or Close may reach. It runs when a move
// is written; the fold records what was written.
func CheckStatus(defs []StatusDef, name string) (StatusDef, error) {
	d, ok := FindStatus(defs, name)
	switch {
	case !ok:
		return d, fmt.Errorf("no status %q in this workspace: %s", name, StatusNames(defs))
	case d.Stage == StageDone:
		return d, fmt.Errorf("%s is marked through verify, which checks the Done-when", d.Name)
	case d.Stage == StageClosed:
		return d, fmt.Errorf("%s is reached through close, with a reason", d.Name)
	}
	return d, nil
}

// StatusName is the named status a task shows: Done's or the close
// outcome's name once the task has ended (done-elsewhere with no status of
// its own reads as Done), else the last status set, else
// the workflow's first status for where it stands (claimed reads as the
// first active one).
func StatusName(defs []StatusDef, t *Task, claimed bool) string {
	first := func(stage, outcome string) string {
		for _, d := range defs {
			if d.Stage == stage && (outcome == "" || d.Outcome == outcome) {
				return d.Name
			}
		}
		return ""
	}
	switch {
	case t.Closed != nil:
		if n := first(StageClosed, t.ClosedAs); n != "" {
			return n
		}
		if t.ClosedAs == "done-elsewhere" {
			// The work was done, outside tafereel: with no status recording
			// that, it reads as Done rather than as a cancellation.
			if n := first(StageDone, ""); n != "" {
				return n
			}
		}
		return first(StageClosed, "")
	case t.Done != nil:
		return first(StageDone, "")
	case t.Status != "":
		// A done or closed name on a task that has not ended (a hand-written
		// event, or a workflow renamed since) shows where it really stands.
		if d, ok := FindStatus(defs, t.Status); ok && d.Stage != StageDone && d.Stage != StageClosed {
			return d.Name
		}
	}
	if claimed {
		if n := first(StageActive, ""); n != "" {
			return n
		}
	}
	return first(StageOpen, "")
}

// CheckClose refuses a close the machine does not allow: when a closed
// status records the outcome, the task must have an exit to one. Closes no
// status names (a derived task's gap closing, a TTL expiring) are
// housekeeping and pass.
func CheckClose(defs []StatusDef, t *Task, outcome string, can func(string) bool) error {
	named := false
	for _, d := range defs {
		named = named || InStage(StageClosed, outcome)(d)
	}
	if !named {
		return nil
	}
	return CheckMove(defs, CurrentStatus(defs, t), InStage(StageClosed, outcome), can)
}

// CheckDone refuses Done the machine does not allow: no exit of the task's
// current status leads to a done status that the agent may take.
func CheckDone(defs []StatusDef, t *Task, can func(string) bool) error {
	return CheckMove(defs, CurrentStatus(defs, t), InStage(StageDone, ""), can)
}

// PathTo is the shortest walk along the machine's exits from from to to,
// through open and active statuses only, taking exits that can (holding a
// role) may: the statuses passed through, to last, or nil when there is
// none. Exits are tried by event name, so the walk is the same for every
// reader. In a workflow that is not a machine the walk is the one step.
func PathTo(defs []StatusDef, from, to string, can func(role string) bool) []string {
	target, ok := FindStatus(defs, to)
	if !ok {
		return nil
	}
	if !IsMachine(defs) {
		return []string{target.Name}
	}
	start, ok := FindStatus(defs, from)
	if !ok {
		return nil
	}
	prev := map[string]string{start.Name: ""}
	queue := []string{start.Name}
	for len(queue) > 0 {
		cur, _ := FindStatus(defs, queue[0])
		queue = queue[1:]
		evs := make([]string, 0, len(cur.On))
		for ev := range cur.On {
			evs = append(evs, ev)
		}
		sort.Strings(evs)
		for _, ev := range evs {
			tr := cur.On[ev]
			next, ok := FindStatus(defs, tr.Target)
			if _, seen := prev[next.Name]; !ok || seen || next.Stage != StageTriage && next.Stage != StageOpen && next.Stage != StageActive {
				continue
			}
			if !mayTake(tr, can) {
				continue
			}
			prev[next.Name] = cur.Name
			if next.Name == target.Name {
				var path []string
				for n := next.Name; n != start.Name; n = prev[n] {
					path = append([]string{n}, path...)
				}
				return path
			}
			queue = append(queue, next.Name)
		}
	}
	return nil
}

func mayTake(tr Transition, can func(string) bool) bool {
	if len(tr.Roles) == 0 {
		return true
	}
	for _, r := range tr.Roles {
		if can(r) {
			return true
		}
	}
	return false
}
