package linear

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// patchSection has the planner write text over section name of task, based
// on its current version.
func (f *fixture) patchSection(t *testing.T, task, name, text string, at int64) {
	t.Helper()
	cur := f.state(t).Tasks[task].Sections[name].Current.ID
	if _, err := f.r.Append(f.plan, 0, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: task, Section: name, Base: cur, Text: text}, at); err != nil {
		t.Fatal(err)
	}
}

// An agent's change to a section reaches the issue's description as an edit
// of that section's lines alone: every other line stays byte for byte as a
// person wrote it. A second push writes nothing. The next import reads the
// description back without a patch or a contest, even with the ticked box
// in Linear's own [X], file names made links, punctuation escaped and a
// word bolded, and a coworker's later
// edit in Linear supersedes the agent's version cleanly.
func TestAnAgentsSectionEditReachesTheDescriptionAndNothingElse(t *testing.T) {
	f, start := pushFixture(t)
	task := TaskID(strictID)
	before := f.srv.byID(strictID)["description"].(string)
	f.patchSection(t, task, "done-when", "- [x] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set", start+120)
	// A section of tafereel's own, which the description never held, stays in tafereel.
	if _, err := f.r.Append(f.plan, 0, kernel.Event{V: 1, Kind: kernel.KindPatch, Task: task, Section: "plan", Text: "try the vendor's batch endpoint"}, start+121); err != nil {
		t.Fatal(err)
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil {
		t.Fatal(err)
	}
	after := f.srv.byID(strictID)["description"].(string)
	if want := linearStores(strings.Replace(before, "- [ ] one rate call", "- [x] one rate call", 1)); after != want || !slices.Contains(f.srv.writes, "description ENG-1") || len(rep.Unplaced) != 0 {
		t.Fatalf("description after the push:\n%s\nwrites %v", after, f.srv.writes)
	}
	if err := SavePushed(f.r, rep.Pushed); err != nil {
		t.Fatal(err)
	}
	pushed, err := LoadPushed(f.r)
	if err != nil {
		t.Fatal(err)
	}
	n := len(f.srv.writes)
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, Pushed: pushed}); err != nil || len(f.srv.writes) != n {
		t.Fatalf("a second push wrote %v: %v", f.srv.writes[n:], err)
	}
	imp, err := f.run(t, Options{Team: "ENG", Full: true})
	st := f.state(t)
	if err != nil || len(st.Tasks[task].Contested) != 0 || st.Tasks[task].Sections["done-when"].Current.By != f.plan.Agent {
		t.Fatalf("reading the pushed description back: %+v %v, contests %d", imp, err, len(st.Tasks[task].Contested))
	}
	n = len(f.srv.writes)
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, Pushed: pushed}); err != nil || len(f.srv.writes) != n {
		t.Fatalf("a push after the import read it back wrote %v: %v", f.srv.writes[n:], err)
	}
	// A coworker ticks the other line in Linear.
	is := f.srv.byID(strictID)
	is["description"] = strings.Replace(after, "- [ ] shipping step", "- [x] shipping step", 1)
	is["updatedAt"] = "2026-12-02T00:00:00.000Z"
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	dw := f.state(t).Tasks[task]
	if len(dw.Contested) != 0 || !strings.Contains(dw.Sections["done-when"].Current.Text, "- [x] shipping step") {
		t.Fatalf("the coworker's edit after the push: contests %d, done-when %q", len(dw.Contested), dw.Sections["done-when"].Current.Text)
	}
}

// A description edited in Linear since the import read it is left alone:
// the change waits for the next import to bring that edit in first.
func TestASectionEditWaitsWhileLinearHoldsAnEditTheImportHasNotRead(t *testing.T) {
	f, start := pushFixture(t)
	f.patchSection(t, TaskID(strictID), "done-when", "- [x] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set", start+120)
	is := f.srv.byID(strictID)
	is["description"] = is["description"].(string) + "\n\nA coworker's late note."
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil || slices.Contains(f.srv.writes, "description ENG-1") || !slices.Equal(rep.Waiting, []string{"ENG-1"}) {
		t.Fatalf("a push over an unread Linear edit: writes %v, waiting %v, %v", f.srv.writes, rep.Waiting, err)
	}
}

