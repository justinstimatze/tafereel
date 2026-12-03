package gate

import (
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

func comment(task, text string, mentions []string, replyTo string) kernel.Event {
	return kernel.Event{Kind: kernel.KindComment, Task: task, Text: text, Mentions: mentions, ReplyTo: replyTo}
}

// Under a policy a mention names a person, a member or an agent in it, and
// the refusal lists every bad mention at once, on Append and in a batch,
// with nothing written.
func TestACommentMentioningSomeoneOutsideThePolicyIsRefusedWithEveryName(t *testing.T) {
	g, w := machineGate(t)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	before, _ := g.Read()
	bad := comment("t1", "ping", []string{"justin", "nobody", "ana", "w9@justin"}, "")
	_, errAppend := g.Append(w, bad)
	_, _, errBatch := g.AppendBatch(w, []kernel.Event{bad}, 100)
	for name, err := range map[string]error{"append": errAppend, "batch": errBatch} {
		if err == nil || !strings.Contains(err.Error(), `"nobody"`) || !strings.Contains(err.Error(), `"w9@justin"`) {
			t.Errorf("%s did not name every bad mention: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), `"justin"`) || strings.Contains(err.Error(), `"ana"`) {
			t.Errorf("%s refused a known id: %v", name, err)
		}
	}
	after, _ := g.Read()
	if len(after.Activity) != len(before.Activity) || len(after.Tasks["t1"].Comments) != 0 {
		t.Fatal("a refused comment was written")
	}
	for _, ok := range []kernel.Event{comment("t1", "to a person", []string{"justin"}, ""), comment("t1", "to a member", []string{"ana"}, ""), comment("t1", "to an agent", []string{"w1@justin"}, "")} {
		if _, err := g.Append(w, ok); err != nil {
			t.Errorf("%v: %v", ok.Mentions, err)
		}
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{comment("t1", "batched", []string{"ana", "justin"}, "")}, 101); err != nil {
		t.Fatalf("batch of known mentions: %v", err)
	}
}

// A reply names a comment already on the task, on Append and in a batch;
// the refusal comes with a mention's refusal, every reason together.
func TestACommentReplyMustNameACommentOnTheTask(t *testing.T) {
	g, w := machineGate(t)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w, file("t2", "")); err != nil {
		t.Fatal(err)
	}
	first, err := g.Append(w, comment("t1", "first", nil, ""))
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, err := g.Append(w, comment("t2", "on t2", nil, ""))
	if err != nil {
		t.Fatal(err)
	}
	ghost := strings.Repeat("9", 40)
	for name, id := range map[string]string{"nothing": ghost, "another task's comment": elsewhere.ID} {
		bad := comment("t1", "reply", nil, id)
		if _, err := g.Append(w, bad); err == nil || !strings.Contains(err.Error(), "names no comment on t1") {
			t.Errorf("append, reply to %s: %v", name, err)
		}
		if _, _, err := g.AppendBatch(w, []kernel.Event{bad}, 100); err == nil || !strings.Contains(err.Error(), "names no comment on t1") {
			t.Errorf("batch, reply to %s: %v", name, err)
		}
	}
	_, err = g.Append(w, comment("t1", "both wrong", []string{"nobody"}, ghost))
	if err == nil || !strings.Contains(err.Error(), `"nobody"`) || !strings.Contains(err.Error(), "names no comment") {
		t.Fatalf("one reason only: %v", err)
	}
	if _, err := g.Append(w, comment("t1", "reply", []string{"justin"}, first.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{comment("t1", "reply again", nil, first.ID)}, 101); err != nil {
		t.Fatalf("batch reply to a comment on the task: %v", err)
	}
	st, _ := g.Read()
	if len(st.Tasks["t1"].Comments) != 3 || len(st.Orphans) != 0 {
		t.Fatalf("comments %+v, orphans %v", st.Tasks["t1"].Comments, st.Orphans)
	}
}

// A comment on a task that does not exist is refused, alone or in a batch.
func TestACommentOnATaskThatDoesNotExistIsRefused(t *testing.T) {
	g, w := machineGate(t)
	if _, err := g.Append(w, comment("ghost", "hello", nil, "")); err == nil || !strings.Contains(err.Error(), "no task ghost") {
		t.Fatalf("append: %v", err)
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{comment("ghost", "hello", nil, "")}, 100); err == nil || !strings.Contains(err.Error(), "no task ghost") {
		t.Fatalf("batch: %v", err)
	}
}

// A comment is not news to its writer: the next diff does not report it.
func TestAnAgentsOwnCommentIsNotNewsToIt(t *testing.T) {
	g, s := batchFixture(t)
	if _, err := g.Append(s, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	st, err := view.OpenStore(g.Repo.Dir, s.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g.Store = st
	if _, err := g.Missed("t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(s, comment("t1", "mine", nil, "")); err != nil {
		t.Fatal(err)
	}
	if missed, err := g.Missed("t1"); err != nil || missed != "" {
		t.Fatalf("own comment reported as news: %q %v", missed, err)
	}
}
