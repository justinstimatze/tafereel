package kernel

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// Only a person in the current policy writes an objective. An agent is
// refused at write, and an agent-signed version pushed onto the ref by hand
// is skipped on read, leaving the person's version standing.
func TestOnlyPeopleWriteObjectives(t *testing.T) {
	f := newFleet(t, map[string][]string{"p1@casey": {RolePlanner}})
	pol := f.policy(t)
	o := Objective{V: 1, Title: "ship it", Budget: 5}
	if _, err := f.r.WriteObjective(f.agents["p1@casey"], "ship", o, pol, 20); err == nil {
		t.Fatal("an agent wrote an objective")
	}
	if _, err := f.r.WriteObjective(f.people["casey"], "ship", o, pol, 21); err != nil {
		t.Fatal(err)
	}
	// Forge: the planner signs a version raising the budget and moves the ref.
	ref := ObjectivePrefix + "ship"
	parent := f.r.resolve(ref)
	blob, _ := f.r.git(`{"v":1,"title":"ship it","budget":999}`, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	forged, err := f.r.signedCommit(f.agents["p1@casey"], strings.TrimSpace(tree), parent, "x\n", 22)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", ref, forged, parent); err != nil {
		t.Fatal(err)
	}
	got, err := f.r.Objectives(pol)
	if err != nil {
		t.Fatal(err)
	}
	if got["ship"].Budget != 5 {
		t.Fatalf("forged version counted: %+v", got["ship"])
	}
}

// Once an objective's tasks carry its budget of file and patch events, the
// next one is refused before it is written, is orphaned if written anyway,
// and the state raises a budget decision. Evidence still lands, so a worker
// at the limit can report.
func TestSpendPastBudgetIsRefusedAndRaisesADecision(t *testing.T) {
	f := newFleet(t, map[string][]string{"p1@casey": {RolePlanner, RoleWorker}})
	pol := f.policy(t)
	p := f.agents["p1@casey"]
	if _, err := f.r.WriteObjective(f.people["casey"], "ship", Objective{V: 1, Title: "ship", Budget: 2}, pol, 20); err != nil {
		t.Fatal(err)
	}
	fileID := mustAppend(t, f.r, p, Event{V: 1, Kind: KindFile, Task: "t1", Objective: "ship", Sections: map[string]string{"spec": "a"}}, 30)
	read := func() *State {
		st, _, err := NewReader(f.r, pol).Read()
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	mustAppend(t, f.r, p, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Base: fileID, Text: "b"}, 31)
	st := read()
	if len(st.Decisions) != 1 || st.Decisions[0].Objective != "ship" || st.Spend["ship"].Spent != 2 {
		t.Fatalf("at the limit: spend %+v decisions %+v", st.Spend, st.Decisions)
	}
	if err := CheckBudget(st, Event{Kind: KindPatch, Task: "t1"}); !errors.Is(err, ErrOverBudget) {
		t.Fatalf("a patch past the budget was not refused before writing: %v", err)
	}
	if err := CheckBudget(st, Event{Kind: KindEvidence, Task: "t1"}); err != nil {
		t.Fatalf("evidence refused for budget: %v", err)
	}
	cur := st.Tasks["t1"].Sections["spec"].Current.ID
	over := mustAppend(t, f.r, p, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Base: cur, Text: "c"}, 32)
	mustAppend(t, f.r, p, Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "ran it"}, 33)
	st = read()
	if st.Tasks["t1"].Sections["spec"].Current.Text != "b" {
		t.Fatal("a patch past the budget landed")
	}
	if len(st.Tasks["t1"].Evidence) != 1 {
		t.Fatal("evidence at the limit was dropped")
	}
	found := false
	for _, o := range st.Orphans {
		found = found || (o.ID == over && strings.Contains(o.Reason, "over budget"))
	}
	if !found || !strings.Contains(st.Decisions[0].Why, "1 write(s) refused") {
		t.Fatalf("over-budget patch not named: orphans %+v decisions %+v", st.Orphans, st.Decisions)
	}
	// A person raises the budget: the refused patch now counts, and the
	// decision clears.
	if _, err := f.r.WriteObjective(f.people["casey"], "ship", Objective{V: 1, Title: "ship", Budget: 10}, pol, 40); err != nil {
		t.Fatal(err)
	}
	st = read()
	if st.Tasks["t1"].Sections["spec"].Current.Text != "c" || len(st.Decisions) != 0 {
		t.Fatalf("raised budget: spec %q decisions %+v", st.Tasks["t1"].Sections["spec"].Current.Text, st.Decisions)
	}
}

