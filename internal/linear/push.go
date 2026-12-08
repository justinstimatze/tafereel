package linear

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Push is the overlap option (DESIGN.md, "Linear: import, export, optional
// sync"): while coworkers still read Linear, it writes back what agents did
// in tafereel on tasks imported from it, and nothing else. An issue's state
// follows a status, Done or close an agent made in tafereel after the issue
// last changed in Linear; a change older than that is left alone and
// counted, so a coworker's change of state is never reverted; a comment or
// any other edit after the move does not hold it back. Nothing made before the
// team's first push is written: that push records when it started, and
// every push after it writes only what agents did since. Each handoff and piece of
// evidence an agent wrote goes into Linear as a comment, one per agent per
// issue per push (commentsFor), with a hidden marker per event that keeps it
// from being posted twice or imported back as evidence.
// A section an agent changed goes into the description as a patch on that
// section's lines (sections.go), only while the description is still what
// the import last read; one that cannot be placed is posted as a comment.
// No other field is touched, except the delegate under Delegate; the one
// issue a push creates is for a task an agent filed in tafereel (create.go).
//
// Delegate mirrors claims the way linear-strict makes them, so agents still
// on Linear see what a tafereel agent holds: an issue the agent holds a
// lease on is delegated to the key's app user when nobody is its delegate.
// Like linear-strict, the delegate stays with the agent through review and
// Done. A delegate someone else set is never overwritten: the issue is left
// alone and counted as taken. A release is mirrored too (pushRelease): an
// issue the agent let go of while Linear still shows it being worked goes
// back to the team's first unstarted state with no delegate, so Linear
// stops saying an agent is on it.

// PushOptions: the team, the workspace the key must belong to, and whether
// to write.
type PushOptions struct {
	Team     string   // a team key such as ENG; "" for every team the key can read
	Org      string   // the urlKey of the Linear workspace; a key of any other workspace is refused before any write
	Importer string   // the agent the import wrote as: what it wrote came from Linear, so it is never pushed
	HandsOff []string // labels that mark an issue people-only; it is left alone and counted
	DryRun   bool     // read and work out the writes; write nothing
	Since    int64    // write only what agents did at or after this (unix seconds): the team's first push
	For      string   // write only this agent's work, as the Linear user the key belongs to; "" for every agent's
	Delegate bool     // mirror For's claims as the issue's delegate; needs For and an app user's key
	Held     []string // the tasks For holds a live lease on, for Delegate
	// Released is the tasks whose newest lease was For's and ended in a
	// release, with when (Released), for Delegate.
	Released map[string]int64
	// Pushed is the section versions earlier pushes wrote into descriptions
	// (LoadPushed); what this push writes comes back in PushReport.Pushed.
	Pushed map[string]string
	// Directory is the workspace's directory (kernel.ReadDirectory): a
	// comment's mention of an entry with a Linear name becomes a mention of
	// that Linear user. nil: no mention reaches Linear as one.
	Directory *kernel.Directory
	// Members is the policy's members, by id: a created issue's assignee is
	// found through the aliases a member shares with a directory entry.
	Members map[string]kernel.Member
}

// PushReport is what a push did, or under DryRun would do.
type PushReport struct {
	Org      string   `json:"org"`
	Fetched  int      `json:"fetched"`
	States   []string `json:"states"`   // issues moved to the state tafereel has them in
	Comments int      `json:"comments"` // comments posted, one per agent per issue
	Edited   []string `json:"edited"`   // left in their state: changed in Linear since tafereel's move
	NoState  []string `json:"no_state"` // tafereel's status names no state of the issue's team
	HandsOff int      `json:"hands_off"`
	// Delegate: issues delegated to the agent, and held in tafereel but
	// delegated in Linear to someone else.
	Delegated []string `json:"delegated"`
	Taken     []string `json:"taken"`
	// Released: issues moved back to unstarted, delegate cleared, after the
	// agent released them.
	Released []string `json:"released"`
	// Sections: "<issue> <section> (<n> lines)" written into the description;
	// Unplaced: changes that could not be placed, posted as a comment;
	// Waiting: issues edited in Linear since the import read them, left
	// for the next import to bring in first.
	// Created: tafereel tasks agents filed whose Linear issue this push
	// created.
	Created []string `json:"created"`
	// Unassigned is the created issues no Linear user could be found to
	// assign: their task's person has no directory entry with a Linear user.
	Unassigned []string `json:"unassigned,omitempty"`
	// Assigned is the issues this push assigned to the Linear user an
	// agent's assignee is; NoUser, the tasks whose assignee an agent set
	// has no Linear user in the directory, so their issue was left.
	Assigned []string `json:"assigned,omitempty"`
	NoUser   []string `json:"no_user,omitempty"`
	// Linked is each issue and link a push attached to it.
	Linked   []string          `json:"linked,omitempty"`
	Sections []string          `json:"sections"`
	Unplaced []string          `json:"unplaced"`
	Waiting  []string          `json:"waiting"`
	Pushed   map[string]string `json:"-"`
	Requests int               `json:"requests"`
	DryRun   bool              `json:"dry_run,omitempty"`
}

// mark is the marker a push puts in a comment for each event it carries:
// an empty link, which Linear keeps in the comment's markdown and renders as
// nothing, so a person reading the issue never sees it.
func mark(id string) string { return "[](tafereel:event:" + id + ")" }

// oldMarker started the visible last line of comments earlier pushes posted.
const oldMarker = "tafereel event "

// pushed says a Linear comment was posted by a push.
func pushed(body string) bool {
	if strings.Contains(body, "](tafereel:event:") {
		return true
	}
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), oldMarker) {
			return true
		}
	}
	return false
}

