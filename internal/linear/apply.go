package linear

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/justinstimatze/tafereel/internal/gate"
	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Options: the team, whether to start over, and whether to write.
type Options struct {
	Team   string // a team key such as ENG; "" for every team the key can read
	Full   bool   // ignore the cursor and read every issue
	DryRun bool   // work out the writes and report them; write nothing

	// Finished says what happens to an issue that is already over in
	// Linear (completed, canceled, duplicate) and has no task yet:
	// FinishedOpen (the zero value) files it like any other, so a completed
	// one waits open on a verifier; FinishedReference files it and closes
	// it, a completed one as done-elsewhere, so a team's history can be
	// read without becoming open work; FinishedSkip leaves it out. An issue
	// already imported is always followed: completing it in Linear adds the
	// evidence for a verifier, whatever this says.
	Finished string

	// HandsOff are labels that mark an issue people-only, as linear-strict's
	// no-agents does: such an issue is never filed, only counted. One
	// labelled after its import is followed like any other, so its task
	// carries the label and no agent may claim it (kernel.MayTake).
	HandsOff []string

	// Queue names the Linear states (by name, any case) whose issues are
	// live work: after the import, each such task that is open, has a
	// done-when and is neither queued nor claimed is made ready, at its
	// Linear priority (urgent 4, high 3, medium 2, low 1, none 0), so
	// agents get it from next. By name, because a team's started states
	// also hold work waiting on review.
	Queue []string

	// QueueLabel, when set, also requires that label (any case) for the
	// import to queue an issue: one way a fleet marks what agents may take.
	// Its absence withdraws nothing: the queue is tafereel's, and a planner
	// readies and withdraws there too.
	QueueLabel string

	// QueueRoutes lets a filer say who takes its issues. For a Linear user
	// listed here (by user id), the issues it created are queued only by
	// their route line, "Route: <name> · priority <n>", and only when the
	// line names the route given here; their Linear state and the Queue
	// states do not count. The line is read on no one else's issues, since
	// anyone can type it. Its priority is tafereel's (higher first); with
	// none, the issue's Linear priority stands. A done-when section is
	// still needed. An issue that is finished, or whose line comes to name
	// another route, loses a ready the import gave it.
	QueueRoutes map[string]string

	// Routes files a Linear user's issues into an objective (Fill.Routes).
	Routes map[string]string

	// From reads issues from a JSON-lines backup of Linear instead of the
	// API: nothing is fetched, and the cursor is neither read nor moved.
	From string

	// Objectives signs the objectives Linear projects become: a person, or
	// their personal agent. The importer cannot, since an agent with task
	// roles is never personal. Nil, projects are listed as Waiting instead.
	Objectives *kernel.Signer
}

// Report is what an import did, or under DryRun would do.
type Report struct {
	Fetched    int            `json:"fetched"`   // issues read from Linear
	Skipped    int            `json:"skipped"`   // finished issues left out under FinishedSkip
	HandsOff   int            `json:"hands_off"` // issues left alone for a hands-off label
	Queued     []string       `json:"queued"`    // tasks made ready because Linear has them in a Queue state
	Withdrawn  []string       `json:"withdrawn"` // queued tasks no one holds that Linear moved out of every Queue state
	Requests   int            `json:"requests"`  // calls to Linear
	Objectives []string       `json:"objectives"`
	Waiting    []string       `json:"waiting"` // projects whose objective needs a person's signer
	Filed      []string       `json:"filed"`
	Retargeted []string       `json:"retargeted"`
	Patched    int            `json:"patched"`
	Fields     int            `json:"fields"`   // tasks given fields they lacked
	Statuses   int            `json:"statuses"` // tasks given the status Linear has them in
	Evidence   int            `json:"evidence"`
	Closed     []string       `json:"closed"`
	Omitted    map[string]int `json:"omitted"` // Linear fields not modelled: how many issues had each
	Cursor     string         `json:"cursor"`  // where the next import starts
	DryRun     bool           `json:"dry_run,omitempty"`
}

