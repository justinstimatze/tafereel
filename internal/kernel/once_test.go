package kernel

import (
	"bytes"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// onceFleet is a workspace whose objective "ship" has the budget given
// and has spent 3 of it: one file, two patches and evidence by p1@justin, all in
// lane 0. With no budget a slim reader refolds only the touched task.
func onceFleet(t *testing.T, budget int) (*fleet, Auth, string) {
	t.Helper()
	f := newFleet(t, map[string][]string{"p1@justin": {RolePlanner, RoleWorker}})
	pol := f.policy(t)
	p := f.agents["p1@justin"]
	if _, err := f.r.WriteObjective(f.people["justin"], "ship", Objective{V: 1, Title: "ship", Budget: budget}, pol, 20); err != nil {
		t.Fatal(err)
	}
	id := mustAppend(t, f.r, p, Event{V: 1, Kind: KindFile, Task: "t1", Objective: "ship", Sections: map[string]string{"spec": "a"}}, 30)
	id = mustAppend(t, f.r, p, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Base: id, Text: "b"}, 31)
	mustAppend(t, f.r, p, Event{V: 1, Kind: KindPatch, Task: "t1", Section: "spec", Base: id, Text: "c"}, 32)
	mustAppend(t, f.r, p, Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "ran it"}, 33)
	return f, pol, LanePrefix + "p1@justin/0"
}

func gitIn(t *testing.T, r Repo, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"--git-dir", r.Dir}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// counted is what a read counted: the objective's spend, and t1's
// evidence, superseded spec versions and contests.
func counted(st *State) [2]int {
	t1 := st.Tasks["t1"]
	return [2]int{st.Spend["ship"].Spent, len(t1.Evidence) + len(t1.Sections["spec"].History) + len(t1.Contested)}
}

// readEach reads with a fresh full reader, a fresh slim one, and the
// readers given (which read before the change), checks each counts what
// want says, and returns what each dropped.
func readEach(t *testing.T, f *fleet, pol Auth, want [2]int, old ...*Reader) [][]Dropped {
	t.Helper()
	full, slim := NewReader(f.r, pol), NewReader(f.r, pol)
	slim.Slim = true
	var dropped [][]Dropped
	for i, rd := range append([]*Reader{full, slim}, old...) {
		st, d, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		if got := counted(st); got != want {
			t.Errorf("reader %d: counted %v (spend; evidence, history and contests), want %v", i, got, want)
		}
		dropped = append(dropped, d)
	}
	return dropped
}

// warmReaders are a full and a slim reader that read before a change, and
// what they counted.
func warmReaders(t *testing.T, f *fleet, pol Auth) ([]*Reader, [2]int) {
	t.Helper()
	full, slim := NewReader(f.r, pol), NewReader(f.r, pol)
	slim.Slim = true
	var c [2]int
	for _, rd := range []*Reader{full, slim} {
		st, _, err := rd.Read()
		if err != nil {
			t.Fatal(err)
		}
		c = counted(st)
	}
	return []*Reader{full, slim}, c
}

// eachBudget runs a test on a budgeted objective, which a slim reader folds
// whole, and an unbudgeted one, which it refolds.
func eachBudget(t *testing.T, test func(t *testing.T, budget int)) {
	for _, b := range []int{10, 0} {
		t.Run(strconv.Itoa(b), func(t *testing.T) { test(t, b) })
	}
}

// A pusher with no key points more lane refs of the agent at its lane's
// tip and inside it, under epochs it made up: each event still counts once,
// on a fresh reader and on one that had read before.
func TestTwoLaneRefsAtOneTipCountEachEventOnce(t *testing.T) { eachBudget(t, twoLaneRefs) }

func twoLaneRefs(t *testing.T, budget int) {
	f, pol, lane := onceFleet(t, budget)
	warm, want := warmReaders(t, f, pol)
	tip := gitIn(t, f.r, nil, "rev-parse", lane)
	gitIn(t, f.r, nil, "update-ref", LanePrefix+"p1@justin/7", tip)
	gitIn(t, f.r, nil, "update-ref", LanePrefix+"p1@justin/8", tip+"~1")
	readEach(t, f, pol, want, warm...)
}