// posted says a comment on is already carries the event id.
func posted(is Issue, id string) bool {
	return slices.ContainsFunc(is.Comments, func(c Comment) bool {
		return strings.Contains(c.Body, mark(id)) || strings.Contains(c.Body, oldMarker+id)
	})
}

// short is an agent's name without its person: worker for worker@pat.
func short(agent string) string {
	name, _, _ := strings.Cut(agent, "@")
	return name
}

const viewerQuery = `query TafereelViewer { viewer { id app organization { name urlKey } } }`

const statesQuery = `query TafereelStates($team: String!) {
  workflowStates(first: 250, filter: { team: { key: { eq: $team } } }) { nodes { id name type position } }
}`

const stateMutation = `mutation TafereelState($id: String!, $state: String!) {
  issueUpdate(id: $id, input: { stateId: $state }) { success }
}`

const delegateMutation = `mutation TafereelDelegate($id: String!, $to: String!) {
  issueUpdate(id: $id, input: { delegateId: $to }) { success }
}`

const releaseMutation = `mutation TafereelRelease($id: String!, $state: String!) {
  issueUpdate(id: $id, input: { stateId: $state, delegateId: null }) { success }
}`

const descriptionMutation = `mutation TafereelDescription($id: String!, $d: String!) {
  issueUpdate(id: $id, input: { description: $d }) { success }
}`

const assigneeMutation = `mutation TafereelAssign($id: String!, $to: String!) {
  issueUpdate(id: $id, input: { assigneeId: $to }) { success }
}`

const commentMutation = `mutation TafereelComment($id: String!, $body: String!) {
  commentCreate(input: { issueId: $id, body: $body }) { success }
}`

type workflowState struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Position float64 `json:"position"`
}

// Viewer is the Linear user c's key belongs to: an app user is an agent's.
type Viewer struct {
	ID           string `json:"id"`
	App          bool   `json:"app"`
	Organization struct {
		Name   string `json:"name"`
		URLKey string `json:"urlKey"`
	} `json:"organization"`
}

// Viewer reads who c's key belongs to, and its workspace.
func (c *Client) Viewer(ctx context.Context) (Viewer, error) {
	var resp struct {
		Viewer Viewer `json:"viewer"`
	}
	err := c.do(ctx, viewerQuery, nil, &resp)
	return resp.Viewer, err
}

func (c *Client) mutate(ctx context.Context, query, field string, vars map[string]any) error {
	var resp map[string]struct {
		Success bool `json:"success"`
	}
	if err := c.do(ctx, query, vars, &resp); err != nil {
		return err
	}
	if !resp[field].Success {
		return fmt.Errorf("linear: %s did not succeed", field)
	}
	return nil
}

