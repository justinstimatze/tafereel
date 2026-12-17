package linear

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A close taken back in tafereel survives the round trip through Linear.
// The issue still reads Canceled (the push carried the close), and an
// import before the next push leaves the task open rather than closing it
// again from that stale state. The push then moves the issue to the status
// the task had before its close, and the import after leaves it so. A person
// canceling the issue again in Linear afterwards closes the task again.
func TestAReopenedTaskStaysOpenThroughTheLinearRoundTrip(t *testing.T) {
	f, start := pushFixture(t)
	id := TaskID(plainID)
	if _, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start}); err != nil {
		t.Fatal(err)
	}
	if st := f.srv.byID(plainID)["state"].(map[string]any); st["name"] != "Canceled" {
		t.Fatalf("the close did not reach Linear: %v", st)
	}
	g := f.gate(t, f.plan.Agent)
	at := parse(edited).Unix() + 3600
	g.Now = func() int64 { return at }
	if _, err := g.Reopen(f.plan, id, "the widget is back in scope", at); err != nil {
		t.Fatal(err)
	}
	open := func(when string) {
		t.Helper()
		task := f.state(t).Tasks[id]
		if task.Closed != nil || task.Status != "Todo" {
			t.Fatalf("%s: closed=%+v status=%q", when, task.Closed, task.Status)
		}
	}
	open("after the reopen")
	if rep, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil || slices.Contains(rep.Closed, id) {
		t.Fatalf("an import from Linear's stale Canceled closed it again: %+v %v", rep, err)
	}
	open("after an import before the push")
	f.srv.writes = nil
	rep, err := f.push(t, PushOptions{Team: "ENG", Org: "acme", Since: start})
	if err != nil || !slices.Contains(f.srv.writes, "state ENG-2 Todo") {
		t.Fatalf("the push did not carry the reopen back: wrote %v, %+v %v", f.srv.writes, rep, err)
	}
	if _, err := f.run(t, Options{Team: "ENG", Full: true}); err != nil {
		t.Fatal(err)
	}
	open("after the push and an import")

	later := time.Unix(at+3600, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	is := f.srv.byID(plainID)
	is["state"] = map[string]any{"type": "canceled", "name": "Canceled"}
	is["updatedAt"] = later
	is["stateHistory"] = map[string]any{"nodes": []any{map[string]any{"startedAt": later}}}
	gi := f.gate(t, f.imp.Agent)
	gi.Now = func() int64 { return at + 7200 } // the import runs after that cancel, as it would
	if rep, err := Import(context.Background(), &Client{URL: f.url, Key: "lin_api_test"}, gi, f.imp, Options{Team: "ENG", Full: true, Objectives: &f.desk}, 100); err != nil || !slices.Contains(rep.Closed, id) {
		t.Fatalf("a cancel in Linear after the reopen did not close the task: %+v %v", rep, err)
	}
	if task := f.state(t).Tasks[id]; task.Closed == nil {
		t.Fatal("still open after Linear canceled it again")
	}
}
