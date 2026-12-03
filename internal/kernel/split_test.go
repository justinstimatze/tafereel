package kernel

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// splitFleets makes a coordination repo and two fleets' lane repos, and one
// clone per fleet: each pushes its lanes to its own lane repo and fetches
// the other's.
func splitFleets(t *testing.T) (coord, lanesA, lanesB string, a, b Repo) {
	t.Helper()
	root := t.TempDir()
	coord, lanesA, lanesB = root+"/coord.git", root+"/lanes-a.git", root+"/lanes-b.git"
	for _, d := range []string{coord, lanesA, lanesB} {
		if out, err := exec.Command("git", "init", "-q", "--bare", d).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	mk := func(name, own, peer string) Repo {
		dir := root + "/" + name
		for _, args := range [][]string{
			{"init", "-q", "--bare", dir},
			{"-C", dir, "remote", "add", "origin", coord},
			{"-C", dir, "remote", "add", "mine", own},
			{"-C", dir, "remote", "add", "peer", peer},
			{"-C", dir, "config", "tafereel.laneRemote", "mine"},
			{"-C", dir, "config", "--add", "tafereel.peerLanes", "peer"},
		} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		}
		r := OpenRepo(dir)
		if !r.Split() || r.LaneRemote != "mine" || len(r.PeerLanes) != 1 {
			t.Fatalf("split config not read: %+v", r)
		}
		return r
	}
	return coord, lanesA, lanesB, mk("a", lanesA, lanesB), mk("b", lanesB, lanesA)
}

func refsIn(t *testing.T, repo, prefix string) []string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "for-each-ref", "--format=%(refname)", prefix).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(out))
}

// With split repos each fleet's lanes go to its own lane repo and nowhere
// else, transitions go to the coordination repo and carry no lane, and each
// clone sees the other fleet's events and claims after one sync.
func TestSplitReposKeepEachFleetsLanesInItsOwnRepo(t *testing.T) {
	coord, lanesA, lanesB, a, b := splitFleets(t)
	pa, wb := newSigner("pa"), newSigner("wb")
	keys := keysOf(pa, wb)
	mustAppend(t, a, pa, Event{Kind: KindFile, Task: "t1", Sections: map[string]string{"spec": "s"}}, 10)
	if err := a.MakeReady(keys, pa, "t1", "", 0, 11); err != nil {
		t.Fatal(err)
	}
	if got := lanesOnly(refsIn(t, lanesA, LanePrefix)); len(got) != 1 || !strings.Contains(got[0], "/pa") {
		t.Fatalf("lane repo a holds %v", got)
	}
	if got := refsIn(t, coord, LanePrefix); len(got) != 0 {
		t.Fatalf("the coordination repo holds lanes: %v", got)
	}
	if len(refsIn(t, coord, ReadyPrefix)) != 1 {
		t.Fatal("the ready marker is not in the coordination repo")
	}

	if _, err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	st, _, err := NewReader(b, keys).Read()
	if err != nil || st.Tasks["t1"] == nil {
		t.Fatalf("b does not see a's task: %v", err)
	}
	if _, err := b.Claim(wb, "t1", 300, 12, keys); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, b, wb, Event{Kind: KindHandoff, Task: "t1", Text: "from b"}, 13)
	if err := b.Flush(); err != nil {
		t.Fatal(err)
	}
	got := refsIn(t, lanesB, LanePrefix)
	for _, ref := range got {
		if !strings.HasPrefix(ref, LanePrefix+"wb/") {
			t.Fatalf("lane repo b holds %v: b pushed a lane that is not its own", got)
		}
	}
	if len(lanesOnly(got)) != 1 {
		t.Fatalf("lane repo b holds %v, want wb's one lane", got)
	}
	if len(refsIn(t, coord, ClaimPrefix)) != 1 || len(refsIn(t, coord, LanePrefix)) != 0 {
		t.Fatal("the claim missed the coordination repo, or a lane rode along to it")
	}

	// A lane left in the coordination repo (a stray push, an old layout)
	// is not a lane source once the workspace is split.
	tip := strings.TrimSpace(string(must1(exec.Command("git", "-C", lanesA, "rev-parse", LaneRef("pa", 0)).Output())))
	if out, err := exec.Command("git", "-C", a.Dir, "push", "-q", coord, tip+":refs/tafereel/lanes/ghost/0").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	for _, ref := range refsIn(t, a.Dir, LanePrefix) {
		if strings.Contains(ref, "ghost") {
			t.Fatal("a lane in the coordination repo was taken in a split workspace")
		}
	}
	if _, err := a.Sync(); err != nil { // a second sync must not prune b's lane via a's own repo
		t.Fatal(err)
	}
	st, _, err = NewReader(a, keys).Read()
	if err != nil || len(st.Tasks["t1"].Handoffs) != 1 {
		t.Fatalf("a does not see b's handoff: %v", err)
	}
	if l, _ := a.LeaseOf("t1", keys); l == nil || l.Holder != "wb" {
		t.Fatalf("a does not see b's claim: %+v", l)
	}
	if a.Pending() || b.Pending() {
		t.Fatal("a clone counts another fleet's lane as its own to push")
	}
}

