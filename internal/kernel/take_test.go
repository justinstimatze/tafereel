package kernel

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func taskWith(id string, fields map[string]string, labels ...string) *Task {
	t := &Task{ID: id, Fields: fields}
	if len(labels) > 0 {
		t.Lists = map[string][]string{"labels": labels}
	}
	return t
}

// A delegated task is its delegate's alone, even for the assignee's other
// agents; an assigned one is for the assignee and, when that is a person,
// the person's agents; an unassigned one is anyone's.
func TestATaskDelegatedOrAssignedIsTakenOnlyByItsOwn(t *testing.T) {
	cases := []struct {
		fields map[string]string
		agent  string
		ok     bool
	}{
		{nil, "w1@casey", true},
		{map[string]string{"assignee": "casey"}, "w1@casey", true},
		{map[string]string{"assignee": "alex"}, "w1@casey", false},
		{map[string]string{"assignee": "w2@casey"}, "w1@casey", false},
		{map[string]string{"assignee": "w2@casey"}, "w2@casey", true},
		{map[string]string{"delegate": "w2@casey"}, "w2@casey", true},
		{map[string]string{"assignee": "casey", "delegate": "w2@casey"}, "w1@casey", false},
		{map[string]string{"assignee": "alex", "delegate": "w1@casey"}, "w1@casey", true},
	}
	for _, c := range cases {
		err := MayTake(taskWith("t1", c.fields), c.agent)
		if (err == nil) != c.ok {
			t.Errorf("%s on %v: %v", c.agent, c.fields, err)
		}
	}
}

// ClaimNext offers an agent's own work first (delegated to it, then
// assigned to it or its person), then unassigned work by priority; it never
// offers work held for someone else, honours labels and mine, and when
// nothing is left it says how much was held for others or filtered out.
func TestClaimNextOffersAnAgentsOwnWorkFirstAndNeverSomeoneElses(t *testing.T) {
	r := newRepo(t)
	p, w1 := newSigner("p@casey"), newSigner("w1@casey")
	keys := keysOf(p, w1)
	st := &State{Tasks: map[string]*Task{
		"open-hi":   taskWith("open-hi", nil),
		"labelled":  taskWith("labelled", nil, "api", "infra"),
		"mine":      taskWith("mine", map[string]string{"assignee": "casey"}),
		"delegated": taskWith("delegated", map[string]string{"delegate": "w1@casey"}),
		"alex":      taskWith("alex", map[string]string{"assignee": "alex"}),
		"w2":        taskWith("w2", map[string]string{"delegate": "w2@casey"}),
	}}
	for id, prio := range map[string]int{"open-hi": 9, "labelled": 5, "mine": 1, "delegated": 0, "alex": 99, "w2": 99} {
		if err := r.MakeReady(keys, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
	}
	take := func(pk Pick) string {
		l, err := r.ClaimNext(w1, st, pk, 60, 120, keys)
		if err != nil {
			return err.Error()
		}
		return l.Task
	}
	if got := take(Pick{Labels: []string{"api"}}); got != "labelled" {
		t.Fatalf("labels api took %s", got)
	}
	var order []string
	for range 3 {
		order = append(order, take(Pick{Mine: true}))
	}
	if order[0] != "delegated" || order[1] != "mine" || !strings.Contains(order[2], "outside what you asked for") {
		t.Fatalf("mine took %v", order)
	}
	if got := take(Pick{}); got != "open-hi" {
		t.Fatalf("then took %s", got)
	}
	_, err := r.ClaimNext(w1, st, Pick{}, 60, 120, keys)
	if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "2 are for someone else") {
		t.Fatalf("with only others' work left: %v", err)
	}
}

