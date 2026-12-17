package gate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Reopening a closed task takes its close back: the task is open again in
// the status it had when it was closed, dated to the reopen, with the close kept in the record
// and nobody charged. A task closed with no status comes back in the
// workflow's first open status. A planner may do it, and the worker that
// filed it; an auditor, who may reopen Done, may not take back a close.
// It needs a reason, and the task may be closed again afterwards.
func TestReopeningAClosedTaskRestoresTheStatusItHadAndChargesNobody(t *testing.T) {
	g, w, a, f, clock := endedFixture(t)
	file := func(by kernel.Signer, task string) {
		t.Helper()
		if _, err := g.Append(by, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: map[string]string{"spec": "s " + task, "done-when": "- [ ] it works"}}); err != nil {
			t.Fatal(err)
		}
	}
	file(w, "t1")
	file(w, "t2")
	file(f, "t3")
	if _, err := g.SetStatus(w, "t1", "In Progress", "", *clock); err != nil {
		t.Fatal(err)
	}
	for task, by := range map[string]kernel.Signer{"t1": w, "t2": w, "t3": f} {
		if err := g.Repo.Close(by, task, "wontdo", "not needed", g.Auth, *clock); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := g.Reopen(a, "t1", "needed after all", *clock); !errors.Is(err, kernel.ErrRole) {
		t.Fatalf("an auditor took back a close: %v", err)
	}
	if _, err := g.Reopen(w, "t1", "", *clock); err == nil {
		t.Fatal("took back a close with no reason")
	}
	*clock += 5
	at := *clock
	if _, err := g.Reopen(w, "t1", "needed after all", *clock); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Reopen(w, "t2", "still wanted", *clock); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Reopen(f, "t3", "filed it too soon to close", *clock); err != nil {
		t.Fatalf("the filer took back its own close: %v", err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	defs := kernel.StatusesOf(g.Auth)
	t1 := st.Tasks["t1"]
	if t1.Closed != nil || t1.ClosedAs != "" || t1.Status != "In Progress" || t1.StatusAt <= at || t1.StatusBy != w.Agent || kernel.StatusName(defs, t1, false) != "In Progress" {
		t.Fatalf("t1 after reopen: closed=%v as=%q status=%q at=%d by=%s", t1.Closed, t1.ClosedAs, t1.Status, t1.StatusAt, t1.StatusBy)
	}
	if u := t1.LastUnclose(); u == nil || u.Text != "needed after all" || u.ClosedAs != "wontdo" || u.Closed.Text != "not needed" || len(t1.Reopens) != 0 {
		t.Fatalf("t1's record: unclose %+v, reopens %v", u, t1.Reopens)
	}
	if t2 := st.Tasks["t2"]; t2.Closed != nil || t2.Status != "Backlog" {
		t.Fatalf("t2, closed with no status, came back as %q (closed %v)", t2.Status, t2.Closed)
	}
	if t3 := st.Tasks["t3"]; t3.Closed != nil {
		t.Fatalf("t3 still closed: %+v", t3.Closed)
	}
	if l, err := g.Repo.LeaseOf("t1", g.Auth); err != nil || l != nil {
		t.Fatalf("a reopen queued the task: %+v %v", l, err)
	}
	if _, err := g.SetStatus(w, "t1", "Todo", "", *clock); err != nil {
		t.Fatalf("a move once reopened: %v", err)
	}
	if err := g.Repo.Close(w, "t1", "obsolete", "superseded", g.Auth, *clock+10); err != nil {
		t.Fatalf("closing a reopened task again: %v", err)
	}
	if st, err = g.Read(); err != nil || st.Tasks["t1"].ClosedAs != "obsolete" {
		t.Fatalf("t1 closed again: %+v %v", st.Tasks["t1"].Closed, err)
	}
}

// Reopening a Done task is the failed re-check it always was: its verdict
// is revoked and charged to its verifier, never to an unclose, and the
// task's own verifier may not do it.
func TestReopeningADoneTaskStillRevokesItsVerdict(t *testing.T) {
	g, w, a, _, clock := endedFixture(t)
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [x] it works · fact:seen"}}); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(w, "t1", "", 1, *clock); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Repo.Claim(w, "t1", 3600, time.Now().Unix(), g.Auth); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindEvidence, Task: "t1", Text: "checked", Ref: "run:1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(w, "t1", *clock+1, false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Reopen(w, "t1", "short", *clock); err == nil || !strings.Contains(err.Error(), "verified t1 itself") {
		t.Fatalf("its own verifier reopened t1: %v", err)
	}
	if _, err := g.Reopen(a, "t1", "the page still 500s", *clock); err != nil {
		t.Fatal(err)
	}
	st, err := g.Read()
	if err != nil {
		t.Fatal(err)
	}
	t1 := st.Tasks["t1"]
	if ro := t1.LastReopen(); t1.Done != nil || ro == nil || ro.Verifier != w.Agent || len(t1.Uncloses) != 0 {
		t.Fatalf("after the reopen: done=%v reopen=%+v uncloses=%v", t1.Done, ro, t1.Uncloses)
	}
}