// Push reads st, fetches the issues of o.Team whose task owes Linear
// something (owed), then writes to Linear. It stops
// at the first write Linear refuses; running it again is safe, since what
// already landed is skipped.
func Push(ctx context.Context, c *Client, st *kernel.State, o PushOptions) (PushReport, error) {
	rep := PushReport{DryRun: o.DryRun, States: []string{}, Edited: []string{}, NoState: []string{}}
	if o.Importer == "" {
		return rep, errors.New("linear push: needs the agent the import wrote as")
	}
	rep.Delegated, rep.Taken, rep.Released = []string{}, []string{}, []string{}
	rep.Sections, rep.Unplaced, rep.Waiting, rep.Pushed, rep.Created = []string{}, []string{}, []string{}, map[string]string{}, []string{}
	me, err := c.Viewer(ctx)
	org, name := me.Organization.URLKey, me.Organization.Name
	rep.Org = org
	if err != nil {
		return rep, err
	}
	if o.Org == "" || !strings.EqualFold(o.Org, org) {
		return rep, fmt.Errorf("linear push: this key belongs to the workspace %s (%s), not %q; name it with -org to write to it", name, org, o.Org)
	}
	if o.Delegate && (o.For == "" || !me.App) {
		return rep, errors.New("linear push: mirroring claims as delegates needs -for and that agent's own key, an app user; a person cannot be a delegate")
	}
	held := map[string]bool{}
	for _, id := range o.Held {
		held[id] = true
	}
	created, team := Created(o.Pushed), ""
	for _, id := range slices.Sorted(maps.Keys(st.Tasks)) {
		if t := st.Tasks[id]; o.Team != "" && creating(t, o, created) {
			if err := pushCreate(ctx, c, t, o, &team, &rep); err != nil {
				rep.Requests = c.Requests
				return rep, err
			}
			created[id] = !o.DryRun
		}
	}
	var ids []string
	for id, t := range st.Tasks {
		_, released := o.Released[id]
		if lin := issueOf(id, created); lin != "" && (owed(t, o) || o.Delegate && (held[id] || released)) {
			ids = append(ids, lin)
		}
	}
	task := Resolver(st)
	sort.Strings(ids)
	issues, err := c.IssuesByID(ctx, o.Team, ids)
	rep.Fetched = len(issues)
	if err != nil {
		rep.Requests = c.Requests
		return rep, err
	}
	states := map[string][]workflowState{}
	for _, is := range issues {
		t := st.Tasks[task(is.ID)]
		if t == nil {
			continue
		}
		if handsOff(is, o.HandsOff) {
			rep.HandsOff++
			continue
		}
		moved := false
		if o.Delegate {
			if moved, err = pushRelease(ctx, c, t, is, me.ID, o, states, &rep); err != nil {
				rep.Requests = c.Requests
				return rep, err
			}
		}
		if !moved {
			if err := pushState(ctx, c, t, is, o, states, &rep); err != nil {
				rep.Requests = c.Requests
				return rep, err
			}
		}
		if o.Delegate && held[t.ID] {
			if err := pushDelegate(ctx, c, is, me.ID, o.DryRun, &rep); err != nil {
				rep.Requests = c.Requests
				return rep, err
			}
		}
		if err := pushAssignee(ctx, c, t, is, o, &rep); err != nil {
			return rep, err
		}
		if err := pushLinks(ctx, c, t, is, o, &rep); err != nil {
			rep.Requests = c.Requests
			return rep, err
		}
		if err := pushSections(ctx, c, t, is, o, &rep); err != nil {
			rep.Requests = c.Requests
			return rep, err
		}
		for _, b := range commentsFor(t, is, o.Importer, o.For, o.Since, o.Directory) {
			rep.Comments++
			if !o.DryRun {
				if err := c.mutate(ctx, commentMutation, "commentCreate", map[string]any{"id": is.ID, "body": b}); err != nil {
					rep.Requests = c.Requests
					return rep, err
				}
			}
		}
	}
	rep.Requests = c.Requests
	return rep, nil
}

func handsOff(is Issue, labels []string) bool {
	for _, l := range is.Labels.Nodes {
		if slices.ContainsFunc(labels, func(h string) bool { return strings.EqualFold(h, l.Name) }) {
			return true
		}
	}
	return false
}

