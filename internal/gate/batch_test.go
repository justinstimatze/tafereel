package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

func batchFixture(t *testing.T) (Gate, kernel.Signer) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	s := kernel.Signer{Agent: "plan", Key: k}
	keys := kernel.Keys{"plan": k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	return Gate{Repo: r, Auth: keys, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}, s
}

func file(task, obj string) kernel.Event {
	return kernel.Event{V: 1, Kind: kernel.KindFile, Task: task, Objective: obj, Sections: map[string]string{"spec": "s", "done-when": "- [ ] it works"}}
}

// Each event in a batch is checked against the state plus the events before
// it: a task filed earlier in the batch can take evidence and a close.
func TestABatchSeesItsOwnEarlierEvents(t *testing.T) {
	g, s := batchFixture(t)
	ids, _, err := g.AppendBatch(s, []kernel.Event{
		file("t1", ""),
		{V: 1, Kind: kernel.KindEvidence, Task: "t1", Text: "seen"},
		{V: 1, Kind: kernel.KindClose, Task: "t1", Outcome: "wontdo", Text: "not now"},
	}, 100)
	if err != nil || len(ids) != 3 {
		t.Fatalf("%v %v", ids, err)
	}
	st, _ := g.Read()
	if tk := st.Tasks["t1"]; tk == nil || tk.ClosedAs != "wontdo" || len(tk.Evidence) != 1 {
		t.Fatalf("t1 %+v", tk)
	}
}

// A batch with refusals writes nothing and names every refusal: here a
// second filing of a task the batch already filed, a close of a task that
// does not exist, and a close after the batch closed the task.
func TestABatchIsRefusedWholeWithEveryReason(t *testing.T) {
	g, s := batchFixture(t)
	_, _, err := g.AppendBatch(s, []kernel.Event{
		file("t1", ""),
		file("t1", ""),
		{V: 1, Kind: kernel.KindClose, Task: "t9", Outcome: "wontdo", Text: "x"},
		{V: 1, Kind: kernel.KindClose, Task: "t1", Outcome: "wontdo", Text: "x"},
		{V: 1, Kind: kernel.KindClose, Task: "t1", Outcome: "wontdo", Text: "again"},
	}, 100)
	for _, want := range []string{"event 1", "already filed", "event 2", "no task t9", "event 4", "has ended"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %v", want, err)
		}
	}
	if err != nil && strings.Contains(err.Error(), "event 3") {
		t.Errorf("the first close of t1 was refused: %v", err)
	}
	if st, _ := g.Read(); len(st.Tasks) != 0 {
		t.Fatal("a refused batch wrote")
	}
}

// A close in a batch is refused for a queued task, which must be closed
// alone so its ready ref is released.
func TestABatchRefusesToCloseAQueuedTask(t *testing.T) {
	g, s := batchFixture(t)
	if _, _, err := g.AppendBatch(s, []kernel.Event{file("t1", "")}, 100); err != nil {
		t.Fatal(err)
	}
	if err := g.Ready(s, "t1", "", 0, 100); err != nil {
		t.Fatal(err)
	}
	_, _, err := g.AppendBatch(s, []kernel.Event{{V: 1, Kind: kernel.KindClose, Task: "t1", Outcome: "wontdo", Text: "x"}}, 100)
	if err == nil || !strings.Contains(err.Error(), "queued") {
		t.Fatalf("closing a queued task in a batch: %v", err)
	}
}

// Spending is counted through the batch: with a budget of 2 left, the
// third debit in one batch is refused, as it would be one write at a time.
func TestABatchCountsItsOwnSpending(t *testing.T) {
	g, s := batchFixture(t)
	if _, err := g.Repo.WriteObjective(s, "o", kernel.Objective{V: 1, Title: "o", Budget: 2}, g.Auth, 50); err != nil {
		t.Fatal(err)
	}
	_, _, err := g.AppendBatch(s, []kernel.Event{
		file("t1", "o"),
		{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "spec", Text: "s2"},
		{V: 1, Kind: kernel.KindPatch, Task: "t1", Section: "spec", Text: "s3"},
	}, 100)
	if !errors.Is(err, kernel.ErrOverBudget) || !strings.Contains(err.Error(), "event 2") {
		t.Fatalf("third debit: %v", err)
	}
}

// A batch is stamped on the gate's clock, as a single write is: an import
// run on a fixed clock files its sections at that time, so evidence recorded
// after it on the same clock is newer than every section it wrote.
func TestABatchIsStampedOnTheGatesClock(t *testing.T) {
	g, s := batchFixture(t)
	g.Now = func() int64 { return 12345 }
	if _, _, err := g.AppendBatch(s, []kernel.Event{file("t1", "")}, 12345); err != nil {
		t.Fatal(err)
	}
	st, _ := g.Read()
	if at := st.Tasks["t1"].Sections["spec"].Current.At; at != 12345 {
		t.Fatalf("spec stamped at %d, not the gate's 12345", at)
	}
}