func must1(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// A sync fetches every lane repo at once, and fetches that prune packed
// refs in the same clone, which contend for one lock, still all land: the
// sync names every lane deleted upstream, each fetch having pruned its
// mirror, and keeps every lane here.
func TestParallelLaneFetchesPruneCleanlyUnderOneLock(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	coord := root + "/coord.git"
	git("init", "-q", "--bare", coord)
	reader := root + "/reader.git"
	git("init", "-q", "--bare", reader)
	git("-C", reader, "remote", "add", "origin", coord)
	const fleets = 12
	for i := 0; i < fleets; i++ {
		lanes := fmt.Sprintf("%s/lanes-%02d.git", root, i)
		git("init", "-q", "--bare", lanes)
		w := Repo{Dir: lanes}
		s := newSigner(fmt.Sprintf("w%02d", i))
		for j := 0; j < 2; j++ { // two lanes per fleet: one stays, one goes
			if _, err := w.Append(Signer{Agent: fmt.Sprintf("%s-%d", s.Agent, j), Key: s.Key}, 0, Event{V: 1, Kind: KindHandoff, Task: "t", Text: "x"}, 1); err != nil {
				t.Fatal(err)
			}
		}
		name := fmt.Sprintf("l%02d", i)
		git("-C", reader, "remote", "add", name, lanes)
		if i == 0 {
			git("-C", reader, "config", "tafereel.laneRemote", name)
		} else {
			git("-C", reader, "config", "--add", "tafereel.peerLanes", name)
		}
	}
	r := OpenRepo(reader)
	if _, err := r.Sync(); err != nil {
		t.Fatal(err)
	}
	if n := len(lanesOnly(refsIn(t, reader, LanePrefix))); n != 2*fleets {
		t.Fatalf("%d lanes after the first sync, want %d", n, 2*fleets)
	}
	git("-C", reader, "pack-refs", "--all") // every prune below now needs packed-refs.lock
	for i := 0; i < fleets; i++ {
		git("-C", fmt.Sprintf("%s/lanes-%02d.git", root, i), "update-ref", "-d", LaneRef(fmt.Sprintf("w%02d-1", i), 0))
	}
	_, err := r.Sync()
	if !errors.Is(err, ErrRolledBack) {
		t.Fatalf("sync after the deletions: %v, want ErrRolledBack", err)
	}
	for i := 0; i < fleets; i++ {
		if ref := LaneRef(fmt.Sprintf("w%02d-1", i), 0); !strings.Contains(err.Error(), ref) {
			t.Errorf("the sync did not name %s, deleted upstream: %v", ref, err)
		}
	}
	if got := lanesOnly(refsIn(t, reader, LanePrefix)); len(got) != 2*fleets {
		t.Fatalf("%d lanes after the prune, want all %d kept: %v", len(got), 2*fleets, got)
	}
}

// lanesOnly drops text stores from a list of refs under LanePrefix.
func lanesOnly(refs []string) []string {
	var out []string
	for _, r := range refs {
		if !isTextRef(r) {
			out = append(out, r)
		}
	}
	return out
}
