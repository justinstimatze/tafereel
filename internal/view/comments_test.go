package view

import (
	"fmt"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

func commented(n int, text string) []kernel.Recorded {
	evs := fixture()
	for i := 1; i <= n; i++ {
		evs = append(evs, ev("comment", "justin", int64(300+i), kernel.Event{Text: fmt.Sprintf("c%d %s", i, text)}))
	}
	return evs
}

// The brief shows the newest BriefComments comments, newest first, with
// whom each names and what it answers, and says how many earlier ones it
// left to the log.
func TestBriefShowsTheNewestCommentsAndCountsTheRest(t *testing.T) {
	evs := commented(5, "ship it Friday")
	first := evs[len(evs)-5].ID
	reply := ev("comment", "w1", 400, kernel.Event{Text: "will do", Mentions: []string{"justin"}, ReplyTo: first})
	task := kernel.Fold(append(evs, reply)).Tasks["t1"]
	r := Brief(task, nil, BriefMax)
	if len(task.Comments) != 6 || len(r.Text) > BriefMax {
		t.Fatalf("%d comments, brief %d bytes", len(task.Comments), len(r.Text))
	}
	for _, want := range []string{"c5 ship it Friday", "c4 ship it Friday", "will do", " @justin re " + first} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("brief lacks %q:\n%s", want, r.Text)
		}
	}
	for _, not := range []string{"c1 ship", "c2 ship", "c3 ship"} {
		if strings.Contains(r.Text, not) {
			t.Errorf("brief shows an older comment %q", not)
		}
	}
	if !strings.Contains(strings.Join(r.Omitted, "; "), "earlier comments: 3 (tafereel log -task t1)") {
		t.Fatalf("omitted does not count the earlier comments: %v", r.Omitted)
	}
	if strings.Index(r.Text, "will do") > strings.Index(r.Text, "c5 ship it Friday") {
		t.Fatal("comments are not newest first")
	}
	if few := Brief(kernel.Fold(commented(2, "x")).Tasks["t1"], nil, BriefMax); strings.Contains(few.Text, "earlier comments") {
		t.Fatalf("a brief with every comment shown reports omissions: %v", few.Omitted)
	}
}

// Comments never starve the sections: a flood of long comments stays inside
// the cap, keeps the done-when, and names what was cut.
func TestLongCommentsStayInsideTheBriefCapAndNameTheCut(t *testing.T) {
	task := kernel.Fold(commented(40, strings.Repeat("long comment words. ", 80))).Tasks["t1"]
	r := Brief(task, nil, BriefMax)
	if len(r.Text) > BriefMax {
		t.Fatalf("brief is %d bytes, cap %d", len(r.Text), BriefMax)
	}
	if !strings.Contains(r.Text, "- [ ] p99 under 50ms") {
		t.Fatal("comments starved the done-when")
	}
	joined := strings.Join(r.Omitted, "; ")
	if !strings.Contains(joined, "earlier comments: 37") || !strings.Contains(r.Text, "omitted: ") {
		t.Fatalf("omitted %v", r.Omitted)
	}
}

// The log holds every comment, however many the brief leaves out.
func TestTheLogHoldsEveryComment(t *testing.T) {
	task := kernel.Fold(commented(5, "note")).Tasks["t1"]
	r := Log(task, nil, LogOldest, 0, 0)
	for i := 1; i <= 5; i++ {
		if !strings.Contains(r.Text, fmt.Sprintf("c%d note", i)) {
			t.Errorf("log lacks comment %d", i)
		}
	}
}

// A comment someone else wrote since the last read shows in the diff, and a
// diff with nothing else new still reports it.
func TestDiffShowsACommentWrittenSinceTheLastRead(t *testing.T) {
	before := kernel.Fold(fixture()).Tasks["t1"]
	cur := CursorOf(before, lease)
	if r := Diff(before, lease, &cur, DiffMax); r.Text != "" {
		t.Fatalf("an unchanged task has a diff: %q", r.Text)
	}
	after := kernel.Fold(append(fixture(), ev("comment", "justin", 500, kernel.Event{Text: "hold the release"}))).Tasks["t1"]
	r := Diff(after, lease, &cur, DiffMax)
	if !strings.Contains(r.Text, "new comment") || !strings.Contains(r.Text, "hold the release") {
		t.Fatalf("diff:\n%s", r.Text)
	}
	cur2 := CursorOf(after, lease)
	if r := Diff(after, lease, &cur2, DiffMax); r.Text != "" {
		t.Fatalf("a comment already read came back: %q", r.Text)
	}
}

// Full detail carries every comment; summary carries a count and leaves the
// list empty.
func TestExportCarriesCommentsInFullAndACountInSummary(t *testing.T) {
	st := kernel.Fold(commented(4, "note"))
	full := ExportOf(st, nil, nil, Filter{Tasks: []string{"t1"}}).Tasks[0]
	if len(full.Comments) != 4 || full.Comments[0].By != "justin" || full.Counts.Comments != 4 {
		t.Fatalf("full %+v counts %+v", full.Comments, full.Counts)
	}
	sum := ExportOf(st, nil, nil, Filter{Tasks: []string{"t1"}, Detail: Summary}).Tasks[0]
	if sum.Comments == nil || len(sum.Comments) != 0 || sum.Counts.Comments != 4 {
		t.Fatalf("summary %+v counts %+v", sum.Comments, sum.Counts)
	}
	none := ExportOf(kernel.Fold(fixture()), nil, nil, Filter{Tasks: []string{"t1"}}).Tasks[0]
	if none.Comments == nil || none.Counts.Comments != 0 {
		t.Fatalf("a task with no comments: %+v", none.Comments)
	}
}

// On an imported task, whose evidence is mostly the import's copies of
// Linear comments, the brief still shows what agents wrote: the newest
// evidence by an agent (not the newest copy), the latest handoff and the
// newest comments; the copies are what yields to the cap.
func TestBriefShowsAgentsWorkBeforeImportedCopies(t *testing.T) {
	task := &kernel.Task{ID: "t1", FiledBy: "linear@justin", Sections: map[string]*kernel.Section{
		"spec":   {Current: kernel.Version{Text: "s", By: "linear@justin"}},
		"source": {Current: kernel.Version{Text: "linear ACME-1", By: "linear@justin"}},
	}}
	for i := range 19 {
		task.Evidence = append(task.Evidence, kernel.Entry{ID: fmt.Sprintf("e%02d", i), By: "linear@justin", Text: strings.Repeat("copied from Linear ", 30)})
		if i == 5 {
			task.Evidence = append(task.Evidence, kernel.Entry{ID: "mine", By: "w1@justin", Text: "the test run passed"})
		}
	}
	task.Handoffs = []kernel.Entry{{ID: "h1", By: "w1@justin", Text: "blocked on Q1"}}
	task.Comments = []kernel.Comment{{ID: "c1", By: "w1@justin", Text: "a short note for justin"}}
	r := Brief(task, nil, BriefMax)
	for _, want := range []string{"a short note for justin", "the test run passed", "blocked on Q1"} {
		if !strings.Contains(r.Text, want) {
			t.Fatalf("brief lost %q:\n%s", want, r.Text)
		}
	}
	if !strings.Contains(strings.Join(r.Omitted, "|"), "evidence: ") {
		t.Fatalf("the copies were not counted as left out: %v", r.Omitted)
	}
	for _, o := range r.Omitted {
		if strings.HasPrefix(o, ":") {
			t.Fatalf("an omitted entry names nothing: %v", r.Omitted)
		}
	}
}
