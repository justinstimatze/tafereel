package main

import (
	"encoding/json"
	"github.com/justinstimatze/tafereel/internal/view"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The CLI runs the same checks as the MCP server: a write on a task that
// moved since the agent's last read prints what it missed, and a verify on a
// stale read is refused with it, then not refused for staleness on retry.
func TestCLIRefusesAStaleVerifyAndReportsWhatAWriteMissed(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	var keys []byte
	for _, a := range []string{"p", "v"} {
		k, err := exec.Command(bin, "keygen", "-as", a, "-key", root+"/"+a+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k...)
	}
	if err := os.WriteFile(root+"/keys", keys, 0o644); err != nil {
		t.Fatal(err)
	}
	tf := func(as string, args ...string) (string, error) {
		args = append(args, "-repo", ws, "-as", as, "-key", root+"/"+as+".key", "-keys", root+"/keys")
		out, err := exec.Command(bin, args...).CombinedOutput()
		return string(out), err
	}
	if out, err := tf("p", "file", "-task", "t1", "-section", "spec=x", "-section", "done-when=- [ ] it works"); err != nil {
		t.Fatalf("file: %v %s", err, out)
	}
	if out, err := tf("v", "brief", "-task", "t1"); err != nil {
		t.Fatalf("brief: %v %s", err, out)
	}
	if out, err := tf("p", "evidence", "-task", "t1", "-text", "the API changed"); err != nil {
		t.Fatalf("evidence: %v %s", err, out)
	}
	if out, err := tf("v", "evidence", "-task", "t1", "-text", "tests pass"); err != nil || !strings.Contains(out, "moved since your last read of t1") || !strings.Contains(out, "the API changed") {
		t.Fatalf("write did not print what it missed: %v %q", err, out)
	}
	if out, err := tf("p", "evidence", "-task", "t1", "-text", "one more change"); err != nil {
		t.Fatalf("evidence: %v %s", err, out)
	}
	if out, err := tf("v", "verify", "-task", "t1"); err == nil || !strings.Contains(out, "moved since your last read") || !strings.Contains(out, "one more change") {
		t.Fatalf("stale verify: err %v out %q", err, out)
	}
	if out, _ := tf("v", "verify", "-task", "t1"); strings.Contains(out, "moved since your last read") {
		t.Fatalf("retry after the miss was shown still refused as stale: %q", out)
	}
}

// Two CLI writes back to back leave one flusher waiting, and both events
// reach the remote within the flush interval without another command.
func TestCLIWritesShareOneFlushToTheRemote(t *testing.T) {
	root := flusherDir(t)
	bin, origin, ws := root+"/tafereel", root+"/origin.git", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	for _, args := range [][]string{{"init", "-q", "--bare", origin}, {"init", "-q", "--bare", ws}, {"-C", ws, "remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	keys, err := exec.Command(bin, "keygen", "-as", "p", "-key", root+"/p.key").Output()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(root+"/keys", keys, 0o644)
	tf := func(args ...string) {
		args = append(args, "-repo", ws, "-as", "p", "-key", root+"/p.key", "-keys", root+"/keys")
		if out, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	tf("file", "-task", "t1", "-section", "spec=x")
	tf("evidence", "-task", "t1", "-text", "second")
	if _, err := os.Stat(ws + "/tafereel-flush-pending"); err != nil {
		t.Fatal("no flusher is waiting after two writes")
	}
	local, _ := exec.Command("git", "-C", ws, "rev-parse", "refs/tafereel/lanes/p/0").Output()
	deadline := time.Now().Add(15 * time.Second)
	for {
		remote, _ := exec.Command("git", "-C", origin, "rev-parse", "refs/tafereel/lanes/p/0").Output()
		if string(remote) == string(local) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("remote lane %q never caught up with %q", remote, local)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// flusherDir is a temp dir for a test whose writes start the detached
// flusher, which may still be writing into it when the test returns: its
// removal is retried until the flusher is done, instead of failing the test
// on "directory not empty".
func flusherDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tafereel-flush-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(30 * time.Second)
		for os.RemoveAll(dir) != nil && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
	})
	return dir
}

// A verify asks the remote first even when no background sync is due, so
// evidence another clone pushed moments ago is weighed, not missed.
func TestVerifySyncsFirstEvenWhenNoSyncIsDue(t *testing.T) {
	root := flusherDir(t)
	bin, origin := root+"/tafereel", root+"/origin.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	cmds := [][]string{{"init", "-q", "--bare", origin}}
	for _, c := range []string{"a", "b"} {
		cmds = append(cmds, []string{"init", "-q", "--bare", root + "/" + c}, []string{"-C", root + "/" + c, "remote", "add", "origin", origin})
	}
	cmds = append(cmds, []string{"-C", root + "/a", "config", "tafereel.syncGap", "1h"})
	for _, args := range cmds {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	var keys []byte
	for _, a := range []string{"p", "v"} {
		k, err := exec.Command(bin, "keygen", "-as", a, "-key", root+"/"+a+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k...)
	}
	os.WriteFile(root+"/keys", keys, 0o644)
	tf := func(clone, as string, args ...string) (string, error) {
		args = append(args, "-repo", root+"/"+clone, "-as", as, "-key", root+"/"+as+".key", "-keys", root+"/keys")
		out, err := exec.Command(bin, args...).CombinedOutput()
		return string(out), err
	}
	if out, err := tf("b", "p", "file", "-task", "t1", "-section", "spec=x", "-section", "done-when=- [ ] it works"); err != nil {
		t.Fatalf("file: %v %s", err, out)
	}
	if out, err := tf("b", "p", "sync"); err != nil {
		t.Fatalf("flush: %v %s", err, out)
	}
	if out, err := tf("a", "v", "brief", "-task", "t1"); err != nil {
		t.Fatalf("brief: %v %s", err, out)
	}
	if out, err := tf("b", "p", "evidence", "-task", "t1", "-text", "pushed moments ago"); err != nil {
		t.Fatalf("evidence: %v %s", err, out)
	}
	if out, err := tf("b", "p", "sync"); err != nil {
		t.Fatalf("flush: %v %s", err, out)
	}
	if out, err := tf("a", "v", "verify", "-task", "t1"); err == nil || !strings.Contains(out, "pushed moments ago") {
		t.Fatalf("verify passed on a clone a sync behind: err %v out %q", err, out)
	}
}

// The bundle Claude Desktop installs launches personal mode: deploy/mcpb's
// manifest command, with the install form's answers filled in, serves
// exactly the tools the manifest lists, as a personal agent a person
// The bundle Claude Desktop installs takes a person from nothing to a
// working personal agent with no git and no keygen: the manifest's command,
// with the install form's answers filled in, makes tafereel's own clone from
// the URL, makes the key, says through tafereel_whoami the one grant line
// the person runs, serves exactly the tools the manifest lists, and once
// granted commits an objective signed as the agent.
func TestTheDesktopBundleLaunchesPersonalMode(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	run := func(args ...string) string {
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	roots := run("keygen", "-as", "pat", "-key", root+"/pat.key")
	os.WriteFile(root+"/roots", []byte(roots), 0o644)
	run("grant", "-repo", ws, "-as", "pat", "-key", root+"/pat.key", "-roots", root+"/roots") // the workspace's first policy

	var m struct {
		Server struct {
			MCPConfig struct {
				Args []string          `json:"args"`
				Env  map[string]string `json:"env"`
			} `json:"mcp_config"`
		} `json:"server"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	b, err := os.ReadFile("../../deploy/mcpb/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	keyPath := root + "/home/.config/tafereel/desktop.key"
	answers := strings.NewReplacer("${user_config.workspace_url}", ws, "${user_config.agent}", "desk@pat",
		"${user_config.key}", keyPath, "${user_config.roots}", roots, "${user_config.github_token}", "")
	var args []string
	for _, a := range m.Server.MCPConfig.Args {
		args = append(args, answers.Replace(a))
	}
	c := exec.Command(bin, args...)
	c.Env = append(os.Environ(), "XDG_CACHE_HOME="+root+"/cache", "HOME="+root+"/home")
	for k, v := range m.Server.MCPConfig.Env {
		c.Env = append(c.Env, k+"="+answers.Replace(v))
	}
	var stderr strings.Builder
	c.Stderr = &stderr
	stdin, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	dec := json.NewDecoder(stdout)
	type reply struct {
		ID     int `json:"id"`
		Result struct {
			IsError bool `json:"isError"`
			Tools   []struct {
				Name string `json:"name"`
			} `json:"tools"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Structured map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	n := 0
	ask := func(method string, params any) reply {
		n++
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": n, "method": method, "params": params})
		io.WriteString(stdin, string(req)+"\n")
		for {
			var r reply
			if err := dec.Decode(&r); err != nil {
				t.Fatalf("no answer to %s: %v\n%s", method, err, stderr.String())
			}
			if r.ID == n {
				return r
			}
		}
	}
	tool := func(name string, args map[string]any) string {
		r := ask("tools/call", map[string]any{"name": name, "arguments": args})
		if len(r.Result.Content) == 0 {
			t.Fatalf("%s: empty reply", name)
		}
		return r.Result.Content[0].Text
	}
	ask("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "0"}})
	io.WriteString(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	var served, listed []string
	for _, tl := range ask("tools/list", map[string]any{}).Result.Tools {
		served = append(served, tl.Name)
	}
	for _, tl := range m.Tools {
		listed = append(listed, tl.Name)
	}
	sort.Strings(served)
	sort.Strings(listed)
	if strings.Join(served, " ") != strings.Join(listed, " ") {
		t.Fatalf("bundle serves %v, manifest lists %v", served, listed)
	}
	if fi, err := os.Stat(keyPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("first run did not make the key, mode 600: %v", err)
	}
	who := ask("tools/call", map[string]any{"name": "tafereel_whoami", "arguments": map[string]any{}}).Result.Structured
	grant, _ := who["grant"].(string)
	if who["state"] != "not-granted" || !strings.HasPrefix(grant, "tafereel grant -as pat ") {
		t.Fatalf("whoami before the grant: %v", who)
	}
	pub, _ := who["key"].(string)
	if !strings.Contains(grant, strconv.Quote(pub)) {
		t.Fatalf("the grant line %q does not name this agent's key %q", grant, pub)
	}
	run("grant", "-repo", ws, "-as", "pat", "-key", root+"/pat.key", "-roots", root+"/roots", "-agent", "desk@pat", "-agent-key", pub, "-personal")
	if who := ask("tools/call", map[string]any{"name": "tafereel_whoami", "arguments": map[string]any{}}).Result.Structured; who["state"] != "personal" || who["grant"] != nil {
		t.Fatalf("whoami after the grant: %v", who)
	}
	draftID := func() string {
		d := tool("tafereel_objective_draft", map[string]any{"objective": "ship", "title": "Ship"})
		return strings.TrimSpace(d[strings.LastIndex(d, "draft: ")+len("draft: "):])
	}
	stale := draftID()
	run("objective", "-repo", ws, "-as", "pat", "-key", root+"/pat.key", "-roots", root+"/roots", "-objective", "ship", "-title", "Pat's own")
	if got := tool("tafereel_objective_commit", map[string]any{"objective": "ship", "title": "Ship", "draft": stale}); !strings.Contains(got, "draft again") {
		t.Fatalf("a draft made before the person changed the objective was committed: %q", got)
	}
	id := draftID()
	if got := tool("tafereel_objective_commit", map[string]any{"objective": "ship", "title": "Ship", "draft": id}); !strings.Contains(got, "signed desk@pat") {
		t.Fatalf("commit from the bundle: %q\n%s", got, stderr.String())
	}
	if out := run("export", "-repo", ws, "-roots", root+"/roots"); !strings.Contains(out, `"title":"Ship"`) {
		t.Fatalf("the objective never reached the workspace: %s", out)
	}
}

// tafereel sample writes a workspace a view can be built against: every
// status, a decision waiting on the person, a contested section, shipped
// tasks with evidence and a done date in the last two weeks, and a personal
// agent's key granted as desk@pat. The export command it prints works as
// printed.
func TestSampleWorkspaceHoldsEverythingAViewShows(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	out, err := exec.Command(bin, "sample", "-out", root+"/s").CombinedOutput()
	if err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	if again, err := exec.Command(bin, "sample", "-out", root+"/s").CombinedOutput(); err == nil || !strings.Contains(string(again), "already exists") {
		t.Fatalf("a second sample over the first: %v %s", err, again)
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[1])
	args := strings.Fields(line)[1:]
	raw, err := exec.Command(bin, args...).Output()
	if err != nil {
		t.Fatalf("the printed command %q: %v", line, err)
	}
	var ex struct {
		Totals    map[string]int `json:"totals"`
		Decisions []struct {
			Objective string `json:"objective"`
		} `json:"decisions"`
		Tasks []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			DoneAt int64  `json:"done_at"`
			Counts struct {
				Contested, Evidence int
			} `json:"counts"`
		} `json:"tasks"`
	}
	full, err := view.ReadLines(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	whole, _ := json.Marshal(full)
	if err := json.Unmarshal(whole, &ex); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"open", "ready", "claimed", "done", "closed"} {
		if ex.Totals[s] == 0 {
			t.Errorf("no %s task: %v", s, ex.Totals)
		}
	}
	if len(ex.Decisions) == 0 {
		t.Error("no decision waiting")
	}
	contested, shipped := 0, 0
	for _, tk := range ex.Tasks {
		contested += tk.Counts.Contested
		if tk.Status == "done" {
			if tk.Counts.Evidence == 0 || time.Since(time.Unix(tk.DoneAt, 0)) > 14*24*time.Hour {
				t.Errorf("shipped task %s: evidence %d, done %v ago", tk.ID, tk.Counts.Evidence, time.Since(time.Unix(tk.DoneAt, 0)))
			}
			shipped++
		}
	}
	if contested == 0 || shipped == 0 {
		t.Errorf("contested %d, shipped %d", contested, shipped)
	}
	pol, err := exec.Command("git", "-C", root+"/s/workspace.git", "show", "refs/tafereel/policy:policy.json").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pol), `"desk@pat"`) || !strings.Contains(string(pol), `"personal": true`) && !strings.Contains(string(pol), `"personal":true`) {
		t.Errorf("desk@pat is not granted as personal: %s", pol)
	}
}