// Import reads Linear, then writes through g as s. Everything is fetched
// before anything is written, so a fetch that stops short (a failed page, a
// rate limit) writes nothing and leaves the cursor where it was. The cursor
// moves only after every write has landed. Running again after a write
// failed is safe, since the plan skips what is already there.
func Import(ctx context.Context, c *Client, g gate.Gate, s kernel.Signer, o Options, now int64) (Report, error) {
	since := ""
	if !o.Full && o.From == "" {
		var err error
		if since, err = LoadCursor(g.Repo, o.Team); err != nil {
			return Report{}, err
		}
	}
	var issues []Issue
	var err error
	requests := 0
	if o.From != "" {
		issues, err = ReadBackup(o.From)
		if err == nil && o.Team != "" {
			var keep []Issue
			for _, is := range issues {
				if is.Team.Key == o.Team {
					keep = append(keep, is)
				}
			}
			issues = keep
		}
	} else {
		issues, err = c.Issues(ctx, o.Team, since)
		if err == nil {
			issues, err = readWaiting(ctx, c, g.Repo, o.Team, issues)
		}
		requests = c.Requests
	}
	rep := Report{Fetched: len(issues), Requests: requests, Cursor: since, DryRun: o.DryRun,
		Objectives: []string{}, Waiting: []string{}, Filed: []string{}, Retargeted: []string{}, Closed: []string{}, Queued: []string{}, Withdrawn: []string{}, Omitted: map[string]int{}}
	if err != nil {
		return rep, err
	}
	st, err := g.Read()
	if err != nil {
		return rep, err
	}
	objs, err := g.Repo.Objectives(g.Auth)
	if err != nil {
		return rep, err
	}
	task := Resolver(st)
	if len(o.HandsOff) > 0 {
		var keep []Issue
		for _, is := range issues {
			if st.Tasks[task(is.ID)] == nil && slices.ContainsFunc(labelNames(is), func(n string) bool { return slices.Contains(o.HandsOff, n) }) {
				rep.HandsOff++
				continue
			}
			keep = append(keep, is)
		}
		issues = keep
	}
	var history []Issue // finished issues with no task yet
	switch o.Finished {
	case FinishedOpen, "open", FinishedReference, FinishedSkip:
	default:
		return rep, fmt.Errorf("linear: -finished %q is not one of open, reference, skip", o.Finished)
	}
	if o.Finished == FinishedReference || o.Finished == FinishedSkip {
		var keep []Issue
		for _, is := range issues {
			if Finished(is) && st.Tasks[task(is.ID)] == nil {
				if o.Finished == FinishedSkip {
					rep.Skipped++
					continue
				}
				history = append(history, is)
			}
			keep = append(keep, is)
		}
		issues = keep
	}
	fill := Fill{Statuses: kernel.StatusesOf(g.Auth), Can: func(r string) bool { return g.Auth == nil || g.Auth.Can(s.Agent, r, now) }, Routes: o.Routes}
	if fill.Pushed, err = LoadPushed(g.Repo); err != nil {
		return rep, err
	}
	if pol, ok := g.Auth.(*kernel.Policy); ok {
		fill.Who = pol.Doc.ByAlias
	}
	if fill.Directory, err = g.Repo.ReadDirectory(g.Auth); err != nil {
		return rep, err
	}
	fill.Imported = map[string]Imported{}
	for _, is := range issues {
		if is.Project == nil {
			continue
		}
		id := ObjectiveID(is.Project.ID)
		if _, done := fill.Imported[id]; done || objs[id].Refs["linear"] != is.Project.ID {
			continue
		}
		last, set, err := g.Repo.ObjectiveFrom(id, "linear", g.Auth)
		if err != nil {
			return rep, err
		}
		fill.Imported[id] = Imported{Last: last, Set: set}
	}
	p := MakePlan(st, objs, issues, s.Agent, o.Objectives != nil, fill)
	for _, is := range history {
		if is.State.Type == "completed" {
			p.Closes = append(p.Closes, Close{Task: task(is.ID), Outcome: "done-elsewhere",
				Why: fmt.Sprintf("Completed in Linear (%s) before it was imported; kept for reference. Linear's word is evidence, not a verifier's pass.", is.Identifier)})
		}
	}
	rep.Omitted = p.Omitted
	for _, ow := range p.Objectives {
		rep.Objectives = append(rep.Objectives, ow.ID)
	}
	if o.Objectives == nil {
		rep.Waiting = MakePlan(st, objs, issues, s.Agent, true, fill).objectiveIDs()
	}
	for _, rt := range p.Retargets {
		rep.Retargeted = append(rep.Retargeted, rt.Task)
	}
	for _, e := range p.Events {
		switch e.Kind {
		case kernel.KindFile:
			rep.Filed = append(rep.Filed, e.Task)
		case kernel.KindPatch:
			rep.Patched++
		case kernel.KindEvidence:
			rep.Evidence++
		case kernel.KindFields:
			rep.Fields++
		case kernel.KindStatus:
			rep.Statuses++
		}
	}
	for _, cl := range p.Closes {
		rep.Closed = append(rep.Closed, cl.Task)
	}
	if o.DryRun {
		return rep, nil
	}
	for _, ow := range p.Objectives {
		if _, err := g.Repo.WriteObjectiveFrom(*o.Objectives, ow.ID, ow.Objective, g.Auth, now, "linear", ow.Set); err != nil {
			return rep, fmt.Errorf("objective %s for a Linear project: %w", ow.ID, err)
		}
	}
	if err := writeBatches(g, s, p.Events, now); err != nil {
		return rep, err
	}
	for _, rt := range p.Retargets {
		if err := g.Repo.Retarget(s, rt.Task, rt.Objective, g.Auth, now); err != nil {
			return rep, fmt.Errorf("retarget %s: %w", rt.Task, err)
		}
	}
	// A queued task is closed alone, which also releases its ready ref; the
	// rest are close events written in batches.
	queued, err := g.Repo.Queued()
	if err != nil {
		return rep, err
	}
	var closes []kernel.Event
	for _, cl := range p.Closes {
		if queued[cl.Task] {
			if err := g.Repo.Close(s, cl.Task, cl.Outcome, cl.Why, g.Auth, now); err != nil {
				return rep, fmt.Errorf("close %s: %w", cl.Task, err)
			}
			continue
		}
		closes = append(closes, kernel.Event{V: 1, Kind: kernel.KindClose, Task: cl.Task, Outcome: cl.Outcome, Text: cl.Why})
	}
	if err := writeBatches(g, s, closes, now); err != nil {
		return rep, err
	}
	if err := queue(g, s, issues, o.Queue, o.QueueLabel, o.QueueRoutes, &rep, now); err != nil {
		return rep, err
	}
	if o.From != "" {
		return rep, nil // a backup says nothing about what Linear holds now
	}
	rep.Cursor = newest(issues, since, c.Through)
	if rep.Cursor != since {
		if err := SaveCursor(g.Repo, o.Team, rep.Cursor); err != nil {
			return rep, err
		}
	}
	return rep, forgetWaiting(g.Repo, o.Team, issues)
}