// pushState moves is to the state t is in when an agent put it there,
// since o.Since and after is last changed in Linear. A move the import made
// is to the state Linear had, so it writes nothing.
func pushState(ctx context.Context, c *Client, t *kernel.Task, is Issue, o PushOptions, states map[string][]workflowState, rep *PushReport) error {
	name, typ, at, by := target(t)
	if at == 0 || o.For != "" && by != o.For {
		return nil
	}
	ws, err := teamStates(ctx, c, is.Team.Key, states)
	if err != nil {
		return err
	}
	var to *workflowState
	for i, s := range ws {
		if name != "" && strings.EqualFold(s.Name, name) || name == "" && s.Type == typ {
			to = &ws[i]
			break
		}
	}
	switch {
	case at < o.Since:
		return nil
	case to == nil:
		rep.NoState = append(rep.NoState, is.Identifier)
		return nil
	case strings.EqualFold(to.Name, is.State.Name) || name == "" && is.State.Type == typ:
		return nil
	case at <= stateSince(is) && !createdState(is):
		rep.Edited = append(rep.Edited, is.Identifier)
		return nil
	}
	rep.States = append(rep.States, is.Identifier)
	if o.DryRun {
		return nil
	}
	return c.mutate(ctx, stateMutation, "issueUpdate", map[string]any{"id": is.ID, "state": to.ID})
}

// teamStates is team's workflow states in board order, read once per push.
func teamStates(ctx context.Context, c *Client, team string, states map[string][]workflowState) ([]workflowState, error) {
	if ws, ok := states[team]; ok {
		return ws, nil
	}
	var resp struct {
		WorkflowStates struct {
			Nodes []workflowState `json:"nodes"`
		} `json:"workflowStates"`
	}
	if err := c.do(ctx, statesQuery, map[string]any{"team": team}, &resp); err != nil {
		return nil, err
	}
	ws := resp.WorkflowStates.Nodes
	sort.SliceStable(ws, func(i, j int) bool { return ws[i].Position < ws[j].Position })
	states[team] = ws
	return ws, nil
}

// first is the first of ws, in board order, of type typ.
func first(ws []workflowState, typ string) *workflowState {
	for i := range ws {
		if ws[i].Type == typ {
			return &ws[i]
		}
	}
	return nil
}

// pushRelease moves is back to its team's first unstarted state and clears
// its delegate when the agent released it and Linear still shows it being
// worked: not Done or closed in tafereel, nor in a status past started (a
// task finished and released before a push ran gets that status instead),
// in the team's first started state
// since before the release or by a push of the agent's own status, delegated to the agent or nobody, and with no
// status the agent set after the release. A later state (review, merged)
// says more than "someone is on it" and is left, as is anything a coworker
// changed after the release. It says whether it moved is.
func pushRelease(ctx context.Context, c *Client, t *kernel.Task, is Issue, me string, o PushOptions, states map[string][]workflowState, rep *PushReport) (bool, error) {
	at, ok := o.Released[t.ID]
	if !ok || t.Done != nil || t.Closed != nil || is.State.Type != "started" || is.Delegate != nil && is.Delegate.ID != me {
		return false, nil
	}
	// A move into the state the agent itself set is a push's, however late
	// it landed; any other move after the release is a coworker's.
	name, _, sat, by := target(t)
	if by == o.For && sat > at || stateSince(is) > at && !(by == o.For && strings.EqualFold(name, is.State.Name)) {
		return false, nil
	}
	ws, err := teamStates(ctx, c, is.Team.Key, states)
	if err != nil {
		return false, err
	}
	started, to := first(ws, "started"), first(ws, "unstarted")
	if started == nil || to == nil || !strings.EqualFold(started.Name, is.State.Name) {
		return false, nil
	}
	if name != "" && !strings.EqualFold(name, started.Name) && !strings.EqualFold(name, to.Name) {
		return false, nil // a later status, such as Merged, is the state push's to write
	}
	rep.Released = append(rep.Released, is.Identifier)
	if o.DryRun {
		return true, nil
	}
	return true, c.mutate(ctx, releaseMutation, "issueUpdate", map[string]any{"id": is.ID, "state": to.ID})
}

// Released is the tasks whose newest lease was agent's and ended in a
// release at or after since, with when it ended.
func Released(r kernel.Repo, keys kernel.Auth, agent string, since int64) (map[string]int64, error) {
	fs, err := r.Fences(keys)
	out := map[string]int64{}
	for task, h := range fs {
		top := -1
		for ep := range h {
			top = max(top, ep)
		}
		if tn, ok := h[top]; ok && tn.Holder == agent && tn.EndedBy == "release" && tn.End >= since {
			out[task] = tn.End
		}
	}
	return out, err
}