// Linear can change a description without moving its updatedAt past the
// import's cursor. The push that left the issue waiting marks it, the next
// import from the cursor reads it by id, and the push after that writes
// the agent's edit instead of waiting on every tick.
func TestAnIssueThePushLeftWaitingIsReadByTheNextImportEvenWhenItsUpdatedAtIsBehindTheCursor(t *testing.T) {
	f, start := pushFixture(t)
	f.patchSection(t, TaskID(strictID), "done-when", "- [x] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set", start+120)
	is := f.srv.byID(strictID)
	is["description"] = is["description"].(string) + "\n\nA coworker's late note."
	cursor, _ := LoadCursor(f.r, "ENG")
	if !parse(is["updatedAt"].(string)).Before(parse(cursor)) {
		t.Fatalf("the issue's updatedAt %v is not behind the cursor %v", is["updatedAt"], cursor)
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil || !slices.Equal(rep.Waiting, []string{"ENG-1"}) {
		t.Fatalf("waiting %v, %v", rep.Waiting, err)
	}
	if err := SavePushed(f.r, rep.Pushed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	if src := f.state(t).Tasks[TaskID(strictID)].Sections["source"].Current.Text; !strings.Contains(src, descHash(is["title"].(string), is["description"].(string))) {
		t.Fatalf("the import did not read the waiting issue again; source:\n%s", src)
	}
	pushed, err := LoadPushed(f.r)
	if err != nil {
		t.Fatal(err)
	}
	rep, err = f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, Pushed: pushed})
	if err != nil || len(rep.Waiting) != 0 || !slices.Contains(f.srv.writes, "description ENG-1") {
		t.Fatalf("the push after that import: writes %v, waiting %v, %v", f.srv.writes, rep.Waiting, err)
	}
	if m, _ := loadCursors(f.r); m[waitingKey("ENG", strictID)] != "" {
		t.Fatal("the import kept the waiting mark of an issue it read")
	}
}

// An agent's write to source, the import's mirror of the issue, leaves
// every later import of it contested, so source's current text is the
// agent's. A push still compares Linear's description with the hash the
// import last read, and writes the agent's section edit instead of
// waiting on it forever.
func TestAPushIsNotHeldByAnAgentsWriteToTheSourceSection(t *testing.T) {
	f, start := pushFixture(t)
	task := TaskID(strictID)
	f.patchSection(t, task, "source", "notes an agent kept in the wrong section", start+100)
	is := f.srv.byID(strictID)
	is["description"] = is["description"].(string) + "\n\nA coworker's late note."
	is["updatedAt"] = "2026-12-02T00:00:00.000Z"
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	st := f.state(t)
	if !slices.ContainsFunc(st.Tasks[task].Contested, func(c kernel.Contest) bool { return c.Section == "source" && c.Proposed.By == f.imp.Agent }) {
		t.Fatalf("the re-import left no contest on source: %+v", st.Tasks[task].Contested)
	}
	f.patchSection(t, task, "done-when", "- [x] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set", start+120)
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil || !slices.Contains(f.srv.writes, "description ENG-1") || len(rep.Waiting) != 0 {
		t.Fatalf("a push after an agent wrote source: writes %v, waiting %v, %v", f.srv.writes, rep.Waiting, err)
	}
}

// On a task whose source an agent wrote, every later import of a changed
// issue proposes source again on its own last proposal. Those proposals
// revise one open contest instead of piling up one per Linear change.
func TestTheImportersRepeatedSourceProposalsOnAnAgentFiledTaskLeaveOneOpenContest(t *testing.T) {
	f, start := pushFixture(t)
	task := TaskID(strictID)
	f.patchSection(t, task, "source", "notes an agent kept in the wrong section", start+100)
	is := f.srv.byID(strictID)
	for i, at := range []string{"2026-12-02T00:00:00.000Z", "2026-12-03T00:00:00.000Z", "2026-12-04T00:00:00.000Z"} {
		is["description"] = is["description"].(string) + fmt.Sprintf("\n\nA coworker's note %d.", i)
		is["updatedAt"] = at
		if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
			t.Fatal(err)
		}
	}
	var src []kernel.Contest
	for _, c := range f.state(t).Tasks[task].Contested {
		if c.Section == "source" {
			src = append(src, c)
		}
	}
	if len(src) != 1 || src[0].Proposed.By != f.imp.Agent || !strings.Contains(src[0].Proposed.Text, descHash(is["title"].(string), is["description"].(string))) {
		t.Fatalf("three imports of a changed issue left source contests %+v", src)
	}
}

