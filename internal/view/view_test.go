package view

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

var seq int

func id() string { seq++; return fmt.Sprintf("%040x", seq) }

func ev(kind, by string, at int64, e kernel.Event) kernel.Recorded {
	e.V, e.Kind = 1, kind
	if e.Task == "" {
		e.Task = "t1"
	}
	return kernel.Recorded{Event: e, ID: id(), Agent: by, At: at}
}

// fixture is a task with every part a brief renders.
func fixture() []kernel.Recorded {
	file := ev("file", "alice", 100, kernel.Event{Objective: "o1", Sections: map[string]string{
		"spec": "Make the widget fast.", "done-when": "- [ ] p99 under 50ms", "notes": "n", "risks": "r", "zeta": "z",
	}})
	patch := ev("patch", "bob", 110, kernel.Event{Section: "spec", Base: file.ID, Text: "Make the widget fast, and cached."})
	stale := ev("patch", "carol", 120, kernel.Event{Section: "spec", Base: file.ID, Text: "Make it slower."})
	return []kernel.Recorded{file, patch, stale,
		ev("evidence", "bob", 130, kernel.Event{Text: "bench: 61ms"}),
		ev("handoff", "bob", 140, kernel.Event{Text: "first pass done"}),
		ev("evidence", "bob", 150, kernel.Event{Text: "bench: 48ms"}),
		ev("handoff", "bob", 160, kernel.Event{Text: "cache landed; verify the p99"}),
	}
}

var lease = &kernel.Lease{OID: "l1", Task: "t1", State: "claimed", Holder: "bob", Epoch: 2, Expires: 1700000300}

// Two agents folding the same events, read in any order, render byte-identical
// briefs, and every stable section comes before the first volatile line.
func TestBriefIsByteIdenticalAndStableFirst(t *testing.T) {
	evs := fixture()
	want := Brief(kernel.Fold(evs).Tasks["t1"], lease, BriefMax).Text
	for i := 0; i < 20; i++ {
		shuffled := append([]kernel.Recorded{}, evs...)
		rand.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		if got := Brief(kernel.Fold(shuffled).Tasks["t1"], lease, BriefMax).Text; got != want {
			t.Fatalf("brief differs by read order:\n%s\n---\n%s", got, want)
		}
	}
	cut := strings.Index(want, "\n---\n")
	if cut < 0 {
		t.Fatal("no stable/volatile boundary")
	}
	order := []string{"## spec", "## done-when", "## notes", "## risks", "## zeta"}
	last := -1
	for _, h := range order {
		i := strings.Index(want, h)
		if i < 0 || i > cut || i < last {
			t.Fatalf("%q missing, after the boundary, or out of order:\n%s", h, want)
		}
		last = i
	}
	for _, v := range []string{"lease: claimed by bob", "handoff 2 of 2", "contested spec", "evidence "} {
		if i := strings.Index(want, v); i < cut {
			t.Fatalf("volatile %q is not after the boundary:\n%s", v, want)
		}
	}
	if strings.Contains(want, "first pass done") {
		t.Fatal("brief pushed an earlier handoff; it shows only the latest")
	}
	if !strings.Contains(want, "earlier handoffs: 1") {
		t.Fatal("brief does not name the earlier handoff it left out")
	}
}

// A closed task's brief opens with the close: its outcome, who closed it and
// why, so an agent cannot mistake it for open work.
func TestAClosedTasksBriefFirstLineNamesTheCloseItsOutcomeAndWhoClosedIt(t *testing.T) {
	evs := append(fixture(), ev("close", "dana", 170, kernel.Event{Outcome: "duplicate", Text: "same as t2"}))
	got := Brief(kernel.Fold(evs).Tasks["t1"], nil, BriefMax).Text
	first, _, _ := strings.Cut(got, "\n")
	if !strings.HasPrefix(first, "CLOSED as duplicate by dana (") {
		t.Fatalf("first line does not name the close:\n%s", got)
	}
	if !strings.Contains(got, "same as t2") {
		t.Fatalf("brief leaves out why it was closed:\n%s", got)
	}
	if open := Brief(kernel.Fold(fixture()).Tasks["t1"], lease, BriefMax).Text; strings.Contains(open, "CLOSED") {
		t.Fatalf("an open task's brief says closed:\n%s", open)
	}
}