// A task labelled no-agents is people-only: no agent may claim it, not even
// its delegate, and ClaimNext passes over it however high its priority.
func TestAHandsOffLabelKeepsEveryAgentOffTheTask(t *testing.T) {
	off := taskWith("off", map[string]string{"delegate": "w1@casey"}, "api", HandsOffLabel)
	if err := MayTake(off, "w1@casey"); err == nil || !strings.Contains(err.Error(), "people only") {
		t.Fatalf("claim of a hands-off task: %v", err)
	}
	r := newRepo(t)
	p, w1 := newSigner("p@casey"), newSigner("w1@casey")
	keys := keysOf(p, w1)
	st := &State{Tasks: map[string]*Task{"off": off, "on": taskWith("on", nil)}}
	for id, prio := range map[string]int{"off": 9, "on": 1} {
		if err := r.MakeReady(keys, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := r.ClaimNext(w1, st, Pick{}, 60, 120, keys); err != nil || l.Task != "on" {
		t.Fatalf("next took %+v %v", l, err)
	}
}

// A task with a start date is not offered by next before that day (UTC) and
// is offered from it, and the refusal counts it as waiting. A start that is
// not a date is refused as a field.
func TestNextSkipsATaskUntilItsStartDate(t *testing.T) {
	r := newRepo(t)
	p, w1 := newSigner("p@casey"), newSigner("w1@casey")
	keys := keysOf(p, w1)
	st := &State{Tasks: map[string]*Task{"later": taskWith("later", map[string]string{"start": "2026-12-01"})}}
	if err := r.MakeReady(keys, p, "later", "", 3, 100); err != nil {
		t.Fatal(err)
	}
	nov30 := int64(1796083199) // 2026-11-30T23:59:59Z
	_, err := r.ClaimNext(w1, st, Pick{}, 60, nov30, keys)
	if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 wait for a start date, a blocker or a promotion to main") {
		t.Fatalf("offered before its start: %v", err)
	}
	if l, err := r.ClaimNext(w1, st, Pick{}, 60, nov30+1, keys); err != nil || l.Task != "later" {
		t.Fatalf("not offered on its start date: %v %v", l, err)
	}
	if err := validateFields(Event{Kind: KindFields, Task: "x", Set: map[string]string{"start": "next week"}}); err == nil {
		t.Fatal("a start that is not a date was accepted")
	}
}

// A ready task waiting to be checked (status Merged or Verify) is never
// offered by next to an agent that held it, whatever the policy says about
// independent verification: it goes to another agent, the builder hears
// how many it was spared, and it may still claim one by name. Work in other
// statuses is offered to its former holder once someone else has written to
// it since the release.
func TestNextNeverOffersAnAgentTheCheckOfWorkItHeld(t *testing.T) {
	r := newRepo(t)
	p, w1, w2 := newSigner("p@casey"), newSigner("w1@casey"), newSigner("w2@casey")
	keys := keysOf(p, w1, w2)
	st := &State{Tasks: map[string]*Task{
		"merged": {ID: "merged", Status: "Merged"},
		"verify": {ID: "verify", Status: "verify"},
		"redo":   {ID: "redo", Status: "In Progress", Comments: []Comment{{By: "p@casey", At: 118}}},
	}}
	for id, prio := range map[string]int{"merged": 3, "verify": 2, "redo": 1} {
		if err := r.MakeReady(keys, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Claim(w1, id, 60, 110, keys); err != nil {
			t.Fatal(err)
		}
		if err := r.Release(w1, id, "built it", 115, keys); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.ClaimNext(w1, st, Pick{}, 60, 120, keys)
	if err != nil || l.Task != "redo" {
		t.Fatalf("the builder was offered %q (%v), want only redo", l.Task, err)
	}
	_, err = r.ClaimNext(w1, st, Pick{}, 60, 121, keys)
	if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "2 wait for someone other than you to check work you held") {
		t.Fatalf("with only its own work to check left: %v", err)
	}
	if l, err := r.ClaimNext(w2, st, Pick{}, 60, 122, keys); err != nil || l.Task != "merged" {
		t.Fatalf("another agent was offered %q (%v), want merged", l.Task, err)
	}
	if _, err := r.Claim(w1, "verify", 60, 123, keys); err != nil {
		t.Fatalf("the builder could not claim its own check by name: %v", err)
	}
}

// A task an agent released is not offered back to it by next until someone
// else writes to it after the release: its own later writes do not count,
// and another agent is offered it at once. The refusal counts it, and the
// agent may still claim it by name. A task reaped from it is offered back,
// and so is one it worked on and released ReleasedRest ago.
func TestNextSkipsATaskTheAgentReleasedUntilSomeoneElseWritesToIt(t *testing.T) {
	r := newRepo(t)
	p, w1, w2 := newSigner("p@casey"), newSigner("w1@casey"), newSigner("w2@casey")
	keys := keysOf(p, w1, w2)
	scoped := &Task{ID: "scoped", Status: "Todo", Evidence: []Entry{{By: "w1@casey", At: 111, Text: "half done"}}}
	st := &State{Tasks: map[string]*Task{"scoped": scoped, "reaped": {ID: "reaped", Status: "Todo"}}}
	for id, prio := range map[string]int{"scoped": 2, "reaped": 1} {
		if err := r.MakeReady(keys, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Claim(w1, id, 5, 110, keys); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Release(w1, "scoped", "outside tonight's focus", 112, keys); err != nil {
		t.Fatal(err)
	}
	if err := r.Reap(w2, "reaped", 120, keys); err != nil {
		t.Fatal(err)
	}
	if l, err := r.ClaimNext(w1, st, Pick{}, 60, 121, keys); err != nil || l.Task != "reaped" {
		t.Fatalf("w1 was offered %q (%v), want the reaped task and not the one it released", l.Task, err)
	}
	scoped.Comments = append(scoped.Comments, Comment{By: w1.Agent, At: 122}) // its own comment after the release
	_, err := r.ClaimNext(w1, st, Pick{}, 60, 123, keys)
	if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 you released and nobody else has written to since") {
		t.Fatalf("w1 with only its own release left: %v", err)
	}
	if l, err := r.ClaimNext(w1, st, Pick{}, 60, 112+ReleasedRest, keys); err != nil || l.Task != "scoped" {
		t.Fatalf("%d s after its release w1 was offered %q (%v), want scoped", ReleasedRest, l.Task, err)
	}
	if err := r.Release(w1, "scoped", "still outside the focus", 112+ReleasedRest+1, keys); err != nil {
		t.Fatal(err)
	}
	scoped.Comments = append(scoped.Comments, Comment{By: p.Agent, At: 112 + ReleasedRest + 2}) // a person answers it
	if l, err := r.ClaimNext(w1, st, Pick{}, 60, 112+ReleasedRest+3, keys); err != nil || l.Task != "scoped" {
		t.Fatalf("after another's write w1 was offered %q (%v), want scoped", l.Task, err)
	}
}

// A task an agent released without leaving evidence or a section version
// in that lease was declined: next never offers it back to that agent, however
// long ago, until someone else writes to it. A look in the same lease that
// left work behind brings it back after the rest.
func TestNextNeverOffersBackATaskTheAgentReleasedUntouched(t *testing.T) {
	r := newRepo(t)
	p, w := newSigner("p@casey"), newSigner("w@casey")
	keys := keysOf(p, w)
	declined := &Task{ID: "declined", Status: "Todo", Fields: map[string]string{"delegate": "w@casey"},
		Evidence: []Entry{{By: "w@casey", At: 50, Text: "an earlier lease"}},
		Sections: map[string]*Section{"spec": {Current: Version{By: "w@casey", At: 200}}}}
	st := &State{Tasks: map[string]*Task{"declined": declined}}
	if err := r.MakeReady(keys, p, "declined", "", 1, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w, "declined", 5, 110, keys); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(w, "declined", "not tonight's focus", 112, keys); err != nil {
		t.Fatal(err)
	}
	later := int64(112 + 30*ReleasedRest)
	if l, err := r.ClaimNext(w, st, Pick{}, 60, later, keys); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 you released") {
		t.Fatalf("long after declining it w was offered %q (%v), want it passed over", l.Task, err)
	}
	declined.Comments = append(declined.Comments, Comment{By: p.Agent, At: later + 1}) // a person comments on it
	if l, err := r.ClaimNext(w, st, Pick{}, 60, later+2, keys); err != nil || l.Task != "declined" {
		t.Fatalf("after another's write w was offered %q (%v), want declined", l.Task, err)
	}
}

// A tracker's echo of a release (a field change, its source section
// rewritten) is not someone adding to the task, so next still passes the
// task over for the agent that released it. One released for a person
// stays passed over past ReleasedRest, until someone else comments.
func TestNextKeepsPassingOverAReleaseThroughEchoesAndUntilAPersonAnswers(t *testing.T) {
	r := newRepo(t)
	p, w, o := newSigner("p@casey"), newSigner("w@casey"), newSigner("o@casey")
	keys := keysOf(p, w, o)
	asks := &Task{ID: "asks", Status: "Todo", Evidence: []Entry{{By: "w@casey", At: 111, Text: "built half"}}}
	st := &State{Tasks: map[string]*Task{"asks": asks}}
	if err := r.MakeReady(keys, p, "asks", "", 1, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w, "asks", 5, 110, keys); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(w, "asks", "waits on the owner's call", 112, keys); err != nil {
		t.Fatal(err)
	}
	asks.Handoffs = []Entry{{By: w.Agent, At: 112, Reason: "needs-person"}}
	asks.LastAt, asks.LastBy = 120, "linear@casey" // the import echoes the release
	asks.Sections = map[string]*Section{"source": {Current: Version{By: "linear@casey", At: 120}}}
	if l, err := r.ClaimNext(w, st, Pick{}, 60, 121, keys); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 were given back for a person's answer") {
		t.Fatalf("after the import's echo w was offered %q (%v), want it passed over", l.Task, err)
	}
	// Any other agent would meet the same wall: it is passed over for them
	// too, and the releasing agent's own note is no answer.
	asks.Comments = append(asks.Comments, Comment{By: w.Agent, At: 122})
	if l, err := r.ClaimNext(o, st, Pick{}, 60, 123, keys); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 were given back for a person's answer") {
		t.Fatalf("another agent was offered %q (%v), want it passed over", l.Task, err)
	}
	if l, err := r.ClaimNext(w, st, Pick{}, 60, 112+2*ReleasedRest, keys); !errors.Is(err, ErrNotReady) {
		t.Fatalf("past the rest, a release for a person was offered back: %q (%v)", l.Task, err)
	}
	asks.Comments = append(asks.Comments, Comment{By: p.Agent, At: 112 + 2*ReleasedRest + 1}) // the person answers
	if l, err := r.ClaimNext(w, st, Pick{}, 60, 112+2*ReleasedRest+2, keys); err != nil || l.Task != "asks" {
		t.Fatalf("after the person answered w was offered %q (%v), want asks", l.Task, err)
	}
}

