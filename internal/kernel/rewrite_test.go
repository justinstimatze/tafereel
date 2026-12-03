package kernel

import (
	"fmt"
	"strings"
	"testing"
)

// The holder may tick its own done-when, but changing what a line claims
// is flagged for the verifier; a rewrite by someone not holding the task
// that puts every agreed line back clears the flag.
func TestAHolderRewritingItsDoneWhenClaimsIsFlaggedButTickingIsNot(t *testing.T) {
	patch := func(id, agent, base, text string, fence int, at int64) Recorded {
		return Recorded{Event: Event{V: 1, Kind: KindPatch, Task: "t1", Section: "done-when", Base: base, Text: text, Fence: fence}, ID: id, Agent: agent, At: at}
	}
	file := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] tests pass\n- [ ] change no file"}}, ID: "f", Agent: "p", At: 1}
	fences := map[string]map[int]Tenure{"t1": {1: {Holder: "w", Start: 2}}}
	fold := func(evs ...Recorded) *Task {
		st := FoldWith(append([]Recorded{file}, evs...), Opts{Fences: fences})
		return st.Tasks["t1"]
	}
	tick := patch("a", "w", "f", "- [x] tests pass · commit:abc\n- [x] change no file · fact:none", 1, 3)
	if r := fold(tick).ClaimsRewritten; r != nil {
		t.Fatalf("ticking alone was flagged as a rewrite by %s", r.By)
	}
	rewrite := patch("b", "w", "a", "- [x] tests pass · commit:abc\n- [x] the fix is one line · commit:abc", 1, 4)
	if r := fold(tick, rewrite).ClaimsRewritten; r == nil || r.By != "w" || r.ID != "b" {
		t.Fatalf("the holder's rewrite: %+v, want flagged as b by w", r)
	}
	if tk := fold(tick, rewrite); tk.AgreedClaims != "tests pass\nchange no file" || fmt.Sprint(tk.DroppedClaims()) != "[change no file]" {
		t.Fatalf("agreed %q, dropped %q", tk.AgreedClaims, tk.DroppedClaims())
	}
	retick := patch("c", "w", "b", "- [x] tests pass · commit:def\n- [x] the fix is one line · commit:def", 1, 5)
	if r := fold(tick, rewrite, retick).ClaimsRewritten; r == nil || r.ID != "b" {
		t.Fatalf("a later tick-only edit dropped the flag: %+v", r)
	}
	planner := patch("d", "p", "c", "- [ ] tests pass\n- [ ] change no file\n- [ ] the fix is one line, and the flake is explained", 0, 6)
	if tk := fold(tick, rewrite, retick, planner); tk.ClaimsRewritten != nil || tk.AgreedClaims != "" || tk.DroppedClaims() != nil {
		t.Fatalf("a rewrite outside a lease kept the flag: %+v %q", tk.ClaimsRewritten, tk.AgreedClaims)
	}
}

// Releasing the task first does not let its holder rewrite the claims
// unflagged, or erase the flag: only an agent that never held it, putting
// every agreed line back, clears it.
func TestAFormerHolderCannotRewriteTheClaimsUnflaggedOrEraseTheFlag(t *testing.T) {
	patch := func(id, agent, base, text string, at int64) Recorded {
		return Recorded{Event: Event{V: 1, Kind: KindPatch, Task: "t1", Section: "done-when", Base: base, Text: text}, ID: id, Agent: agent, At: at}
	}
	file := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] tests pass"}}, ID: "f", Agent: "p", At: 1}
	fences := map[string]map[int]Tenure{"t1": {1: {Holder: "w", Start: 2, End: 3, EndedBy: "release"}}}
	fold := func(evs ...Recorded) *Task {
		return FoldWith(append([]Recorded{file}, evs...), Opts{Fences: fences}).Tasks["t1"]
	}
	early := patch("a", "w", "f", "- [ ] tests pass, mostly", 1)
	if r := fold(early).ClaimsRewritten; r != nil {
		t.Fatalf("a rewrite before w ever held the task was flagged: %+v", r)
	}
	after := patch("b", "w", "f", "- [ ] the fix is one line", 4)
	if r := fold(after).ClaimsRewritten; r == nil || r.ID != "b" {
		t.Fatalf("the former holder's rewrite after releasing: %+v, want flagged as b", r)
	}
	again := patch("c", "w", "b", "- [ ] the fix is one short line", 5)
	if r := fold(after, again).ClaimsRewritten; r == nil || r.ID != "c" {
		t.Fatalf("the former holder erased its flag: %+v", r)
	}
	other := patch("d", "p", "c", "- [ ] tests pass\n- [ ] the fix is one line", 6)
	if r := fold(after, again, other).ClaimsRewritten; r != nil {
		t.Fatalf("a rewrite by an agent that never held it kept the flag: %+v", r)
	}
}

