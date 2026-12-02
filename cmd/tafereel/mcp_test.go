package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// tafereel mcp leases for the server's own 15 minutes when -ttl is not
// given: the CLI's 300 s default is for CLI claims, and passing it on cost
// agents their leases mid-task. A -ttl given on the command line still wins.
func TestTheMCPServerLeasesForFifteenMinutesUnlessTold(t *testing.T) {
	root := t.TempDir()
	bin, ws := root+"/tafereel", root+"/ws.git"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	var keys []byte
	for _, a := range []string{"p", "w1", "w2"} {
		k, err := exec.Command(bin, "keygen", "-as", a, "-key", root+"/"+a+".key").Output()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k...)
	}
	if err := os.WriteFile(root+"/keys", keys, 0o644); err != nil {
		t.Fatal(err)
	}
	as := func(a string) []string {
		return []string{"-repo", ws, "-as", a, "-key", root + "/" + a + ".key", "-keys", root + "/keys"}
	}
	for _, task := range []string{"t1", "t2"} {
		if out, err := exec.Command(bin, append([]string{"file", "-task", task, "-section", "spec=x", "-section", "done-when=- [ ] it works"}, as("p")...)...).CombinedOutput(); err != nil {
			t.Fatalf("file: %v %s", err, out)
		}
		if out, err := exec.Command(bin, append([]string{"ready", "-task", task}, as("p")...)...).CombinedOutput(); err != nil {
			t.Fatalf("ready: %v %s", err, out)
		}
	}
	for _, c := range []struct {
		task, worker string
		flags        []string
		want         int64
	}{{"t1", "w1", nil, 900}, {"t2", "w2", []string{"-ttl", "120"}, 120}} {
		now := time.Now().Unix()
		exp := mcpClaim(t, bin, append(append([]string{"mcp"}, as(c.worker)...), c.flags...), c.task)
		if got := exp - now; got < c.want-5 || got > c.want+30 {
			t.Errorf("mcp %v leased %s for %d s, want %d", c.flags, c.task, got, c.want)
		}
	}
}

// mcpClaim starts the MCP server, claims task through it and returns the
// lease's expiry.
func mcpClaim(t *testing.T, bin string, args []string, task string) int64 {
	t.Helper()
	cmd := exec.Command(bin, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); cmd.Wait() }()
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
	fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	fmt.Fprintf(in, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tafereel_claim","arguments":{"task":%q}}}`+"\n", task)
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var resp struct {
			ID     int `json:"id"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if json.Unmarshal(sc.Bytes(), &resp) != nil || resp.ID != 2 {
			continue
		}
		if resp.Result.IsError || len(resp.Result.Content) == 0 {
			t.Fatalf("claim over MCP: %s", sc.Text())
		}
		var l struct {
			Expires int64 `json:"expires"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Result.Content[0].Text)), &l); err != nil || l.Expires == 0 {
			t.Fatalf("claim result %q: %v", resp.Result.Content[0].Text, err)
		}
		return l.Expires
	}
	t.Fatalf("the server closed before answering the claim: %v", sc.Err())
	return 0
}