// A delegated task waiting to be checked is its delegate's own work: next
// skips it for the delegate and offers it to other agents, and another agent
// may claim it by id, though not as its own work (Pick.Mine), even when its
// assignee is the agent's person. Before it waits to be checked, the
// delegation still keeps everyone else off it.
func TestACheckIsOfferedToEveryoneButTheDelegate(t *testing.T) {
	r := newRepo(t)
	p, d, w := newSigner("p@casey"), newSigner("d@casey"), newSigner("w@casey")
	keys := keysOf(p, d, w)
	st := &State{Tasks: map[string]*Task{
		"merged": {ID: "merged", Status: "Merged", Fields: map[string]string{"delegate": d.Agent, "assignee": "casey"}},
		"check":  {ID: "check", Status: "Verify", Fields: map[string]string{"delegate": d.Agent}},
		"build":  {ID: "build", Status: "Todo", Fields: map[string]string{"delegate": d.Agent}},
	}}
	for id, prio := range map[string]int{"merged": 3, "check": 2, "build": 1} {
		if err := r.MakeReady(keys, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := r.ClaimNext(d, st, Pick{}, 60, 110, keys); err != nil || l.Task != "build" {
		t.Fatalf("the delegate was offered %q (%v), want only build", l.Task, err)
	}
	if _, err := r.ClaimNext(d, st, Pick{}, 60, 111, keys); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "2 wait for someone other than you") {
		t.Fatalf("with only its own checks left: %v", err)
	}
	if l, err := r.ClaimNext(w, st, Pick{Mine: true}, 60, 112, keys); err == nil {
		t.Fatalf("another agent asking for its own work was offered %q, delegated to %s", l.Task, d.Agent)
	}
	if l, err := r.ClaimNext(w, st, Pick{}, 60, 112, keys); err != nil || l.Task != "merged" {
		t.Fatalf("another agent was offered %q (%v), want merged", l.Task, err)
	}
	if _, err := r.Claim(w, "check", 60, 113, keys); err != nil {
		t.Fatalf("another agent could not claim a check by id: %v", err)
	}
	if err := MayTake(st.Tasks["build"], w.Agent); err == nil {
		t.Fatal("a delegated task not yet waiting to be checked was open to another agent")
	}
}

// A task released waiting to be checked (Merged or Verify) is a check, not
// new work: next offers it only to an agent holding the verifier role, and
// a plain worker hears how many it was kept from. Work in any other active
// status (Dark: a flag still to turn on) is offered to workers as before,
// and the worker may still claim a check by name.
func TestNextOffersACheckOnlyToAVerifier(t *testing.T) {
	f := newFleet(t, map[string][]string{
		"p@casey": {RolePlanner}, "w1@casey": {RoleWorker}, "w2@casey": {RoleWorker},
		"v@casey": {RoleVerifier, RoleWorker}})
	r, pol := f.r, f.policy(t)
	p, w1, w2, v := f.agents["p@casey"], f.agents["w1@casey"], f.agents["w2@casey"], f.agents["v@casey"]
	st := &State{Tasks: map[string]*Task{
		"merged": {ID: "merged", Status: "Merged"},
		"dark":   {ID: "dark", Status: "Dark"},
	}}
	for id, prio := range map[string]int{"merged": 3, "dark": 1} {
		if err := r.MakeReady(pol, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Claim(w1, id, 60, 110, pol); err != nil {
			t.Fatal(err)
		}
		if err := r.Release(w1, id, "built it", 115, pol); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := r.ClaimNext(w2, st, Pick{}, 60, 120, pol); err != nil || l.Task != "dark" {
		t.Fatalf("a worker was offered %q (%v), want only dark", l.Task, err)
	}
	if _, err := r.ClaimNext(w2, st, Pick{}, 60, 121, pol); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 wait for a verifier to check them") {
		t.Fatalf("with only a check left for a worker: %v", err)
	}
	if l, err := r.ClaimNext(v, st, Pick{}, 60, 122, pol); err != nil || l.Task != "merged" {
		t.Fatalf("the verifier was offered %q (%v), want merged", l.Task, err)
	}
	if err := r.Release(v, "merged", "not yet", 123, pol); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w2, "merged", 60, 124, pol); err != nil {
		t.Fatalf("a worker could not claim a check by name: %v", err)
	}
}

// WaitingOnMain lists the tasks waiting to be checked whose cited commits
// main lacks, a commit the checkout does not have among them, and none that
// are still being built, already on main or finished; with no checkout it
// lists nothing.
func TestWaitingOnMainListsTheChecksAPromotionReleases(t *testing.T) {
	code := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", code, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "base")
	landed := git("rev-parse", "HEAD")
	git("checkout", "-q", "-b", "develop")
	git("commit", "-q", "--allow-empty", "-m", "work")
	pending := git("rev-parse", "HEAD")
	git("checkout", "-q", "main")
	cites := func(status, sha string) *Task {
		return &Task{Status: status, Evidence: []Entry{{Ref: "commit:" + sha}}}
	}
	finished := cites("Verify", pending)
	finished.Done = &Verdict{By: "v@casey"}
	st := &State{Tasks: map[string]*Task{
		"merged":   cites("Merged", pending),
		"missing":  cites("Verify", "0123456789abcdef0123456789abcdef01234567"),
		"verify":   cites("Verify", pending),
		"on-main":  cites("Verify", landed),
		"building": cites("In Progress", pending),
		"finished": finished,
	}}
	if got := strings.Join(WaitingOnMain(st, code), ","); got != "merged,missing,verify" {
		t.Fatalf("waiting on main: %s, want merged,missing,verify", got)
	}
	if got := WaitingOnMain(st, ""); len(got) != 0 {
		t.Fatalf("with no checkout: %v", got)
	}
}

// next passes over a task an unfinished task blocks, named in its own
// blocked-by or in the blocker's blocks (by id or short name), counts it as
// waiting, and offers it once the blocker is Done or closed. A blocker the
// state lacks blocks nothing, and a blocked task is still claimable by name.
func TestNextPassesOverATaskUntilItsBlockerIsFinished(t *testing.T) {
	r := newRepo(t)
	p, w1, w2 := newSigner("p@casey"), newSigner("w1@casey"), newSigner("w2@casey")
	keys := keysOf(p, w1, w2)
	waits := &Task{ID: "waits", Lists: map[string][]string{"blocked-by": {"first"}}}
	keyed := &Task{ID: "keyed"}
	stray := &Task{ID: "stray", Lists: map[string][]string{"blocked-by": {"nowhere"}}}
	first := &Task{ID: "first"}
	second := &Task{ID: "second", Lists: map[string][]string{"blocks": {"ACME-2"}}}
	st := &State{Tasks: map[string]*Task{"waits": waits, "keyed": keyed, "stray": stray, "first": first, "second": second},
		Keys: map[string]string{"ACME-2": "keyed"}}
	for _, id := range []string{"waits", "keyed", "stray"} {
		if err := r.MakeReady(keys, p, id, "", 3, 100); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := r.ClaimNext(w1, st, Pick{}, 60, 110, keys); err != nil || l.Task != "stray" {
		t.Fatalf("offered %q (%v), want only stray, whose blocker does not exist", l.Task, err)
	}
	if _, err := r.ClaimNext(w1, st, Pick{}, 60, 111, keys); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "2 wait for a start date, a blocker or a promotion to main") {
		t.Fatalf("with only blocked tasks left: %v", err)
	}
	first.Done = &Verdict{By: "v@casey"}
	second.Closed = &Entry{By: "p@casey"}
	got := map[string]bool{}
	for i := range 2 {
		l, err := r.ClaimNext(w1, st, Pick{}, 60, int64(112+i), keys)
		if err != nil {
			t.Fatalf("a task whose blocker finished was not offered: %v", err)
		}
		got[l.Task] = true
	}
	if !got["waits"] || !got["keyed"] {
		t.Fatalf("offered %v, want waits and keyed", got)
	}
	first.Done = nil
	if err := r.Release(w1, "waits", "again", 120, keys); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Claim(w2, "waits", 60, 121, keys); err != nil {
		t.Fatalf("a blocked task could not be claimed by name: %v", err)
	}
}

// next passes over a check that Pick.Unpromoted names (a promotion to main
// has not released it), counts it as waiting, and offers it once it is no
// longer named; it is still claimable by name.
func TestNextPassesOverACheckAPromotionHasNotReleased(t *testing.T) {
	r := newRepo(t)
	p, v1, v2 := newSigner("p@casey"), newSigner("v1@casey"), newSigner("v2@casey")
	keys := keysOf(p, v1, v2)
	st := &State{Tasks: map[string]*Task{"check": {ID: "check", Status: "Merged"}}}
	if err := r.MakeReady(keys, p, "check", "", 3, 100); err != nil {
		t.Fatal(err)
	}
	held := Pick{Unpromoted: map[string]bool{"check": true}}
	if _, err := r.ClaimNext(v1, st, held, 60, 110, keys); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 wait for a start date, a blocker or a promotion to main") {
		t.Fatalf("an unpromoted check was offered: %v", err)
	}
	if _, err := r.Claim(v2, "check", 60, 111, keys); err != nil {
		t.Fatalf("an unpromoted check could not be claimed by name: %v", err)
	}
	if err := r.Release(v2, "check", "not yet", 112, keys); err != nil {
		t.Fatal(err)
	}
	if l, err := r.ClaimNext(v1, st, Pick{}, 60, 113, keys); err != nil || l.Task != "check" {
		t.Fatalf("a promoted check was not offered: %v %v", l, err)
	}
}

