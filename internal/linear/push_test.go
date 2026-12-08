package linear

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

func (f *fixture) push(t *testing.T, o PushOptions) (PushReport, error) {
	t.Helper()
	if o.Importer == "" {
		o.Importer = f.imp.Agent
	}
	return Push(context.Background(), &Client{URL: f.url, Key: "lin_api_test"}, f.state(t), o)
}

// pushFixture imports the recorded workspace, then has agents work on it
// around start, the team's first push: evidence on ENG-3 and a close of
// ENG-1 before it, and after it
// evidence on ENG-3 and a close of ENG-2.
func pushFixture(t *testing.T) (*fixture, int64) {
	t.Helper()
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	start := parse("2026-11-20T00:00:00Z").Unix()
	if _, err := f.r.Append(f.ver, 0, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: TaskID(doneID), Text: "an old note from before the first push"}, start-60); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Append(f.ver, 0, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: TaskID(doneID), Text: "the trace shows no address call", Ref: "run:ci-5000"}, start+60); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Close(f.plan, TaskID(strictID), "obsolete", "closed before the first push", f.pol, start-60); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Close(f.plan, TaskID(plainID), "wontdo", "the widget is gone", f.pol, start+60); err != nil {
		t.Fatal(err)
	}
	return f, start
}

// A push writes only what agents did since the team's first push: the
// close of ENG-2 as its canceled state and the new evidence as a comment,
// never the older evidence or anything the import brought from Linear. It
// fetches only those two issues, not the team. A second push writes nothing, and the pushed comment is not imported back.
func TestAPushWritesOnlyAgentsWorkSinceTheFirstPushAndASecondWritesNothing(t *testing.T) {
	f, start := pushFixture(t)
	if _, err := f.r.Append(f.imp, 0, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: TaskID(strictID), Text: "a comment the import brought from Linear"}, start+60); err != nil {
		t.Fatal(err)
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"state ENG-2 Canceled", "comment ENG-3"}
	if !slices.Equal(f.srv.writes, want) || rep.Comments != 1 || !slices.Equal(rep.States, []string{"ENG-2"}) || rep.Fetched != 2 {
		t.Fatalf("first push wrote %v, report %+v", f.srv.writes, rep)
	}
	body := f.srv.comments[doneID][len(f.srv.comments[doneID])-1]["body"].(string)
	if !strings.Contains(body, "the trace shows no address call") || !strings.Contains(body, "run:ci-5000") || !pushed(body) {
		t.Fatalf("pushed comment %q", body)
	}
	if rep, err = f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start}); err != nil || len(f.srv.writes) != 2 {
		t.Fatalf("a second push wrote %v: %+v %v", f.srv.writes[2:], rep, err)
	}
	imp, err := f.run(t, Options{Team: "ENG", Full: true})
	if err != nil || imp.Evidence != 0 {
		t.Fatalf("the pushed comment came back as evidence: %+v %v", imp, err)
	}
}

// A push to a workspace other than the one named is refused before it reads
// an issue or writes anything; so is a push with no workspace named.
func TestAPushRefusesAKeyOfAnotherWorkspaceBeforeAnyWrite(t *testing.T) {
	f, start := pushFixture(t)
	for _, org := range []string{"", "other"} {
		_, err := f.push(t, PushOptions{Team: "ENG", Org: org, Since: start})
		if err == nil || !strings.Contains(err.Error(), "acme") {
			t.Fatalf("org %q: %v", org, err)
		}
	}
	if len(f.srv.writes) != 0 {
		t.Fatalf("wrote %v", f.srv.writes)
	}
}

// A state change made in Linear after tafereel's move is left alone and
// counted, so a push never reverts a coworker; a comment or other edit
// after the move does not hold it back. A dry run writes nothing.
func TestAPushLeavesAStateChangedInLinearSinceTafereelsMove(t *testing.T) {
	f, start := pushFixture(t)
	f.srv.byID(plainID)["updatedAt"] = edited // a coworker's "nice!" after the close
	f.srv.byID(plainID)["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": "2026-11-11T09:00:00.000Z"}}}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, DryRun: true})
	if err != nil || !slices.Equal(rep.States, []string{"ENG-2"}) || len(rep.Edited) != 0 {
		t.Fatalf("a comment held back the close: %+v %v", rep, err)
	}
	f.srv.byID(plainID)["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": edited}}} // a coworker moved it
	rep, err = f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, DryRun: true})
	if err != nil || !slices.Equal(rep.Edited, []string{"ENG-2"}) || len(rep.States) != 0 || rep.Comments != 1 {
		t.Fatalf("report %+v %v", rep, err)
	}
	if len(f.srv.writes) != 0 {
		t.Fatalf("a dry run wrote %v", f.srv.writes)
	}
}

// A team's first push starts now; once saved, every later push starts at
// that same moment, so nothing from before it is ever pushed.
func TestEveryPushStartsWhereTheTeamsFirstPushDid(t *testing.T) {
	f := setup(t)
	if since, first, err := PushStart(f.r, "ENG", 500); err != nil || since != 500 || !first {
		t.Fatalf("before any push: %d %v %v", since, first, err)
	}
	if err := SavePushStart(f.r, "ENG", 500); err != nil {
		t.Fatal(err)
	}
	if since, first, err := PushStart(f.r, "ENG", 900); err != nil || since != 500 || first {
		t.Fatalf("after the first push: %d %v %v", since, first, err)
	}
	if c, _ := LoadCursor(f.r, "ENG"); c != "" {
		t.Fatalf("the push start moved the import cursor: %q", c)
	}
}