// A change that cannot be placed without touching other lines, such as a
// new title, is posted once as a comment and the description left alone.
func TestASectionChangeThatCannotBePlacedIsPostedOnceAsAComment(t *testing.T) {
	f, start := pushFixture(t)
	f.patchSection(t, TaskID(strictID), "spec", "Cache every rate lookup\n\nImpact: checkout pages load faster for every shopper.", start+120)
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil || slices.Contains(f.srv.writes, "description ENG-1") || !slices.Equal(rep.Unplaced, []string{"ENG-1 spec"}) {
		t.Fatalf("an unplaceable change: writes %v, report %+v, %v", f.srv.writes, rep, err)
	}
	n := len(f.srv.comments[strictID])
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start}); err != nil || len(f.srv.comments[strictID]) != n {
		t.Fatalf("the unplaced change was posted again: %v", err)
	}
}

// A checklist that sits in the description with no Done when heading is
// ticked in place at its own indentation, a line added under it lands after
// it, a section the description lacks is added under its heading, and a
// body for a spec that was only a title leads the description.
func TestASectionChangeIsPlacedWhereTheLinesAre(t *testing.T) {
	d := "Load it below the fold.\n\n  - [ ] first paint no longer waits on it\n\n```\n- [ ] inside a fence, not a check\n```"
	got, ok := place("T", d, "done-when", "- [ ] first paint no longer waits on it", "- [x] first paint no longer waits on it\n- [ ] no layout shift")
	want := "Load it below the fold.\n\n  - [x] first paint no longer waits on it\n  - [ ] no layout shift\n\n```\n- [ ] inside a fence, not a check\n```"
	if !ok || got != want {
		t.Fatalf("checklist without a heading (%v):\n%s", ok, got)
	}
	got, ok = place("T", "Load it below the fold.", "cause", "", "The widget fetches on mount.")
	if !ok || got != "Load it below the fold.\n\n## Cause\nThe widget fetches on mount." {
		t.Fatalf("a new section (%v):\n%s", ok, got)
	}
	got, ok = place("T", "## Observed\nIt fails.", "spec", "T", "T\nImpact: none for visitors.")
	if !ok || got != "Impact: none for visitors.\n\n## Observed\nIt fails." {
		t.Fatalf("a body for a spec that was only a title (%v):\n%s", ok, got)
	}
	got, ok = place("T", "", "spec", "T", "T\nImpact: none for visitors.")
	if !ok || got != "Impact: none for visitors." {
		t.Fatalf("a body for a spec in an empty description (%v):\n%q", ok, got)
	}

	// A title too long for Linear leads the description whole, so the spec's
	// body is patched below it.
	long := strings.TrimSpace(strings.Repeat("word ", maxTitle/5+10))
	short, _ := shorten(long)
	got, ok = place(short, long+"\n\nAdd a script.\n\n## Observed\nIt fails.", "spec", long+"\n\nAdd a script.", long+"\n\nAdd a script.\nImpact: none for visitors.")
	if want := long + "\n\nAdd a script.\nImpact: none for visitors.\n\n## Observed\nIt fails."; !ok || got != want {
		t.Fatalf("a spec body under a title Linear cut short (%v):\n%s", ok, got)
	}
}