// A read that cuts anything says so in Omitted and in its text, stays within
// its cap, and keeps the Done-when whole however long the spec is.
func TestBriefReportsOmittedWhenItTruncates(t *testing.T) {
	file := ev("file", "alice", 100, kernel.Event{Sections: map[string]string{
		"spec": strings.Repeat("long spec line. ", 1000), "done-when": "- [ ] the one check that matters",
	}})
	evs := []kernel.Recorded{file}
	for i := 0; i < 40; i++ {
		evs = append(evs, ev("evidence", "bob", int64(200+i), kernel.Event{Text: strings.Repeat("e", 300)}))
	}
	r := Brief(kernel.Fold(evs).Tasks["t1"], nil, BriefMax)
	if len(r.Text) > BriefMax {
		t.Fatalf("brief is %d bytes, cap %d", len(r.Text), BriefMax)
	}
	if !strings.Contains(r.Text, "- [ ] the one check that matters") {
		t.Fatal("a long spec starved the done-when")
	}
	joined := strings.Join(r.Omitted, "; ")
	if !strings.Contains(joined, "section spec:") || !strings.Contains(joined, "evidence:") {
		t.Fatalf("omitted does not name the cut spec and evidence: %v", r.Omitted)
	}
	if !strings.Contains(r.Text, "omitted: ") || !strings.Contains(r.Text, "[…]") {
		t.Fatal("the text itself does not mark the cut")
	}

	small := Brief(kernel.Fold(fixture()[:1]).Tasks["t1"], nil, BriefMax)
	if len(small.Omitted) != 0 || strings.Contains(small.Text, "omitted") {
		t.Fatalf("an uncut brief reports omissions: %v", small.Omitted)
	}
}

// Diff renders nothing when nothing moved, and when something did it shows
// exactly that: here the patched spec and the new evidence, not the
// untouched Done-when.
func TestDiffIsEmptyWhenNothingMovedAndNamesWhatDid(t *testing.T) {
	evs := fixture()
	task := kernel.Fold(evs).Tasks["t1"]
	c := CursorOf(task, lease)
	if r := Diff(task, lease, &c, DiffMax); r.Text != "" {
		t.Fatalf("unchanged task rendered %q", r.Text)
	}
	cur := task.Sections["spec"].Current.ID
	evs = append(evs,
		ev("patch", "bob", 200, kernel.Event{Section: "spec", Base: cur, Text: "Fast, cached, and measured."}),
		ev("evidence", "bob", 210, kernel.Event{Text: "bench: 40ms"}))
	r := Diff(kernel.Fold(evs).Tasks["t1"], lease, &c, DiffMax)
	for _, want := range []string{"## spec now", "Fast, cached, and measured.", "was " + cur, "bench: 40ms"} {
		if !strings.Contains(r.Text, want) {
			t.Fatalf("diff missing %q:\n%s", want, r.Text)
		}
	}
	if strings.Contains(r.Text, "done-when") || strings.Contains(r.Text, "bench: 48ms") {
		t.Fatalf("diff repeats what was already read:\n%s", r.Text)
	}
	if r := Diff(task, lease, nil, DiffMax); !strings.Contains(r.Text, "## done-when") {
		t.Fatal("with no cursor, diff is not the brief")
	}
}

// An event that arrives after a read but is ordered before what was read
// still shows in the next diff.
func TestDiffSeesALateEventOrderedEarlier(t *testing.T) {
	evs := fixture()
	task := kernel.Fold(evs).Tasks["t1"]
	c := CursorOf(task, lease)
	evs = append(evs, ev("evidence", "dave", 101, kernel.Event{Text: "late but early"}))
	if r := Diff(kernel.Fold(evs).Tasks["t1"], lease, &c, DiffMax); !strings.Contains(r.Text, "late but early") {
		t.Fatalf("late event missed:\n%s", r.Text)
	}
}