// readWaiting adds to issues those a push of team left waiting and the
// scan did not bring, fetched by id.
func readWaiting(ctx context.Context, c *Client, r kernel.Repo, team string, issues []Issue) ([]Issue, error) {
	m, err := loadCursors(r)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, is := range issues {
		have[is.ID] = true
	}
	var ids []string
	for k := range m {
		if id, ok := strings.CutPrefix(k, waitingKey(team, "")); ok && !have[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return issues, nil
	}
	slices.Sort(ids)
	got, err := c.IssuesByID(ctx, team, ids)
	return append(issues, got...), err
}

// forgetWaiting drops the waiting mark of every issue the import read.
func forgetWaiting(r kernel.Repo, team string, issues []Issue) error {
	m, err := loadCursors(r)
	if err != nil {
		return err
	}
	n := len(m)
	for _, is := range issues {
		delete(m, waitingKey(team, is.ID))
	}
	if len(m) == n {
		return nil
	}
	return saveCursors(r, m)
}

// inFlight says Linear has the issue started and delegated to an agent of
// the workspace: work that agent was doing in Linear before it moved.
func inFlight(is Issue, t *kernel.Task) bool {
	d := ""
	if t != nil {
		d = t.Fields["delegate"]
	}
	return is.State.Type == "started" && d != "" && d != kernel.Outsider
}

// queue makes ready each imported task Linear has in one of states (and,
// with a label, carrying it), or started and delegated to an agent, unless
// it has ended, lacks a done-when, or is already queued or claimed, and
// withdraws a ready it gave whose issue Linear has in none of the states.
func queue(g gate.Gate, s kernel.Signer, issues []Issue, states []string, label string, routes map[string]string, rep *Report, now int64) error {
	if len(states) == 0 && len(routes) == 0 {
		return nil
	}
	st, err := g.Read()
	if err != nil {
		return err
	}
	by, err := g.Repo.QueuedBy()
	if err != nil {
		return err
	}
	queued := map[string]bool{}
	for id := range by {
		queued[id] = true
	}
	claimed, _, err := g.Repo.Tips(kernel.ClaimPrefix)
	if err != nil {
		return err
	}
	var todo []kernel.Lease
	var gone []string
	task := Resolver(st)
	for _, is := range issues {
		id := task(is.ID)
		t := st.Tasks[id]
		live := slices.ContainsFunc(states, func(n string) bool { return strings.EqualFold(strings.TrimSpace(n), strings.TrimSpace(is.State.Name)) })
		want, routed := "", false
		if is.Creator != nil {
			want, routed = routes[is.Creator.ID]
		}
		name, fixed := RouteLine(is.Description)
		finished := is.State.Type == "completed" || is.State.Type == "canceled" || is.State.Type == "duplicate"
		if inFlight(is, t) {
			// Started in Linear and delegated to one of our agents: its
			// own work, queued so that agent (and only it, kernel.MayTake)
			// takes it back.
		} else if routed {
			// The filer's route line decides, not the Linear state.
			if finished || !strings.EqualFold(name, want) {
				if queued[id] && by[id] == s.Agent {
					gone = append(gone, id)
				}
				continue
			}
		} else if !live {
			// Out of live work: withdraw a ready the import gave. A ready
			// someone gave in tafereel stands, since an import reads every
			// issue anything touched, not only one that moved; a closed
			// issue ends its task, which drops the ready anyway. A claimed
			// task has no ready marker.
			if queued[id] && by[id] == s.Agent {
				gone = append(gone, id)
			}
			continue
		} else if label != "" && !handsOff(is, []string{label}) {
			continue // unmarked: not queued from here, and a ready a planner gave it in tafereel stands
		}
		if t == nil || queued[id] || claimed[kernel.ClaimPrefix+id] != "" || kernel.CheckReady(st, id) != nil {
			continue
		}
		prio := 0
		if p := int(is.Priority); p >= 1 && p <= 4 {
			prio = 5 - p
		}
		if routed && fixed >= 0 {
			prio = fixed
		}
		todo = append(todo, kernel.Lease{Task: id, Objective: t.Objective, Priority: prio})
	}
	for len(gone) > 0 {
		b := gone[:min(BatchSize, len(gone))]
		gone = gone[len(b):]
		if err := g.Repo.UnreadyAll(g.Auth, s, b, now); err != nil {
			return fmt.Errorf("withdraw: %w (import again to withdraw the rest)", err)
		}
		rep.Withdrawn = append(rep.Withdrawn, b...)
	}
	// BatchSize tasks to a transaction, so against a remote a batch is one
	// push. A batch that lost a race (a task claimed meanwhile) fails whole;
	// the next import queues the rest, since a claimed task is skipped.
	for len(todo) > 0 {
		b := todo[:min(BatchSize, len(todo))]
		todo = todo[len(b):]
		if err := g.ReadyAll(s, b, now); err != nil {
			return fmt.Errorf("queue: %w (import again to queue the rest)", err)
		}
		for _, l := range b {
			rep.Queued = append(rep.Queued, l.Task)
		}
	}
	return nil
}

// BatchSize is how many events one lane write carries.
var BatchSize = 500

// writeBatches writes events through the gate BatchSize at a time, each
// batch checked and written whole or not at all.
func writeBatches(g gate.Gate, s kernel.Signer, events []kernel.Event, now int64) error {
	for len(events) > 0 {
		n := min(BatchSize, len(events))
		if _, _, err := g.AppendBatch(s, events[:n], now); err != nil {
			return err
		}
		events = events[n:]
	}
	return nil
}

// The cursor is per clone, in <gitdir>/tafereel/linear-cursor: for each team
// key ("" for all teams), the newest updatedAt an import has fully written.
// The next import asks for issues updated at or after it; re-reading the
// newest one again is harmless, because the plan writes nothing for it.

func cursorPath(r kernel.Repo) (string, error) {
	dir, err := r.GitDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tafereel", "linear-cursor"), nil
}

func loadCursors(r kernel.Repo) (map[string]string, error) {
	p, err := cursorPath(r)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("linear cursor %s: %w; delete it, or pass -full", p, err)
	}
	return m, nil
}