// A push for one agent writes only that agent's work, so it can run with
// that agent's own Linear key and Linear credits the agent: on ENG-2 the
// planner's close goes out in the planner's push and the verifier's note in
// the verifier's; an agent with no work fetches nothing.
func TestAPushForOneAgentWritesOnlyThatAgentsWork(t *testing.T) {
	f, start := pushFixture(t)
	if _, err := f.r.Append(f.ver, 0, kernel.Event{V: 1, Kind: kernel.KindEvidence, Task: TaskID(plainID), Text: "the widget route returns 404"}, start+90); err != nil {
		t.Fatal(err)
	}
	if rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: "nobody@pat"}); err != nil || len(f.srv.writes) != 0 || rep.Fetched != 0 {
		t.Fatalf("a push for an agent with no work wrote %v: %+v %v", f.srv.writes, rep, err)
	}
	if rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.plan.Agent}); err != nil || !slices.Equal(f.srv.writes, []string{"state ENG-2 Canceled"}) || rep.Fetched != 1 {
		t.Fatalf("planner's push wrote %v: %+v %v", f.srv.writes, rep, err)
	}
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.ver.Agent}); err != nil || !slices.Equal(f.srv.writes[1:], []string{"comment ENG-2", "comment ENG-3"}) {
		t.Fatalf("verifier's push wrote %v: %v", f.srv.writes[1:], err)
	}
}

// Comments, questions and answers reach Linear too, each once, a comment
// alone on an issue included, and none comes back through the import. What
// one agent wrote on an issue since the last push goes out as one comment
// under a short header, oldest first, with no tracker marker a person can see.
func TestAPushPostsOneCommentPerAgentPerIssue(t *testing.T) {
	f, start := pushFixture(t)
	for i, e := range []struct {
		s  kernel.Signer
		ev kernel.Event
	}{
		{f.ver, kernel.Event{V: 1, Kind: kernel.KindComment, Task: TaskID(doneID), Text: "correction: the pointer did fire"}},
		{f.ver, kernel.Event{V: 1, Kind: kernel.KindAsk, Task: TaskID(doneID), Text: "is a native speaker needed?"}},
		{f.plan, kernel.Event{V: 1, Kind: kernel.KindAnswer, Task: TaskID(doneID), Answers: "Q1", Text: "no, drop it"}},
		{f.ver, kernel.Event{V: 1, Kind: kernel.KindComment, Task: TaskID(strictID), Text: "closed too early?"}},
	} {
		if _, err := f.r.Append(e.s, 0, e.ev, start+70+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil || rep.Comments != 3 || len(f.srv.comments[strictID]) == 0 {
		t.Fatalf("push: %+v %v (one comment per agent per issue; a comment alone must reach its issue)", rep, err)
	}
	cs := f.srv.comments[doneID][len(f.srv.comments[doneID])-2:]
	ver, plan := cs[0]["body"].(string), cs[1]["body"].(string)
	vh := "🤖 " + short(f.ver.Agent) + " · evidence, comment, question Q1\n\n"
	if !strings.HasPrefix(ver, vh) || !strings.HasPrefix(plan, "🤖 "+short(f.plan.Agent)+" · answer to Q1\n\n") {
		t.Fatalf("headers:\n%s\n--\n%s", ver, plan)
	}
	if e, c, q := strings.Index(ver, "the trace shows"), strings.Index(ver, "correction:"), strings.Index(ver, "native speaker"); !(e < c && c < q) {
		t.Fatalf("not oldest first:\n%s", ver)
	}
	for _, b := range []string{ver, plan} {
		if strings.Contains(b, oldMarker) || strings.Contains(b, " in tafereel") || !pushed(b) {
			t.Fatalf("a marker shows, or none is there:\n%s", b)
		}
	}
	if rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start}); err != nil || rep.Comments != 0 {
		t.Fatalf("a second push: %+v %v", rep, err)
	}
	if imp, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || imp.Evidence != 0 {
		t.Fatalf("pushed comments came back: %+v %v", imp, err)
	}
}

// Of several handoffs an agent wrote since the last push, only the newest
// reaches Linear, since it says where the work is now; the older one is
// never posted later either. An event an earlier push posted under the old
// visible marker is not posted again.
func TestOnlyTheNewestHandoffInAPushReachesLinear(t *testing.T) {
	f, start := pushFixture(t)
	if err := f.r.MakeReady(f.pol, f.plan, TaskID(strictID), "", 0, start+60); err != nil {
		t.Fatal(err)
	}
	l, err := f.r.Claim(f.work, TaskID(strictID), 3600, start+65, f.pol)
	if err != nil {
		t.Fatal(err)
	}
	old, err := f.r.Append(f.work, l.Epoch, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: TaskID(strictID), Text: "status stays In Review"}, start+70)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Append(f.work, l.Epoch, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: TaskID(strictID), Text: "set to Merged"}, start+71); err != nil {
		t.Fatal(err)
	}
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent}); err != nil {
		t.Fatal(err)
	}
	cs := f.srv.comments[strictID]
	b := cs[len(cs)-1]["body"].(string)
	if !strings.Contains(b, "set to Merged") || strings.Contains(b, "stays In Review") || strings.Count(b, "](tafereel:event:") != 2 {
		t.Fatalf("posted:\n%s", b)
	}
	if rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent}); err != nil || rep.Comments != 0 {
		t.Fatalf("the older handoff went out later: %+v %v", rep, err)
	}
	if !posted(Issue{Comments: []Comment{{Body: "x\n\n" + oldMarker + old}}}, old) {
		t.Fatal("an event under the old marker reads as not posted")
	}
}

