package kernel

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// onDisk reports whether any object in the repository, reachable or not,
// holds text.
func onDisk(t *testing.T, r Repo, text string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", r.Dir, "cat-file", "--batch-all-objects", "--batch").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(out), text)
}

func idsOf(evs []Recorded) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		out[e.ID] = true
	}
	return out
}

func eventWithID(t *testing.T, evs []Recorded, id string) Recorded {
	t.Helper()
	for _, e := range evs {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no event %s", id)
	return Recorded{}
}

// A redaction deletes one event's text from every read and from this
// clone's disk, and leaves every event, its id and its signature as it was,
// so everything that names the event still finds it.
func TestARedactionDeletesTheTextAndKeepsEveryEventIDAndSignature(t *testing.T) {
	r := newRepo(t)
	plan, work, pat := newSigner("plan"), newSigner("work"), newSigner("pat")
	keys := keysOf(plan, work, pat)
	mustAppend(t, r, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "the spec"}}, 10)
	gone := mustAppend(t, r, work, Event{Kind: KindEvidence, Task: "t1", Text: "a home address"}, 11)
	mustAppend(t, r, work, Event{Kind: KindEvidence, Task: "t1", Text: "a test log"}, 12)
	before, _ := read(t, r, keys)
	if !onDisk(t, r, "a home address") {
		t.Fatal("the text was never written")
	}

	if _, err := r.Redact(pat, 0, eventWithID(t, before, gone), 13); err != nil {
		t.Fatal(err)
	}

	after, dropped := read(t, r, keys)
	if len(dropped) != 0 {
		t.Fatalf("redaction left events unreadable: %v", dropped)
	}
	for id := range idsOf(before) {
		if !idsOf(after)[id] {
			t.Fatalf("event %s is gone or renamed after the redaction", id)
		}
	}
	st := FoldWith(after, Opts{Auth: keys})
	ev := st.Tasks["t1"].Evidence
	if len(ev) != 2 || ev[0].Text != RedactedText || ev[1].Text != "a test log" {
		t.Fatalf("evidence after redaction = %+v", ev)
	}
	if got := st.Tasks["t1"].Redactions; len(got) != 1 || got[0].Event != gone || got[0].By != "pat" {
		t.Fatalf("redactions = %+v", got)
	}
	if onDisk(t, r, "a home address") {
		t.Fatal("the redacted text is still in this clone's objects")
	}
	if !onDisk(t, r, "a test log") || !onDisk(t, r, "the spec") {
		t.Fatal("redaction deleted text it was not asked to")
	}
}

// Two events with the same words keep separate blobs, so redacting one
// leaves the other.
func TestTheSameTextTwiceIsTwoBlobsSoRedactingOneKeepsTheOther(t *testing.T) {
	r := newRepo(t)
	plan, work, pat := newSigner("plan"), newSigner("work"), newSigner("pat")
	keys := keysOf(plan, work, pat)
	mustAppend(t, r, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 10)
	first := mustAppend(t, r, work, Event{Kind: KindEvidence, Task: "t1", Text: "same words"}, 11)
	mustAppend(t, r, work, Event{Kind: KindEvidence, Task: "t1", Text: "same words"}, 11)
	evs, _ := read(t, r, keys)
	if _, err := r.Redact(pat, 0, eventWithID(t, evs, first), 12); err != nil {
		t.Fatal(err)
	}
	evs, _ = read(t, r, keys)
	ev := FoldWith(evs, Opts{Auth: keys}).Tasks["t1"].Evidence
	if len(ev) != 2 || ev[0].Text != RedactedText || ev[1].Text != "same words" {
		t.Fatalf("evidence = %+v", ev)
	}
}

// appendInline writes an event the way tafereel did before the text store:
// its text inside the signed event.
func appendInline(t *testing.T, r Repo, s Signer, e Event, at int64) string {
	t.Helper()
	e.V = 1
	ref := LaneRef(s.Agent, 0)
	parent := r.resolve(ref)
	blob, err := r.git(string(e.canonical()), "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tevent.json\n", "mktree")
	if err != nil {
		t.Fatal(err)
	}
	oid, err := r.git(laneCommit(s, strings.TrimSpace(tree), parent, e, at), "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	oid = strings.TrimSpace(oid)
	if _, err := r.git("", "update-ref", ref, oid, orZero(parent)); err != nil {
		t.Fatal(err)
	}
	return oid
}

// Events written before the text store keep reading as they did, and a
// redaction of one is refused, since it would mean rewriting its lane.
func TestAnEventWithItsTextInsideItReadsAsBeforeAndCannotBeRedacted(t *testing.T) {
	r := newRepo(t)
	plan, pat := newSigner("plan"), newSigner("pat")
	keys := keysOf(plan, pat)
	id := appendInline(t, r, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "old words"}}, 10)
	evs, _ := read(t, r, keys)
	if got := FoldWith(evs, Opts{Auth: keys}).Tasks["t1"].Sections["spec"].Current.Text; got != "old words" {
		t.Fatalf("inline spec reads %q", got)
	}
	if _, err := r.Redact(pat, 0, eventWithID(t, evs, id), 11); err == nil || !strings.Contains(err.Error(), "inline") {
		t.Fatalf("redacting an inline event: %v", err)
	}
}

