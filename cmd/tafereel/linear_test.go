package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// `tafereel linear import` reads a Linear team over the API (here a fake
// serving one issue in one project), files it, writes the project's
// objective with the person's personal agent, and reports it all as a
// tafereel.result/1; run again, it writes nothing.
func TestLinearImportFromTheCommandLine(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	line, err := exec.Command(bin, "keygen", "-as", "linear@pat", "-key", root+"/linear.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	pub := strings.TrimSpace(strings.TrimPrefix(string(line), "linear@pat "))
	if out, err := exec.Command(bin, "grant", "-repo", s+"/workspace.git", "-as", "pat", "-key", s+"/pat.key", "-roots", s+"/roots",
		"-agent", "linear@pat", "-agent-key", pub, "-roles", "planner,auditor").CombinedOutput(); err != nil {
		t.Fatalf("grant: %v %s", err, out)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "lin_api_cli" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"e"},"nodes":[{
			"id":"5f0c1e2d-aaaa-4bbb-8ccc-000000000009","identifier":"ENG-9","title":"Retry the label printer",
			"description":"## Done when\n\n- [ ] a failed print retries once","url":"https://linear.app/acme/issue/ENG-9",
			"updatedAt":"2026-11-19T12:00:00.000Z","state":{"type":"unstarted","name":"Todo"},"team":{"key":"ENG"},
			"project":{"id":"7a7a7a7a-bbbb-4ccc-8ddd-000000000001","name":"Warehouse","description":"Ship on time."},
			"priority":0,"labels":{"nodes":[]},"comments":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}}}`)
	}))
	defer srv.Close()
	run := func(extra ...string) (result, string) {
		args := append([]string{"linear", "import", "-repo", s + "/workspace.git", "-roots", s + "/roots", "-as", "linear@pat", "-key", root + "/linear.key",
			"-team", "ENG", "-objectives-as", "desk@pat", "-objectives-key", s + "/desk.key"}, extra...)
		c := exec.Command(bin, args...)
		c.Env = append(os.Environ(), "LINEAR_API_KEY=lin_api_cli", "TAFEREEL_LINEAR_URL="+srv.URL)
		out, err := c.Output()
		var r result
		if json.Unmarshal(out, &r) != nil {
			if err != nil {
				t.Fatalf("%v: %v %s", extra, err, out)
			}
			return r, string(out)
		}
		return r, string(out)
	}
	if _, text := run("-dry-run"); !strings.Contains(text, "would write (dry run, nothing written): 1 objectives, 1 filed") {
		t.Fatalf("dry run: %q", text)
	}
	r, _ := run("-json")
	if !r.OK || r.Verb != "linear import" || r.Import == nil || len(r.Import.Filed) != 1 || len(r.Import.Objectives) != 1 || r.Import.Cursor != "2026-11-19T12:00:00.000Z" {
		t.Fatalf("import: %+v %+v", r, r.Import)
	}
	out, err := exec.Command(bin, "export", "-repo", s+"/workspace.git", "-roots", s+"/roots", "-task", "lin-5f0c1e2d-aaaa-4bbb-8ccc-000000000009", "-detail", "summary").Output()
	if err != nil || !strings.Contains(string(out), `"title":"Retry the label printer"`) || !strings.Contains(string(out), `"objective":"lin-7a7a7a7a-bbbb-4ccc-8ddd-000000000001"`) {
		t.Fatalf("export of the imported task: %v %s", err, out)
	}
	if r, _ := run("-json", "-full"); !r.OK || len(r.Import.Filed)+r.Import.Patched+r.Import.Evidence+len(r.Import.Objectives) != 0 {
		t.Fatalf("second import wrote: %+v", r.Import)
	}
}
