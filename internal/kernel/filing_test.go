package kernel

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A filing is refused with every reason at once: a reused id, an unwritten
// objective, an unfiled related task, a scope path or glob that
// is missing or outside the checkout. A good filing passes, and with no
// checkout the path check says it did not run rather than passing silently.
func TestFilingNamingMissingThingsIsRefusedWithEveryReason(t *testing.T) {
	code := t.TempDir()
	if err := os.MkdirAll(filepath.Join(code, "internal", "view"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(code, "internal", "view", "pulse.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	st := &State{Tasks: map[string]*Task{"t1": {ID: "t1"}}}
	objs := map[string]Objective{"o": {V: 1, Title: "o"}}

	bad := Event{Kind: KindFile, Task: "t1", Objective: "ghost", Sections: map[string]string{
		"related": "t1, t404",
		"scope":   "internal/view/pulse.go\n- internal/nope.go\ninternal/*/missing*.go\n../outside",
	}}
	_, err := CheckFiling(st, objs, bad, code)
	if !errors.Is(err, ErrBadFiling) {
		t.Fatalf("bad filing: %v", err)
	}
	for _, want := range []string{
		"task t1 is already filed", "objective ghost",
		"related task t404", "scope path internal/nope.go does not exist",
		"scope pattern internal/*/missing*.go matches nothing", "../outside is outside",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %v", want, err)
		}
	}
	for _, not := range []string{"pulse.go", "related task t1 "} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("refusal names %q, which exists: %v", not, err)
		}
	}

	good := Event{Kind: KindFile, Task: "t2", Objective: "o", Sections: map[string]string{
		"spec": "rough idea, no done-when yet", "related": "t1", "scope": "internal/view/pulse.go\ninternal/*/*.go",
	}}
	if note, err := CheckFiling(st, objs, good, code); err != nil || note != "" {
		t.Fatalf("good filing: note %q err %v", note, err)
	}
	if note, err := CheckFiling(st, objs, good, ""); err != nil || !strings.Contains(note, "not checked") {
		t.Fatalf("no checkout: note %q err %v", note, err)
	}
}

// A rough idea files without a done-when but cannot be queued until a patch
// adds one with a checklist line a verifier can pass; a closed or unfiled task cannot be queued at all.
func TestTaskWithoutDoneWhenFilesButCannotBeQueued(t *testing.T) {
	f := newFleet(t, map[string][]string{"pm@justin": {RolePlanner}})
	pol := f.policy(t)
	pm := f.agents["pm@justin"]
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindFile, Task: "idea", Sections: map[string]string{"spec": "maybe cache briefs"}}, 100)
	if err := CheckReady(stateOf(t, f.r, pol), "idea"); !errors.Is(err, ErrNoDoneWhen) {
		t.Fatalf("queued with no done-when: %v", err)
	}
	if err := CheckReady(stateOf(t, f.r, pol), "nothing"); err == nil {
		t.Fatal("queued an unfiled task")
	}
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindFile, Task: "prose", Sections: map[string]string{"spec": "s", "done-when": "brief p95 under 5 ms"}}, 101)
	if err := CheckReady(stateOf(t, f.r, pol), "prose"); !errors.Is(err, ErrNoDoneWhen) || !strings.Contains(err.Error(), "- [ ]") {
		t.Fatalf("queued with a done-when no verifier could pass: %v", err)
	}
	mustAppend(t, f.r, pm, Event{V: 1, Kind: KindPatch, Task: "idea", Section: "done-when", Text: "- [ ] brief p95 under 5 ms"}, 101)
	if err := CheckReady(stateOf(t, f.r, pol), "idea"); err != nil {
		t.Fatalf("done-when added, still refused: %v", err)
	}
	if err := f.r.Close(pm, "idea", "wontdo", "not now", pol, 102); err != nil {
		t.Fatal(err)
	}
	if err := CheckReady(stateOf(t, f.r, pol), "idea"); err == nil {
		t.Fatal("queued a closed task")
	}
}

// A filing under no objective is allowed, and when objectives exist the note
// names them; with none written there is nothing to suggest and no note.
func TestFilingWithoutAnObjectiveIsAllowedAndNudged(t *testing.T) {
	st := &State{Tasks: map[string]*Task{}}
	e := Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "x"}}
	note, err := CheckFiling(st, map[string]Objective{"ship": {V: 1}, "docs": {V: 1}}, e, "")
	if err != nil || !strings.Contains(note, "no objective; open objectives: docs, ship") {
		t.Fatalf("note %q err %v", note, err)
	}
	if note, err := CheckFiling(st, nil, e, ""); err != nil || note != "" {
		t.Fatalf("no objectives written: note %q err %v", note, err)
	}
}

