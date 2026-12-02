package view

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Stats counts only what happened at or after since: filings by their
// oldest section version, Done, closes by outcome, reaped leases, contests
// open or turned down, and Done verdicts that no longer count.
func TestStatsCountsWhatTheFleetDidSince(t *testing.T) {
	sec := func(at ...int64) *kernel.Section {
		s := &kernel.Section{Current: kernel.Version{At: at[len(at)-1]}}
		for _, a := range at[:len(at)-1] {
			s.History = append(s.History, kernel.Version{At: a})
		}
		return s
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"old": {ID: "old", Sections: map[string]*kernel.Section{"spec": sec(50, 150)}, // filed before, edited after
			Closed: &kernel.Entry{At: 60}, ClosedAs: "wontdo"},
		"dup": {ID: "dup", Sections: map[string]*kernel.Section{"spec": sec(110)}, Closed: &kernel.Entry{At: 120}, ClosedAs: "duplicate"},
		"won": {ID: "won", Sections: map[string]*kernel.Section{"spec": sec(105), "done-when": sec(140)}, Done: &kernel.Verdict{At: 160},
			Contested: []kernel.Contest{{Proposed: kernel.Version{At: 130}}}, Rejected: []kernel.Version{{At: 90}, {At: 135}}},
		"undone": {ID: "undone", Sections: map[string]*kernel.Section{"spec": sec(101)}, Done: &kernel.Verdict{At: 99}, NotDone: "done-when edited"},
	}}
	fences := map[string]map[int]kernel.Tenure{
		"won": {1: {End: 120, EndedBy: "reap"}, 2: {End: 130, EndedBy: "release"}, 3: {}},
		"old": {1: {End: 70, EndedBy: "reap"}},
	}
	s := StatsOf(st, fences, 100, "")
	want := Stats{Since: 100, Filed: 3, Done: 1, Closed: map[string]int{"duplicate": 1}, Reaped: 1, Contests: 2, Undone: 1}
	if s.Filed != want.Filed || s.Done != want.Done || len(s.Closed) != 1 || s.Closed["duplicate"] != 1 ||
		s.Reaped != want.Reaped || s.Contests != want.Contests || s.Undone != want.Undone {
		t.Fatalf("got %+v, want %+v", s, want)
	}
	if txt := s.Text(); !strings.Contains(txt, "filed 3, done 1 (3.00 filed per done; 1 signed by an agent that held the task)") || !strings.Contains(txt, "closed: duplicate 1") {
		t.Fatalf("text:\n%s", txt)
	}
}

