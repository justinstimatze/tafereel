package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/linear"
)

// A member is matched to a Linear user by email, then by a display name
// equal to their login, then by a name only one user has; each Linear user
// is taken once, a disabled one never, and an active user no member matched
// gets a linear- id. Emails go in hashed only.
func TestTheDirectoryMatchesMembersToLinearByEmailThenDisplayNameThenName(t *testing.T) {
	gh := []ghUser{
		{Login: "Octo", Name: "Mona Octo", Email: "mona@example.org"},
		{Login: "rin", Name: "Rin Example"},
		{Login: "kit", Name: "Kit Example"},
		{Login: "dup", Name: "Pat Same"},
		{Login: "mona"}, // L1's display name, but L1 is octo's by email
	}
	lin := []linear.User{
		{ID: "L1", Name: "Mona O", DisplayName: "mona", Email: "MONA@example.org", Active: true},
		{ID: "L2", Name: "Someone Else", DisplayName: "rin", Email: "r@example.org", Active: true},
		{ID: "L3", Name: "Kit Example", DisplayName: "kitty", Email: "k@example.org", Active: true},
		{ID: "L4", Name: "Pat Same", DisplayName: "pat1", Active: true},
		{ID: "L5", Name: "Pat Same", DisplayName: "pat2", Active: true},
		{ID: "L6", Name: "Gone Person", DisplayName: "gone", Active: false},
		{ID: "L7", Name: "Lin Only", DisplayName: "Lin.Only", Email: "lo@example.org", Active: true},
	}
	got := map[string]kernel.DirectoryEntry{}
	var ids []string
	for _, e := range buildDirectory(gh, lin) {
		got[e.ID] = e
		ids = append(ids, e.ID)
	}
	if strings.Join(ids, " ") != "dup kit linear-lin-only linear-pat1 linear-pat2 mona octo rin" {
		t.Fatalf("ids %v", ids)
	}
	for id, want := range map[string]string{"octo": "L1/mona", "rin": "L2/rin", "kit": "L3/kitty", "dup": "/", "mona": "/", "linear-lin-only": "L7/Lin.Only"} {
		if e := got[id]; e.LinearID+"/"+e.LinearName != want {
			t.Errorf("%s matched %s/%s, want %s", id, e.LinearID, e.LinearName, want)
		}
	}
	if a := got["octo"].Aliases; len(a) != 1 || a[0] != kernel.AliasOf("mona@example.org") {
		t.Errorf("octo's aliases %v", a)
	}
	if got["octo"].Name != "Mona Octo" || got["linear-lin-only"].Name != "Lin Only" {
		t.Errorf("names %q %q", got["octo"].Name, got["linear-lin-only"].Name)
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "@example.org") {
		t.Errorf("an email in the clear: %s", raw)
	}
}

// A member the exact keys miss is linked by a looser one: the login without
// trailing digits, or the first word of their name, against a display name
// or a Linear name's first word, only when the two pick each other alone. A
// Linear name that is an email address never goes in the clear.
func TestAMemberTheExactKeysMissIsLinkedOnlyByAKeyNoOneElseShares(t *testing.T) {
	gh := []ghUser{
		{Login: "ana42"},                       // login digits: display name ana
		{Login: "bsample", Name: "Bea Sample"}, // first word: display name bea
		{Login: "cyrus", Name: "Cy Long Name"}, // first word cy: Linear "Cy Short"
		{Login: "dee1", Name: "Dee One"},       // two members, one Linear dee:
		{Login: "deetwo", Name: "Dee Two"},     // nobody is linked
		{Login: "eli", Name: "Eli Other"},      // no Linear user at all
	}
	lin := []linear.User{
		{ID: "L1", Name: "Ana Example", DisplayName: "ana", Active: true},
		{ID: "L2", Name: "bea@example.org", DisplayName: "bea", Email: "bea@example.org", Active: true},
		{ID: "L3", Name: "Cy Short", DisplayName: "cshort", Active: true},
		{ID: "L4", Name: "Dee", DisplayName: "dee", Active: true},
		{ID: "L5", Name: "fay@example.org", DisplayName: "fay", Email: "fay@example.org", Active: true},
	}
	got := map[string]kernel.DirectoryEntry{}
	for _, e := range buildDirectory(gh, lin) {
		got[e.ID] = e
	}
	for id, want := range map[string]string{"ana42": "L1", "bsample": "L2", "cyrus": "L3", "dee1": "", "deetwo": "", "eli": ""} {
		if got[id].LinearID != want {
			t.Errorf("%s linked to %q, want %q", id, got[id].LinearID, want)
		}
	}
	if got["ana42"].Name != "Ana Example" || got["linear-dee"].LinearID != "L4" || got["linear-fay"].Name != "fay" {
		t.Errorf("ana %+v, dee %+v", got["ana42"], got["linear-dee"])
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "@example.org") {
		t.Errorf("an email in the clear: %s", raw)
	}
}

