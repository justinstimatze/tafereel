package kernel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	mrand "math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

func newRepo(t *testing.T) Repo {
	t.Helper()
	dir := t.TempDir()
	r := Repo{Dir: dir}
	if _, err := r.git("", "init", "-q", "--bare", dir); err != nil {
		t.Fatal(err)
	}
	return r
}

func newSigner(agent string) Signer {
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	return Signer{Agent: agent, Key: k}
}

func keysOf(ss ...Signer) Keys {
	k := Keys{}
	for _, s := range ss {
		k[s.Agent] = s.Key.Public().(ed25519.PublicKey)
	}
	return k
}

func mustAppend(t *testing.T, r Repo, s Signer, e Event, at int64) string {
	t.Helper()
	e.V = 1
	id, err := r.Append(s, 0, e, at)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func read(t *testing.T, r Repo, k Keys) ([]Recorded, []Dropped) {
	t.Helper()
	evs, dropped, err := r.ReadLanes(k, newVerified())
	if err != nil {
		t.Fatal(err)
	}
	return evs, dropped
}

// The fold depends only on the set of events, never on the order lanes are
// read or events arrive in.
func TestFoldIsDeterministicUnderAnyInterleaving(t *testing.T) {
	r := newRepo(t)
	a, b, c := newSigner("alice"), newSigner("bob"), newSigner("carol")
	f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1", "done-when": "- [ ] x"}}, 100)
	p := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v2", Base: f}, 110)
	mustAppend(t, r, c, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v2-carol", Base: f}, 120) // stale: contested
	mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v3", Base: p}, 130)
	mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "t1", Text: "check:unit@abc green"}, 140)
	mustAppend(t, r, c, Event{Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "other"}}, 140)
	mustAppend(t, r, a, Event{Kind: KindHandoff, Task: "t2", Text: "tried X, stuck on Y"}, 150)
	evs, dropped := read(t, r, keysOf(a, b, c))
	if len(dropped) != 0 {
		t.Fatalf("dropped: %v", dropped)
	}
	want := Fold(evs).JSON()
	rng := mrand.New(mrand.NewSource(1))
	for i := 0; i < 200; i++ {
		shuffled := append([]Recorded(nil), evs...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := Fold(shuffled).JSON(); !bytes.Equal(got, want) {
			t.Fatalf("interleaving %d folded differently:\n%s\nvs\n%s", i, got, want)
		}
	}
}

// A patch built on a version that is no longer current does not win and is
// not lost: it is contested, its author sees it, and a resolve settles it.
func TestStalePatchIsContestedThenResolved(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("alice"), newSigner("bob")
	f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
	win := mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "alice v2", Base: f}, 110)
	stale := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob v2", Base: f}, 120)
	evs, _ := read(t, r, keysOf(a, b))
	st := Fold(evs)
	tk := st.Tasks["t1"]
	if tk.Sections["spec"].Current.ID != win {
		t.Fatalf("current = %q, want alice's patch", tk.Sections["spec"].Current.Text)
	}
	if len(tk.Contested) != 1 || tk.Contested[0].Proposed.ID != stale || tk.Contested[0].Current != win {
		t.Fatalf("contested = %+v", tk.Contested)
	}
	if got := st.ContestsBy("bob"); len(got) != 1 || got[0].Task != "t1" {
		t.Fatalf("bob should be told his patch on t1 is contested, got %v", got)
	}
	if tk.Contested[0].Task != "" {
		t.Fatal("listing a contest wrote its task into the fold")
	}
	if len(tk.Sections["spec"].History) != 1 || tk.Sections["spec"].History[0].ID != f {
		t.Fatalf("superseded version not kept: %+v", tk.Sections["spec"].History)
	}

	mustAppend(t, r, newSignerFor(a), Event{Kind: KindResolve, Task: "t1", Section: "spec", Winner: stale}, 130)
	evs, _ = read(t, r, keysOf(a, b))
	tk = Fold(evs).Tasks["t1"]
	if tk.Sections["spec"].Current.ID != stale || tk.Sections["spec"].Current.Supersedes != win {
		t.Fatalf("after resolve current = %+v", tk.Sections["spec"].Current)
	}
	if len(tk.Contested) != 0 {
		t.Fatalf("contest not cleared: %+v", tk.Contested)
	}
	if n := len(tk.Sections["spec"].History); n != 2 {
		t.Fatalf("history len %d, want 2 (v1, alice v2)", n)
	}
}