// A lease end or a retirement cuts a lane at a tip. An event before the cut
// is before it whichever of two refs naming the lane it was read through.
func TestAnEventBeforeACutStaysBeforeItWhenASecondRefNamesItsLane(t *testing.T) {
	a, b := LanePrefix+"w/0", LanePrefix+"w/9"
	place := map[string]struct {
		lanes []string
		seq   int
	}{"tip": {[]string{a}, 5}, "early": {[]string{b, a}, 2}, "late": {[]string{a, b}, 6}, "other": {[]string{LanePrefix + "w/1"}, 1}}
	at := func(oid string) ([]string, int, bool) { p, ok := place[oid]; return p.lanes, p.seq, ok }
	if !upTo(Recorded{ID: "early", Lane: b, Seq: 2}, []string{"tip"}, at) {
		t.Error("an event before the cut, read through the second ref, fell after it")
	}
	if upTo(Recorded{ID: "late", Lane: b, Seq: 6}, []string{"tip"}, at) {
		t.Error("an event after the cut counted")
	}
	if upTo(Recorded{ID: "other", Lane: LanePrefix + "w/1", Seq: 1}, []string{"tip"}, at) {
		t.Error("an event in another lane counted as before the cut")
	}
}

// Re-encoded copies of a signed event (its signature re-armored with a
// blank line, its gpgsig header moved, or its event.json given trailing
// bytes) are refused and named, and count nothing.
func TestAReArmoredCopyOfASignedEventIsRefusedAndNamed(t *testing.T) {
	f, pol, lane := onceFleet(t, 10)
	warm, want := warmReaders(t, f, pol)
	tip := gitIn(t, f.r, nil, "rev-parse", lane)
	raw := []byte(gitIn(t, f.r, nil, "cat-file", "commit", tip) + "\n")
	payload, sig, _, _ := sshsig.SplitCommit(raw)
	if !bytes.Equal(raw, sshsig.JoinCommit(payload, sig)) {
		t.Fatal("the lane commit is not in the canonical form the reader wants")
	}
	headers, msg, _ := bytes.Cut(payload, []byte("\n\n"))
	indented := strings.ReplaceAll(sig, "\n", "\n ")
	blankLine := strings.Replace(indented, "\n ", "\n \n ", 1)
	lines := strings.SplitN(string(headers), "\n", 2) // tree, then the rest
	// event.json with a trailing newline, in a tree the signature never saw.
	blob := gitIn(t, f.r, []byte(gitIn(t, f.r, nil, "cat-file", "blob", tip+":event.json")+"\n\n"), "hash-object", "-w", "--stdin")
	tree := gitIn(t, f.r, []byte("100644 blob "+blob+"\tevent.json\n"), "mktree")
	copies := map[string][]byte{
		"blank line in the armor": []byte(string(headers) + "\ngpgsig " + blankLine + "\n\n" + string(msg)),
		"gpgsig moved up":         []byte(lines[0] + "\ngpgsig " + indented + "\n" + lines[1] + "\n\n" + string(msg)),
		"trailing bytes in event": bytes.Replace(raw, []byte(lines[0]), []byte("tree "+tree), 1),
	}
	n := 10
	for name, c := range copies {
		oid := gitIn(t, f.r, c, "hash-object", "-t", "commit", "-w", "--stdin", "--literally")
		if oid == tip {
			t.Fatalf("%s: the copy is the original", name)
		}
		n++
		gitIn(t, f.r, nil, "update-ref", LanePrefix+"p1@justin/"+strconv.Itoa(n), oid)
	}
	dropped := readEach(t, f, pol, want, warm...)[0]
	refused := 0
	for _, d := range dropped {
		if strings.Contains(d.Reason, "canonical") || strings.Contains(d.Reason, "does not verify") {
			refused++
		}
	}
	if refused != len(copies) {
		t.Fatalf("%d of %d copies refused and named: %+v", refused, len(copies), dropped)
	}
}

