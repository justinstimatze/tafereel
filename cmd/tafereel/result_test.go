package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// With -json a write verb prints one tafereel.result/1 object: what it
// wrote on success, and on refusal every reason the gate gave, one per
// entry, with nothing written and a failing exit code.
func TestWriteVerbsReportJSONResultsAndEveryReasonForARefusal(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	keys := ""
	for _, a := range []string{"plan", "w1", "v1"} {
		out, err := exec.Command(bin, "keygen", "-as", a, "-key", root+"/"+a+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		keys += string(out)
	}
	os.WriteFile(root+"/keys", []byte(keys), 0o644)
	run := func(as string, args ...string) (result, int) {
		c := exec.Command(bin, append(args, "-json", "-repo", ws, "-keys", root+"/keys", "-as", as, "-key", root+"/"+as+".key")...)
		out, _ := c.Output()
		var r result
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("%v: not one JSON object: %q", args, out)
		}
		if r.Schema != ResultSchema || r.Verb != args[0] || r.Errors == nil || r.Notes == nil {
			t.Fatalf("%v: header %+v", args, r)
		}
		return r, c.ProcessState.ExitCode()
	}
	r, code := run("plan", "file", "-task", "t1", "-section", "spec=s", "-section", "done-when=- [ ] a\n- [ ] b")
	if !r.OK || code != 0 || r.ID == "" || r.Task != "t1" {
		t.Fatalf("file: %+v exit %d", r, code)
	}
	if r, _ := run("plan", "ready", "-task", "t1"); !r.OK {
		t.Fatalf("ready: %+v", r)
	}
	r, _ = run("w1", "claim", "-task", "t1")
	if !r.OK || r.Epoch == 0 || r.Expires == 0 {
		t.Fatalf("claim: %+v", r)
	}
	if out, err := exec.Command(bin, "brief", "-repo", ws, "-keys", root+"/keys", "-as", "v1", "-task", "t1").CombinedOutput(); err != nil {
		t.Fatalf("brief: %v %s", err, out)
	}
	r, code = run("v1", "verify", "-task", "t1")
	if r.OK || code == 0 || len(r.Errors) < 3 {
		t.Fatalf("verify of a held, unticked task: %+v exit %d", r, code)
	}
	if !strings.Contains(strings.Join(r.Errors, "|"), "held") || strings.Count(strings.Join(r.Errors, "|"), "not ticked") != 2 {
		t.Fatalf("reasons arrive apart: %q", r.Errors)
	}
	if last := r.Errors[len(r.Errors)-1]; !strings.HasPrefix(last, "next: ") || !strings.Contains(last, "tafereel patch") {
		t.Fatalf("a refusal's last entry is not the next call: %q", last)
	}
	if out, _ := exec.Command(bin, "show", "-repo", ws, "-keys", root+"/keys", "-task", "t1").Output(); strings.Contains(string(out), "done") && strings.Contains(string(out), "verified") {
		t.Fatalf("a refused verify wrote: %s", out)
	}
}

// docs/result.schema.json names every field -json prints and no other.
func TestResultSchemaNamesEveryField(t *testing.T) {
	b, err := os.ReadFile("../../docs/result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	var inSchema, inCode []string
	for k, p := range s.Properties {
		inSchema = append(inSchema, k)
		if p.Description == "" {
			t.Errorf("%s has no description", k)
		}
	}
	rt := reflect.TypeOf(result{})
	for i := 0; i < rt.NumField(); i++ {
		inCode = append(inCode, strings.Split(rt.Field(i).Tag.Get("json"), ",")[0])
	}
	sort.Strings(inSchema)
	sort.Strings(inCode)
	if strings.Join(inSchema, " ") != strings.Join(inCode, " ") {
		t.Fatalf("schema %v, code %v", inSchema, inCode)
	}
}