// LoadCursor is where the next import of team starts: "" for the beginning.
func LoadCursor(r kernel.Repo, team string) (string, error) {
	m, err := loadCursors(r)
	return m[team], err
}

// SaveCursor records that every issue of team updated before at is in.
func SaveCursor(r kernel.Repo, team, at string) error {
	m, err := loadCursors(r)
	if err != nil {
		return err
	}
	m[team] = at
	return saveCursors(r, m)
}

func saveCursors(r kernel.Repo, m map[string]string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	p, _ := cursorPath(r)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// What Options.Finished may say.
const (
	FinishedOpen      = ""
	FinishedReference = "reference"
	FinishedSkip      = "skip"
)

// Finished reports an issue Linear counts as over: completed, canceled or
// a duplicate.
func Finished(is Issue) bool {
	switch is.State.Type {
	case "completed", "canceled", "duplicate":
		return true
	}
	return false
}

func (p Plan) objectiveIDs() []string {
	ids := []string{}
	for _, ow := range p.Objectives {
		ids = append(ids, ow.ID)
	}
	return ids
}

var routeLine = regexp.MustCompile(`(?im)^[ \t]*route:[ \t]*([A-Za-z0-9._@-]+)[ \t]*(?:·[ \t]*priority[ \t]*([0-4]))?[ \t]*$`)

// RouteLine reads a filer's route line, "Route: <name> · priority <n>",
// from an issue's description: the first such line's name, and its
// priority or -1 when it gives none. No line, "" and -1.
func RouteLine(description string) (string, int) {
	m := routeLine.FindStringSubmatch(description)
	if m == nil {
		return "", -1
	}
	if m[2] == "" {
		return m[1], -1
	}
	return m[1], int(m[2][0] - '0')
}