// With Delegate, an issue the agent holds a lease on is delegated to the
// key's app user in Linear, the way linear-strict claims, so agents still on
// Linear leave it; a second push writes nothing. An issue someone else is
// delegate of is never taken over, only counted. As in linear-strict, the
// delegate stays once the lease ends, and an expired lease delegates nothing.
func TestAPushMirrorsAnAgentsClaimsAsItsLinearDelegate(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}}); err != nil {
		t.Fatal(err)
	}
	const now = 1796100000 // after the fixture's import, before any reader's clock (which holds an event dated ahead of it)
	for _, id := range []string{strictID, plainID} {
		if _, err := f.r.Claim(f.work, TaskID(id), 3600, now, f.pol); err != nil {
			t.Fatal(err)
		}
	}
	f.srv.byID(plainID)["delegate"] = map[string]any{"id": "u-mars", "name": "mars"}
	// A comment on ENG-4, which the agent does not hold: read, not delegated.
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindComment, Task: TaskID(dupID), Text: "kept as the duplicate"}, now); err != nil {
		t.Fatal(err)
	}
	pushAs := func(at int64, dry bool) PushReport {
		t.Helper()
		held, err := Held(f.r, f.pol, f.work.Agent, at)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", For: f.work.Agent, Delegate: true, Held: held, DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	push := func(at int64) PushReport { return pushAs(at, false) }
	if rep := pushAs(now+60, true); len(f.srv.writes) != 0 || !slices.Equal(rep.Delegated, []string{"ENG-1"}) {
		t.Fatalf("a dry run: writes %v, delegated %v", f.srv.writes, rep.Delegated)
	}
	if rep := push(now + 60); !slices.Equal(f.srv.writes, []string{"delegate ENG-1 " + fakeMe, "comment ENG-4"}) || !slices.Equal(rep.Taken, []string{"ENG-2"}) {
		t.Fatalf("while held: writes %v, taken %v", f.srv.writes, rep.Taken)
	}
	f.srv.byID(strictID)["delegate"] = nil // someone cleared it in Linear
	if push(now + 7200); len(f.srv.writes) != 2 {
		t.Fatalf("after the lease expired: writes %v", f.srv.writes)
	}
	f.srv.byID(strictID)["delegate"] = map[string]any{"id": fakeMe, "name": "w1"}
	if push(now + 60); len(f.srv.writes) != 2 {
		t.Fatalf("a second push wrote %v", f.srv.writes[2:])
	}
	if held, _ := Held(f.r, f.pol, f.plan.Agent, now+60); len(held) != 0 {
		t.Fatalf("another agent holds %v", held)
	}
}

