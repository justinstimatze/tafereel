package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
)

// notify pushes a question to the person's ntfy topic once, with its kind
// and not its text unless asked, under the topic's token; once the question
// is answered it clears that push by the same sequence id.
func TestNotifyPushesAQuestionOnceAndClearsItWhenAnswered(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 512)
		n, _ := r.Body.Read(buf)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Sequence-ID")+" "+r.Header.Get("Authorization")+" "+string(buf[:n]))
		mu.Unlock()
	}))
	defer srv.Close()
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	run := func(env []string, args ...string) string {
		t.Helper()
		c := exec.Command(bin, append(args, ws...)...)
		c.Env = append(c.Environ(), env...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	topic := []string{"TAFEREEL_NTFY_URL=" + srv.URL + "/pat-topic", "TAFEREEL_NTFY_TOKEN=tk"}
	desk := []string{"-as", "desk@pat", "-key", s + "/desk.key"}
	run(nil, append([]string{"ask", "-task", "c4", "-to", "pat", "-text", "ship the review step change?"}, desk...)...)
	// A host that refuses fails the round, and the next round sends again.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	c := exec.Command(bin, append([]string{"notify", "-to", "pat"}, ws...)...)
	c.Env = append(c.Environ(), "TAFEREEL_NTFY_URL="+down.URL+"/pat-topic")
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "503") {
		t.Fatalf("notify to a host that refused: %v %s", err, out)
	}
	// A host that cannot be reached is named by its error, never by the
	// topic's URL, which is as good as a password.
	c = exec.Command(bin, append([]string{"notify", "-to", "pat"}, ws...)...)
	c.Env = append(c.Environ(), "TAFEREEL_NTFY_URL=http://127.0.0.1:1/secret-topic")
	if out, err := c.CombinedOutput(); err == nil || strings.Contains(string(out), "secret-topic") {
		t.Fatalf("notify to an unreachable host: %v %s", err, out)
	}
	run(topic, "notify", "-to", "pat")
	run(topic, "notify", "-to", "pat")
	var push []string
	for _, g := range got {
		if strings.Contains(g, "question waiting for you") {
			push = append(push, g)
		}
	}
	if len(push) != 1 || !strings.HasPrefix(push[0], "POST /pat-topic ") || !strings.Contains(push[0], " Bearer tk ") || strings.Contains(strings.Join(got, "\n"), "ship the review") {
		t.Fatalf("pushes after two rounds:\n%s", strings.Join(got, "\n"))
	}
	id := strings.Fields(push[0])[2]
	run(nil, append([]string{"answer", "-task", "c4", "-answers", "Q1", "-text", "yes"}, desk...)...)
	got = nil
	run(topic, "notify", "-to", "pat")
	if !strings.Contains(strings.Join(got, "\n"), "PUT /pat-topic/"+id+"/clear ") {
		t.Fatalf("after the answer, want a clear of %s:\n%s", id, strings.Join(got, "\n"))
	}
	c = exec.Command(bin, append([]string{"notify", "-to", "pat"}, ws...)...)
	if out, err := c.CombinedOutput(); err == nil || !strings.Contains(string(out), "TAFEREEL_NTFY_URL") {
		t.Fatalf("notify without a topic: %v %s", err, out)
	}
}