// A text store blob is believed only for the hash its content has, so a blob
// swapped in under another text's name never reads as that text.
func TestATextBlobThatDoesNotMatchItsHashIsNeverRead(t *testing.T) {
	r := newRepo(t)
	plan, work := newSigner("plan"), newSigner("work")
	keys := keysOf(plan, work)
	mustAppend(t, r, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 10)
	id := mustAppend(t, r, work, Event{Kind: KindEvidence, Task: "t1", Text: "what work wrote"}, 11)
	evs, _ := read(t, r, keys)
	hash := eventWithID(t, evs, id).Texts["text"]
	forged := strings.Repeat("0", 32) + "\nwhat someone else wrote"
	b, err := r.git(forged, "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(b)+"\t"+hash+"\n", "mktree")
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.git(textCommit(strings.TrimSpace(tree), "", 12), "hash-object", "-t", "commit", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.git("", "update-ref", TextRef("work"), strings.TrimSpace(c)); err != nil {
		t.Fatal(err)
	}
	evs, _ = read(t, r, keys)
	if got := FoldWith(evs, Opts{Auth: keys}).Tasks["t1"].Evidence[0].Text; got != RedactedText {
		t.Fatalf("evidence reads %q from a blob that does not match its hash", got)
	}
}

type onlyPersonalFor struct {
	Keys
	who string
}

func (a onlyPersonalFor) Can(agent, role string, at int64) bool {
	if role == RolePersonal {
		return agent == a.who
	}
	return true
}

// The fold hides a redacted event's text even where a copy is still on disk
// (a clone that has not synced), but only for a redact by an agent allowed
// to redact.
func TestTheFoldHidesTextOnlyForAnAuthorizedRedact(t *testing.T) {
	evs := []Recorded{
		{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, ID: "a1", Agent: "plan", At: 10},
		{Event: Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "still on disk"}, ID: "b2", Agent: "work", At: 11},
		{Event: Event{V: 1, Kind: KindRedact, Task: "t1", Redacts: "b2"}, ID: "c3", Agent: "pat", At: 12},
	}
	allowed := FoldWith(evs, Opts{Auth: onlyPersonalFor{Keys{}, "pat"}}).Tasks["t1"].Evidence[0].Text
	if allowed != RedactedText {
		t.Fatalf("an authorized redact left the text showing: %q", allowed)
	}
	refused := FoldWith(evs, Opts{Auth: onlyPersonalFor{Keys{}, "someone-else"}}).Tasks["t1"]
	if refused.Evidence[0].Text != "still on disk" || len(refused.Redactions) != 0 {
		t.Fatalf("an unauthorized redact hid the text: %+v", refused)
	}
}

// A redaction made on one clone reaches another when it syncs: the text
// reads as redacted there and leaves that clone's disk.
func TestARedactionReachesAnotherCloneOnItsNextSync(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	plan, work, pat := newSigner("plan"), newSigner("work"), newSigner("pat")
	keys := keysOf(plan, work, pat)
	mustAppend(t, a, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 10)
	id := mustAppend(t, a, work, Event{Kind: KindEvidence, Task: "t1", Text: "a phone number"}, 11)
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if !onDisk(t, b, "a phone number") {
		t.Fatal("b never got the text")
	}
	evs, _ := read(t, a, keys)
	if _, err := a.Redact(pat, 0, eventWithID(t, evs, id), 12); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, b, keys).Tasks["t1"].Evidence[0].Text; got != RedactedText {
		t.Fatalf("b reads %q after syncing a redaction", got)
	}
	if onDisk(t, b, "a phone number") {
		t.Fatal("the redacted text is still on b's disk after it synced")
	}
}

// A writer's texts not yet pushed survive a redaction of its text store made
// elsewhere: the sync puts them on top of the rewritten store and pushes
// them, so no clone loses an event's text that nobody redacted.
func TestUnpushedTextSurvivesARedactionOfTheSameStoreElsewhere(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	plan, work, pat := newSigner("plan"), newSigner("work"), newSigner("pat")
	keys := keysOf(plan, work, pat)
	mustAppend(t, b, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 10)
	old := mustAppend(t, b, work, Event{Kind: KindEvidence, Task: "t1", Text: "to be erased"}, 11)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, b, work, Event{Kind: KindEvidence, Task: "t1", Text: "written meanwhile"}, 12) // not pushed yet
	evs, _ := read(t, a, keys)
	if _, err := a.Redact(pat, 0, eventWithID(t, evs, old), 13); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]Repo{"a": a, "b": b} {
		ev := stateOf(t, r, keys).Tasks["t1"].Evidence
		if len(ev) != 2 || ev[0].Text != RedactedText || ev[1].Text != "written meanwhile" {
			t.Fatalf("%s reads evidence %+v", name, ev)
		}
	}
	if onDisk(t, b, "to be erased") {
		t.Fatal("the redacted text is still on b's disk")
	}
}