// An author's patch on its own open proposal revises it: the section keeps
// one contest holding the newest text. Another writer's patch on that
// proposal disagrees with it and opens a contest of its own. The fold stays
// the same in any order.
func TestAnAuthorsPatchOnItsOwnOpenProposalRevisesItAndAnothersStillContests(t *testing.T) {
	r := newRepo(t)
	a, b, c := newSigner("alice"), newSigner("bob"), newSigner("carol")
	f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
	win := mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "alice v2", Base: f}, 110)
	p1 := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob v2", Base: f}, 120)
	p2 := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob v3", Base: p1}, 130)
	p3 := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob v4", Base: p2}, 130)
	evs, _ := read(t, r, keysOf(a, b, c))
	tk := Fold(evs).Tasks["t1"]
	if len(tk.Contested) != 1 || tk.Contested[0].Proposed.ID != p3 || tk.Contested[0].Proposed.Supersedes != p2 || tk.Contested[0].Current != win || tk.Contested[0].Base != f {
		t.Fatalf("bob's revisions left contests %+v", tk.Contested)
	}
	cp := mustAppend(t, r, c, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "carol's take", Base: p3}, 140)
	evs, _ = read(t, r, keysOf(a, b, c))
	want := Fold(evs)
	if n := len(want.Tasks["t1"].Contested); n != 2 || want.Tasks["t1"].Contested[1].Proposed.ID != cp {
		t.Fatalf("carol's patch on bob's proposal: contests %+v", want.Tasks["t1"].Contested)
	}
	rng := mrand.New(mrand.NewSource(2))
	for i := 0; i < 200; i++ {
		shuffled := append([]Recorded(nil), evs...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := Fold(shuffled).JSON(); !bytes.Equal(got, want.JSON()) {
			t.Fatalf("interleaving %d folded differently", i)
		}
	}
}

func newSignerFor(s Signer) Signer { return s }

// Events written within the same second, in any lane, still fold in causal
// order: a patch never lands before the task it patches or the version it
// names, whatever their oids sort to.
func TestSameSecondEventsFoldCausally(t *testing.T) {
	for trial := 0; trial < 20; trial++ {
		r := newRepo(t)
		a, b := newSigner("alice"), newSigner("bob")
		f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
		p := mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v2", Base: f}, 100)
		q := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v3", Base: p}, 100)
		mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "t1", Text: "e", Base: ""}, 100)
		evs, _ := read(t, r, keysOf(a, b))
		st := Fold(evs)
		if len(st.Orphans) != 0 {
			t.Fatalf("trial %d: orphans %+v", trial, st.Orphans)
		}
		tk := st.Tasks["t1"]
		if tk.Sections["spec"].Current.ID != q || len(tk.Contested) != 0 || len(tk.Evidence) != 1 {
			t.Fatalf("trial %d: wrong state %+v", trial, tk)
		}
	}
}