// A pulse over unchanged tips is the empty string; over moved tips it names
// tasks by transition and agents by lane, from ref names alone.
func TestPulseIsSilentWhenNothingMoved(t *testing.T) {
	old := map[string]string{
		kernel.ReadyPrefix + "t1":        "a",
		kernel.ReadyPrefix + "t2":        "b",
		kernel.LanePrefix + "bob/0":      "c",
		kernel.PolicyRef:                 "d",
		kernel.ClaimPrefix + "t3":        "e",
		kernel.LanePrefix + "carol/0":    "f",
		kernel.DonePrefix + "t0":         "g",
		kernel.ClaimPrefix + "unchanged": "h",
	}
	same := map[string]string{}
	for k, v := range old {
		same[k] = v
	}
	if r := Pulse(old, same, PulseMax, nil, ""); r.Text != "" || len(r.Omitted) != 0 {
		t.Fatalf("unchanged pulse rendered %q", r.Text)
	}
	now := map[string]string{
		kernel.ClaimPrefix + "t1":        "x", // claimed
		kernel.ReadyPrefix + "t2":        "b",
		kernel.LanePrefix + "bob/0":      "y", // bob wrote
		kernel.PolicyRef:                 "d",
		kernel.ClaimPrefix + "t3":        "z", // renewed
		kernel.LanePrefix + "carol/0":    "f",
		kernel.DonePrefix + "t0":         "g",
		kernel.ClaimPrefix + "unchanged": "h",
	}
	r := Pulse(old, now, PulseMax, nil, "").Text
	for _, want := range []string{"2 task(s) moved", "t1: ready -> claimed", "t3: claimed (lease renewed", "new events from: bob\n"} {
		if !strings.Contains(r, want) {
			t.Fatalf("pulse missing %q:\n%s", want, r)
		}
	}
	for _, not := range []string{"t2", "carol", "policy", "unchanged"} {
		if strings.Contains(r, not) {
			t.Fatalf("pulse names %q, which did not move:\n%s", not, r)
		}
	}
}

// A first pulse over a large workspace stays within its cap and counts the
// tasks it left out; short names are not listed, and objectives and other
// refs are capped and counted like tasks.
func TestPulseCapsAndCountsWhatItLeftOut(t *testing.T) {
	now := map[string]string{}
	for i := 0; i < 500; i++ {
		now[fmt.Sprintf("%st%03d", kernel.ReadyPrefix, i)] = "x"
		now[fmt.Sprintf("%sACME-%d", kernel.KeyPrefix, i)] = "x"
		now[fmt.Sprintf("%so%03d", kernel.ObjectivePrefix, i)] = "x"
		now[fmt.Sprintf("refs/tafereel/elsewhere/r%03d", i)] = "x"
	}
	r := Pulse(nil, now, PulseMax, nil, "")
	if len(r.Text) > PulseMax {
		t.Fatalf("pulse is %d bytes, cap %d", len(r.Text), PulseMax)
	}
	if strings.Contains(r.Text, "ACME-") {
		t.Fatal("pulse lists short names")
	}
	if len(r.Omitted) != 3 || !strings.Contains(strings.Join(r.Omitted, "|"), "objectives changed: ") || !strings.Contains(strings.Join(r.Omitted, "|"), "other refs moved: ") || !slices.ContainsFunc(r.Omitted, func(o string) bool {
		return strings.HasPrefix(o, "other refs moved: ") && strings.HasSuffix(o, " of 500 not shown")
	}) {
		t.Fatalf("omitted = %v", r.Omitted)
	}
	if !slices.ContainsFunc(r.Omitted, func(o string) bool {
		return strings.HasPrefix(o, "tasks moved: ") && strings.HasSuffix(o, " of 500 not shown")
	}) {
		t.Fatalf("omitted = %v", r.Omitted)
	}
	if !strings.Contains(r.Text, "500 task(s) moved") {
		t.Fatal("pulse header does not count every task")
	}
}

func TestStoreRoundTripsAndRefusesPathAgents(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenStore(dir, "../escape"); err == nil {
		t.Fatal("an agent id with a path separator named a directory")
	}
	s, err := OpenStore(dir, "w1@casey")
	if err != nil {
		t.Fatal(err)
	}
	if tips, err := s.Tips(); err != nil || tips != nil {
		t.Fatalf("fresh store: %v %v", tips, err)
	}
	want := map[string]string{"refs/tafereel/ready/t1": "a", "refs/tafereel/policy": "b"}
	if err := s.SaveTips(want); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Tips()
	if !equalTips(got, want) {
		t.Fatalf("tips %v, want %v", got, want)
	}
	task := kernel.Fold(fixture()).Tasks["t1"]
	if err := s.SaveCursor("t1", CursorOf(task, lease)); err != nil {
		t.Fatal(err)
	}
	c, err := s.Cursor("t1")
	if err != nil || c == nil || Diff(task, lease, c, DiffMax).Text != "" {
		t.Fatalf("cursor did not round-trip: %v %v", c, err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "tafereel", "agents", "w1@casey", "seen", ".tmp-*")); len(m) != 0 {
		t.Fatalf("temp files left behind: %v", m)
	}
}