// Held is the tasks agent holds a lease on at now: an expired lease nobody
// reaped yet is not held.
func Held(r kernel.Repo, keys kernel.Auth, agent string, now int64) ([]string, error) {
	ls, err := r.List(kernel.ClaimPrefix, keys)
	var out []string
	for _, l := range ls {
		if l.Holder == agent && l.Expires > now {
			out = append(out, l.Task)
		}
	}
	return out, err
}

// pushDelegate delegates is, which the agent holds, to the agent (me),
// unless someone else already is its delegate.
func pushDelegate(ctx context.Context, c *Client, is Issue, me string, dry bool, rep *PushReport) error {
	switch {
	case is.Delegate == nil:
		rep.Delegated = append(rep.Delegated, is.Identifier)
	case is.Delegate.ID != me:
		rep.Taken = append(rep.Taken, is.Identifier)
		return nil
	default:
		return nil
	}
	if dry {
		return nil
	}
	return c.mutate(ctx, delegateMutation, "issueUpdate", map[string]any{"id": is.ID, "to": me})
}

// target is the Linear state t's issue should be in: a state name, or a
// state type when Done or closed, when t got there and who moved it; at is
// 0 when t has none.
func target(t *kernel.Task) (name, typ string, at int64, by string) {
	switch {
	case t.Done != nil:
		return "", "completed", t.Done.At, t.Done.By
	case t.Closed != nil && t.ClosedAs == "done-elsewhere":
		return "", "completed", t.Closed.At, t.Closed.By
	case t.Closed != nil:
		return "", "canceled", t.Closed.At, t.Closed.By
	case t.Status != "":
		return t.Status, "", t.StatusAt, t.StatusBy
	}
	return "", "", 0, ""
}

// owed says t may owe its Linear issue a write: its target state reached,
// or anything written that becomes a comment (written), by an agent (o.For when set) at or
// after o.Since. Only
// these issues are fetched, so a push costs requests by what agents did,
// not by the size of the team.
func owed(t *kernel.Task, o PushOptions) bool {
	if _, _, at, by := target(t); at >= o.Since && by != o.Importer && (o.For == "" || by == o.For) {
		return true
	}
	for _, e := range written(t) {
		if e.By != o.Importer && e.At >= o.Since && (o.For == "" || e.By == o.For) {
			return true
		}
	}
	if assigned(t, o) {
		return true
	}
	if len(linksOwed(t, o)) > 0 {
		return true
	}
	for name, s := range t.Sections {
		if described(name) && s.Current.By != o.Importer && s.Current.At >= o.Since && (o.For == "" || s.Current.By == o.For) {
			return true
		}
	}
	return false
}

// assigned says the push owes t's assignee: an agent it writes for set
// it, at or after the push's start, to someone, not to an outsider.
func assigned(t *kernel.Task, o PushOptions) bool {
	a := t.Assigned
	v := t.Fields["assignee"]
	return a != nil && a.By != o.Importer && a.At >= o.Since && (o.For == "" || a.By == o.For) && v != "" && v != kernel.Outsider
}

// pushAssignee assigns is to the Linear user t's assignee is, when an
// agent this push writes for set it and is is assigned to someone else.
// An assignee with no Linear user is named in the report and left; a
// cleared assignee is not mirrored, so tafereel never unassigns an issue.
func pushAssignee(ctx context.Context, c *Client, t *kernel.Task, is Issue, o PushOptions, rep *PushReport) error {
	if !assigned(t, o) {
		return nil
	}
	to := linearUser(t.Fields["assignee"], o)
	switch {
	case to == "":
		rep.NoUser = append(rep.NoUser, t.ID)
		return nil
	case is.Assignee != nil && is.Assignee.ID == to:
		return nil
	}
	rep.Assigned = append(rep.Assigned, t.ID)
	if o.DryRun {
		return nil
	}
	return c.mutate(ctx, assigneeMutation, "issueUpdate", map[string]any{"id": is.ID, "to": to})
}