// A resolve that keeps the current version folds after the proposals it
// names as turned down, even when the judge's clock is behind the
// proposer's: the contest closes and the proposal is rejected, every trial.
func TestAResolveFoldsAfterTheProposalsItTurnsDown(t *testing.T) {
	for trial := 0; trial < 20; trial++ {
		r := newRepo(t)
		a, b, j := newSigner("alice"), newSigner("bob"), newSigner("judge")
		f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
		p := mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "alice's", Base: f}, 100)
		q := mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob's", Base: f}, 101)
		mustAppend(t, r, j, Event{Kind: KindResolve, Task: "t1", Section: "spec", Winner: p, Rejects: []string{q}}, 99)
		evs, _ := read(t, r, keysOf(a, b, j))
		st := Fold(evs)
		tk := st.Tasks["t1"]
		if len(st.Orphans) != 0 || len(tk.Contested) != 0 || len(tk.Rejected) != 1 || tk.Rejected[0].ID != q || tk.Sections["spec"].Current.ID != p {
			t.Fatalf("trial %d: orphans %+v, contested %+v, rejected %+v", trial, st.Orphans, tk.Contested, tk.Rejected)
		}
	}
}

// Events whose signature, signer or committer does not match the lane owner
// are dropped with a reason, and the fold never sees them.
func TestForgedAndUnsignedEventsAreDropped(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("alice"), newSigner("bob")
	mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)

	// 1. bob signs a commit that claims to be alice's, in alice's lane.
	forger := Signer{Agent: "alice", Key: b.Key}
	mustAppend(t, r, forger, Event{Kind: KindEvidence, Task: "t1", Text: "forged"}, 110)

	// 2. an unsigned commit appended to alice's lane by hand.
	tip := r.resolve(LaneRef("alice", 0))
	blob, _ := r.git(`{"v":1,"kind":"evidence","task":"t1","text":"unsigned"}`, "hash-object", "-w", "--stdin")
	tree, _ := r.git("100644 blob "+strings.TrimSpace(blob)+"\tevent.json\n", "mktree")
	raw := fmt.Sprintf("tree %sparent %s\nauthor alice <alice@tafereel> 120 +0000\ncommitter alice <alice@tafereel> 120 +0000\n\nunsigned\n", tree, tip)
	oid, err := r.git(raw, "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.git("", "update-ref", LaneRef("alice", 0), strings.TrimSpace(oid), tip); err != nil {
		t.Fatal(err)
	}

	// 3. bob's own valid commit moved into a lane named for alice.
	bobOwn := mustAppend(t, r, b, Event{Kind: KindEvidence, Task: "t1", Text: "bob's"}, 130)
	if _, err := r.git("", "update-ref", LaneRef("alice", 1), bobOwn); err != nil {
		t.Fatal(err)
	}

	evs, dropped := read(t, r, keysOf(a, b))
	reasons := []string{}
	for _, d := range dropped {
		reasons = append(reasons, d.Reason)
	}
	all := strings.Join(reasons, " | ")
	for _, want := range []string{"signed by a key that is not \"alice\"'s", "unsigned", "committer \"bob\" is not the lane owner \"alice\""} {
		if !strings.Contains(all, want) {
			t.Errorf("no drop for %q; got: %s", want, all)
		}
	}
	tk := Fold(evs).Tasks["t1"]
	for _, e := range tk.Evidence {
		if e.Text != "bob's" {
			t.Errorf("forged or unsigned evidence reached the fold: %q", e.Text)
		}
	}
}

// git itself accepts tafereel's signatures, so `git verify-commit` and any host
// that shows SSH signatures agree with tafereel's reader.
func TestGitVerifyCommitAcceptsNlSignatures(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	r := newRepo(t)
	a := newSigner("alice")
	id := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
	allowed := filepath.Join(t.TempDir(), "allowed")
	os.WriteFile(allowed, []byte("alice@tafereel "+sshsig.AuthorizedKey(a.Key.Public().(ed25519.PublicKey))+"\n"), 0o600)
	cmd := exec.Command("git", "-c", "gpg.format=ssh", "-c", "gpg.ssh.program=ssh-keygen",
		"-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-commit", id)
	cmd.Dir = r.Dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git verify-commit refused: %v\n%s", err, out)
	}
}