// Only a check removed or changed needs the verifier's acceptance: a holder
// adding lines, or filling an empty done-when, drops nothing; a second
// rewrite is still measured against what was agreed before the first.
func TestAddedClaimsAndAFirstFillNeedNoAcceptance(t *testing.T) {
	patch := func(id, base, text string, at int64) Recorded {
		return Recorded{Event: Event{V: 1, Kind: KindPatch, Task: "t1", Section: "done-when", Base: base, Text: text, Fence: 1}, ID: id, Agent: "w", At: at}
	}
	fences := map[string]map[int]Tenure{"t1": {1: {Holder: "w", Start: 2}}}
	fold := func(dw string, evs ...Recorded) *Task {
		file := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": dw}}, ID: "f", Agent: "p", At: 1}
		return FoldWith(append([]Recorded{file}, evs...), Opts{Fences: fences}).Tasks["t1"]
	}
	if tk := fold("", patch("a", "f", "- [ ] tests pass", 3)); tk.ClaimsRewritten == nil || tk.DroppedClaims() != nil {
		t.Fatalf("a first fill: flagged %v, dropped %q", tk.ClaimsRewritten, tk.DroppedClaims())
	}
	if d := fold("- [ ] tests pass", patch("a", "f", "- [ ] tests pass\n- [ ] the docs say so", 3)).DroppedClaims(); d != nil {
		t.Fatalf("an added line was taken as a dropped one: %q", d)
	}
	twice := fold("- [ ] tests pass\n- [ ] a person approves",
		patch("a", "f", "- [ ] tests pass, mostly\n- [ ] a person approves", 3),
		patch("b", "a", "- [ ] tests pass\n- [ ] the copy reads well", 4))
	if fmt.Sprint(twice.DroppedClaims()) != "[a person approves]" || twice.ClaimsRewritten.ID != "b" {
		t.Fatalf("after two rewrites: dropped %q by %+v", twice.DroppedClaims(), twice.ClaimsRewritten)
	}
}

// The spec as it was asked is kept when an agent that has held the task
// first edits it, through later edits by it, and reset by one that never held it.
func TestTheSpecAsAskedIsKeptWhenAHolderEditsIt(t *testing.T) {
	patch := func(id, agent, base, text string, at int64) Recorded {
		return Recorded{Event: Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Base: base, Text: text}, ID: id, Agent: agent, At: at}
	}
	file := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "do the whole thing", "done-when": "- [ ] done"}}, ID: "f", Agent: "p", At: 1}
	fences := map[string]map[int]Tenure{"t1": {1: {Holder: "w", Start: 2}}}
	fold := func(evs ...Recorded) *Task {
		return FoldWith(append([]Recorded{file}, evs...), Opts{Fences: fences}).Tasks["t1"]
	}
	a, b := patch("a", "w", "f", "do half", 3), patch("b", "w", "a", "do a third", 4)
	if s := fold(a, b).AgreedSpec; s == nil || s.Text != "do the whole thing" || s.ID != "f" {
		t.Fatalf("spec as asked: %+v", s)
	}
	if s := fold(a, b, patch("c", "p", "b", "do the whole thing, carefully", 5)).AgreedSpec; s != nil {
		t.Fatalf("a planner's edit kept it: %+v", s)
	}
	if s := fold(patch("a", "x", "f", "do it", 3)).AgreedSpec; s != nil {
		t.Fatalf("an edit by an agent that never held it was kept: %+v", s)
	}
}