// A redact hides text only on its own task, and a writer cannot pass in
// hashes of its own choosing or put text in a redact.
func TestARedactActsOnlyOnItsOwnTaskAndTextsAreTheWritersToSet(t *testing.T) {
	evs := []Recorded{
		{Event: Event{V: 1, Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, ID: "a1", Agent: "plan", At: 10},
		{Event: Event{V: 1, Kind: KindFile, Task: "t2", Sections: map[string]string{"spec": "s"}}, ID: "a2", Agent: "plan", At: 10},
		{Event: Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "stays"}, ID: "b2", Agent: "work", At: 11},
		{Event: Event{V: 1, Kind: KindRedact, Task: "t2", Redacts: "b2"}, ID: "c3", Agent: "pat", At: 12},
	}
	if got := FoldWith(evs, Opts{Auth: onlyPersonalFor{Keys{}, "pat"}}).Tasks["t1"].Evidence[0].Text; got != "stays" {
		t.Fatalf("a redact on t2 hid text on t1: %q", got)
	}
	r := newRepo(t)
	w := newSigner("work")
	_, err := r.Append(w, 0, Event{V: 1, Kind: KindEvidence, Task: "t1", Texts: map[string]string{"text": strings.Repeat("a", 64)}}, 10)
	if err == nil || !strings.Contains(err.Error(), "set by the writer") {
		t.Fatalf("a writer passed in its own text hashes: %v", err)
	}
	_, err = r.Append(w, 0, Event{V: 1, Kind: KindRedact, Task: "t1", Redacts: strings.Repeat("b", 40), Text: "why"}, 10)
	if err == nil || !strings.Contains(err.Error(), "no text of its own") {
		t.Fatalf("a redact carried text: %v", err)
	}
}

// The same holds when the redaction leaves other texts in the store, so the
// store is rewritten rather than emptied.
func TestUnpushedTextSurvivesARewriteThatKeepsOtherTexts(t *testing.T) {
	_, rs := clones(t, 2)
	a, b := rs[0], rs[1]
	plan, work, pat := newSigner("plan"), newSigner("work"), newSigner("pat")
	keys := keysOf(plan, work, pat)
	mustAppend(t, b, plan, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 10)
	old := mustAppend(t, b, work, Event{Kind: KindEvidence, Task: "t1", Text: "to be erased"}, 11)
	mustAppend(t, b, work, Event{Kind: KindEvidence, Task: "t1", Text: "kept"}, 11)
	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, b, work, Event{Kind: KindEvidence, Task: "t1", Text: "written meanwhile"}, 12)
	evs, _ := read(t, a, keys)
	if _, err := a.Redact(pat, 0, eventWithID(t, evs, old), 13); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Repo{b, a} {
		if _, err := r.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	for name, r := range map[string]Repo{"a": a, "b": b} {
		ev := stateOf(t, r, keys).Tasks["t1"].Evidence
		if len(ev) != 3 || ev[0].Text != RedactedText || ev[1].Text != "kept" || ev[2].Text != "written meanwhile" {
			t.Fatalf("%s reads evidence %+v", name, ev)
		}
	}
}

// A prune a sync asks for runs only in a bare repository: in a working
// checkout it leaves the person's dangling objects alone. No prune expires
// a reflog outside refs/tafereel/, so a person's branch history stays.
func TestAPruneNeverTouchesAPersonsOwnHistory(t *testing.T) {
	dangling := func(r Repo) string {
		oid, err := r.git("a person's lost work\n", "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(oid)
	}
	has := func(r Repo, oid string) bool {
		_, err := r.git("", "cat-file", "-e", oid)
		return err == nil
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	work := Repo{Dir: dir}
	for i := range 2 { // a week old, so an expiry at now would take them
		c := exec.Command("git", "-C", dir, "-c", "user.name=p", "-c", "user.email=p@x", "commit", "-q", "--allow-empty", "-m", fmt.Sprint("c", i))
		week := fmt.Sprintf("@%d +0000", time.Now().Add(-7*24*time.Hour).Unix()) // inside gc's own 90-day reflog expiry
		c.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+week, "GIT_AUTHOR_DATE="+week)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	if _, err := work.git("", "update-ref", "--create-reflog", "refs/tafereel/lanes/a/text", "HEAD"); err != nil {
		t.Fatal(err)
	}
	lost := dangling(work)
	if err := work.prune(true); err != nil {
		t.Fatal(err)
	}
	if !has(work, lost) {
		t.Fatal("a sync's prune collected garbage in a working checkout")
	}
	if err := work.prune(false); err != nil {
		t.Fatal(err)
	}
	if log, err := work.git("", "reflog", "show", "main"); err != nil || len(strings.Fields(log)) == 0 {
		t.Fatalf("a prune expired the person's branch reflog: %q %v", log, err)
	}

	bare := newRepo(t)
	gone := dangling(bare)
	if err := bare.prune(true); err != nil {
		t.Fatal(err)
	}
	if has(bare, gone) {
		t.Fatal("a sync's prune left unreachable objects in a bare clone")
	}
}