// commentsFor is what an agent wrote on t at or after since that is not on
// is yet, as one comment body per agent, so a push adds at most one comment
// per agent to an issue. The comment opens with a short header in the style
// agents used in Linear and carries each entry oldest first; of several
// handoffs only the newest is posted, since each states where the work is
// and an older one in the same batch is already out of date. Every entry's
// marker goes in, the skipped handoffs' too, so none is posted later.
func commentsFor(t *kernel.Task, is Issue, importer, only string, since int64, dir *kernel.Directory) []string {
	var order []string
	by := map[string][]entry{}
	for _, e := range written(t) {
		if e.By == importer || only != "" && e.By != only || e.At < since || e.Text == kernel.RedactedText || posted(is, e.ID) {
			continue
		}
		if by[e.By] == nil {
			order = append(order, e.By)
		}
		by[e.By] = append(by[e.By], e)
	}
	var out []string
	for _, agent := range order {
		es, last := by[agent], ""
		for _, e := range es {
			if e.kind == "handoff" {
				last = e.ID
			}
		}
		var kinds, parts, marks []string
		for _, e := range es {
			marks = append(marks, mark(e.ID))
			if e.kind == "handoff" && e.ID != last {
				continue
			}
			if !slices.Contains(kinds, e.kind) {
				kinds = append(kinds, e.kind)
			}
			text := withMentions(strings.TrimSpace(e.Text), e.mentions, dir)
			if e.Ref != "" {
				text += "\n\n" + e.Ref
			}
			parts = append(parts, text)
		}
		body := fmt.Sprintf("🤖 %s · %s\n\n%s\n\n%s", short(agent), strings.Join(kinds, ", "), strings.Join(parts, "\n\n---\n\n"), strings.Join(marks, " "))
		out = append(out, body)
	}
	return out
}

// entry is something written on a task that becomes one Linear comment.
type entry struct {
	kernel.Entry
	kind     string
	mentions []string // a comment's declared mentions
}

// written is everything written on t that a push posts as a comment, oldest
// first: comments, handoffs, evidence, questions and their answers, and a
// person's holds and their lifts.
func written(t *kernel.Task) []entry {
	var es []entry
	for _, c := range t.Comments {
		es = append(es, entry{kernel.Entry{ID: c.ID, By: c.By, At: c.At, Text: c.Text}, "comment", c.Mentions})
	}
	for _, e := range t.Handoffs {
		es = append(es, entry{e, "handoff", nil})
	}
	for _, e := range t.Evidence {
		es = append(es, entry{e, "evidence", nil})
	}
	for _, q := range t.Questions {
		es = append(es, entry{kernel.Entry{ID: q.ID, By: q.By, At: q.At, Text: q.Text}, fmt.Sprintf("question Q%d", q.N), nil})
		if q.Answer != nil {
			es = append(es, entry{*q.Answer, fmt.Sprintf("answer to Q%d", q.N), nil})
		}
	}
	for _, h := range t.Holds {
		if h.Text == "" {
			h.Text = "The hold is lifted: work on this issue may go on."
			es = append(es, entry{h, "hold lifted", nil})
			continue
		}
		es = append(es, entry{h, "hold", nil})
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].At < es[j].At })
	return es
}

// PushStart is when team's first push started, kept beside the import's
// cursor: now, and first true, when there has been none.
func PushStart(r kernel.Repo, team string, now int64) (since int64, first bool, err error) {
	at, err := LoadCursor(r, "push "+team)
	if err != nil || at == "" {
		return now, true, err
	}
	_, err = fmt.Sscan(at, &since)
	return since, false, err
}

// SavePushStart records since as team's first push.
func SavePushStart(r kernel.Repo, team string, since int64) error {
	return SaveCursor(r, "push "+team, fmt.Sprint(since))
}

// createdState says is still holds the state it was created in: Linear's
// default for a new issue (Triage, say), which nobody chose, so a status
// an agent set before the issue existed, as for a task it filed and
// started before the push created the issue, is still the push's to write.
func createdState(is Issue) bool {
	return is.CreatedAt != "" && stateSince(is) == parse(is.CreatedAt).Unix()
}

// stateSince is when is entered its current state, from its state history;
// with none, when it last changed at all.
func stateSince(is Issue) int64 {
	if n := is.StateHistory.Nodes; len(n) > 0 && n[len(n)-1].StartedAt != "" {
		return parse(n[len(n)-1].StartedAt).Unix()
	}
	return parse(is.UpdatedAt).Unix()
}

