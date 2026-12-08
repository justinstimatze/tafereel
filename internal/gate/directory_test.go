package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// directoryGate is a workspace with a worker and a bridge agent holding the
// directory role, and its clock at now.
func directoryGate(t *testing.T, now int64) (Gate, kernel.Signer, kernel.Signer) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := kernel.OpenRepo(dir)
	_, pk, _ := ed25519.GenerateKey(rand.Reader)
	_, wk, _ := ed25519.GenerateKey(rand.Reader)
	_, bk, _ := ed25519.GenerateKey(rand.Reader)
	root := pk.Public().(ed25519.PublicKey)
	key := func(k ed25519.PrivateKey) string { return sshsig.AuthorizedKey(k.Public().(ed25519.PublicKey)) }
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"casey": sshsig.AuthorizedKey(root)},
		Agents: map[string]kernel.Delegation{
			"w1@casey":     {Key: key(wk), Roles: []string{kernel.RolePlanner, kernel.RoleWorker}},
			"bridge@casey": {Key: key(bk), Roles: []string{kernel.RoleDirectory}},
		},
		Members: map[string]kernel.Member{"ana": {Name: "Ana"}}}
	if _, err := r.WritePolicy(kernel.Signer{Agent: "casey", Key: pk}, doc, []ed25519.PublicKey{root}, 10); err != nil {
		t.Fatal(err)
	}
	pol, err := r.LoadPolicy([]ed25519.PublicKey{root})
	if err != nil {
		t.Fatal(err)
	}
	rd := kernel.NewReader(r, pol)
	g := Gate{Repo: r, Auth: pol, Now: func() int64 { return now },
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	return g, kernel.Signer{Agent: "w1@casey", Key: wk}, kernel.Signer{Agent: "bridge@casey", Key: bk}
}

// Someone in the directory may be mentioned, and assigned, with no change
// to the policy; being in it does not make them a delegate, which stays an
// agent of the policy's.
func TestAMentionOfADirectoryEntryIsAcceptedWithNoPolicyChange(t *testing.T) {
	g, w, bridge := directoryGate(t, 10_000)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w, comment("t1", "before the sync", []string{"robin"}, "")); err == nil {
		t.Fatal("a mention of someone in no policy and no directory was written")
	}
	d := kernel.Directory{SyncedAt: 5000, Entries: []kernel.DirectoryEntry{{ID: "robin", Name: "Robin Example"}}}
	if _, err := g.Repo.WriteDirectory(bridge, d, g.Auth, 5000); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(w, comment("t1", "ping", []string{"robin", "ana"}, "")); err != nil {
		t.Fatalf("a directory entry was refused: %v", err)
	}
	if _, _, err := g.AppendBatch(w, []kernel.Event{comment("t1", "batched", []string{"robin"}, "")}, 10_001); err != nil {
		t.Fatalf("batch: %v", err)
	}
	st, _ := g.Read()
	if c := st.Tasks["t1"].Comments; len(c) != 2 || c[0].Mentions[0] != "robin" {
		t.Fatalf("comments %+v", c)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFields, Task: "t1", Set: map[string]string{"assignee": "robin"}}); err != nil {
		t.Fatalf("a directory entry could not be assigned: %v", err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFields, Task: "t1", Set: map[string]string{"delegate": "robin"}}); err == nil {
		t.Fatal("a directory entry was made a delegate")
	}
}

// A mention that names no one is refused with the nearest names, the
// directory's age and who synced it; with no directory, the refusal says
// none is synced.
func TestAnUnknownMentionIsRefusedWithTheNearestEntriesAndTheDirectorysAge(t *testing.T) {
	g, w, bridge := directoryGate(t, 10_000)
	if _, err := g.Append(w, file("t1", "")); err != nil {
		t.Fatal(err)
	}
	_, err := g.Append(w, comment("t1", "hi", []string{"rbin"}, ""))
	if err == nil || !strings.Contains(err.Error(), "no directory is synced") {
		t.Fatalf("no directory: %v", err)
	}
	d := kernel.Directory{SyncedAt: 2000, Entries: []kernel.DirectoryEntry{
		{ID: "robin", Name: "Robin Example"}, {ID: "roberta"}, {ID: "zed"}}}
	if _, err := g.Repo.WriteDirectory(bridge, d, g.Auth, 2800); err != nil {
		t.Fatal(err)
	}
	_, err = g.Append(w, comment("t1", "hi", []string{"rbin", "ana"}, ""))
	if err == nil {
		t.Fatal("an unknown mention was written")
	}
	for _, want := range []string{`"rbin"`, "synced 2h ago by bridge@casey", "nearest: robin (Robin Example)", "tafereel directory sync"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "zed") || strings.Contains(err.Error(), "roberta") {
		t.Errorf("a far name offered: %v", err)
	}
}