// The backlog opens with the edges (each objective's open and done work, an
// objective nothing is open toward, tasks under an objective never written),
// then lists every open task oldest activity first with its queue state,
// leaves out closed and done ones, filters by objective, and when cut says
// how many tasks it did not show.
func TestBacklogListsOpenTasksOldestFirst(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"new":    {ID: "new", Objective: "a", LastAt: 300, Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "fresh one\nmore"}}}},
		"old":    {ID: "old", Objective: "b", LastAt: 100, Sections: map[string]*kernel.Section{"spec": {Current: kernel.Version{Text: "stale one"}}}},
		"mid":    {ID: "mid", Objective: "a", LastAt: 200},
		"gone":   {ID: "gone", LastAt: 50, Closed: &kernel.Entry{Text: "x"}},
		"finish": {ID: "finish", LastAt: 60, Done: &kernel.Verdict{}},
	}}
	objs := map[string]kernel.Objective{"a": {V: 1, Title: "ship a"}, "c": {V: 1, Title: "ship c"}}
	r := Backlog(st, objs, map[string]bool{"old": true}, map[string]bool{"mid": true}, "", nil, 0, BacklogMax)
	lines := strings.Split(strings.TrimSpace(r.Text), "\n")
	for i, want := range []string{
		"tafereel backlog: 3 open (1 ready, 1 claimed, 1 unqueued)",
		"objective a (ship a): 2 open, 0 done",
		"objective b: 1 open, but no such objective is written",
		"objective c (ship c): 0 open, 0 done; nothing open toward it",
		"old ready obj=b last=1970-01-01: stale one",
		"mid claimed obj=a",
		"new unqueued obj=a last=1970-01-01: fresh one",
	} {
		if !strings.HasPrefix(lines[i], want) {
			t.Fatalf("line %d %q, want prefix %q", i, lines[i], want)
		}
	}
	if strings.Contains(r.Text, "gone") || strings.Contains(r.Text, "finish") {
		t.Fatal("closed or done tasks listed")
	}
	if a := Backlog(st, nil, nil, nil, "a", nil, 0, BacklogMax); strings.Contains(a.Text, "old ") || !strings.Contains(a.Text, "2 open") {
		t.Fatalf("objective filter: %q", a.Text)
	}
	if cut := Backlog(st, nil, nil, nil, "", nil, 0, 520); !strings.Contains(cut.Text, "tasks: ") || !strings.Contains(cut.Text, "of 3 not shown") {
		t.Fatalf("cut backlog did not say what it left out: %q", cut.Text)
	}
}

// Evidence with a ref shows what it points at; evidence without one is
// marked as the agent's own account, so a verifier can tell them apart.
func TestBriefMarksWhetherEvidenceIsCheckable(t *testing.T) {
	evs := []kernel.Recorded{
		ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "x", "done-when": "y"}}),
		ev(kernel.KindEvidence, "w", 2, kernel.Event{Task: "t1", Text: "tests pass", Ref: "commit:3f2a9c1"}),
		ev(kernel.KindEvidence, "w", 3, kernel.Event{Task: "t1", Text: "looked fine to me"}),
		ev(kernel.KindEvidence, "w", 4, kernel.Event{Task: "t1", Text: "ci green", Ref: "run:9876"}),
	}
	b := Brief(kernel.Fold(evs).Tasks["t1"], nil, BriefMax).Text
	for _, want := range []string{"[commit:3f2a9c1]:\ntests pass", "(unreferenced: the agent's own account):\nlooked fine to me", "[run:9876, not checked by tafereel]:\nci green"} {
		if !strings.Contains(b, want) {
			t.Fatalf("brief lacks %q:\n%s", want, b)
		}
	}
}