// `tafereel directory sync` reads the org through GitHub's GraphQL API,
// asking again without emails when the token may not read them, joins
// Linear's users, and writes a version signed by the directory role; a
// second run that finds no change leaves the ref where it was. A comment may then mention
// an entry. A person without the role, and an org with no members, write
// nothing.
func TestDirectorySyncWritesOnlyWhatChangedAndAnEntryMayThenBeMentioned(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	var ghCalls atomic.Int32
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghCalls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Query     string
			Variables map[string]any
		}
		json.Unmarshal(raw, &req)
		if r.Header.Get("Authorization") != "Bearer gh-test" {
			w.WriteHeader(401)
			return
		}
		if strings.Contains(req.Query, "email") {
			fmt.Fprint(w, `{"data":null,"errors":[{"type":"INSUFFICIENT_SCOPES","message":"The 'email' field requires one of the following scopes: ['user:email', 'read:user']"}]}`)
			return
		}
		if req.Variables["org"] == "empty" {
			fmt.Fprint(w, `{"data":{"organization":{"membersWithRole":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}`)
			return
		}
		fmt.Fprint(w, `{"data":{"organization":{"membersWithRole":{"nodes":[{"login":"Rin","name":"Rin Example"},{"login":"kit","name":null}],"pageInfo":{"hasNextPage":false,"endCursor":"c1"}}}}}`)
	}))
	defer github.Close()
	lin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"users":{"nodes":[{"id":"L2","name":"Rin E","displayName":"rin","email":"r@example.org","active":true},{"id":"L9","name":"Lin Only","displayName":"linonly","email":"lo@example.org","active":true}],"pageInfo":{"hasNextPage":false,"endCursor":"x"}}}}`)
	}))
	defer lin.Close()
	env := []string{"TAFEREEL_GITHUB_TOKEN=gh-test", "TAFEREEL_GITHUB_GRAPHQL=" + github.URL, "LINEAR_API_KEY=lin-test", "TAFEREEL_LINEAR_URL=" + lin.URL}
	cli := func(args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Env = append(os.Environ(), env...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	pub, err := cli("keygen", "-as", "bridge@pat", "-key", root+"/bridge.key")
	if err != nil {
		t.Fatalf("keygen: %v %s", err, pub)
	}
	_, key, _ := strings.Cut(strings.TrimSpace(pub), " ")
	if out, err := cli(append([]string{"grant", "-as", "pat", "-key", s + "/pat.key", "-agent", "bridge@pat", "-agent-key", key, "-roles", "directory"}, ws...)...); err != nil {
		t.Fatalf("grant: %v %s", err, out)
	}
	bridge := append([]string{"-as", "bridge@pat", "-key", root + "/bridge.key"}, ws...)
	if out, err := cli(append([]string{"directory", "sync", "-github-org", "acme", "-linear", "-as", "pat", "-key", s + "/pat.key"}, ws...)...); err == nil || !strings.Contains(out, "directory role") {
		t.Fatalf("a person without the role synced: %v %s", err, out)
	}
	if out, err := cli(append([]string{"directory", "sync", "-github-org", "empty"}, bridge...)...); err == nil || !strings.Contains(out, "empty directory") {
		t.Fatalf("an empty org: %v %s", err, out)
	}
	ghCalls.Store(0)
	out, err := cli(append([]string{"directory", "sync", "-github-org", "acme", "-linear"}, bridge...)...)
	if err != nil || !strings.Contains(out, "directory written, 3 entries: 2 from GitHub org acme, 1 of them matched in Linear, 1 only in Linear") {
		t.Fatalf("sync: %v %s", err, out)
	}
	if n := ghCalls.Load(); n != 2 {
		t.Errorf("GitHub calls %d, want the email query refused then one without", n)
	}
	r := kernel.OpenRepo(s + "/workspace.git")
	pol, err := r.LoadPolicy(rootKeys(s + "/roots"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := r.ReadDirectory(pol)
	if err != nil || d == nil || d.By != "bridge@pat" {
		t.Fatalf("directory %+v %v", d, err)
	}
	if e, _ := d.Entry("rin"); e.LinearName != "rin" || e.Name != "Rin Example" {
		t.Errorf("rin %+v", e)
	}
	tip := func() string {
		out, _ := exec.Command("git", "-C", s+"/workspace.git", "rev-parse", kernel.DirectoryRef).Output()
		return strings.TrimSpace(string(out))
	}
	first := tip()
	if out, err := cli(append([]string{"directory", "sync", "-github-org", "acme", "-linear"}, bridge...)...); err != nil || !strings.Contains(out, "directory unchanged") {
		t.Fatalf("second sync: %v %s", err, out)
	}
	if tip() != first {
		t.Error("an unchanged sync wrote a version")
	}
	desk := append([]string{"-as", "desk@pat", "-key", s + "/desk.key"}, ws...)
	if out, err := cli(append([]string{"comment", "-task", "c1", "-text", "for you", "-mention", "linear-linonly"}, desk...)...); err != nil {
		t.Fatalf("a mention of an entry: %v %s", err, out)
	}
	if out, err := cli(append([]string{"comment", "-task", "c1", "-text", "for you", "-mention", "rn"}, desk...)...); err == nil || !strings.Contains(out, "nearest: rin (Rin Example)") {
		t.Fatalf("an unknown mention: %v %s", err, out)
	}
}