// An issue the agent released while Linear still shows it being worked goes
// back to the team's first unstarted state with no delegate, once, so Linear
// stops saying an agent is on it. It is left alone when someone else is its
// delegate, when Linear moved it after the release, and when it sits in a
// later started state such as review.
func TestAReleaseTakesTheIssueOutOfInProgressInLinear(t *testing.T) {
	const now = 1796100000 // after the fixture's import, before any reader's clock (which holds an event dated ahead of it)
	setupReleased := func(t *testing.T) (*fixture, map[string]int64) {
		f := setup(t)
		if _, err := f.run(t, Options{Team: "ENG", Finished: FinishedReference, Queue: []string{"todo", "In Progress"}}); err != nil {
			t.Fatal(err)
		}
		is := f.srv.byID(strictID)
		is["state"] = map[string]any{"type": "started", "name": "In Progress"}
		is["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": "2026-11-10T09:00:00.000Z"}}}
		is["delegate"] = map[string]any{"id": fakeMe, "name": "w1"}
		if _, err := f.r.Claim(f.work, TaskID(strictID), 3600, now, f.pol); err != nil {
			t.Fatal(err)
		}
		// Its handoff was written before the push started, so only the
		// release itself makes the push fetch the issue.
		if err := f.r.ReleaseNoted(f.work, TaskID(strictID), now+60, f.pol); err != nil {
			t.Fatal(err)
		}
		// A lease that expired and was reaped is not a release.
		if _, err := f.r.Claim(f.work, TaskID(plainID), 60, now, f.pol); err != nil {
			t.Fatal(err)
		}
		if err := f.r.Reap(f.plan, TaskID(plainID), now+120, f.pol); err != nil {
			t.Fatal(err)
		}
		rel, err := Released(f.r, f.pol, f.work.Agent, 0)
		if err != nil || rel[TaskID(strictID)] != now+60 || len(rel) != 1 {
			t.Fatalf("released %v %v", rel, err)
		}
		if other, _ := Released(f.r, f.pol, f.plan.Agent, 0); len(other) != 0 {
			t.Fatalf("another agent released %v", other)
		}
		if later, _ := Released(f.r, f.pol, f.work.Agent, now+61); len(later) != 0 {
			t.Fatalf("a release before the first push counted: %v", later)
		}
		return f, rel
	}
	push := func(t *testing.T, f *fixture, rel map[string]int64, dry bool) PushReport {
		t.Helper()
		rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", For: f.work.Agent, Delegate: true, Released: rel, DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	f, rel := setupReleased(t)
	if rep := push(t, f, rel, true); len(f.srv.writes) != 0 || !slices.Equal(rep.Released, []string{"ENG-1"}) {
		t.Fatalf("a dry run: writes %v, released %v", f.srv.writes, rep.Released)
	}
	if push(t, f, rel, false); !slices.Equal(f.srv.writes, []string{"release ENG-1 Todo"}) || f.srv.byID(strictID)["delegate"] != nil {
		t.Fatalf("wrote %v, delegate %v", f.srv.writes, f.srv.byID(strictID)["delegate"])
	}
	if push(t, f, rel, false); len(f.srv.writes) != 1 {
		t.Fatalf("a second push wrote %v", f.srv.writes[1:])
	}
	for name, change := range map[string]func(map[string]any){
		"someone else's delegate": func(is map[string]any) { is["delegate"] = map[string]any{"id": "u-mars", "name": "mars"} },
		"moved in Linear since": func(is map[string]any) {
			is["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": "2033-05-18T03:40:00.000Z"}}}
		},
		"in review": func(is map[string]any) { is["state"] = map[string]any{"type": "started", "name": "In Review"} },
	} {
		f, rel := setupReleased(t)
		change(f.srv.byID(strictID))
		if rep := push(t, f, rel, false); slices.ContainsFunc(f.srv.writes, func(w string) bool { return strings.HasPrefix(w, "release") }) || len(rep.Released) != 0 {
			t.Fatalf("%s: wrote %v", name, f.srv.writes)
		}
	} // The agent set In Progress before releasing, and a push wrote it to
	// Linear only after the release: that move is the push's own, not a
	// coworker's, and the release still takes it out.
	f, rel = setupReleased(t)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: TaskID(strictID), Status: "In Progress"}, now+30); err != nil {
		t.Fatal(err)
	}
	f.srv.byID(strictID)["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": "2033-05-18T03:40:00.000Z"}}}
	if rep := push(t, f, rel, false); !slices.Equal(rep.Released, []string{"ENG-1"}) {
		t.Fatalf("its own late push held the release back: %v", f.srv.writes)
	}
	// The agent finished, set a later status and released before any push
	// ran: Linear gets that status, never Todo, and keeps it.
	f, rel = setupReleased(t)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: TaskID(strictID), Status: "In Review"}, now+30); err != nil {
		t.Fatal(err)
	}
	if rep := push(t, f, rel, false); len(rep.Released) != 0 || slices.ContainsFunc(f.srv.writes, func(w string) bool { return strings.HasPrefix(w, "release") }) || f.srv.byID(strictID)["state"].(map[string]any)["name"] != "In Review" {
		t.Fatalf("finished work went back to Todo: %v", f.srv.writes)
	}
	// Put back to Todo before the release: still a release, which clears
	// the delegate as a move to Todo would not.
	f, rel = setupReleased(t)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: TaskID(strictID), Status: "Todo"}, now+30); err != nil {
		t.Fatal(err)
	}
	if rep := push(t, f, rel, false); !slices.Equal(rep.Released, []string{"ENG-1"}) || f.srv.byID(strictID)["delegate"] != nil {
		t.Fatalf("a task set back to Todo kept its delegate: %v", f.srv.writes)
	}
	// Closed in tafereel after the release: the close is what Linear gets,
	// in a push for whoever closed it, never a move back to Todo.
	f, rel = setupReleased(t)
	if err := f.r.Close(f.plan, TaskID(strictID), "wontdo", "the lookup is gone", f.pol, now+70); err != nil {
		t.Fatal(err)
	}
	if rep := push(t, f, rel, false); len(rep.Released) != 0 {
		t.Fatalf("a closed task went back to Todo: %v", f.srv.writes)
	}
	// The agent put it back in progress after releasing it: that stands.
	f, rel = setupReleased(t)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: TaskID(strictID), Status: "In Progress"}, now+90); err != nil {
		t.Fatal(err)
	}
	if rep := push(t, f, rel, false); len(rep.Released) != 0 {
		t.Fatalf("a status set after the release was undone: %v", f.srv.writes)
	}
}

// Only an app user can be a delegate, so a push mirroring claims with a
// person's key, or without naming the agent, is refused before any write.
func TestMirroringClaimsNeedsTheAgentsOwnKey(t *testing.T) {
	f := setup(t)
	if _, err := f.run(t, Options{Team: "ENG"}); err != nil {
		t.Fatal(err)
	}
	f.srv.person = true
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", For: f.work.Agent, Delegate: true, Held: []string{TaskID(strictID)}}); err == nil || len(f.srv.writes) != 0 {
		t.Fatalf("a person's key: %v, writes %v", err, f.srv.writes)
	}
	f.srv.person = false
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Delegate: true, Held: []string{TaskID(strictID)}}); err == nil || len(f.srv.writes) != 0 {
		t.Fatalf("no -for: %v, writes %v", err, f.srv.writes)
	}
}