// notify -exec hands each item for the agent a person works through to a
// local command as a JSON line, and a clear once the item is gone; a
// command that fails fails the round, which the next round sends again.
// The command never sees tafereel's secrets.
func TestNotifyExecHandsAPersonalAgentItsPersonsItemsAndClears(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	notify := func(cmd string) error {
		c := exec.Command(bin, append([]string{"notify", "-to", "desk@pat", "-exec", cmd}, ws...)...)
		c.Env = append(os.Environ(), "LINEAR_API_KEY=sekrit-linear", "TAFEREEL_NTFY_TOKEN=sekrit-ntfy")
		out, err := c.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v %s", err, out)
		}
		return nil
	}
	desk := []string{"-as", "desk@pat", "-key", s + "/desk.key"}
	if out, err := exec.Command(bin, append(append([]string{"fields", "-task", "c4", "-set", "assignee=pat"}, desk...), ws...)...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	got := root + "/got"
	if err := notify("exit 1"); err == nil {
		t.Fatal("a failing command did not fail the round")
	}
	if err := notify("env > " + root + "/env; cat >> " + got); err != nil {
		t.Fatal(err)
	}
	if env, _ := os.ReadFile(root + "/env"); !strings.Contains(string(env), "PATH=") || strings.Contains(string(env), "sekrit") {
		t.Fatalf("the notify command's environment:\n%s", env)
	}
	if out, err := exec.Command(bin, append(append([]string{"fields", "-task", "c4", "-set", "assignee=", "-take-over"}, desk...), ws...)...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := notify("cat >> " + got); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(got)
	var lines []map[string]string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]string
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		lines = append(lines, m)
	}
	assigned := 0
	for _, m := range lines {
		if m["action"] == "send" && m["kind"] == "assigned" && strings.Contains(m["line"], "you are its assignee") {
			assigned++
		}
	}
	last := lines[len(lines)-1]
	if assigned != 1 || last["action"] != "clear" || !strings.HasPrefix(last["id"], "assigned:") || last["seq"] != seq(last["id"]) {
		t.Fatalf("command got:\n%s", b)
	}
}

// notify posts a question put to a person to the team's Slack webhook once,
// pinging them by Slack member id when given; with -lines the question's
// text goes too, escaped so it cannot write Slack markup. Nothing that only
// informs is posted, and a webhook that fails is named without its URL.
func TestNotifyPostsWhatNeedsAPersonToSlackOnce(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	var mu sync.Mutex
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		posts = append(posts, r.Method+" "+r.URL.Path+" "+m["text"])
		mu.Unlock()
	}))
	defer srv.Close()
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	run := func(env []string, args ...string) {
		t.Helper()
		c := exec.Command(bin, append(args, ws...)...)
		c.Env = append(c.Environ(), env...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	desk := []string{"-as", "desk@pat", "-key", s + "/desk.key"}
	run(nil, append([]string{"ask", "-task", "c4", "-to", "pat", "-text", "ship <it> & see?"}, desk...)...)
	run(nil, append([]string{"comment", "-task", "c4", "-mention", "pat", "-text", "fyi only"}, desk...)...)
	hook := []string{"TAFEREEL_SLACK_WEBHOOK=" + srv.URL + "/services/T/B/secret"}
	run(hook, "notify", "-to", "pat", "-slack-user", "U123")
	run(hook, "notify", "-to", "pat", "-slack-user", "U123")
	sort.Strings(posts)
	if len(posts) != 2 || posts[0] != "POST /services/T/B/secret <@U123>: a decision waits for you in tafereel; ask your chat what's waiting on you" ||
		posts[1] != "POST /services/T/B/secret <@U123>: a question waits for you in tafereel; ask your chat what's waiting on you" {
		t.Fatalf("posts after two rounds:\n%s", strings.Join(posts, "\n"))
	}
	posts = nil
	c := exec.Command(bin, append([]string{"notify", "-to", "pat", "-lines"}, ws...)...)
	c.Env = append(c.Environ(), "TAFEREEL_SLACK_WEBHOOK="+srv.URL+"/services/T/B/secret")
	// A fresh cursor (another reader's store) sees the question again.
	os.RemoveAll(s + "/workspace.git/tafereel/agents/notify-pat")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("notify -lines: %v %s", err, out)
	}
	all := strings.Join(posts, "\n")
	if len(posts) != 2 || !strings.HasPrefix(posts[0], "POST /services/T/B/secret pat: ") || !strings.Contains(all, "ship &lt;it&gt; &amp; see?") || strings.Contains(all, "fyi only") {
		t.Fatalf("a post with its line:\n%s", strings.Join(posts, "\n"))
	}
	c = exec.Command(bin, append([]string{"notify", "-to", "pat"}, ws...)...)
	c.Env = append(c.Environ(), "TAFEREEL_SLACK_WEBHOOK=http://127.0.0.1:1/services/T/B/secret-hook")
	os.RemoveAll(s + "/workspace.git/tafereel/agents/notify-pat")
	if out, err := c.CombinedOutput(); err == nil || strings.Contains(string(out), "secret-hook") {
		t.Fatalf("notify to an unreachable webhook: %v %s", err, out)
	}
}