// An evidence ref must name a commit or a run; anything else, or a ref on
// another kind of event, is refused before it is written.
func TestEvidenceRefMustNameACommitOrARun(t *testing.T) {
	for ref, ok := range map[string]bool{
		"commit:3f2a9c1": true, "run:https://github.com/o/r/actions/runs/9": true, "run:9876": true,
		"commit:XYZ": false, "commit:3f2a": false, "trust me": false, "run:": false, "run:a b": false,
	} {
		err := Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "x", Ref: ref}.Validate()
		if (err == nil) != ok {
			t.Errorf("ref %q: err %v, want ok=%v", ref, err, ok)
		}
	}
	// A pull request's URL is the likeliest wrong ref; the refusal names
	// the form that gets past it.
	err := Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "x", Ref: "https://github.com/o/r/pull/86"}.Validate()
	if err == nil || !strings.Contains(err.Error(), "cite its merge commit as commit:<sha>") {
		t.Errorf("a pull request URL as a ref: %v", err)
	}
	if err := (Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "x", Ref: "trust me"}).Validate(); err == nil || strings.Contains(err.Error(), "merge commit") {
		t.Errorf("a ref that is not a pull request: %v", err)
	}
	if err := (Event{V: 1, Kind: KindHandoff, Task: "t1", Text: "x", Ref: "commit:3f2a9c1"}).Validate(); err == nil {
		t.Error("a ref on a handoff was accepted")
	}
}

// A cited commit must exist in the code checkout; a made-up one is refused.
// A run, or a commit with no checkout to look in, passes with a note saying
// it was not checked.
func TestEvidenceCitingAMissingCommitIsRefused(t *testing.T) {
	code := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", code, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("commit", "-q", "--allow-empty", "-m", "real")
	real := run("rev-parse", "HEAD")
	ev := func(ref string) Event { return Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "x", Ref: ref} }

	if note, err := CheckEvidenceRef(ev("commit:"+real[:12]), code, "", nil); err != nil || note != "" {
		t.Fatalf("real commit: note %q err %v", note, err)
	}
	if _, err := CheckEvidenceRef(ev("commit:3f2a9c1deadbeef"), code, "", nil); !errors.Is(err, ErrBadRef) {
		t.Fatalf("made-up commit: %v", err)
	}
	if note, err := CheckEvidenceRef(ev("run:9876"), code, "", nil); err != nil || !strings.Contains(note, "not checked") {
		t.Fatalf("run: note %q err %v", note, err)
	}
	if note, err := CheckEvidenceRef(ev("commit:3f2a9c1deadbeef"), "", "", nil); err != nil || !strings.Contains(note, "not checked") {
		t.Fatalf("no checkout: note %q err %v", note, err)
	}
}

// A filing refusal gives the form that gets past it, so the second try
// lands: an objective named by its title with hyphens for spaces resolves,
// one naming nothing lists the closest objectives, a related section of
// prose is refused once with the ids-only form rather than once per word,
// and the near-duplicate refusal names that same form.
func TestAFilingRefusalGivesTheFormThatGetsPastIt(t *testing.T) {
	objs := map[string]Objective{
		"o-fork":  {V: 1, Title: "Fork and self-host the app"},
		"o-speed": {V: 1, Title: "Pages load fast"},
		"o-other": {V: 1, Title: "Nothing in common"},
	}
	if id, err := ObjectiveRef(objs, "Fork-and-self-host"); err != nil || id != "o-fork" {
		t.Fatalf("hyphenated title words: %q %v", id, err)
	}
	if id, err := ObjectiveRef(objs, "fork_and_self_host"); err != nil || id != "o-fork" {
		t.Fatalf("underscored title words: %q %v", id, err)
	}
	_, err := ObjectiveRef(objs, "self-host-fast")
	if err == nil || !strings.Contains(err.Error(), "nearest: o-fork (Fork and self-host the app), o-speed (Pages load fast)") || strings.Contains(err.Error(), "o-other") {
		t.Fatalf("an objective naming nothing: %v", err)
	}

	st := &State{Tasks: map[string]*Task{"t1": {ID: "t1", Sections: map[string]*Section{"spec": {Current: Version{ID: "v", Text: "Cache the pulse between turns of the hook"}}}}}}
	prose := Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"related": "t1 (separate because this is the CPU path)"}}
	_, err = CheckFiling(st, objs, prose, "")
	if err == nil || !strings.Contains(err.Error(), "related holds task ids only") || strings.Contains(err.Error(), "related task CPU") {
		t.Fatalf("prose in related: %v", err)
	}
	one := Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"related": "t1, t404"}}
	if _, err := CheckFiling(st, objs, one, ""); err == nil || !strings.Contains(err.Error(), "related task t404 is not filed") {
		t.Fatalf("one unfiled related id: %v", err)
	}

	alike := Alike(st, "Cache the pulse between turns of the hook", nil)
	if len(alike) != 1 || !strings.Contains(alike[0], "related set to t1 alone (task ids only; say why in spec)") {
		t.Fatalf("near-duplicate refusal: %q", alike)
	}
}