// The fleet view puts the agent touching the most tasks first, counts only
// the window, and says what each agent filed and handed off, so a coordinator
// nobody appointed is the first line a person reads.
func TestFleetPutsTheWidestAgentFirst(t *testing.T) {
	f := func(by string, at int64, task, obj string) kernel.Recorded {
		return ev(kernel.KindFile, by, at, kernel.Event{Task: task, Objective: obj, Sections: map[string]string{"spec": "x"}})
	}
	evs := []kernel.Recorded{
		f("coord", 1000, "a", "o1"), f("coord", 1001, "b", "o2"),
		f("planner", 1002, "c", "o1"), f("planner", 1003, "d", "o1"),
		ev(kernel.KindEvidence, "coord", 1004, kernel.Event{Task: "c", Text: "x"}),
		ev(kernel.KindHandoff, "coord", 1005, kernel.Event{Task: "d", Text: "take this"}),
		ev(kernel.KindEvidence, "worker", 1006, kernel.Event{Task: "a", Text: "x"}),
		f("old", 10, "e", "o3"),
		ev(kernel.KindEvidence, "ghost", 1007, kernel.Event{Task: "never-filed", Text: "x"}), // orphaned by the fold
	}
	r := Fleet(kernel.Fold(evs), 4600, 3600, FleetMax) // the window starts at 1000
	lines := strings.Split(strings.TrimSpace(r.Text), "\n")
	for i, want := range []string{
		"tafereel fleet: 3 agents active in the 1h",
		"coord: 4 events on 4 tasks under 2 objectives (2 filed, 1 handed off)",
		"planner: 2 events on 2 tasks under 1 objectives (2 filed, 0 handed off)",
		"worker: 1 events on 1 tasks under 1 objectives; last",
	} {
		if i >= len(lines) || !strings.HasPrefix(lines[i], want) {
			t.Fatalf("line %d: got %q, want prefix %q\n%s", i, lines[min(i, len(lines)-1)], want, r.Text)
		}
	}
	if strings.Contains(r.Text, "old:") || strings.Contains(r.Text, "ghost:") {
		t.Fatalf("listed an agent outside the window or one whose only event was refused:\n%s", r.Text)
	}
}

// A view ends with the tip it was read from; an empty view stays empty, so
// an unchanged pulse still prints nothing.
func TestEveryViewCarriesItsTip(t *testing.T) {
	if got := Stamp("brief\n", "3f2a9c1d0e1f22334455"); got != "brief\ntip 3f2a9c1d0e1f\n" {
		t.Fatalf("stamped %q", got)
	}
	if got := Stamp("no newline", "ab"); got != "no newline\ntip ab\n" {
		t.Fatalf("stamped %q", got)
	}
	if got := Stamp("", "3f2a9c1d0e1f"); got != "" {
		t.Fatalf("an empty view gained a tip: %q", got)
	}
}

// A long log comes in pages: each fits the cap, names how many entries
// remain and the from that reads them, and the pages together hold every
// entry exactly once.
func TestLogPagesFitTheCapAndTogetherHoldEveryEntry(t *testing.T) {
	evs := []kernel.Recorded{ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] x"}})}
	for i := 0; i < 40; i++ {
		evs = append(evs, ev(kernel.KindEvidence, "w", int64(2+i), kernel.Event{Task: "t1", Text: fmt.Sprintf("note %02d %s", i, strings.Repeat("x", 120))}))
	}
	task := kernel.Fold(evs).Tasks["t1"]
	const max = 1200
	seen := map[string]int{}
	from, pages := 0, 0
	for {
		r := Log(task, nil, LogByKind, from, max)
		pages++
		if len(r.Text) > max {
			t.Fatalf("page %d is %d bytes, over %d", pages, len(r.Text), max)
		}
		for i := 0; i < 40; i++ {
			if strings.Contains(r.Text, fmt.Sprintf("note %02d ", i)) {
				seen[fmt.Sprint(i)]++
			}
		}
		_, next, ok := strings.Cut(r.Text, "read again with order kind from ")
		if !ok {
			if len(r.Omitted) != 0 {
				t.Fatalf("last page still names omitted %v", r.Omitted)
			}
			break
		}
		if len(r.Omitted) == 0 {
			t.Fatal("a page that stops early names nothing omitted")
		}
		fmt.Sscan(next, &from)
		if pages > 40 {
			t.Fatal("paging does not end")
		}
	}
	if pages < 2 || len(seen) != 40 {
		t.Fatalf("%d pages, %d of 40 entries seen", pages, len(seen))
	}
	for k, n := range seen {
		if n != 1 {
			t.Fatalf("entry %s shown %d times", k, n)
		}
	}
	if whole := Log(task, nil, LogByKind, 0, 0); strings.Contains(whole.Text, "log continues") || !strings.Contains(whole.Text, "note 39 ") {
		t.Fatal("max 0 did not return the whole record")
	}
}

