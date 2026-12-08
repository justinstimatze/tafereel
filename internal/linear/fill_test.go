package linear

import (
	"crypto/ed25519"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// backupLines is a synthetic two-issue backup in the shape a Linear export
// writes: comments as a plain list, relations under nodes.
const backupLines = `{"id":"bk-1","identifier":"ENG-1","title":"First","description":"","url":"https://linear.app/x/ENG-1","updatedAt":"2026-11-19T10:00:00.000Z","state":{"type":"started","name":"In Progress"},"team":{"key":"ENG"},"priority":1,"assignee":{"name":"Pat Doe","email":"Pat@Example.org"},"delegate":{"name":"Verifier Bot"},"cycle":{"name":"C7","number":7},"parent":{"identifier":"ENG-9"},"dueDate":"2026-12-01","estimate":3,"labels":{"nodes":[{"name":"bug"},{"name":"api"}]},"relations":{"nodes":[{"type":"blocks","relatedIssue":{"identifier":"ENG-2"}},{"type":"related","relatedIssue":{"identifier":"ENG-3"}},{"type":"duplicate","relatedIssue":{"identifier":"ENG-4"}}]},"comments":[{"id":"c2","body":"second","createdAt":"2026-11-19T09:00:00.000Z","url":"https://linear.app/x/c2"},{"id":"c1","body":"first","createdAt":"2026-11-19T08:00:00.000Z","url":"https://linear.app/x/c1"}]}
{"id":"bk-2","identifier":"ENG-2","title":"Second","description":"","url":"https://linear.app/x/ENG-2","updatedAt":"2026-11-19T10:00:00.000Z","state":{"type":"triage","name":"Triage"},"team":{"key":"ENG"},"priority":0,"assignee":{"name":"Nobody Known","email":"nobody@example.org"},"delegate":{"name":"Stranger Bot"},"estimate":2.5,"labels":{"nodes":[]},"relations":{"nodes":[]},"comments":[]}
`

// An import from a backup fetches nothing, gives each task the fields and
// status it lacks (people found by their hashed aliases in the policy:
// members need no key), counts what it cannot carry, leaves the cursor alone, and on a
// second run writes nothing and never undoes a change made in tafereel. An
// assignee it cannot match still holds the task, as an outsider, until
// that person is invited.
func TestABackupFillsFieldsAndStatusOnceAndNeverOverwrites(t *testing.T) {
	f := setup(t)
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	if err := os.WriteFile(path, []byte(backupLines), 0o600); err != nil {
		t.Fatal(err)
	}
	f.repolicy(t, func(d *kernel.PolicyDoc) {
		d.Members = map[string]kernel.Member{"pat-doe": {Name: "Pat Doe", Aliases: []string{kernel.AliasOf("pat@example.org")}}}
		v := d.Agents["v1@pat"]
		v.Aliases = []string{kernel.AliasOf("Verifier Bot")}
		d.Agents["v1@pat"] = v
	})
	o := Options{From: path}
	rep, err := f.run(t, o)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Fetched != 2 || rep.Requests != 0 || len(rep.Filed) != 2 || rep.Fields != 2 || rep.Statuses != 1 {
		t.Fatalf("first import %+v", rep)
	}
	for _, m := range []string{"assignee (no member with that alias)", "delegate (no agent with that alias)", "estimate (not a whole number)", "status Triage (not in the workflow)"} {
		if rep.Omitted[m] != 1 {
			t.Errorf("omitted %q = %d: %v", m, rep.Omitted[m], rep.Omitted)
		}
	}
	if cur, err := LoadCursor(f.r, ""); err != nil || cur != "" {
		t.Fatalf("a backup moved the cursor: %q %v", cur, err)
	}
	st := f.state(t)
	one := st.Tasks[TaskID("bk-1")]
	want := map[string]string{"priority": "urgent", "assignee": "pat-doe", "delegate": "v1@pat", "cycle": "7", "parent": "ENG-9", "due": "2026-12-01", "estimate": "3"}
	for k, v := range want {
		if one.Fields[k] != v {
			t.Errorf("%s = %q, want %q", k, one.Fields[k], v)
		}
	}
	if got := strings.Join(one.Lists["labels"], ",") + "|" + strings.Join(one.Lists["blocks"], ",") + "|" + strings.Join(one.Lists["related"], ","); got != "api,bug|ENG-2|ENG-3,ENG-4" {
		t.Errorf("lists %s", got)
	}
	if one.Status != "In Progress" {
		t.Errorf("status %q", one.Status)
	}
	// An assignee nobody matched still holds the task: it is kept as an
	// outsider, which no agent may take, never left looking unassigned.
	two := st.Tasks[TaskID("bk-2")]
	if two.Fields["assignee"] != kernel.Outsider || two.Fields["delegate"] != kernel.Outsider || two.Status != "" {
		t.Errorf("an unmapped assignee is not held, or an unknown state was written: %v %q", two.Fields, two.Status)
	}
	if err := kernel.MayTake(two, "plan@pat"); err == nil {
		t.Error("an agent may take a ticket assigned to someone the workspace does not know")
	}
	if n := len(one.Evidence); n != 2 || !strings.Contains(one.Evidence[0].Text, "first") {
		t.Errorf("comments not oldest first: %d", n)
	}

	// Stamped clearly after the import, which writes at the clock's second.
	later := time.Now().Unix() + 5
	if _, err := f.r.Append(f.plan, 0, kernel.Event{V: 1, Kind: kernel.KindFields, Task: TaskID("bk-1"), Set: map[string]string{"assignee": "plan@pat", "priority": "low"}, TakeOver: true}, later); err != nil {
		t.Fatal(err)
	}
	again, err := f.run(t, o)
	if err != nil {
		t.Fatal(err)
	}
	if again.Fields != 0 || again.Statuses != 0 || again.Patched != 0 || again.Evidence != 0 {
		t.Fatalf("second import wrote: %+v", again)
	}
	if fs := f.state(t).Tasks[TaskID("bk-1")].Fields; fs["assignee"] != "plan@pat" || fs["priority"] != "low" {
		t.Fatalf("the import undid a tafereel change: %v", fs)
	}

	// Once the assignee it could not match is invited, the next import
	// replaces the outsider with them, and nothing else.
	f.repolicy(t, func(d *kernel.PolicyDoc) {
		d.Members["nobody"] = kernel.Member{Name: "Nobody Known", Aliases: []string{kernel.AliasOf("nobody@example.org")}}
	})
	if third, err := f.run(t, o); err != nil || third.Fields != 1 {
		t.Fatalf("import after the invite: %+v %v", third, err)
	}
	if fs := f.state(t).Tasks[TaskID("bk-2")].Fields; fs["assignee"] != "nobody" || fs["delegate"] != kernel.Outsider {
		t.Fatalf("after the invite bk-2 holds %v", fs)
	}
}

// Under a state machine, the import walks a task to its Linear status along
// the exits, one event a step, through exits its roles allow; a status no
// walk reaches is counted, and done or closed is never set.
func TestAnImportedStatusWalksTheMachine(t *testing.T) {
	fill := Fill{Statuses: []kernel.StatusDef{
		{Name: "Todo", Stage: kernel.StageOpen, On: map[string]kernel.Transition{"CLAIM": {Target: "In Progress"}}},
		{Name: "In Progress", Stage: kernel.StageActive, On: map[string]kernel.Transition{"HANDOFF": {Target: "Verify"}, "SHIP": {Target: "Merged", Roles: []string{kernel.RoleVerifier}}}},
		{Name: "Verify", Stage: kernel.StageActive, On: map[string]kernel.Transition{"CLOSE": {Target: "Done"}}},
		{Name: "Merged", Stage: kernel.StageActive},
		{Name: "Island", Stage: kernel.StageActive},
		// A walk never passes through Done, even where Done has an exit on.
		{Name: "Done", Stage: kernel.StageDone, On: map[string]kernel.Transition{"REOPEN": {Target: "Merged"}}},
	}, Can: func(r string) bool { return r != kernel.RoleVerifier }}
	at := func(name string) Issue { return Issue{State: State{Name: name}} }
	names := func(es []kernel.Event) string {
		var out []string
		for _, e := range es {
			out = append(out, e.Status)
		}
		return strings.Join(out, " > ")
	}
	if es, m := fill.statusEvents(nil, "t1", at("verify")); names(es) != "In Progress > Verify" || m != "" {
		t.Errorf("Todo to Verify walked %q (%q)", names(es), m)
	}
	if es, _ := fill.statusEvents(nil, "t1", at("In Progress")); names(es) != "In Progress" {
		t.Errorf("one step walked %q", names(es))
	}
	for _, name := range []string{"Island", "Merged"} {
		if es, m := fill.statusEvents(nil, "t1", at(name)); es != nil || !strings.Contains(m, "no walk") {
			t.Errorf("%s: walked %q (%q)", name, names(es), m)
		}
	}
	if es, m := fill.statusEvents(nil, "t1", at("Done")); es != nil || m != "" {
		t.Errorf("Done set by import: %q %q", names(es), m)
	}
	if es, _ := fill.statusEvents(&kernel.Task{Status: "Todo"}, "t1", at("In Progress")); es != nil {
		t.Errorf("overwrote a status tafereel has: %q", names(es))
	}
	// Of two walks the same length, the one by the first event name, always.
	tie := Fill{Statuses: []kernel.StatusDef{
		{Name: "Todo", Stage: kernel.StageOpen, On: map[string]kernel.Transition{"B_GO": {Target: "Beta"}, "A_GO": {Target: "Alpha"}}},
		{Name: "Alpha", Stage: kernel.StageActive, On: map[string]kernel.Transition{"ON": {Target: "End"}}},
		{Name: "Beta", Stage: kernel.StageActive, On: map[string]kernel.Transition{"ON": {Target: "End"}}},
		{Name: "End", Stage: kernel.StageActive},
		{Name: "Done", Stage: kernel.StageDone},
	}}
	for range 50 {
		if es, _ := tie.statusEvents(nil, "t1", at("End")); names(es) != "Alpha > End" {
			t.Fatalf("tie walked %q", names(es))
		}
	}
	plain := Fill{Statuses: kernel.DefaultStatuses}
	if es, m := plain.statusEvents(nil, "t1", at("Backlog")); es != nil || m != "" {
		t.Errorf("wrote the status a new task already stands in: %q %q", names(es), m)
	}
	if es, _ := plain.statusEvents(nil, "t1", at("In Review")); names(es) != "In Review" {
		t.Errorf("a workflow that is not a machine jumps: %q", names(es))
	}
}

// repolicy signs a new version of the fixture's policy, changed by edit.
func (f *fixture) repolicy(t *testing.T, edit func(*kernel.PolicyDoc)) {
	t.Helper()
	doc := f.pol.Doc
	doc.Agents = maps.Clone(doc.Agents)
	edit(&doc)
	roots := []ed25519.PublicKey{f.pat.Key.Public().(ed25519.PublicKey)}
	if _, err := f.r.WritePolicy(f.pat, doc, roots, 2); err != nil {
		t.Fatal(err)
	}
	pol, err := f.r.LoadPolicy(roots)
	if err != nil {
		t.Fatal(err)
	}
	f.pol = pol
}

// The import walks only through exits the importer's own roles may take.
func TestAnImportWalksOnlyThroughExitsItMayTake(t *testing.T) {
	f := setup(t)
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	if err := os.WriteFile(path, []byte(backupLines), 0o600); err != nil {
		t.Fatal(err)
	}
	f.repolicy(t, func(d *kernel.PolicyDoc) {
		d.Statuses = []kernel.StatusDef{
			{Name: "Todo", Stage: kernel.StageOpen, On: map[string]kernel.Transition{"CLAIM": {Target: "In Progress", Roles: []string{kernel.RoleVerifier}}}},
			{Name: "In Progress", Stage: kernel.StageActive},
			{Name: "Done", Stage: kernel.StageDone},
		}
	})
	rep, err := f.run(t, Options{From: path})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Statuses != 0 || rep.Omitted["status In Progress (no walk to it from Todo)"] != 1 {
		t.Fatalf("walked through an exit the importer may not take: %d %v", rep.Statuses, rep.Omitted)
	}
}

// A newcomer's own ticket, delegated in Linear to an agent app that matches
// no tafereel agent, is left without a delegate, so their agents may take
// it; a ticket whose assignee is unknown too stays held as an outsider.
func TestANewcomersImportLeavesTheirOwnDelegatedTicketsTakeable(t *testing.T) {
	f := setup(t)
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	lines := `{"id":"nc-1","identifier":"ENG-5","title":"Mine","description":"","url":"https://linear.app/x/ENG-5","updatedAt":"2026-11-19T10:00:00.000Z","state":{"type":"unstarted","name":"Todo"},"team":{"key":"ENG"},"priority":0,"assignee":{"name":"Pat Doe","email":"pat@example.org"},"delegate":{"name":"Some Agent App"},"labels":{"nodes":[]},"relations":{"nodes":[]},"comments":[]}
{"id":"nc-2","identifier":"ENG-6","title":"Theirs","description":"","url":"https://linear.app/x/ENG-6","updatedAt":"2026-11-19T10:00:00.000Z","state":{"type":"unstarted","name":"Todo"},"team":{"key":"ENG"},"priority":0,"assignee":{"name":"Nobody Known","email":"nobody@example.org"},"delegate":{"name":"Some Agent App"},"labels":{"nodes":[]},"relations":{"nodes":[]},"comments":[]}
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	f.repolicy(t, func(d *kernel.PolicyDoc) {
		d.Members = map[string]kernel.Member{"pat": {Name: "Pat Doe", Aliases: []string{kernel.AliasOf("pat@example.org")}}}
	})
	rep, err := f.run(t, Options{From: path})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Omitted["delegate (no agent with that alias; the assignee's agents may take it)"] != 1 || rep.Omitted["delegate (no agent with that alias)"] != 1 {
		t.Errorf("omitted %v", rep.Omitted)
	}
	st := f.state(t)
	mine := st.Tasks[TaskID("nc-1")]
	if mine.Fields["assignee"] != "pat" || mine.Fields["delegate"] != "" {
		t.Fatalf("the newcomer's ticket holds %v", mine.Fields)
	}
	if err := kernel.MayTake(mine, "v1@pat"); err != nil {
		t.Errorf("the newcomer's own agent may not take their ticket: %v", err)
	}
	theirs := st.Tasks[TaskID("nc-2")]
	if theirs.Fields["delegate"] != kernel.Outsider || kernel.MayTake(theirs, "v1@pat") == nil {
		t.Errorf("a stranger's delegated ticket is takeable: %v", theirs.Fields)
	}
}

// A Linear assignee no member's alias names is read as the directory entry
// with that Linear user, so an assignee a push wrote comes back as the same
// person; one in neither is still held as an outsider.
func TestAnImportedAssigneeIsFoundInTheDirectoryByLinearUser(t *testing.T) {
	f := Fill{Directory: &kernel.Directory{Entries: []kernel.DirectoryEntry{{ID: "robinexample", LinearID: "lu-m"}}}}
	if set, _, _ := f.issueFields(Issue{Assignee: &Ref{ID: "lu-m", Name: "robin"}}); set["assignee"] != "robinexample" {
		t.Fatalf("a directory person assigned in Linear reads as %q", set["assignee"])
	}
	if set, _, _ := f.issueFields(Issue{Assignee: &Ref{ID: "lu-x", Name: "stranger"}}); set["assignee"] != kernel.Outsider {
		t.Fatalf("someone in neither reads as %q", set["assignee"])
	}
}