// Work waiting on a merge (In Review) and work whose done-when is ticked
// line by line are checks, not new work: next keeps both from a worker,
// and from the verifier who built them, and offers them to another
// verifier. A done-when with a line left open is still work.
func TestNextKeepsWorkWaitingOnMergeOrFullyTickedForAVerifier(t *testing.T) {
	f := newFleet(t, map[string][]string{
		"p@casey": {RolePlanner}, "w@casey": {RoleWorker},
		"b@casey": {RoleVerifier, RoleWorker}, "v@casey": {RoleVerifier, RoleWorker}})
	r, pol := f.r, f.policy(t)
	p, w, b, v := f.agents["p@casey"], f.agents["w@casey"], f.agents["b@casey"], f.agents["v@casey"]
	dw := func(text string) map[string]*Section {
		return map[string]*Section{"done-when": {Current: Version{Text: text}}}
	}
	st := &State{Tasks: map[string]*Task{
		"review": {ID: "review", Status: "In Review"},
		"ticked": {ID: "ticked", Status: "In Progress", Sections: dw("- [x] it works · commit:abcdef1")},
		"open":   {ID: "open", Status: "In Progress", Sections: dw("- [x] it works · commit:abcdef1\n- [ ] it ships")},
	}}
	for id, prio := range map[string]int{"review": 3, "ticked": 2, "open": 1} {
		if err := r.MakeReady(pol, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Claim(b, id, 60, 110, pol); err != nil {
			t.Fatal(err)
		}
		if err := r.Release(b, id, "built it", 115, pol); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := r.ClaimNext(w, st, Pick{}, 60, 120, pol); err != nil || l.Task != "open" {
		t.Fatalf("a worker was offered %q (%v), want only open", l.Task, err)
	}
	if _, err := r.ClaimNext(b, st, Pick{}, 60, 121, pol); !errors.Is(err, ErrNotReady) {
		t.Fatalf("the builder was offered a check of its own work: %v", err)
	}
	got := map[string]bool{}
	for i := int64(0); i < 2; i++ {
		l, err := r.ClaimNext(v, st, Pick{}, 60, 122+i, pol)
		if err != nil {
			t.Fatalf("the verifier: %v", err)
		}
		got[l.Task] = true
	}
	if !got["review"] || !got["ticked"] {
		t.Fatalf("the verifier was offered %v, want review and ticked", got)
	}
}

// Where verification must be independent, next offers a verifier a fully
// ticked task from the ready queue as a verify with no lease, so its verify
// is not refused for holding the task. A check verify would still refuse is
// passed over and counted: one waiting on review with nothing ticked, and one
// the verifier wrote to under someone else's lease.
func TestNextOffersAReadyCheckAsAVerifyWithoutALeaseWhenVerifyingMustBeIndependent(t *testing.T) {
	f := newFleet(t, map[string][]string{
		"p@casey": {RolePlanner}, "b@casey": {RoleWorker}, "v@casey": {RoleVerifier, RoleWorker}})
	pol := f.strict(t)
	r, p, b, v := f.r, f.agents["p@casey"], f.agents["b@casey"], f.agents["v@casey"]
	st := &State{Tasks: map[string]*Task{
		"ticked": {ID: "ticked", Status: "In Progress", Sections: map[string]*Section{"done-when": {Current: Version{Text: "- [x] it works · commit:abcdef1"}}}},
		"review": {ID: "review", Status: "In Review"},
		"wrote": {ID: "wrote", Status: "In Progress", Sections: map[string]*Section{"done-when": {Current: Version{Text: "- [x] it works · commit:abcdef1"}}},
			Fenced: []Entry{{By: "v@casey", Text: "a patch under b's lease"}}},
	}}
	for id, prio := range map[string]int{"wrote": 3, "ticked": 2, "review": 1} {
		if err := r.MakeReady(pol, p, id, "", prio, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Claim(b, id, 60, 110, pol); err != nil {
			t.Fatal(err)
		}
		if err := r.Release(b, id, "built it", 115, pol); err != nil {
			t.Fatal(err)
		}
	}
	l, err := r.ClaimNext(v, st, Pick{}, 60, 120, pol)
	if err != nil || l.Task != "ticked" || l.State != StateToVerify {
		t.Fatalf("the verifier was given %+v (%v), want ticked as %s", l, err, StateToVerify)
	}
	if oid := r.resolve(ClaimPrefix + "ticked"); oid != "" {
		t.Fatalf("the offer took a lease: %s", oid)
	}
	if err := r.Verify(v, "ticked", st, 121, pol); err != nil {
		t.Fatalf("the verifier next offered it to could not verify it: %v", err)
	}
	if _, err := r.ClaimNext(v, st, Pick{}, 60, 122, pol); !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "1 wait to be checked but verify would refuse them yet") || !strings.Contains(err.Error(), "1 wait for someone other than you to check work you held") {
		t.Fatalf("with only a check verify refuses left: %v", err)
	}
	if r.resolve(ClaimPrefix+"review") != "" || r.resolve(ClaimPrefix+"wrote") != "" {
		t.Fatal("next leased a check to a verifier")
	}
}