// A ref under the lanes prefix that is not <agent>/<epoch> in decimal or
// <agent>/text is never read, and the read names it.
func TestALaneRefOutsideAgentEpochOrTextIsIgnoredAndNamed(t *testing.T) {
	eachBudget(t, laneRefOutside)
}

func laneRefOutside(t *testing.T, budget int) {
	f, pol, lane := onceFleet(t, budget)
	warm, want := warmReaders(t, f, pol)
	tip := gitIn(t, f.r, nil, "rev-parse", lane)
	bad := []string{"p1@justin/00", "p1@justin/07", "p1@justin/x", "p1@justin/5/1", "p1@justin/a/text", "p1@justin/1234567890"}
	for _, b := range bad {
		gitIn(t, f.r, nil, "update-ref", LanePrefix+b, tip)
	}
	gitIn(t, f.r, nil, "update-ref", LanePrefix+"p1@justin/12", tip) // a well-formed second name: read, counted once
	for i, dropped := range readEach(t, f, pol, want, warm...) {
		for _, b := range bad {
			named := false
			for _, d := range dropped {
				named = named || (d.Lane == LanePrefix+b && strings.Contains(d.Reason, "not <agent>/<epoch>"))
			}
			if !named {
				t.Errorf("reader %d: %s was not named: %+v", i, b, dropped)
			}
		}
		for _, d := range dropped {
			if d.Lane == LanePrefix+"p1@justin/12" {
				t.Errorf("reader %d: a well-formed lane ref was refused: %+v", i, d)
			}
		}
	}
	for _, ok := range []string{"p1@justin/0", "p1@justin/12", "p1@justin/text", "a/987654321"} {
		if why := laneRefShape(LanePrefix + ok); why != "" {
			t.Errorf("%s refused: %s", ok, why)
		}
	}
}

// A ref of another agent pointed at a lane is refused commit by commit, and
// gives the lane's commits no place: a cut at the lane's tip still covers
// the events before it.
func TestARefOfAnotherAgentAtALaneGivesItsCommitsNoPlace(t *testing.T) {
	f, pol, lane := onceFleet(t, 10)
	tip := gitIn(t, f.r, nil, "rev-parse", lane)
	gitIn(t, f.r, nil, "update-ref", LanePrefix+"a@justin/0", tip) // sorts before p1@justin
	rd := NewReader(f.r, pol)
	if _, _, err := rd.Read(); err != nil {
		t.Fatal(err)
	}
	for _, oid := range []string{tip, tip + "~1"} {
		lanes, _, ok := rd.lanePlace(gitIn(t, f.r, nil, "rev-parse", oid))
		if !ok || len(lanes) != 1 || lanes[0] != lane {
			t.Errorf("%s placed in %v, want only %s", oid, lanes, lane)
		}
	}
}

// A misshapen ref holding an event no lane has (here a lane's old tip) is
// read by no reader: a slim one that refolds after a later write folds the
// same as a full one.
func TestAnEventOnlyAMisshapenRefHoldsIsReadByNoReader(t *testing.T) {
	f, pol, lane := onceFleet(t, 0)
	p := f.agents["p1@justin"]
	mustAppend(t, f.r, p, Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "only under the bad ref"}, 34)
	tip := gitIn(t, f.r, nil, "rev-parse", lane)
	gitIn(t, f.r, nil, "update-ref", lane, tip+"~1")
	gitIn(t, f.r, nil, "update-ref", LanePrefix+"p1@justin/x", tip)
	warm, before := warmReaders(t, f, pol)
	mustAppend(t, f.r, p, Event{V: 1, Kind: KindEvidence, Task: "t1", Text: "later"}, 35)
	readEach(t, f, pol, [2]int{before[0], before[1] + 1}, warm...)
	if warm[1].Refolds == 0 {
		t.Fatal("the slim reader folded whole; this test needs it to refold")
	}
}