// A task an agent files in tafereel gets a Linear issue, once, under the
// filer's push: titled by its spec's first line, the rest of the spec and
// each section under its heading in the description. The issue's id comes
// from the task's, so a push that lost its cursor gets Linear's conflict
// and makes no second issue, and the import finds the task by that id
// rather than filing a copy or reading its own description back as an
// edit. Another agent's filing, a closed one, one filed before the first
// push, a task derived from a gap, and a dry run create nothing. The import
// then gives the task the issue's name, once.
// An agent that files a task and starts on it before the push creates the
// issue gets its status in Linear: the state Linear gives a new issue is the
// team's default, no coworker's move. A coworker's move after that stands.
func TestAFiledTaskWorkedBeforeItsIssueExistsGetsItsStatus(t *testing.T) {
	f, start := pushFixture(t)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "rate-cache-cold", Sections: map[string]string{
		"spec": "The rate cache misses after a deploy\n\nEvery deploy empties it.", "done-when": "- [ ] warm after deploy"}}, start+10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindStatus, Task: "rate-cache-cold", Status: "In Progress"}, start+20); err != nil {
		t.Fatal(err)
	}
	pushed := map[string]string{}
	push := func() PushReport {
		t.Helper()
		rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent, Pushed: pushed})
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(pushed, rep.Pushed)
		return rep
	}
	if !strings.Contains(issuesQuery, "url updatedAt createdAt") { // the fake answers every field; Linear only those asked for
		t.Fatal("the issues query does not ask for createdAt")
	}
	rep := push()
	is := f.srv.byID(IssueID("rate-cache-cold"))
	if name := is["state"].(map[string]any)["name"]; name != "In Progress" || len(rep.Edited) != 0 {
		t.Fatalf("a new issue kept Linear's default %v; writes %v, left %v", name, f.srv.writes, rep.Edited)
	}
	is["state"] = map[string]any{"type": "unstarted", "name": "Todo"}
	is["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": "2033-05-18T03:40:00.000Z"}}}
	if rep := push(); !slices.Equal(rep.Edited, []string{is["identifier"].(string)}) || is["state"].(map[string]any)["name"] != "Todo" {
		t.Fatalf("a coworker's move after the create was undone: %v, left %v", f.srv.writes, rep.Edited)
	}
}

func TestAFiledTaskGetsOneLinearIssueAndIsNotImportedBack(t *testing.T) {
	f, start := pushFixture(t)
	file := func(s kernel.Signer, id string, at int64) {
		t.Helper()
		if _, err := f.r.Append(s, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: id, Sections: map[string]string{
			"spec": "The rate cache misses after a deploy\n\nEvery deploy empties it.", "done-when": "- [ ] warm after deploy"}}, at); err != nil {
			t.Fatal(err)
		}
	}
	file(f.work, "filed-before", start-10) // first: a writer never dates before its lane's tip
	file(f.work, "rate-cache-cold", start+10)
	file(f.work, "closed-already", start+11)
	file(f.plan, "planners-own", start+12)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "derived-gap", Source: "check:ci-red", Sections: map[string]string{"spec": "CI is red"}}, start+14); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Close(f.plan, "closed-already", "wontdo", "not needed", f.pol, start+13); err != nil {
		t.Fatal(err)
	}
	pushed := map[string]string{}
	push := func(dry bool) PushReport {
		t.Helper()
		rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent, Pushed: pushed, DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(pushed, rep.Pushed)
		if err := SavePushed(f.r, rep.Pushed); err != nil { // as the push command does
			t.Fatal(err)
		}
		return rep
	}
	if rep := push(true); len(f.srv.writes) != 0 || !slices.Equal(rep.Created, []string{"rate-cache-cold"}) {
		t.Fatalf("a dry run: writes %v, created %v", f.srv.writes, rep.Created)
	}
	if rep := push(false); !slices.Equal(rep.Created, []string{"rate-cache-cold"}) || !slices.ContainsFunc(f.srv.writes, func(w string) bool { return strings.HasPrefix(w, "create ") }) || len(rep.Waiting) != 0 {
		t.Fatalf("writes %v, created %v, waiting on its own description %v", f.srv.writes, rep.Created, rep.Waiting)
	}
	is := f.srv.byID(IssueID("rate-cache-cold"))
	if is["title"] != "The rate cache misses after a deploy" || is["description"] != "Every deploy empties it.\n\n## Done when\n\n- [ ] warm after deploy" {
		t.Fatalf("issue %q:\n%s", is["title"], is["description"])
	}
	n := len(f.srv.writes)
	if rep := push(false); len(f.srv.writes) != n || len(rep.Created) != 0 {
		t.Fatalf("a second push wrote %v", f.srv.writes[n:])
	}
	if rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent}); err != nil || len(f.srv.writes) != n || !slices.Equal(rep.Created, []string{"rate-cache-cold"}) {
		t.Fatalf("a push with no cursor: %v, wrote %v", err, f.srv.writes[n:])
	}
	before := len(f.state(t).Tasks)
	imp, err := f.run(t, Options{Team: "ENG", Full: true})
	if err != nil || len(imp.Filed) != 0 || len(f.state(t).Tasks) != before {
		t.Fatalf("the import: %+v %v (tasks %d to %d)", imp, err, before, len(f.state(t).Tasks))
	}
	task := f.state(t).Tasks["rate-cache-cold"]
	for name, sec := range task.Sections {
		if described(name) && (sec.Current.By != f.work.Agent || len(sec.History) > 0) {
			t.Fatalf("the import read its own description back into %s: %+v", name, sec)
		}
	}
	if len(task.Contested) > 0 {
		t.Fatalf("contested: %+v", task.Contested)
	}
	ident := is["identifier"].(string)
	if task.Key != ident || f.r.KeyTask(ident) != "rate-cache-cold" {
		t.Fatalf("the import named the task %q, and %s finds %q", task.Key, ident, f.r.KeyTask(ident))
	}
	if again, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || again.Fields != 0 {
		t.Fatalf("a second import: %+v %v", again, err)
	}
}