// pushSections writes into is's description each section of t an agent
// changed since it was last in Linear, while the description is still what
// the import read. A change that cannot be placed is posted once as a
// comment, so a person reading Linear still sees it.
func pushSections(ctx context.Context, c *Client, t *kernel.Task, is Issue, o PushOptions, rep *PushReport) error {
	desc, wrote := is.Description, map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(t.Sections)) {
		cur := t.Sections[name].Current
		if !described(name) || cur.By == o.Importer || o.For != "" && cur.By != o.For || cur.At < o.Since || cur.Text == kernel.RedactedText {
			continue
		}
		was, _ := inLinear(t, name, o.Importer, o.Pushed)
		if was.ID == cur.ID || rep.Pushed[pushedKey(t.ID, name)] == cur.ID { // the latter: created by this push
			continue
		}
		if importedHash(t, o.Importer) != descHash(is.Title, is.Description) {
			rep.Waiting = append(rep.Waiting, is.Identifier)
			rep.Pushed[waitingKey(o.Team, is.ID)] = is.Identifier // the next import reads it whatever its updatedAt
			return nil
		}
		if nd, ok := place(is.Title, desc, name, was.Text, cur.Text); ok {
			desc, wrote[pushedKey(t.ID, name)] = nd, cur.ID
			lines := 0 // how much it changes, for a dry run to show without the text
			for _, e := range diff(splitLines(was.Text), splitLines(cur.Text)) {
				if e.kind != '=' {
					lines++
				}
			}
			rep.Sections = append(rep.Sections, fmt.Sprintf("%s %s (%d lines)", is.Identifier, name, lines))
			continue
		}
		if posted(is, cur.ID) {
			continue
		}
		rep.Unplaced = append(rep.Unplaced, is.Identifier+" "+name)
		heading := headingOf[name]
		if heading == "" {
			heading = "The description"
		}
		body := fmt.Sprintf("🤖 %s · %s\n\nThis changed, and could not be placed in the description without touching other lines. It now reads:\n\n%s\n\n%s", short(cur.By), strings.ToLower(heading), linearText(strings.TrimSpace(cur.Text), nil, o.Directory), mark(cur.ID))
		if !o.DryRun {
			if err := c.mutate(ctx, commentMutation, "commentCreate", map[string]any{"id": is.ID, "body": body}); err != nil {
				return err
			}
		}
	}
	if len(wrote) == 0 || o.DryRun {
		return nil
	}
	if err := c.mutate(ctx, descriptionMutation, "issueUpdate", map[string]any{"id": is.ID, "d": desc}); err != nil {
		return err
	}
	maps.Copy(rep.Pushed, wrote)
	return nil
}

// wordJoiner, put after an @, keeps Linear from reading the word as a
// mention (checked in a Linear sandbox workspace: a backslash or &#64; is still a mention; this
// and a code span are not) and shows nothing.
const wordJoiner = "\u2060"

// linearText is text as a push posts it to Linear, where any @word at a
// word's start mentions, and so notifies, the Linear user of that name. Only
// a declared mention whose directory entry has a Linear name stays one,
// written as that name; every other @word gets a word joiner after the @.
// Code spans and fenced blocks, which Linear never reads mentions in, are
// left as they are. With no directory synced, text goes as written, so an
// agent's @name still reaches its person until there is a directory to
// resolve mentions against.
func linearText(text string, mentions []string, dir *kernel.Directory) string {
	out, _ := mentioning(text, mentions, dir)
	return out
}

// withMentions is linearText for a comment, which also notifies each
// declared mention the text never wrote as an @name: an agent that names a
// person in prose ("Hi Rin") and declares the mention means to reach them,
// so a "cc" line ends the text with the rest.
func withMentions(text string, mentions []string, dir *kernel.Directory) string {
	out, wrote := mentioning(text, mentions, dir)
	var cc []string
	for _, id := range mentions {
		if name := linearName(id, mentions, dir); name != "" && !wrote[name] && !slices.Contains(cc, "@"+name) {
			cc = append(cc, "@"+name)
		}
	}
	if len(cc) == 0 {
		return out
	}
	return out + "\n\ncc " + strings.Join(cc, " ")
}

