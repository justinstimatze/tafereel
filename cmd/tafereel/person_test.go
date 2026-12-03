package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// A person adds a teammate with grant -person; the teammate then grants
// their own agent, and can neither grant the first person's agents, change
// the objectives one is limited to, nor replace the first person's key.
func TestAPersonAddsATeammateWhoGrantsOnlyTheirOwnAgents(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	repo := root + "/w.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	cli := func(args ...string) (string, error) {
		c := exec.Command(bin, append(args, "-repo", repo, "-roots", root+"/roots")...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	pub := map[string]string{}
	for _, id := range []string{"ana", "ben", "w1@ana", "w1@ben", "w2@ana"} {
		out, err := exec.Command(bin, "keygen", "-as", id, "-key", root+"/"+id+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		_, pub[id], _ = strings.Cut(strings.TrimSpace(string(out)), " ")
	}
	os.WriteFile(root+"/roots", []byte("ana "+pub["ana"]+"\n"), 0o644)
	as := func(who string) []string { return []string{"-as", who, "-key", root + "/" + who + ".key"} }
	must := func(args ...string) {
		if out, err := cli(args...); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	must(append([]string{"grant", "-agent", "w1@ana", "-agent-key", pub["w1@ana"], "-roles", "worker"}, as("ana")...)...)
	if out, err := cli(append([]string{"grant", "-person", "ben", "-person-key", "not a key"}, as("ana")...)...); err == nil {
		t.Fatalf("a person added without a key: %s", out)
	}
	must(append([]string{"grant", "-person", "ben", "-person-key", pub["ben"]}, as("ana")...)...)
	must(append([]string{"grant", "-agent", "w1@ben", "-agent-key", pub["w1@ben"], "-roles", "worker"}, as("ben")...)...)
	if out, err := cli(append([]string{"grant", "-agent", "w2@ana", "-agent-key", pub["w2@ana"], "-roles", "verifier"}, as("ben")...)...); err == nil || !strings.Contains(out, "acts for") {
		t.Fatalf("ben granted ana's agent: %v %s", err, out)
	}
	if out, err := cli(append([]string{"grant", "-person", "ana", "-person-key", pub["ben"]}, as("ben")...)...); err == nil || !strings.Contains(out, "key") {
		t.Fatalf("ben replaced ana's key: %v %s", err, out)
	}
	pol, err := kernel.OpenRepo(repo).LoadPolicy(rootKeys(root + "/roots"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pol.Doc.People) != 2 || pol.Doc.People["ana"] != pub["ana"] || pol.Doc.People["ben"] != pub["ben"] ||
		len(pol.Doc.Agents) != 2 || pol.Doc.Agents["w1@ben"].Key != pub["w1@ben"] {
		t.Fatalf("policy: %+v", pol.Doc)
	}
	// A later grant of a role keeps what it does not name: the key, the
	// hashed aliases and the expiry.
	must(append([]string{"grant", "-agent", "w2@ana", "-agent-key", pub["w2@ana"], "-roles", "worker", "-aliases", "w2@example.com", "-expires", "30d"}, as("ana")...)...)
	must(append([]string{"grant", "-agent", "w2@ana", "-roles", "worker,verifier"}, as("ana")...)...)
	pol, err = kernel.OpenRepo(repo).LoadPolicy(rootKeys(root + "/roots"))
	if err != nil {
		t.Fatal(err)
	}
	if d := pol.Doc.Agents["w2@ana"]; d.Key != pub["w2@ana"] || len(d.Aliases) != 1 || d.Expires == 0 || strings.Join(d.Roles, ",") != "worker,verifier" {
		t.Fatalf("a role grant over an existing agent: %+v", d)
	}
	scope := func() string {
		t.Helper()
		pol, err := kernel.OpenRepo(repo).LoadPolicy(rootKeys(root + "/roots"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(pol.Doc.Agents["w2@ana"].Objectives, ",")
	}
	must(append([]string{"grant", "-agent", "w2@ana", "-objectives", "pai,lexicon"}, as("ana")...)...)
	if got := scope(); got != "pai,lexicon" {
		t.Fatalf("grant -objectives set %q", got)
	}
	if out, err := cli(append([]string{"grant", "-agent", "w2@ana", "-objectives", "all"}, as("ben")...)...); err == nil || !strings.Contains(out, "acts for") || scope() != "pai,lexicon" {
		t.Fatalf("ben widened ana's agent's objectives: %v %s", err, out)
	}
	must(append([]string{"grant", "-agent", "w2@ana", "-objectives", "all"}, as("ana")...)...)
	if got := scope(); got != "" {
		t.Fatalf("grant -objectives all left %q", got)
	}
}

// grant -expires sets when an agent's delegation stops counting, from days,
// a duration or a date; one already past is refused.
func TestGrantExpiresSetsTheDelegationsExpiry(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	repo := root + "/w.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	pub := map[string]string{}
	for _, id := range []string{"ana", "run@ana"} {
		out, err := exec.Command(bin, "keygen", "-as", id, "-key", root+"/"+id+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		_, pub[id], _ = strings.Cut(strings.TrimSpace(string(out)), " ")
	}
	os.WriteFile(root+"/roots", []byte("ana "+pub["ana"]+"\n"), 0o644)
	grant := func(expires string) (string, error) {
		c := exec.Command(bin, "grant", "-agent", "run@ana", "-agent-key", pub["run@ana"], "-roles", "worker", "-expires", expires,
			"-as", "ana", "-key", root+"/ana.key", "-repo", repo, "-roots", root+"/roots")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	expiry := func() int64 {
		pol, err := kernel.OpenRepo(repo).LoadPolicy(rootKeys(root + "/roots"))
		if err != nil {
			t.Fatal(err)
		}
		return pol.Doc.Agents["run@ana"].Expires
	}
	before := time.Now().Unix()
	if out, err := grant("7d"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got, want := expiry(), before+7*86400; got < want || got > want+60 {
		t.Fatalf("7d set expiry %d, want about %d", got, want)
	}
	if out, err := grant("2099-01-01"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if got := expiry(); got != 4070908800 {
		t.Fatalf("a date set expiry %d, want 4070908800", got)
	}
	if out, err := grant("2020-01-01"); err == nil || !strings.Contains(out, "after now") {
		t.Fatalf("a past expiry was granted: %v %s", err, out)
	}
}