// A task with a name keeps it: an issue moved to another team comes back
// under a new identifier, and the import does not try to rename the task
// on every run.
func TestAnIssueMovedToAnotherTeamDoesNotRenameItsTask(t *testing.T) {
	id := "11111111-2222-4333-8444-555555555555"
	st := &kernel.State{Tasks: map[string]*kernel.Task{TaskID(id): {ID: TaskID(id), Key: "ACME-1", Sections: map[string]*kernel.Section{}}},
		Keys: map[string]string{"ACME-1": TaskID(id)}}
	p := MakePlan(st, nil, []Issue{{ID: id, Identifier: "ENG-9", Title: "moved", State: State{Type: "unstarted", Name: "Todo"}}}, "linear@acme", false, Fill{})
	for _, e := range p.Events {
		if e.Key != "" {
			t.Fatalf("the import renamed the task: %+v", e)
		}
	}
}

// A spec that is one line longer than Linear takes as a title still gets
// its issue: the title is cut at a word with an ellipsis and the whole line
// leads the description, and the import reads that back as the same spec
// instead of patching the task.
func TestASpecLineTooLongForALinearTitleIsCreatedWholeAndReadBackUnchanged(t *testing.T) {
	f, start := pushFixture(t)
	line := strings.TrimSpace(strings.Repeat("the widget waits on the font before first paint ", 14)) // 685 characters
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "long-line", Sections: map[string]string{
		"spec": line, "done-when": "- [ ] first paint does not wait"}}, start+10); err != nil {
		t.Fatal(err)
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent})
	if err != nil || !slices.Equal(rep.Created, []string{"long-line"}) {
		t.Fatalf("the push: %v, created %v", err, rep.Created)
	}
	if err := SavePushed(f.r, rep.Pushed); err != nil {
		t.Fatal(err)
	}
	is := f.srv.byID(IssueID("long-line"))
	title, desc := is["title"].(string), is["description"].(string)
	kept, cut := strings.CutSuffix(title, "…")
	if n := len([]rune(title)); n > 512 || !cut || !strings.HasPrefix(line, kept+" ") { // cut at a word
		t.Fatalf("title (%d characters) %q", n, title)
	}
	if !strings.HasPrefix(desc, line+"\n\n## Done when") {
		t.Fatalf("description:\n%s", desc)
	}
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	if sec := f.state(t).Tasks["long-line"].Sections["spec"]; sec.Current.By != f.work.Agent || len(sec.History) > 0 {
		t.Fatalf("the import patched the spec: %q by %s", sec.Current.Text, sec.Current.By)
	}
}

// A person's hold and its lift reach the imported issue as that agent's
// comment, so coworkers on Linear see the work stopped, why, and when it
// may go on.
func TestAPushPostsAPersonsHoldAndItsLift(t *testing.T) {
	task := &kernel.Task{ID: "t1", Holds: []kernel.Entry{
		{ID: "h1", By: "desk@casey", At: 10, Text: "the customer pulled the request"},
		{ID: "h2", By: "desk@casey", At: 20},
	}}
	got := commentsFor(task, Issue{}, "importer@casey", "", 0, nil)
	if len(got) != 1 || !strings.Contains(got[0], "hold, hold lifted") || !strings.Contains(got[0], "the customer pulled the request") ||
		!strings.Contains(got[0], "The hold is lifted") || !strings.Contains(got[0], mark("h1")) || !strings.Contains(got[0], mark("h2")) {
		t.Fatalf("comments %q", got)
	}
}

// In what a push posts, a comment's declared mention of a directory entry
// becomes a mention of that entry's Linear user, by its Linear name; every
// other @word, an undeclared one or one with no Linear name, gets a word
// joiner so Linear neither mentions nor subscribes anyone. Emails and code
// are left as written. With no directory synced, text goes as written.
func TestAPushMentionsOnlyDeclaredDirectoryEntriesInLinear(t *testing.T) {
	dir := &kernel.Directory{Entries: []kernel.DirectoryEntry{
		{ID: "rin", Name: "Rin Example", LinearName: "rin.e"},
		{ID: "kit", Name: "Kit Example"},
	}}
	j := wordJoiner
	for _, c := range []struct{ in, want string }{
		{"@rin, please look.", "@rin.e, please look."},
		{"ask @Rin.", "ask @rin.e."},
		{"and @kit too", "and @" + j + "kit too"},
		{"not @zed", "not @" + j + "zed"},
		{"mail rin@example.org", "mail rin@example.org"},
		{"run `npm i @scope/pkg` then\n```\n@rin\n```", "run `npm i @scope/pkg` then\n```\n@rin\n```"},
		{"bump @sveltejs/kit", "bump @" + j + "sveltejs/kit"},
		{"@@zed", "@@" + j + "zed"},
		{"a stray ` then @zed", "a stray ` then @" + j + "zed"},
		{"end.@zed and x-@zed", "end.@" + j + "zed and x-@" + j + "zed"},
	} {
		if got := linearText(c.in, []string{"rin", "kit"}, dir); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
	if got := linearText("@rin", nil, dir); got != "@"+j+"rin" {
		t.Errorf("an undeclared entry was mentioned: %q", got)
	}
	if got := linearText("@rin and @zed", []string{"rin"}, nil); got != "@rin and @zed" {
		t.Errorf("with no directory synced, text must go as written: %q", got)
	}

	f, start := pushFixture(t)
	if _, err := f.r.Append(f.ver, 0, kernel.Event{V: 1, Kind: kernel.KindComment, Task: TaskID(strictID), Text: "@rin can you check? @zed said so", Mentions: []string{"rin"}}, start+70); err != nil {
		t.Fatal(err)
	}
	if rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, Directory: dir}); err != nil || rep.Comments == 0 {
		t.Fatalf("push: %+v %v", rep, err)
	}
	cs := f.srv.comments[strictID]
	if b := cs[len(cs)-1]["body"].(string); !strings.Contains(b, "@rin.e can you check? @"+j+"zed said so") {
		t.Fatalf("posted:\n%s", b)
	}
}