// One section version larger than a page is split across pages, never cut
// inside a character, and every byte of it is still in the log.
func TestLogSplitsAnEntryLargerThanAPage(t *testing.T) {
	spec := strings.Repeat("één woord ", 600) // 6,600 bytes, multibyte
	task := kernel.Fold([]kernel.Recorded{ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": spec}})}).Tasks["t1"]
	const max = 1500
	var got strings.Builder
	from := 0
	for pages := 1; ; pages++ {
		r := Log(task, nil, LogByKind, from, max)
		if len(r.Text) > max || !utf8.ValidString(r.Text) {
			t.Fatalf("page %d: %d bytes, valid UTF-8 %v", pages, len(r.Text), utf8.ValidString(r.Text))
		}
		got.WriteString(r.Text)
		_, next, ok := strings.Cut(r.Text, "read again with order kind from ")
		if !ok {
			break
		}
		fmt.Sscan(next, &from)
		if pages > 20 {
			t.Fatal("paging does not end")
		}
	}
	entry := "## spec\n" + spec + "\n"
	pieces := splitLong([]string{entry}, 1000)
	var back strings.Builder
	for i, p := range pieces {
		if len(p) > 1000 || !utf8.ValidString(p) {
			t.Fatalf("piece %d: %d bytes, valid UTF-8 %v", i, len(p), utf8.ValidString(p))
		}
		if i > 0 {
			p = strings.TrimPrefix(p, "(continued) ")
		}
		if i < len(pieces)-1 {
			p = strings.TrimSuffix(p, "\n")
		}
		back.WriteString(p)
	}
	if len(pieces) < 7 || back.String() != entry {
		t.Fatalf("%d pieces; reassembled equal %v", len(pieces), back.String() == entry)
	}
}

// The default order is newest first, so one page carries the latest
// evidence; oldest reverses it; kind groups as sections then the rest.
func TestLogReadsNewestFirstByDefault(t *testing.T) {
	task := kernel.Fold([]kernel.Recorded{
		ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "the spec"}}),
		ev(kernel.KindEvidence, "w", 2, kernel.Event{Task: "t1", Text: "early note"}),
		ev(kernel.KindHandoff, "w", 3, kernel.Event{Task: "t1", Text: "handed over"}),
		ev(kernel.KindEvidence, "w", 4, kernel.Event{Task: "t1", Text: "latest note"}),
	}).Tasks["t1"]
	pos := func(order, s string) int { return strings.Index(Log(task, nil, order, 0, 0).Text, s) }
	if !(pos("", "latest note") < pos("", "handed over") && pos("", "handed over") < pos("", "early note") && pos("", "early note") < pos("", "the spec")) {
		t.Fatal("default is not newest first")
	}
	if !(pos(LogOldest, "the spec") < pos(LogOldest, "early note") && pos(LogOldest, "handed over") < pos(LogOldest, "latest note")) {
		t.Fatal("oldest is not oldest first")
	}
	if !(pos(LogByKind, "the spec") < pos(LogByKind, "handed over") && pos(LogByKind, "handed over") < pos(LogByKind, "early note")) {
		t.Fatal("kind does not group sections, handoffs, then evidence")
	}
	if ValidLogOrder("sideways") || !ValidLogOrder("") {
		t.Fatal("order validation")
	}
}

// The log lists work the fold fenced out, with its reason, so dropped
// work is seen as dropped and not as never done.
func TestLogNamesEachFencedOutEventWithItsReason(t *testing.T) {
	task := kernel.Fold([]kernel.Recorded{
		ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] x"}}),
		ev(kernel.KindPatch, "w", 2, kernel.Event{Task: "t1", Section: "done-when", Text: "- [x] x · fact:y", Fence: 3}),
	}).Tasks["t1"]
	out := Log(task, nil, "", 0, 0).Text
	if !strings.Contains(out, "fenced out") || !strings.Contains(out, "by w at 2, not applied: patch done-when: fenced: no lease epoch 3 on record") {
		t.Fatalf("log does not name the fenced patch:\n%s", out)
	}
}

