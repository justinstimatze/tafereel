package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A person enrolls an agent with one command; a fresh process given only the
// printed secret writes as that agent, checked against the pinned roots.
// Enrolling the same agent again is refused, and retiring it ends its
// writes while what it signed before still counts.
func TestEnrollPrintsOneSecretAnAgentWritesWith(t *testing.T) {
	root := flusherDir(t)
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	remote := root + "/w.git"
	if out, err := exec.Command("git", "init", "-q", "--bare", remote).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var clean []string // nothing from the machine's own tafereel settings
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "TAFEREEL_") && !strings.HasPrefix(e, "XDG_CACHE_HOME=") {
			clean = append(clean, e)
		}
	}
	clean = append(clean, "XDG_CACHE_HOME="+root+"/cache")
	run := func(env []string, args ...string) (string, error) {
		c := exec.Command(bin, args...)
		c.Env = append(append([]string{}, clean...), env...)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	out, err := exec.Command(bin, "keygen", "-as", "ana", "-key", root+"/ana.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/roots", out, 0o644)
	ana := []string{"-clone", remote, "-as", "ana", "-key", root + "/ana.key", "-roots", root + "/roots"}

	if out, err := run(nil, append([]string{"enroll", "-agent", "w@ana", "-roles", "planner,worker", "-o", root + "/secret"}, ana...)...); err != nil {
		t.Fatalf("enroll: %v %s", err, out)
	} else if strings.Contains(out, secretPrefix) {
		t.Fatalf("enroll -o printed the secret: %s", out)
	}
	line, _ := os.ReadFile(root + "/secret")
	secret := []string{strings.TrimSpace(string(line))}
	if !strings.HasPrefix(secret[0], "TAFEREEL_SECRET="+secretPrefix) {
		t.Fatalf("secret file: %q", line)
	}

	if out, err := run(secret, "file", "-task", "t1", "-section", "spec=s", "-section", "done-when=d"); err != nil {
		t.Fatalf("a write with only the secret: %v %s", err, out)
	}
	filedBy := func() string {
		out, err := run(nil, append([]string{"show", "-task", "t1"}, ana...)...)
		if err != nil {
			t.Fatalf("show: %v %s", err, out)
		}
		var v struct {
			Task *struct {
				FiledBy string `json:"filed_by"`
			} `json:"task"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("show: %v %s", err, out)
		}
		if v.Task == nil {
			return ""
		}
		return v.Task.FiledBy
	}
	if got := filedBy(); got != "w@ana" {
		t.Fatalf("t1 filed by %q under the pinned roots, want w@ana", got)
	}

	if out, err := run([]string{"TAFEREEL_SECRET=" + secretPrefix + "not-base64!"}, "show", "-task", "t1"); err == nil || !strings.Contains(out, "damaged") {
		t.Fatalf("a damaged secret: %v %s", err, out)
	}
	if out, err := run([]string{"TAFEREEL_SECRET=hunter2"}, "show", "-task", "t1"); err == nil || !strings.Contains(out, "tafereel enroll") {
		t.Fatalf("a value that is not a secret: %v %s", err, out)
	}
	if out, err := run(nil, append([]string{"enroll", "-agent", "w@ana", "-o", root + "/again"}, ana...)...); err == nil || !strings.Contains(out, "-retire") {
		t.Fatalf("enrolled w@ana twice: %v %s", err, out)
	}

	if out, err := run(nil, append([]string{"grant", "-agent", "w@ana", "-retire"}, ana...)...); err != nil {
		t.Fatalf("retire: %v %s", err, out)
	}
	time.Sleep(1100 * time.Millisecond) // retirement is by the second
	if out, err := run(secret, "file", "-task", "t2", "-section", "spec=s", "-section", "done-when=d"); err == nil {
		t.Fatalf("a retired agent's secret still writes: %s", out)
	}
	if got := filedBy(); got != "w@ana" {
		t.Fatalf("after retiring, t1 filed by %q: what it signed before must still count", got)
	}
}