// mentioning is linearText, with the Linear names it wrote as mentions.
func mentioning(text string, mentions []string, dir *kernel.Directory) (string, map[string]bool) {
	wrote := map[string]bool{}
	if dir == nil {
		return text, wrote
	}
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] == '`' {
			n := 1
			for i+n < len(text) && text[i+n] == '`' {
				n++
			}
			fence := strings.Repeat("`", n)
			if end := strings.Index(text[i+n:], fence); end >= 0 {
				b.WriteString(text[i : i+n+end+n])
				i += n + end + n
				continue
			}
			b.WriteString(fence) // no closing run: Markdown shows the backticks as text, so what follows is scanned
			i += n
			continue
		}
		if text[i] != '@' || i+1 >= len(text) || !nameByte(text[i+1]) || i > 0 && wordByte(text[i-1]) {
			b.WriteByte(text[i])
			i++
			continue
		}
		j := i + 1
		for j < len(text) && nameByte(text[j]) {
			j++
		}
		word := strings.TrimRight(text[i+1:j], ".-") // a sentence's full stop is not part of the name
		j = i + 1 + len(word)
		if name := linearName(strings.ToLower(word), mentions, dir); name != "" {
			b.WriteString("@" + name)
			wrote[name] = true
		} else {
			b.WriteString("@" + wordJoiner + word)
		}
		i = j
	}
	return b.String(), wrote
}

// linearName is the Linear name a declared mention of id is written as, or
// "" when id is not declared, has no directory entry or no Linear name, or
// the name would not read as one mention.
func linearName(id string, mentions []string, dir *kernel.Directory) string {
	if !slices.Contains(mentions, id) {
		return ""
	}
	e, ok := dir.Entry(id)
	if !ok || e.LinearName == "" {
		return ""
	}
	for k := 0; k < len(e.LinearName); k++ {
		if !nameByte(e.LinearName[k]) {
			return ""
		}
	}
	return e.LinearName
}

// wordByte: a byte that, before an @, makes it part of a word, as in an
// email; after '.' or '-' an @ still starts a mention.
func wordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}

// linkKey names, in the cursor file, a link a push attached to a task's
// issue.
func linkKey(task, url string) string { return "link " + task + " " + url }

// prURL matches a GitHub pull request, which Linear attaches as one.
var prURL = regexp.MustCompile(`^https://github\.com/[^/]+/[^/]+/pull/\d+$`)

// linksOwed is each link on t a push has not attached to its issue:
// for an agent's push, only on the tasks it filed, so each link is
// attached as the agent that gave it.
func linksOwed(t *kernel.Task, o PushOptions) []string {
	if o.For != "" && t.FiledBy != o.For {
		return nil
	}
	var out []string
	for _, u := range t.Lists["links"] {
		if o.Pushed[linkKey(t.ID, u)] == "" {
			out = append(out, u)
		}
	}
	return out
}

const (
	linkURLMutation = `mutation TafereelLink($issue: String!, $url: String!) { attachmentLinkURL(issueId: $issue, url: $url, skipLinkback: true) { success } }`
	linkPRMutation  = `mutation TafereelLinkPR($issue: String!, $url: String!) { attachmentLinkGitHubPR(issueId: $issue, url: $url, skipLinkback: true) { success } }`
)

// pushLinks attaches to is each link of t it lacks: a pull request as one,
// anything else as a plain link. A link already on the issue is only
// recorded, so it is never attached twice.
func pushLinks(ctx context.Context, c *Client, t *kernel.Task, is Issue, o PushOptions, rep *PushReport) error {
	have := map[string]bool{}
	for _, a := range is.Attachments.Nodes {
		have[a.URL] = true
	}
	for _, u := range linksOwed(t, o) {
		if !have[u] {
			rep.Linked = append(rep.Linked, is.Identifier+" "+u)
			if !o.DryRun {
				q, name := linkURLMutation, "attachmentLinkURL"
				if prURL.MatchString(u) {
					q, name = linkPRMutation, "attachmentLinkGitHubPR"
				}
				if err := c.mutate(ctx, q, name, map[string]any{"issue": is.ID, "url": u}); err != nil {
					return err
				}
			}
		}
		if !o.DryRun {
			rep.Pushed[linkKey(t.ID, u)] = is.Identifier
		}
	}
	return nil
}