// Every log page opens with the task's current state, so one page read
// alone is never an old picture.
func TestEveryLogPageCarriesTheCurrentState(t *testing.T) {
	evs := []kernel.Recorded{ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "s"}})}
	for i := 0; i < 30; i++ {
		evs = append(evs, ev(kernel.KindEvidence, "w", int64(2+i), kernel.Event{Task: "t1", Text: strings.Repeat("y", 150)}))
	}
	task := kernel.Fold(evs).Tasks["t1"]
	newest := task.Evidence[len(task.Evidence)-1].ID
	for _, from := range []int{0, 10, 25} {
		if r := Log(task, nil, LogOldest, from, 1200); !strings.Contains(r.Text, "now: spec ") || !strings.Contains(r.Text, "newest evidence "+newest) {
			t.Fatalf("page from %d lacks the current state", from)
		}
	}
}

// A section none of whose text fits the cap loses its heading too, so the
// brief never shows a heading over nothing; omitted still names it.
func TestABriefDropsTheHeadingOfASectionItCannotShow(t *testing.T) {
	v := func(s string) *kernel.Section { return &kernel.Section{Current: kernel.Version{Text: s}} }
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{
		"spec": v("do it"), "done-when": v("- [ ] done"),
		"fix": v(strings.Repeat("f", 900)), "observed": v(strings.Repeat("o", 900)),
	}}
	r := Brief(task, nil, 900)
	if strings.Contains(r.Text, "## observed") && !strings.Contains(r.Text, "ooo") {
		t.Fatalf("a heading over nothing:\n%s", r.Text)
	}
	if !strings.Contains(r.Text, "## spec") || !strings.Contains(r.Text, "## done-when") {
		t.Fatalf("spec or done-when lost its heading:\n%s", r.Text)
	}
	if !strings.Contains(strings.Join(r.Omitted, ";"), "section observed: 0 of 900") {
		t.Fatalf("omitted does not name the dropped section: %v", r.Omitted)
	}
}

// Under the cap, the newest evidence is served right after the done-when,
// before a long spec and long extra sections, so a verifier sees what was
// last claimed even on an imported task with many comments as evidence.
func TestABriefShowsTheNewestEvidenceBeforeTheSpecAndExtraSections(t *testing.T) {
	v := func(s string) *kernel.Section { return &kernel.Section{Current: kernel.Version{Text: s}} }
	task := &kernel.Task{ID: "t1", Sections: map[string]*kernel.Section{
		"spec": v(strings.Repeat("s", 3000)), "done-when": v("- [x] done"), "observed": v(strings.Repeat("o", 3000)),
	}, Evidence: []kernel.Entry{{ID: "e0", By: "linear", Text: strings.Repeat("old ", 200)}, {ID: "e1", By: "w1", Text: "dry run: no work was done"}}}
	r := Brief(task, nil, 1200)
	if !strings.Contains(r.Text, "dry run: no work was done") {
		t.Fatalf("evidence lost to a long section:\n%s\nomitted %v", r.Text, r.Omitted)
	}
}

// A task whose newest event is the import's last moved when Linear says it
// was updated, so a backlog of fresh imports still sorts and dates by real
// staleness; once an agent writes on it, its own last activity counts.
func TestBacklogDatesAnImportOnlyTaskByLinearsUpdate(t *testing.T) {
	imported := int64(1795000000) // the day of the import
	src := func(updated string) map[string]*kernel.Section {
		return map[string]*kernel.Section{"source": {Current: kernel.Version{By: "linear@casey", Text: "linear ACME-1 https://x\nid u\nupdated " + updated + "\nhash sha256:0"}}}
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"fresh":   {ID: "fresh", LastAt: imported, LastBy: "linear@casey", Sections: src("2026-11-01T00:00:00.000Z")},
		"stale":   {ID: "stale", LastAt: imported, LastBy: "linear@casey", Sections: src("2026-09-01T00:00:00.000Z")},
		"touched": {ID: "touched", LastAt: imported, LastBy: "w1@casey", Sections: src("2026-08-01T00:00:00.000Z")},
	}}
	lines := strings.Split(Backlog(st, nil, nil, nil, "", nil, 0, BacklogMax).Text, "\n")
	var got []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 2 && strings.HasPrefix(f[2], "last=") {
			got = append(got, f[0]+" "+f[2])
		}
	}
	want := []string{"stale last=2026-09-01", "fresh last=2026-11-01", "touched last=" + time.Unix(imported, 0).UTC().Format("2006-01-02")}
	if !slices.Equal(got, want) {
		t.Fatalf("backlog rows %q, want %q", got, want)
	}
}