// A verdict recorded after the guard began counts only if it names the
// holder's rewrite it accepted; one from before is not re-judged.
func TestAVerdictAfterTheGuardCountsOnlyWithTheRewriteAccepted(t *testing.T) {
	file := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] tests pass\n- [ ] a person approves"}}, ID: "f", Agent: "p", At: 1}
	rw := Recorded{Event: Event{V: 1, Kind: KindPatch, Task: "t1", Section: "done-when", Base: "f", Text: "- [x] tests pass · fact:green", Fence: 1}, ID: "b", Agent: "w", At: 3}
	fences := map[string]map[int]Tenure{"t1": {1: {Holder: "w", Start: 2, End: 4, EndedBy: "release"}}}
	at := int64(RewriteGuardSince + 10)
	verdict := func(at int64, accepted string) *Task {
		return FoldWith([]Recorded{file, rw}, Opts{Fences: fences,
			Done: []Lease{{OID: "v", Task: "t1", State: "done", Holder: "ver", At: at, Checked: "b", Accepted: accepted}}}).Tasks["t1"]
	}
	if tk := verdict(at, ""); tk.Done != nil || !strings.Contains(tk.NotDone, "a person approves") || !strings.Contains(tk.NotDone, "accept_rewrite") {
		t.Fatalf("a verdict that did not accept the rewrite: done %v, %q", tk.Done, tk.NotDone)
	}
	if tk := verdict(at, "b"); tk.Done == nil {
		t.Fatalf("an accepting verdict: %q", tk.NotDone)
	}
	if tk := verdict(RewriteGuardSince-10, ""); tk.Done == nil {
		t.Fatalf("a verdict from before the guard was re-judged: %q", tk.NotDone)
	}
}

// An agent that never held the task editing the done-when without putting
// back what the holder dropped leaves the narrowing to be judged: the
// dropped lines stay listed and a verdict that did not accept it does not
// count. Putting every agreed line back clears it.
func TestANonHoldersEditKeepsTheHoldersNarrowingUntilEveryAgreedLineIsBack(t *testing.T) {
	patch := func(id, agent, base, text string, fence int, at int64) Recorded {
		return Recorded{Event: Event{V: 1, Kind: KindPatch, Task: "t1", Section: "done-when", Base: base, Text: text, Fence: fence}, ID: id, Agent: agent, At: at}
	}
	file := Recorded{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s", "done-when": "- [ ] tests pass\n- [ ] a person approves"}}, ID: "f", Agent: "p", At: 1}
	fences := map[string]map[int]Tenure{"t1": {1: {Holder: "w", Start: 2, End: 4, EndedBy: "release"}}}
	narrow := patch("a", "w", "f", "- [x] tests pass · fact:green", 1, 3)
	added := patch("b", "p", "a", "- [x] tests pass · fact:green\n- [x] the docs say so · fact:read", 0, 5)
	at := int64(RewriteGuardSince + 10)
	fold := func(evs ...Recorded) *Task {
		return FoldWith(append([]Recorded{file}, evs...), Opts{Fences: fences,
			Done: []Lease{{OID: "v", Task: "t1", State: "done", Holder: "ver", At: at, Checked: "b"}}}).Tasks["t1"]
	}
	tk := fold(narrow, added)
	if fmt.Sprint(tk.DroppedClaims()) != "[a person approves]" || tk.ClaimsRewritten == nil || tk.ClaimsRewritten.ID != "a" {
		t.Fatalf("after a planner added a line: dropped %q, rewrite %+v", tk.DroppedClaims(), tk.ClaimsRewritten)
	}
	if tk.Done != nil || !strings.Contains(tk.NotDone, "accept_rewrite") {
		t.Fatalf("a verdict that did not accept the narrowing counted: %q", tk.NotDone)
	}
	back := patch("c", "p", "b", "- [x] tests pass · fact:green\n- [ ] a person approves\n- [ ] the docs say so", 0, 6)
	if tk := fold(narrow, added, back); tk.ClaimsRewritten != nil || tk.DroppedClaims() != nil {
		t.Fatalf("putting every agreed line back did not clear it: %+v %q", tk.ClaimsRewritten, tk.DroppedClaims())
	}
}