// A comment's declared mention reaches its person in Linear even when the
// text names them only in prose: the push ends the text with a "cc" line
// for each declared mention with a Linear name that the text never wrote as
// an @name, once each. A mention already written, one with no Linear name,
// and any mention with no directory synced add nothing.
func TestAPushNotifiesADeclaredMentionTheTextOnlyNamedInProse(t *testing.T) {
	dir := &kernel.Directory{Entries: []kernel.DirectoryEntry{
		{ID: "rin", Name: "Rin Example", LinearName: "rin.e"},
		{ID: "kit", Name: "Kit Example"},
	}}
	for _, c := range []struct {
		in       string
		mentions []string
		dir      *kernel.Directory
		want     string
	}{
		{"Hi Rin, a look?", []string{"rin", "kit"}, dir, "Hi Rin, a look?\n\ncc @rin.e"},
		{"@rin, a look?", []string{"rin"}, dir, "@rin.e, a look?"},
		{"see\n```\n@rin\n```", []string{"rin"}, dir, "see\n```\n@rin\n```\n\ncc @rin.e"},
		{"Hi Rin", []string{"rin", "rin"}, dir, "Hi Rin\n\ncc @rin.e"},
		{"Hi Kit", []string{"kit"}, dir, "Hi Kit"},
		{"Hi Rin", []string{"rin"}, nil, "Hi Rin"},
	} {
		if got := withMentions(c.in, c.mentions, c.dir); got != c.want {
			t.Errorf("%q %v: got %q, want %q", c.in, c.mentions, got, c.want)
		}
	}
	task := &kernel.Task{ID: "t1", Comments: []kernel.Comment{{ID: "c1", By: "w@casey", At: 1, Text: "Hi Rin, a look?", Mentions: []string{"rin"}}}}
	if got := commentsFor(task, Issue{}, "importer@casey", "", 0, dir); len(got) != 1 || !strings.Contains(got[0], "a look?\n\ncc @rin.e") {
		t.Fatalf("the posted comment does not notify the declared mention: %q", got)
	}
}

// A created issue is assigned in Linear to the person its task answers to:
// the task's assignee, else the person the filing agent acts for. The
// person is found in the directory by id, or through an alias their policy
// member shares with an entry that has a Linear user. When none has one,
// the issue is created unassigned and the push names it.
func TestACreatedIssueIsAssignedToThePersonItsTaskAnswersTo(t *testing.T) {
	f, start := pushFixture(t)
	file := func(id string, fields map[string]string, at int64) {
		t.Helper()
		if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: id, Sections: map[string]string{
			"spec": "Spec of " + id, "done-when": "- [ ] it works"}}, at); err != nil {
			t.Fatal(err)
		}
		if fields != nil {
			if _, err := f.r.Append(f.plan, 0, kernel.Event{V: 1, Kind: kernel.KindFields, Task: id, Set: fields}, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	file("filers-person", nil, start+10)
	file("assigned-by-id", map[string]string{"assignee": "rin"}, start+11)
	file("assigned-nobody-known", map[string]string{"assignee": "zed"}, start+12)
	file("member-without-entry", map[string]string{"assignee": "sam"}, start+13)
	dir := &kernel.Directory{Entries: []kernel.DirectoryEntry{
		{ID: "pat-gh", LinearID: "lu-pat", Aliases: []string{kernel.AliasOf("pat@example.org")}},
		{ID: "rin", LinearID: "lu-rin"},
		{ID: "zed"},
	}}
	members := map[string]kernel.Member{
		"pat": {Name: "Pat", Aliases: []string{kernel.AliasOf("Pat Doe"), kernel.AliasOf("pat@example.org")}},
		"sam": {Name: "Sam", Aliases: []string{kernel.AliasOf("sam@example.org")}},
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent, Directory: dir, Members: members})
	if err != nil {
		t.Fatal(err)
	}
	for task, want := range map[string]any{"filers-person": "lu-pat", "assigned-by-id": "lu-rin", "assigned-nobody-known": nil, "member-without-entry": nil} {
		if got := f.srv.byID(IssueID(task))["assigneeId"]; got != want {
			t.Errorf("%s: assigned %v, want %v", task, got, want)
		}
	}
	slices.Sort(rep.Unassigned)
	if !slices.Equal(rep.Unassigned, []string{"assigned-nobody-known", "member-without-entry"}) {
		t.Fatalf("unassigned %v", rep.Unassigned)
	}
}