// An order naming one kind of entry reads only that kind, newest first,
// and its next page keeps the order.
func TestALogOrderNamingAKindReadsOnlyThatKind(t *testing.T) {
	task := kernel.Fold([]kernel.Recorded{
		ev(kernel.KindFile, "p", 1, kernel.Event{Task: "t1", Sections: map[string]string{"spec": "the spec"}}),
		ev(kernel.KindEvidence, "w", 2, kernel.Event{Task: "t1", Text: "early note"}),
		ev(kernel.KindHandoff, "w", 3, kernel.Event{Task: "t1", Text: "handed over"}),
		ev(kernel.KindEvidence, "w", 4, kernel.Event{Task: "t1", Text: "latest note"}),
	}).Tasks["t1"]
	if !ValidLogOrder("evidence") || !ValidLogOrder("sections") {
		t.Fatal("a kind is not a valid order")
	}
	got := Log(task, nil, "evidence", 0, 0).Text
	if strings.Contains(got, "the spec") || strings.Contains(got, "handed over") || !(strings.Index(got, "latest note") < strings.Index(got, "early note")) {
		t.Fatalf("order evidence:\n%s", got)
	}
	if page := Log(task, nil, "evidence", 0, 1).Text; !strings.Contains(page, "read again with order evidence from 1") {
		t.Fatalf("first page of one:\n%s", page)
	}
	if got := Log(task, nil, "handoffs", 0, 0).Text; !strings.Contains(got, "handed over") || strings.Contains(got, "note") {
		t.Fatalf("order handoffs:\n%s", got)
	}
}

// A verifier reading the brief sees, word for word, the done-when lines a
// holder removed or changed and the spec as it was asked; lines only added
// show nothing.
func TestTheBriefListsTheRemovedLinesAndTheSpecBeforeTheHoldersEdit(t *testing.T) {
	tk := &kernel.Task{ID: "t1", FiledBy: "p", Sections: map[string]*kernel.Section{
		"spec":      {Current: kernel.Version{ID: "s2", By: "w", Text: "do half"}},
		"done-when": {Current: kernel.Version{ID: "b", By: "w", Text: "- [x] the fix is one line · commit:abc"}}},
		ClaimsRewritten: &kernel.Entry{ID: "b", By: "w"}, AgreedClaims: "the fix is one line\na person approves",
		AgreedSpec: &kernel.Version{ID: "s1", By: "p", Text: "do the whole thing"}}
	b := Brief(tk, nil, BriefMax).Text
	for _, want := range []string{"done-when lines w removed or changed, having held the task (b); verify needs accept_rewrite", "- a person approves", "spec as asked, before an agent that held the task edited it (version s1 by p):", "do the whole thing"} {
		if !strings.Contains(b, want) {
			t.Fatalf("brief lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(b, "- the fix is one line") {
		t.Fatalf("a kept line was listed as removed:\n%s", b)
	}
	tk.AgreedClaims, tk.AgreedSpec = "the fix is one line", nil
	if b := Brief(tk, nil, BriefMax).Text; strings.Contains(b, "accept_rewrite") || strings.Contains(b, "spec as asked") {
		t.Fatalf("nothing removed, yet flagged:\n%s", b)
	}
}

// A release moves a task back to Backlog, and a verify writes no status, so
// a Done task's last status event says Backlog. Its brief reads the workflow
// instead: the done status, under the workspace's own name for it.
func TestADoneTasksBriefShowsTheDoneStatusNotTheOneItsReleaseLeft(t *testing.T) {
	evs := append(fixture(), ev("status", "dana", 170, kernel.Event{Status: "Backlog"}))
	task := kernel.Fold(evs).Tasks["t1"]
	task.Done = &kernel.Verdict{ID: "v1", By: "vera", At: 200}
	head, _, _ := strings.Cut(Brief(task, nil, BriefMax).Text, "\n")
	if !strings.Contains(head, "· status Done") || strings.Contains(head, "Backlog") {
		t.Fatalf("default workflow: %s", head)
	}
	shipped := []kernel.StatusDef{{Name: "Backlog", Stage: kernel.StageOpen}, {Name: "Shipped", Stage: kernel.StageDone}}
	head, _, _ = strings.Cut(Brief(task, nil, BriefMax, shipped...).Text, "\n")
	if !strings.HasSuffix(head, "· status Shipped") {
		t.Fatalf("workspace workflow: %s", head)
	}
}