// Which writes a budget refuses depends on the set of events alone.
func TestBudgetFoldIsDeterministic(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("a"), newSigner("b")
	keys := keysOf(a, b)
	mustAppend(t, r, a, Event{V: 1, Kind: KindFile, Task: "t1", Objective: "o", Sections: map[string]string{"spec": "x"}}, 10)
	for i := 0; i < 6; i++ {
		s := a
		if i%2 == 1 {
			s = b
		}
		mustAppend(t, r, s, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "note" + string(rune('a'+i)), Text: "y"}, int64(11+i/2))
	}
	evs, _ := read(t, r, keys)
	opts := Opts{Objectives: map[string]Objective{"o": {V: 1, Title: "o", Budget: 4}}}
	want := string(FoldWith(evs, opts).JSON())
	for i := 0; i < 20; i++ {
		rand.Shuffle(len(evs), func(x, y int) { evs[x], evs[y] = evs[y], evs[x] })
		if got := string(FoldWith(evs, opts).JSON()); got != want {
			t.Fatal("budget fold depends on event order")
		}
	}
}

// An objective names the record it mirrors in another system by that
// system's id. The refs ride in the person-signed version; a version
// written before refs existed still folds; a malformed ref is refused
// before anything is written.
func TestAnObjectivesRefsAreSignedWithItAndAnOldVersionStillFolds(t *testing.T) {
	f := newFleet(t, nil)
	pol := f.policy(t)
	// The bytes a binary from before refs writes.
	ref := ObjectivePrefix + "old"
	blob, _ := f.r.git(`{"v":1,"title":"from before refs","budget":3}`, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	c, err := f.r.signedCommit(f.people["casey"], strings.TrimSpace(tree), "", "x\n", 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", ref, c); err != nil {
		t.Fatal(err)
	}
	refs := map[string]string{"notion": "0f3a9c1e2b7d4e5f8a6b9c0d1e2f3a4b", "linear": "6b1e7c2a-0000-4000-8000-000000000001"}
	if _, err := f.r.WriteObjective(f.people["casey"], "ship", Objective{V: 1, Title: "ship it", Refs: refs}, pol, 21); err != nil {
		t.Fatal(err)
	}
	got, err := f.r.Objectives(pol)
	if err != nil {
		t.Fatal(err)
	}
	if o := got["old"]; o.Title != "from before refs" || o.Budget != 3 || o.Refs != nil {
		t.Fatalf("a version from before refs: %+v", o)
	}
	if o := got["ship"]; o.Refs["notion"] != refs["notion"] || o.Refs["linear"] != refs["linear"] || len(o.Refs) != 2 {
		t.Fatalf("refs did not round-trip: %+v", o)
	}
	many := map[string]string{}
	for i := range MaxRefs + 1 {
		many[fmt.Sprintf("sys%d", i)] = "x"
	}
	for name, bad := range map[string]map[string]string{
		"an upper-case system": {"Notion": "abc"},
		"an empty id":          {"notion": ""},
		"an id with a space":   {"notion": "a b"},
		"an id too long":       {"notion": strings.Repeat("a", 201)},
		"too many systems":     many,
	} {
		if _, err := f.r.WriteObjective(f.people["casey"], "bad", Objective{V: 1, Title: "t", Refs: bad}, pol, 22); err == nil {
			t.Errorf("%s was written", name)
		}
	}
}

// writeRawObjective signs body as the next version of objective id, as a
// build with fields this one lacks would write it.
func writeRawObjective(t *testing.T, f *fleet, id, body string, at int64) {
	t.Helper()
	ref := ObjectivePrefix + id
	parent := f.r.resolve(ref)
	blob, _ := f.r.git(body, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	c, err := f.r.signedCommit(f.people["casey"], strings.TrimSpace(tree), parent, "x\n", at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", ref, c); err != nil {
		t.Fatal(err)
	}
}

// A version a newer build wrote, with fields this build does not know, is
// still the objective's current version: the known fields read, matched
// without case as encoding/json matches them, and the unknown ones are named.
func TestAnObjectiveVersionWithAFieldThisBuildDoesNotKnowStillFolds(t *testing.T) {
	f := newFleet(t, nil)
	pol := f.policy(t)
	if _, err := f.r.WriteObjective(f.people["casey"], "ship", Objective{V: 1, Title: "ship it"}, pol, 20); err != nil {
		t.Fatal(err)
	}
	writeRawObjective(t, f, "ship", `{"v":1,"title":"ship it by spring","Budget":4,"due":"2027-03-01","Owner":"ana"}`, 21)
	got, err := f.r.Objectives(pol)
	if err != nil {
		t.Fatal(err)
	}
	if o := got["ship"]; o.Title != "ship it by spring" || o.Budget != 4 || strings.Join(o.Unknown, ",") != "Owner,due" {
		t.Fatalf("the newer version: %+v", o)
	}
}

// An edit from this build of an objective whose current version carries
// fields it does not know is refused, naming them: it would sign a version
// that drops them. Every writer goes through WriteObjective.
func TestEditingAnObjectiveWithUnknownFieldsIsRefusedUntilUpgraded(t *testing.T) {
	f := newFleet(t, nil)
	pol := f.policy(t)
	writeRawObjective(t, f, "ship", `{"v":1,"title":"ship it","due":"2027-03-01"}`, 20)
	_, err := f.r.WriteObjective(f.people["casey"], "ship", Objective{V: 1, Title: "ship it sooner"}, pol, 21)
	if err == nil || !strings.Contains(err.Error(), "fields this build does not know (due); upgrade tafereel") {
		t.Fatalf("the edit: %v", err)
	}
	if got, _ := f.r.Objectives(pol); got["ship"].Title != "ship it" {
		t.Fatalf("the objective changed: %+v", got["ship"])
	}
	if _, err := f.r.WriteObjective(f.people["casey"], "other", Objective{V: 1, Title: "other"}, pol, 22); err != nil {
		t.Fatalf("an objective without unknown fields: %v", err)
	}
}

// An objective's newest update carries a health from a fixed list, and
// says who wrote it and when: the oldest version that carries it
// unchanged, so an edit to another field keeps both, and a new update
// takes its own.
func TestAnObjectiveUpdateHasAHealthFromAFixedListAndKeepsItsAuthorAcrossOtherEdits(t *testing.T) {
	f := newFleet(t, map[string][]string{"p1@casey": {RolePlanner}})
	pol := f.policy(t)
	casey := f.people["casey"]
	o := Objective{V: 1, Title: "ship it"}
	for _, bad := range []*Update{{Health: "fine", Text: "all good"}, {Health: "on-track", Text: "  "}, {Health: "on-track", Text: strings.Repeat("x", UpdateMax+1)}} {
		o.Update = bad
		if _, err := f.r.WriteObjective(casey, "ship", o, pol, 20); err == nil {
			t.Fatalf("an update %+v was written", *bad)
		}
	}
	o.Update = &Update{Health: "at-risk", Text: "the cache migration slipped\nmore later"}
	if _, err := f.r.WriteObjective(casey, "ship", o, pol, 21); err != nil {
		t.Fatal(err)
	}
	o.Title = "ship it soon"
	if _, err := f.r.WriteObjective(casey, "ship", o, pol, 22); err != nil {
		t.Fatal(err)
	}
	got, err := f.r.Objectives(pol)
	if err != nil {
		t.Fatal(err)
	}
	if u := got["ship"].Update; u == nil || u.Health != "at-risk" || u.By != "casey" || u.At != 21 || got["ship"].Title != "ship it soon" {
		t.Fatalf("after a title edit the update reads %+v", u)
	}
	o.Update = &Update{Health: "on-track", Text: "migration landed"}
	if _, err := f.r.WriteObjective(casey, "ship", o, pol, 23); err != nil {
		t.Fatal(err)
	}
	again, _ := f.r.Objectives(pol)
	if u := again["ship"].Update; u == nil || u.Health != "on-track" || u.At != 23 {
		t.Fatalf("a new update reads %+v", u)
	}
	twice, _ := f.r.Objectives(pol)
	if *twice["ship"].Update != *again["ship"].Update {
		t.Fatal("the same refs read twice give different updates")
	}
}

// A planner sets objectives and posts their status updates but never moves
// a budget: a write that does is refused, a forged version that does is
// skipped on read, and a worker writes none.
func TestAPlannerSetsObjectivesButNeverTheirBudget(t *testing.T) {
	f := newFleet(t, map[string][]string{"p1@casey": {RolePlanner}, "w1@casey": {RoleWorker}})
	pol := f.policy(t)
	planner := f.agents["p1@casey"]
	base := Objective{V: 1, Title: "ship it", Budget: 5}
	if _, err := f.r.WriteObjective(planner, "funded", Objective{V: 1, Title: "with a budget", Budget: 5}, pol, 20); err == nil {
		t.Fatal("a planner created an objective with a budget")
	}
	if _, err := f.r.WriteObjective(planner, "draft", Objective{V: 1, Title: "drafted by a planner", Rank: 2}, pol, 20); err != nil {
		t.Fatalf("a planner could not create an objective without a budget: %v", err)
	}
	if got, _ := f.r.Objectives(pol); got["draft"].Rank != 2 || got["draft"].Owner != "casey" {
		t.Fatalf("the planner's objective did not count, or its owner is not its person: %+v", got["draft"])
	}
	if _, err := f.r.WriteObjective(f.people["casey"], "ship", base, pol, 21); err != nil {
		t.Fatal(err)
	}
	up := base
	up.Update = &Update{Health: "at-risk", Text: "two tasks stalled on access"}
	if _, err := f.r.WriteObjective(f.agents["w1@casey"], "ship", up, pol, 22); err == nil {
		t.Fatal("a worker posted a status update")
	}
	widened := up
	widened.Budget = 999
	if _, err := f.r.WriteObjective(planner, "ship", widened, pol, 22); err == nil {
		t.Fatal("a planner raised the budget along with its update")
	}
	if _, err := f.r.WriteObjective(planner, "ship", up, pol, 23); err != nil {
		t.Fatal(err)
	}
	got, _ := f.r.Objectives(pol)
	if u := got["ship"].Update; u == nil || u.By != "p1@casey" || u.At != 23 || u.Health != "at-risk" || got["ship"].Owner != "casey" {
		t.Fatalf("after a planner's update: %+v %+v", got["ship"], u)
	}
	// A new text with the same health is a new update, with its own time.
	up.Update = &Update{Health: "at-risk", Text: "one task still stalled"}
	if _, err := f.r.WriteObjective(planner, "ship", up, pol, 24); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.r.Objectives(pol); got["ship"].Update.At != 24 {
		t.Fatalf("a changed text kept the old update's time: %+v", got["ship"].Update)
	}
	// Forge: the planner signs a version that raises the budget along with
	// an update, and moves the ref past the write-side check.
	ref := ObjectivePrefix + "ship"
	parent := f.r.resolve(ref)
	blob, _ := f.r.git(`{"v":1,"title":"ship it","budget":999,"update":{"health":"on-track","text":"all good"}}`, "hash-object", "-w", "--stdin")
	tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	forged, err := f.r.signedCommit(planner, strings.TrimSpace(tree), parent, "x\n", 25)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", ref, forged, parent); err != nil {
		t.Fatal(err)
	}
	got, _ = f.r.Objectives(pol)
	if got["ship"].Budget != 5 || got["ship"].Update.Text != "one task still stalled" {
		t.Fatalf("a planner's forged budget counted: %+v %+v", got["ship"], got["ship"].Update)
	}
	// A worker's update, forged onto the ref, changes nothing either.
	parent = f.r.resolve(ref)
	blob, _ = f.r.git(`{"v":1,"title":"ship it","budget":5,"update":{"health":"on-track","text":"a worker says fine"}}`, "hash-object", "-w", "--stdin")
	tree, _ = f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	forged, err = f.r.signedCommit(f.agents["w1@casey"], strings.TrimSpace(tree), parent, "x\n", 26)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", ref, forged, parent); err != nil {
		t.Fatal(err)
	}
	if got, _ = f.r.Objectives(pol); got["ship"].Update.Text != "one task still stalled" {
		t.Fatalf("a worker's forged update counted: %+v", got["ship"].Update)
	}
	// A write is judged against the newest valid version, as a reader judges
	// it, not against the forged one on the tip: keeping budget 5 passes.
	parent = f.r.resolve(ref)
	blob, _ = f.r.git(`{"v":1,"title":"ship it","budget":999}`, "hash-object", "-w", "--stdin")
	tree, _ = f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
	if forged, err = f.r.signedCommit(planner, strings.TrimSpace(tree), parent, "x\n", 27); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.git("", "update-ref", ref, forged, parent); err != nil {
		t.Fatal(err)
	}
	up.Update = &Update{Health: "on-track", Text: "unstalled"}
	if _, err := f.r.WriteObjective(planner, "ship", up, pol, 28); err != nil {
		t.Fatalf("a planner's write over a skipped version was refused: %v", err)
	}
	if got, _ := f.r.Objectives(pol); got["ship"].Update.Text != "unstalled" || got["ship"].Budget != 5 {
		t.Fatalf("a planner's write over a skipped version did not count: %+v", got["ship"])
	}
}