// A section pushed before is found in the description as Linear stored it,
// escaped and with its ticks in capitals, so a later edit to it is placed
// and not posted as a comment.
func TestASectionIsPlacedOverLinearsRewriteOfItsLastPush(t *testing.T) {
	facts := "\n\n<!-- facts:begin -->\nleave me\n<!-- facts:end -->"
	pushed := "- [x] lints config/**\n- [ ] a fork gets its identity" + facts
	d := "Intro.\n\n## Done when\n\n- [X] lints config/\\*\\*\n- [ ] a fork gets its identity\n\n<!-- facts:begin -->\nleave me\n<!-- facts:end -->"
	now := "- [x] lints config/**\n- [x] a fork gets its identity · run:42" + facts
	got, ok := place("T", d, "done-when", pushed, now)
	want := "Intro.\n\n## Done when\n\n- [X] lints config/\\*\\*\n- [x] a fork gets its identity · run:42\n\n<!-- facts:begin -->\nleave me\n<!-- facts:end -->"
	if !ok || got != want {
		t.Fatalf("not placed over Linear's rewrite (%v):\n%s", ok, got)
	}
	// A line that would start a section of its own reads back as another
	// section, so it is not placed.
	if got, ok := place("T", d, "done-when", pushed, "- [x] lints config/**\n## Cause\nit was slow"+facts); ok {
		t.Fatalf("placed a line that starts a new section:\n%s", got)
	}
}

// A line the section shares with another part of the description is never
// edited in the wrong place: the change lands in its own section or not at
// all.
func TestASectionChangeNeverEditsAnotherSectionsCopyOfALine(t *testing.T) {
	d := "Steps people tried:\n\n- [ ] restart the worker\n\n## Done when\n\n- [ ] restart the worker"
	want := "Steps people tried:\n\n- [ ] restart the worker\n\n## Done when\n\n- [x] restart the worker"
	if got, ok := place("T", d, "done-when", "- [ ] restart the worker", "- [x] restart the worker"); ok && got != want {
		t.Fatalf("edited the wrong copy:\n%s", got)
	}
}

// A Linear edit to a section that was pushed and then edited again in
// tafereel lands as one contest. The next import, reading the same text,
// sees that its own open proposal already says it and plans nothing; a
// newer Linear edit revises that proposal, still one contest. An
// import that compared against the pushed version instead filed the same
// contest on every bridge tick.
func TestAnImportDoesNotReproposeTextItsOpenContestHolds(t *testing.T) {
	f, start := pushFixture(t)
	task := TaskID(strictID)
	f.patchSection(t, task, "done-when", "- [x] one rate call per checkout\n- [ ] shipping step p95 under 300 ms in tests of deploy.sh with RATE*_BASE set", start+120)
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil {
		t.Fatal(err)
	}
	if err := SavePushed(f.r, rep.Pushed); err != nil {
		t.Fatal(err)
	}
	// tafereel moves the section on before the coworker's edit is read.
	f.patchSection(t, task, "done-when", "- [x] one rate call per checkout\n- [ ] shipping step p95 under 250 ms in tests of deploy.sh with RATE*_BASE set", start+180)
	is := f.srv.byID(strictID)
	after := is["description"].(string)
	is["description"] = strings.Replace(after, "- [ ] shipping step", "- [x] shipping step", 1)
	is["updatedAt"] = "2026-12-02T00:00:00.000Z"
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if c := f.state(t).Tasks[task].Contested; len(c) != 1 || c[0].Section != "done-when" {
		t.Fatalf("the coworker's edit should land as one contest: %+v", c)
	}
	before := f.tip(t)
	for i := 0; i < 2; i++ {
		if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || rep.Patched != 0 {
			t.Fatalf("import %d offered its open proposal again: %+v %v", i+2, rep, err)
		}
	}
	if f.tip(t) != before || len(f.state(t).Tasks[task].Contested) != 1 {
		t.Fatalf("re-imports wrote something: contests %d", len(f.state(t).Tasks[task].Contested))
	}
	// A newer Linear edit is still brought in, once, on the open proposal.
	first := f.state(t).Tasks[task].Contested[0].Proposed.ID
	newer := strings.Replace(is["description"].(string), "300 ms", "200 ms", 1)
	if newer == is["description"] {
		t.Fatal("the test's Linear edit changed nothing")
	}
	is["description"] = newer
	is["updatedAt"] = "2026-12-03T00:00:00.000Z"
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if c := f.state(t).Tasks[task].Contested; len(c) != 1 || c[0].Proposed.Supersedes != first || !strings.Contains(c[0].Proposed.Text, "200 ms") {
		t.Fatalf("the newer edit should revise the open proposal %s, still one contest: %+v", first, c)
	}
}