// A lane write is compare-and-swap on the lane tip: a second writer that read
// an older tip cannot overwrite the first.
func TestLaneWriteRefusesMovedTip(t *testing.T) {
	r := newRepo(t)
	a := newSigner("alice")
	first := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
	mustAppend(t, r, a, Event{Kind: KindEvidence, Task: "t1", Text: "e1"}, 110)
	// Simulate a stale writer: point the ref back is not allowed via Append;
	// instead check update-ref CAS directly with the old tip.
	if _, err := r.git("", "update-ref", LaneRef("alice", 0), first, first); err == nil {
		t.Fatal("update-ref with a stale old value succeeded")
	}
}

func TestUnknownFieldsAndBadEventsAreRefused(t *testing.T) {
	if err := (Event{V: 1, Kind: "file", Task: "t1"}).Validate(); err == nil {
		t.Error("file with no sections validated")
	}
	if err := (Event{V: 1, Kind: "patch", Task: "Bad Id", Section: "spec"}).Validate(); err == nil {
		t.Error("bad task id validated")
	}
	// A task id names a ref, so it is one git would take as a component.
	for _, id := range []string{"a..b", "t1.lock", "t1."} {
		if err := (Event{V: 1, Kind: "evidence", Task: id, Text: "x"}).Validate(); err == nil {
			t.Errorf("task id %q validated", id)
		}
	}
	if err := (Event{V: 1, Kind: "evidence", Task: "v1.2-fix", Text: "x"}).Validate(); err != nil {
		t.Errorf("task id with a dot refused: %v", err)
	}
	if err := (Event{V: 2, Kind: "evidence", Task: "t1", Text: "x"}).Validate(); err == nil {
		t.Error("unknown version validated")
	}
}

func BenchmarkReadAndFold1000(b *testing.B) {
	dir := b.TempDir()
	r := Repo{Dir: dir}
	r.git("", "init", "-q", "--bare", dir)
	s := newSigner("alice")
	f, _ := r.Append(s, 0, Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v0"}}, 1)
	base := f
	for i := 0; i < 999; i++ {
		base, _ = r.Append(s, 0, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Text: fmt.Sprint(i), Base: base}, int64(2+i))
	}
	k := keysOf(s)
	b.Run("cold", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			evs, _, _ := r.ReadLanes(k, newVerified())
			Fold(evs)
		}
	})
	cache := newVerified()
	r.ReadLanes(k, cache)
	b.Run("warm-cache", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			evs, _, _ := r.ReadLanes(k, cache)
			Fold(evs)
		}
	})
}

// A contest with nothing to choose between is no contest: a patch on an
// old base that says what the section now says opens none, and an open
// contest goes once a later patch makes its proposal's text current.
func TestAContestWhoseProposalIsTheCurrentTextNeedsNoJudge(t *testing.T) {
	r := newRepo(t)
	a, b := newSigner("alice"), newSigner("bob")
	f := mustAppend(t, r, a, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "v1"}}, 100)
	win := mustAppend(t, r, a, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v2", Base: f}, 110)
	mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "v2", Base: f}, 120)
	evs, _ := read(t, r, keysOf(a, b))
	if tk := Fold(evs).Tasks["t1"]; len(tk.Contested) != 0 || tk.Sections["spec"].Current.ID != win {
		t.Fatalf("an agreeing stale patch was contested: %+v", tk.Contested)
	}

	mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob v3", Base: f}, 130)
	evs, _ = read(t, r, keysOf(a, b))
	if tk := Fold(evs).Tasks["t1"]; len(tk.Contested) != 1 {
		t.Fatalf("a disagreeing stale patch was not contested: %+v", tk.Contested)
	}
	mustAppend(t, r, b, Event{Kind: KindPatch, Task: "t1", Section: "spec", Text: "bob v3", Base: win}, 140)
	evs, _ = read(t, r, keysOf(a, b))
	tk := Fold(evs).Tasks["t1"]
	if len(tk.Contested) != 0 {
		t.Fatalf("a contest whose text is now current stayed open: %+v", tk.Contested)
	}
	if tk.Sections["spec"].Current.Text != "bob v3" {
		t.Fatalf("current = %q", tk.Sections["spec"].Current.Text)
	}
}
