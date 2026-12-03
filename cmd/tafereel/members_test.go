package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// From a Linear backup, `tafereel members` proposes one member per
// assignee in a file only its owner can read, never over an existing one;
// `tafereel invite` adds the reviewed file, or one GitHub login with the
// profile's name, in one signed policy change; a member is then assignable
// though they have no key, and someone not invited is refused.
func TestAMemberIsInvitedWithoutAKeyAndThenAssigned(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	backup := root + "/issues.jsonl"
	line := `{"id":"%s","identifier":"ENG-%d","title":"t","state":{"type":"unstarted","name":"Todo"},"team":{"key":"ENG"},"assignee":{"name":"%s","email":"%s"},"comments":[]}` + "\n"
	body := fmt.Sprintf(line, "i1", 1, "Ana A", "ana@a.example") + fmt.Sprintf(line, "i2", 2, "Ana A", "ana@a.example") + fmt.Sprintf(line, "i3", 3, "Ana B", "Ana@b.example")
	if err := os.WriteFile(backup, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := func(env []string, args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Env = append(os.Environ(), env...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	mf := root + "/members.txt"
	if out, err := cli(nil, "members", "-backup", backup, "-o", mf); err != nil {
		t.Fatalf("members: %v %s", err, out)
	}
	raw, _ := os.ReadFile(mf)
	if fi, _ := os.Stat(mf); fi.Mode().Perm() != 0o600 {
		t.Errorf("members file mode %v", fi.Mode().Perm())
	}
	if !strings.Contains(string(raw), "\nana ana@a.example Ana A  # 2 issues\nana-2 ana@b.example Ana B  # 1 issues\n") {
		t.Fatalf("proposal:\n%s", raw)
	}
	if out, err := cli(nil, "members", "-backup", backup, "-o", mf); err == nil {
		t.Fatalf("members wrote over a reviewed file: %s", out)
	}
	reviewed := strings.Replace(string(raw), "\nana ana@a.example", "\nana-gh ana@a.example", 1)
	if err := os.WriteFile(mf, []byte(reviewed), 0o600); err != nil {
		t.Fatal(err)
	}
	asPat := append([]string{"-as", "pat", "-key", s + "/pat.key"}, ws...)
	if out, err := cli(nil, append([]string{"invite", "-members-file", mf}, asPat...)...); err != nil {
		t.Fatalf("invite file: %v %s", err, out)
	}
	profiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/octocat" {
			w.WriteHeader(404)
			return
		}
		fmt.Fprint(w, `{"login":"octocat","id":583231,"name":"Mona Octocat"}`)
	}))
	defer profiles.Close()
	if out, err := cli([]string{"TAFEREEL_GITHUB_API=" + profiles.URL}, append([]string{"invite", "-member", "octocat", "-aliases", "mona@example.org"}, asPat...)...); err != nil {
		t.Fatalf("invite: %v %s", err, out)
	}
	// A member whose id is not their login names the login with -github.
	if out, err := cli([]string{"TAFEREEL_GITHUB_API=" + profiles.URL}, append([]string{"invite", "-member", "mona", "-github", "octocat"}, asPat...)...); err == nil {
		t.Fatalf("two members took one GitHub account: %s", out)
	}
	// A login GitHub does not know is still invited, as a member the
	// connector will not admit, and the person inviting is told.
	if out, err := cli([]string{"TAFEREEL_GITHUB_API=" + profiles.URL}, append([]string{"invite", "-member", "nosuch", "-name", "No Such"}, asPat...)...); err != nil || !strings.Contains(out, "GitHub has no login nosuch") {
		t.Fatalf("invite nosuch: %v %s", err, out)
	}
	pol, err := kernel.OpenRepo(s + "/workspace.git").LoadPolicy(rootKeys(s + "/roots"))
	if err != nil {
		t.Fatal(err)
	}
	m := pol.Doc.Members
	if m["ana-gh"].Name != "Ana A" || m["ana-2"].Name != "Ana B" || m["octocat"].Name != "Mona Octocat" {
		t.Fatalf("members %+v", m)
	}
	if pol.Doc.ByAlias("ANA@b.example") != "ana-2" || pol.Doc.ByAlias("mona@example.org") != "octocat" {
		t.Fatal("aliases do not find the members")
	}
	// The account's numeric id is what the connector admits by.
	if pol.Doc.ByAlias(kernel.GitHubAccount(583231)) != "octocat" || m["nosuch"].Name != "No Such" || len(m["nosuch"].Aliases) != 0 {
		t.Fatalf("octocat's account is not recorded, or nosuch has one: %+v", m)
	}
	if _, ok := pol.Doc.People["octocat"]; ok {
		t.Fatal("an invited member was given a key")
	}
	st, _, err := kernel.NewReader(kernel.OpenRepo(s+"/workspace.git"), pol).Read()
	if err != nil {
		t.Fatal(err)
	}
	var task string
	for id, tk := range st.Tasks {
		if tk.Closed == nil && tk.Done == nil {
			task = id
			break
		}
	}
	desk := append([]string{"fields", "-as", "desk@pat", "-key", s + "/desk.key", "-task", task, "-take-over"}, ws...)
	if out, err := cli(nil, append(desk, "-set", "assignee=octocat")...); err != nil {
		t.Fatalf("assigning a member: %v %s", err, out)
	}
	if out, err := cli(nil, append(desk, "-set", "assignee=stranger")...); err == nil || !strings.Contains(out, "invite") {
		t.Fatalf("assigned someone never invited: %v %s", err, out)
	}
}
