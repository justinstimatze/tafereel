package linear

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// While coworkers still read Linear, a task an agent files in tafereel
// would be invisible to them, so a push creates its issue (Create). The
// issue's id is derived from the task's (IssueID), which Linear keeps: a
// retried create is refused as a conflict and never makes a second issue,
// and the import finds the task by that id (Resolver) instead of filing a
// copy. From then on the task is mirrored like any imported one.

// IssueID is the Linear issue id for a task filed in tafereel: a UUID in
// version 4 form, from the task id's hash.
func IssueID(task string) string {
	h := sha256.Sum256([]byte("tafereel task " + task))
	h[6] = h[6]&0x0f | 0x40
	h[8] = h[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// Resolver maps a Linear issue id to its task in st: the task the import
// filed for it, else the tafereel task whose issue it is (IssueID), else the
// id the import would file it under.
func Resolver(st *kernel.State) func(issueID string) string {
	native := map[string]string{}
	for id := range st.Tasks {
		if !strings.HasPrefix(id, "lin-") {
			native[IssueID(id)] = id
		}
	}
	return func(issueID string) string {
		id := TaskID(issueID)
		if st.Tasks[id] != nil {
			return id
		}
		if n, ok := native[strings.ToLower(issueID)]; ok {
			return n
		}
		return id
	}
}

// issueOf is the Linear issue a task mirrors: an imported task's own, or
// the one created for a tafereel task (created); "" for neither.
func issueOf(id string, created map[string]bool) string {
	if lin, ok := strings.CutPrefix(id, "lin-"); ok {
		return lin
	}
	if created[id] {
		return IssueID(id)
	}
	return ""
}

// order is the order linear-strict writes a description's sections in.
var order = []string{"observed", "cause", "fix", "done-when", "open-questions"}

// render is the title and description a task's sections make, the inverse
// of Sections: the spec's first line is the title and the rest leads the
// description, then each linear-strict section under its heading.
func render(t *kernel.Task) (title, desc string) {
	text := func(name string) string {
		if s := t.Sections[name]; s != nil && s.Current.Text != kernel.RedactedText {
			return strings.TrimSpace(s.Current.Text)
		}
		return ""
	}
	title, rest, _ := strings.Cut(text("spec"), "\n")
	title = strings.TrimSpace(title)
	parts := []string{}
	if short, cut := shorten(title); cut {
		// Linear refuses the whole line as a title: the description leads
		// with it, and the import reads it back as the spec's first line.
		parts, title = append(parts, title), short
	}
	if r := strings.TrimSpace(rest); r != "" {
		parts = append(parts, r)
	}
	for _, name := range order {
		if x := text(name); x != "" {
			parts = append(parts, "## "+headingOf[name]+"\n\n"+x)
		}
	}
	return title, strings.Join(parts, "\n\n")
}

// maxTitle is the most characters Linear takes in an issue title.
const maxTitle = 512

// shorten cuts a title Linear would refuse at a word before maxTitle and
// marks the cut with an ellipsis; cut is false for one that fits.
func shorten(title string) (short string, cut bool) {
	r := []rune(title)
	if len(r) <= maxTitle {
		return title, false
	}
	s := string(r[:maxTitle-1])
	if i := strings.LastIndex(s, " "); i > 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s) + "…", true
}

// shortened is whether title is shorten's cut of the line that leads body.
func shortened(title, body string) bool {
	prefix, ok := strings.CutSuffix(title, "…")
	first, _, _ := strings.Cut(body, "\n")
	return ok && len([]rune(first)) > maxTitle && strings.HasPrefix(first, prefix)
}

const teamQuery = `query TafereelTeam($key: String!) { teams(filter: { key: { eq: $key } }) { nodes { id } } }`

const createMutation = `mutation TafereelCreate($id: String!, $team: String!, $title: String!, $d: String!, $assignee: String) {
  issueCreate(input: { id: $id, teamId: $team, title: $title, description: $d, assigneeId: $assignee }) { success }
}`

// assigneeOf is the Linear user t's new issue is assigned to: the person in
// t's assignee field, else the person the agent that filed it acts for,
// found in the directory by id or by an alias that person's policy member
// shares with an entry; "" when none of them has a Linear user. A task
// assigned outside the policy is left unassigned.
func assigneeOf(t *kernel.Task, o PushOptions) string {
	person := t.Fields["assignee"]
	switch {
	case person == kernel.Outsider:
		return ""
	case person == "":
		person = kernel.PersonOf(t.FiledBy)
	}
	return linearUser(person, o)
}

// linearUser is the Linear user person is: the directory entry with that
// id, else the entry that shares an alias with that person's policy
// member; "" when neither has a Linear user.
func linearUser(person string, o PushOptions) string {
	if person == "" || o.Directory == nil {
		return ""
	}
	if e, ok := o.Directory.Entry(person); ok && e.LinearID != "" {
		return e.LinearID
	}
	m, ok := o.Members[person]
	if !ok {
		return ""
	}
	for _, e := range o.Directory.Entries {
		if e.LinearID != "" && slices.ContainsFunc(e.Aliases, func(a string) bool { return slices.Contains(m.Aliases, a) }) {
			return e.LinearID
		}
	}
	return ""
}

// creating is whether t is a task the push should create an issue for:
// filed in tafereel (not imported) by an agent the push writes for, at or
// after the first push, still open, and not created yet.
func creating(t *kernel.Task, o PushOptions, created map[string]bool) bool {
	return !strings.HasPrefix(t.ID, "lin-") && !created[t.ID] && t.FiledBy != o.Importer && (o.For == "" || t.FiledBy == o.For) &&
		t.FiledAt >= o.Since && t.Done == nil && t.Closed == nil && t.Source == ""
}

// pushCreate creates t's issue in o.Team, and records each section as in
// Linear so no push patches it in again. An issue already there under that
// id (a create that landed before a failure) counts as created.
func pushCreate(ctx context.Context, c *Client, t *kernel.Task, o PushOptions, team *string, rep *PushReport) error {
	title, desc := render(t)
	if title == "" {
		return nil
	}
	rep.Created = append(rep.Created, t.ID)
	assignee := assigneeOf(t, o)
	if assignee == "" {
		rep.Unassigned = append(rep.Unassigned, t.ID)
	}
	if o.DryRun {
		return nil
	}
	if *team == "" {
		var resp struct {
			Teams struct {
				Nodes []struct {
					ID string `json:"id"`
				} `json:"nodes"`
			} `json:"teams"`
		}
		if err := c.do(ctx, teamQuery, map[string]any{"key": o.Team}, &resp); err != nil {
			return err
		}
		if len(resp.Teams.Nodes) != 1 {
			return fmt.Errorf("linear push: no team %s to create %s in", o.Team, t.ID)
		}
		*team = resp.Teams.Nodes[0].ID
	}
	vars := map[string]any{"id": IssueID(t.ID), "team": *team, "title": title, "d": desc, "assignee": nil}
	if assignee != "" {
		vars["assignee"] = assignee
	}
	err := c.mutate(ctx, createMutation, "issueCreate", vars)
	if err != nil && !strings.Contains(err.Error(), "conflict on insert") {
		return err
	}
	rep.Pushed[createdKey(t.ID)] = IssueID(t.ID)
	for name, s := range t.Sections {
		if described(name) {
			rep.Pushed[pushedKey(t.ID, name)] = s.Current.ID
		}
	}
	return nil
}

// createdKey names, in the cursor file, a task whose issue a push created.
func createdKey(task string) string { return "created " + task }

// Created is the tafereel tasks whose Linear issues pushes created, from
// what LoadPushed read.
func Created(pushed map[string]string) map[string]bool {
	out := map[string]bool{}
	for k := range pushed {
		if task, ok := strings.CutPrefix(k, "created "); ok {
			out[task] = true
		}
	}
	return out
}