// A web link an agent gives a task it filed reaches the task's Linear issue
// as an attachment: a GitHub pull request as one, anything else as a link.
// A link already on the issue is not attached again, and one an earlier
// push attached does not make the issue owed, and another agent's push leaves the task's links to
// the agent that filed it.
func TestALinkOnAFiledTaskIsAttachedToItsIssueOnce(t *testing.T) {
	f, start := pushFixture(t)
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "linked", Sections: map[string]string{
		"spec": "Spec of linked", "done-when": "- [ ] it works"}}, start+10); err != nil {
		t.Fatal(err)
	}
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.work.Agent})
	if err != nil {
		t.Fatal(err)
	}
	pushed := maps.Clone(rep.Pushed)
	pr, doc, known := "https://github.com/acme/app/pull/12", "https://example.org/runbook", "https://example.org/already"
	is := f.srv.byID(IssueID("linked"))
	is["attachments"] = map[string]any{"nodes": []any{map[string]any{"url": known}}} // a person linked it in Linear
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFields, Task: "linked", Add: map[string][]string{"links": {pr, doc, known}}}, start+11); err != nil {
		t.Fatal(err)
	}
	other, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start, For: f.ver.Agent, Pushed: pushed})
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Linked) != 0 {
		t.Fatalf("another agent's push attached %v", other.Linked)
	}
	// Since is past every section write: the links alone make the issue owed.
	rep, err = f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start + 11, For: f.work.Agent, Pushed: pushed})
	if err != nil {
		t.Fatal(err)
	}
	var links []string
	for _, w := range f.srv.writes {
		if strings.HasPrefix(w, "link ") {
			links = append(links, w)
		}
	}
	ident := is["identifier"].(string)
	if want := []string{"link " + ident + " url " + doc, "link " + ident + " pr " + pr}; !slices.Equal(links, want) {
		t.Fatalf("links written %v, want %v", links, want)
	}
	maps.Copy(pushed, rep.Pushed)
	// With nothing newer to push, the issue is not even fetched again.
	again, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start + 3600, For: f.work.Agent, Pushed: pushed})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Linked) != 0 || again.Fetched != 0 {
		t.Fatalf("a later push attached %v again, fetching %d issues", again.Linked, again.Fetched)
	}

	// A link Linear refuses stops the push with its error.
	if _, err := f.r.Append(f.work, 0, kernel.Event{V: 1, Kind: kernel.KindFields, Task: "linked", Add: map[string][]string{"links": {"https://example.org/refused"}}}, start+12); err != nil {
		t.Fatal(err)
	}
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start + 3600, For: f.work.Agent, Pushed: pushed}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a refused link: %v", err)
	}
}

// An assignee an agent sets on an imported task, to someone in the
// directory with a Linear user, reaches the issue through that agent's
// push, once. Another agent's push leaves it, so does a push once the
// issue already has that assignee, and an assignee with no Linear user is
// named and left.
func TestAnAssigneeAnAgentSetsReachesTheIssueThroughItsPush(t *testing.T) {
	f, start := pushFixture(t)
	task := TaskID(doneID)
	dir := &kernel.Directory{Entries: []kernel.DirectoryEntry{{ID: "rin", LinearID: "lu-rin"}, {ID: "zed"}}}
	set := func(who kernel.Signer, v string, at int64) {
		t.Helper()
		if _, err := f.r.Append(who, 0, kernel.Event{V: 1, Kind: kernel.KindFields, Task: task, Set: map[string]string{"assignee": v}, TakeOver: true}, at); err != nil {
			t.Fatal(err)
		}
	}
	assigns := func() []string {
		var out []string
		for _, w := range f.srv.writes {
			if strings.HasPrefix(w, "assign ") {
				out = append(out, w)
			}
		}
		return out
	}
	set(f.plan, "rin", start+100)
	if _, err := f.push(t, PushOptions{Org: "acme", Since: start, For: f.ver.Agent, Directory: dir}); err != nil {
		t.Fatal(err)
	}
	if a := assigns(); len(a) != 0 {
		t.Fatalf("another agent's push assigned %v", a)
	}
	rep, err := f.push(t, PushOptions{Org: "acme", Since: start, For: f.plan.Agent, Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	ident := f.srv.byID(doneID)["identifier"].(string)
	if a := assigns(); !slices.Equal(a, []string{"assign " + ident + " lu-rin"}) || !slices.Equal(rep.Assigned, []string{task}) {
		t.Fatalf("assigned %v, report %v", a, rep.Assigned)
	}
	if _, err := f.push(t, PushOptions{Org: "acme", Since: start, For: f.plan.Agent, Directory: dir}); err != nil {
		t.Fatal(err)
	}
	if a := assigns(); len(a) != 1 {
		t.Fatalf("a second push assigned again: %v", a)
	}
	set(f.plan, "zed", start+200)
	rep, err = f.push(t, PushOptions{Org: "acme", Since: start, For: f.plan.Agent, Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	if a := assigns(); len(a) != 1 || !slices.Equal(rep.NoUser, []string{task}) {
		t.Fatalf("an assignee with no Linear user: writes %v, no user %v", a, rep.NoUser)
	}
}