// A planner edits its own person's objectives, their repos included, and on
// another person's objective it posts a status update and nothing more: on
// write and, for a forged version, on read.
func TestAPlannerSetsItsPersonsReposButLeavesOtherPeoplesObjectivesAlone(t *testing.T) {
	f := newFleet(t, map[string][]string{"p1@casey": {RolePlanner}})
	pol := f.policy(t)
	planner := f.agents["p1@casey"]
	if _, err := f.r.WriteObjective(planner, "wide", Objective{V: 1, Title: "reaches out", Repos: []string{"acme/lib"}}, pol, 10); err != nil {
		t.Fatalf("a planner could not create an objective with repos: %v", err)
	}
	ours := Objective{V: 1, Title: "ours", Repos: []string{"acme/app"}}
	theirs := Objective{V: 1, Title: "theirs"}
	if _, err := f.r.WriteObjective(f.people["casey"], "ours", ours, pol, 11); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.WriteObjective(f.people["alex"], "theirs", theirs, pol, 11); err != nil {
		t.Fatal(err)
	}
	ranked := ours
	ranked.Rank = 1
	if _, err := f.r.WriteObjective(planner, "ours", ranked, pol, 12); err != nil {
		t.Fatalf("a planner could not rank its person's objective: %v", err)
	}
	more := ranked
	more.Repos = []string{"acme/app", "evil/mine"}
	if _, err := f.r.WriteObjective(planner, "ours", more, pol, 13); err != nil {
		t.Fatalf("a planner could not add a repo to its person's objective: %v", err)
	}
	retitled := theirs
	retitled.Title = "now casey's priority"
	retitled.Rank = 1
	if _, err := f.r.WriteObjective(planner, "theirs", retitled, pol, 13); err == nil {
		t.Fatal("a planner edited another person's objective")
	}
	up := theirs
	up.Update = &Update{Health: "at-risk", Text: "blocked on casey's work"}
	if _, err := f.r.WriteObjective(planner, "theirs", up, pol, 14); err != nil {
		t.Fatalf("a planner could not post an update on another person's objective: %v", err)
	}
	forge := func(id, body string, at int64) {
		t.Helper()
		ref := ObjectivePrefix + id
		parent := f.r.resolve(ref)
		blob, _ := f.r.git(body, "hash-object", "-w", "--stdin")
		tree, _ := f.r.git("100644 blob "+strings.TrimSpace(blob)+"\tobjective.json\n", "mktree")
		c, err := f.r.signedCommit(planner, strings.TrimSpace(tree), parent, "x\n", at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.r.git("", "update-ref", ref, c, parent); err != nil {
			t.Fatal(err)
		}
	}
	forge("ours", `{"v":1,"title":"ours","rank":1,"repos":["acme/app","evil/mine"],"budget":9}`, 15)
	forge("theirs", `{"v":1,"title":"theirs","rank":1,"update":{"health":"at-risk","text":"blocked on casey's work"}}`, 15)
	got, _ := f.r.Objectives(pol)
	if got["ours"].Budget != 0 || len(got["ours"].Repos) != 2 || got["ours"].Rank != 1 {
		t.Fatalf("a planner's forged budget counted, or its repos and rank did not: %+v", got["ours"])
	}
	if got["theirs"].Rank != 0 || got["theirs"].Owner != "alex" || got["theirs"].Update == nil {
		t.Fatalf("a planner's forged edit of another person's objective counted: %+v", got["theirs"])
	}
}