// With an agent, stats count only that agent's part: its filings, closes,
// proposals and reaped leases, Done and Done that does not count on the
// tasks it held last, the re-checks that revoked its verdicts, and its own
// tool-call log.
func TestStatsForOneAgentCountThatAgentsPartOnly(t *testing.T) {
	sec := func(at int64) *kernel.Section { return &kernel.Section{Current: kernel.Version{At: at}} }
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a1": {ID: "a1", FiledBy: "a", Sections: map[string]*kernel.Section{"spec": sec(10)}, Done: &kernel.Verdict{By: "v", At: 20},
			Contested: []kernel.Contest{{Proposed: kernel.Version{By: "a", At: 15}}, {Proposed: kernel.Version{By: "b", At: 15}}},
			Rejected:  []kernel.Version{{By: "b", At: 16}}},
		"b1": {ID: "b1", FiledBy: "b", Sections: map[string]*kernel.Section{"spec": sec(10)}, Done: &kernel.Verdict{By: "v", At: 20},
			Closed: nil, Reopens: []kernel.Reopen{{Entry: kernel.Entry{At: 18}, Verifier: "a"}, {Entry: kernel.Entry{At: 19}, Verifier: "v"}}},
		"c1": {ID: "c1", FiledBy: "b", Sections: map[string]*kernel.Section{"spec": sec(10)}, Closed: &kernel.Entry{By: "a", At: 12}, ClosedAs: "wontdo"},
		"c2": {ID: "c2", FiledBy: "a", Sections: map[string]*kernel.Section{"spec": sec(10)}, Closed: &kernel.Entry{By: "b", At: 12}, ClosedAs: "duplicate"},
		"u1": {ID: "u1", FiledBy: "b", Sections: map[string]*kernel.Section{"spec": sec(10)}, NotDone: "done-when edited"},
		"u2": {ID: "u2", FiledBy: "b", Sections: map[string]*kernel.Section{"spec": sec(10)}, NotDone: "done-when edited"},
	}}
	fences := map[string]map[int]kernel.Tenure{
		"a1": {1: {Holder: "b", End: 12, EndedBy: "reap"}, 2: {Holder: "a", End: 14, EndedBy: "release"}},
		"b1": {1: {Holder: "b", End: 11, EndedBy: "reap"}, 2: {Holder: "a", End: 13, EndedBy: "reap"}, 3: {Holder: "b", End: 17, EndedBy: "release"}},
		"u1": {1: {Holder: "a", End: 14, EndedBy: "release"}},
		"u2": {1: {Holder: "b", End: 14, EndedBy: "release"}},
	}
	s := StatsOf(st, fences, 0, "a")
	if s.Filed != 2 || s.Done != 1 || len(s.Closed) != 1 || s.Closed["wontdo"] != 1 || s.Reaped != 1 || s.Contests != 1 || s.Undone != 1 ||
		len(s.Reopened) != 1 || s.Reopened["a"] != 1 {
		t.Fatalf("a's part: %+v", s)
	}
	if txt := s.Text(); !strings.HasPrefix(txt, "a only, since all time: filed 2, done 1") {
		t.Fatalf("text:\n%s", txt)
	}
	all := StatsOf(st, fences, 0, "")
	if all.Filed != 6 || all.Done != 2 || all.Reaped != 3 || all.Contests != 3 || all.Undone != 2 || len(all.Reopened) != 2 {
		t.Fatalf("fleet: %+v", all)
	}

	dir := t.TempDir()
	for _, agent := range []string{"a", "b"} {
		st, err := OpenStore(dir, agent)
		if err != nil {
			t.Fatal(err)
		}
		for range len(agent) + map[string]int{"a": 0, "b": 2}[agent] {
			if err := st.LogCall(Call{At: 5, Tool: "tafereel_brief"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if c, err := CallsSince(dir, 0, "a"); err != nil || c["tafereel_brief"].Calls != 1 {
		t.Fatalf("a's calls: %+v %v", c, err)
	}
	if c, err := CallsSince(dir, 0, "nobody"); err != nil || len(c) != 0 {
		t.Fatalf("an agent with no log: %+v %v", c, err)
	}
	if _, err := CallsSince(dir, 0, "../a"); err == nil {
		t.Fatal("an agent id that is a path was read")
	}
	if c, err := CallsSince(dir, 0, ""); err != nil || c["tafereel_brief"].Calls != 4 {
		t.Fatalf("every agent's calls: %+v %v", c, err)
	}
}

// Done verdicts that no longer count are named for what they are, of any
// age whatever the window, with each reason and its count, a reopen's by
// its verifier and not its text.
func TestStatsNamesTheDoneThatNoLongerCountsByReason(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"a": {ID: "a", NotDone: "done-when changed after it was verified"},
		"b": {ID: "b", NotDone: "done-when changed after it was verified"},
		"c": {ID: "c", NotDone: "reopened by v@justin: the build is red again"},
	}}
	txt := StatsOf(st, nil, 100, "").Text()
	want := "done verdicts that no longer count, of any age: 3 (done-when changed after it was verified 2, reopened by v@justin 1)"
	if !strings.Contains(txt, want) {
		t.Fatalf("text does not say %q:\n%s", want, txt)
	}
	if strings.Contains(txt, "build is red") || strings.Contains(txt, "revoked") {
		t.Fatalf("text carries a reopen's text or the old label:\n%s", txt)
	}
}

// A Done signed by an agent that once held the task is counted as the
// worker's own sign-off; one signed by an agent that never held it is not.
func TestStatsCountsTheDoneItsVerifierHeld(t *testing.T) {
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"own":   {ID: "own", Done: &kernel.Verdict{By: "w@justin", At: 200}},
		"other": {ID: "other", Done: &kernel.Verdict{By: "v@justin", At: 200}},
		"early": {ID: "early", Done: &kernel.Verdict{By: "v@justin", At: 200}},
	}}
	fences := map[string]map[int]kernel.Tenure{
		"own":   {1: {Holder: "w@justin", Start: 100, End: 150}},
		"other": {1: {Holder: "w@justin", Start: 100, End: 150}},
		"early": {1: {Holder: "v@justin", Start: 10, End: 20}, 2: {Holder: "w@justin", Start: 100, End: 150}},
	}
	s := StatsOf(st, fences, 100, "")
	if s.Done != 3 || s.SelfDone != 2 {
		t.Fatalf("done %d, by a holder %d; want 3 and 2", s.Done, s.SelfDone)
	}
	if want := "2 signed by an agent that held the task"; !strings.Contains(s.Text(), want) {
		t.Fatalf("text does not say %q:\n%s", want, s.Text())
	}
	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"done_by_a_holder":2`) {
		t.Fatalf("JSON lacks done_by_a_holder: %s", raw)
	}
}

// Stats over any fleet stays under the brief's cap: the per-agent lines
// name the agents with the largest counts and how many more the JSON holds.
func TestStatsTextStaysUnderTheCapAndNamesWhatItOmits(t *testing.T) {
	s := Stats{Closed: map[string]int{}, Idle: map[string]float64{}, Reopened: map[string]int{}}
	for i := 0; i < 300; i++ {
		s.Idle[fmt.Sprintf("worker-%03d@fleet", i)] = float64(i)
		s.Reopened[fmt.Sprintf("verifier-%03d@fleet", i)] = i
	}
	txt := s.Text()
	if len(txt) > BriefMax {
		t.Fatalf("stats is %d bytes, cap %d:\n%s", len(txt), BriefMax, txt)
	}
	if !strings.Contains(txt, "worker-299@fleet 299.0") || !strings.Contains(txt, "verifier-299@fleet 299") {
		t.Fatalf("stats does not lead with the largest:\n%s", txt)
	}
	if strings.Count(txt, "omitted: 292 more agents, in -json") != 2 {
		t.Fatalf("stats does not name what it cut:\n%s", txt)
	}
}

// A task an import filed, its source section written with its first
// version, counts as imported and not as filed, so filed per done is the
// agents' own filings; an agent's filing still counts, even one that adds a
// source section later.
func TestStatsCountsImportsApartFromFilings(t *testing.T) {
	v := func(by string, at int64) *kernel.Section {
		return &kernel.Section{Current: kernel.Version{By: by, At: at}}
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"lin-1":   {ID: "lin-1", FiledBy: "linear", Sections: map[string]*kernel.Section{"spec": v("linear", 110), "source": v("linear", 110)}},
		"lin-2":   {ID: "lin-2", FiledBy: "linear", Sections: map[string]*kernel.Section{"spec": v("linear", 120), "source": v("linear", 120)}, Done: &kernel.Verdict{At: 130}},
		"mine":    {ID: "mine", FiledBy: "w1", Sections: map[string]*kernel.Section{"spec": v("w1", 115)}},
		"noted":   {ID: "noted", FiledBy: "w1", Sections: map[string]*kernel.Section{"spec": v("w1", 116), "source": v("w1", 140)}},
		"adopted": {ID: "adopted", FiledBy: "w1", Sections: map[string]*kernel.Section{"spec": v("w1", 117), "source": v("linear", 117)}},
	}}
	s := StatsOf(st, nil, 100, "")
	if s.Filed != 3 || s.Imported != 2 || s.Done != 1 {
		t.Fatalf("filed %d imported %d done %d, want 3, 2, 1", s.Filed, s.Imported, s.Done)
	}
	if txt := s.Text(); !strings.Contains(txt, "filed 3, imported 2, done 1 (3.00 filed per done") {
		t.Fatalf("text:\n%s", txt)
	}
	if b, _ := json.Marshal(s); !strings.Contains(string(b), `"imported":2`) {
		t.Fatalf("json: %s", b)
	}
}

// Stats charges each ticked line resting on evidence older than the task's
// last change to whoever last wrote the task's done-when; a task whose
// evidence followed its last change, or one with no ref evidence, adds nothing.
func TestStatsCountsEachAgentsTicksWithoutFreshEvidence(t *testing.T) {
	task := func(id, ticker string, spec, proof int64) *kernel.Task {
		return &kernel.Task{ID: id, FiledBy: "p", Sections: map[string]*kernel.Section{
			"spec":      {Current: kernel.Version{By: "p", At: spec}},
			"done-when": {Current: kernel.Version{By: ticker, At: 5, Text: "- [x] a · run:1\n- [x] b · run:1\n- [ ] c"}},
		}, Evidence: []kernel.Entry{{By: ticker, At: proof, Ref: "run:1"}}}
	}
	st := &kernel.State{Tasks: map[string]*kernel.Task{
		"stale": task("stale", "w1", 9, 3), "fresh": task("fresh", "w2", 2, 3), "also": task("also", "w1", 8, 4),
	}}
	st.Tasks["noref"] = task("noref", "w2", 9, 3)
	st.Tasks["noref"].Evidence[0].Ref = ""
	s := StatsOf(st, nil, 0, "")
	if len(s.Stale) != 1 || s.Stale["w1"] != 4 {
		t.Fatalf("stale ticks %v, want w1: 4", s.Stale)
	}
	if mine := StatsOf(st, nil, 0, "w2"); mine.Stale != nil {
		t.Fatalf("w2's stale ticks %v, want none", mine.Stale)
	}
}

// The call log keeps a task as at most 64 bytes of printable text, since
// it is whatever the caller sent, and sets itself aside at MaxCallLog so it
// never grows past twice that, counting what it set aside.
func TestTheCallLogStaysSmallWhateverTheCallerSends(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStore(dir, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.LogCall(Call{At: 1, Tool: "tafereel_brief", Task: "\x1b[2J" + strings.Repeat("é", 100)}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(st.dir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var c Call
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Task) > 64 || !utf8.ValidString(c.Task) || strings.ContainsRune(c.Task, 0x1b) {
		t.Fatalf("logged task %q (%d bytes)", c.Task, len(c.Task))
	}

	big := filepath.Join(st.dir, "calls.jsonl")
	line, _ := json.Marshal(Call{At: 2, Tool: "tafereel_pulse"})
	if err := os.WriteFile(big, bytes.Repeat(append(line, '\n'), MaxCallLog/len(line)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.LogCall(Call{At: 3, Tool: "tafereel_next"}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(big); err != nil || fi.Size() >= MaxCallLog {
		t.Fatalf("the log was not set aside at MaxCallLog: %v %v", fi.Size(), err)
	}
	got, err := CallsSince(dir, 0, "a")
	if err != nil || got["tafereel_next"].Calls != 1 || got["tafereel_pulse"].Calls == 0 {
		t.Fatalf("calls after setting aside: %+v %v", got, err)
	}
	if every, err := CallsSince(dir, 0, ""); err != nil || every["tafereel_pulse"].Calls != got["tafereel_pulse"].Calls {
		t.Fatalf("every agent's calls left out the set-aside log: %+v %v", every, err)
	}
}
