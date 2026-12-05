package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// ntfy pushes inbox items to one ntfy topic (https://docs.ntfy.sh/publish/).
// The topic URL and token come from the environment, never the workspace,
// which is published: a topic is as good as a password.
type ntfy struct {
	topic, token string
	text         bool // put the item's line in the push, not only its kind
	client       *http.Client
}

// slack posts what needs a person (a question put to them, a decision
// waiting on them) to a Slack channel through an incoming webhook
// (https://api.slack.com/messaging/webhooks), naming the person, by their
// Slack member id when given so Slack pings them. It sends nothing else:
// a channel post is for the rare thing a person must act on. A webhook
// cannot take a post back, so an answered item is not cleared. The URL
// comes from the environment and is never echoed: it is as good as a
// password.
type slack struct {
	hook, who string
	text      bool
	client    *http.Client
}

func (sl slack) send(it view.InboxItem) error {
	kind, _, _ := strings.Cut(it.ID, ":")
	if kind != "question" && kind != "decision" {
		return nil
	}
	what := "a " + kind + " waits for you in tafereel; ask your chat what's waiting on you"
	if sl.text {
		what = it.Line
	}
	// Slack reads &, < and > as markup, so they are escaped, and the
	// mention is the one markup tafereel writes.
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	body, _ := json.Marshal(map[string]string{"text": sl.who + ": " + esc.Replace(what)})
	resp, err := sl.client.Post(sl.hook, "application/json", bytes.NewReader(body))
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("slack webhook: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("slack webhook: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (slack) clear(string) error { return nil }

// sinksFor is where notify sends: the ntfy topic in TAFEREEL_NTFY_URL, the
// Slack webhook in TAFEREEL_SLACK_WEBHOOK (to person, or to the Slack
// member slackUser), the command given with -exec, or any of them.
func sinksFor(text bool, cmd, person, slackUser string) sinks {
	var ss sinks
	if h := os.Getenv("TAFEREEL_SLACK_WEBHOOK"); h != "" {
		who := person
		if slackUser != "" {
			who = "<@" + slackUser + ">"
		}
		ss = append(ss, slack{hook: h, who: who, text: text, client: &http.Client{Timeout: 10 * time.Second}})
	}
	if u := strings.TrimRight(endpoint("TAFEREEL_NTFY_URL", ""), "/"); u != "" {
		ss = append(ss, ntfy{topic: u, token: os.Getenv("TAFEREEL_NTFY_TOKEN"), text: text, client: &http.Client{Timeout: 10 * time.Second}})
	}
	if cmd != "" {
		ss = append(ss, command(cmd))
	}
	need(len(ss) > 0, "notify needs TAFEREEL_SLACK_WEBHOOK, a Slack incoming webhook's URL; TAFEREEL_NTFY_URL, an ntfy topic's URL (https://ntfy.sh/<topic>); or -exec '<command>' to hand each item to. Keep URLs out of the workspace")
	return ss
}

// seq is the push's sequence id: a later push or a clear with the same id
// replaces or dismisses it.
func seq(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:8])
}

func (n ntfy) send(it view.InboxItem) error {
	kind, _, _ := strings.Cut(it.ID, ":")
	body := kind + " waiting for you in tafereel"
	if n.text {
		body = it.Line
	}
	h := map[string]string{"Title": "tafereel", "X-Sequence-ID": seq(it.ID)}
	if kind == "question" || kind == "decision" {
		h["X-Priority"] = "4"
	}
	return n.do(http.MethodPost, n.topic, body, h)
}

func (n ntfy) clear(id string) error {
	return n.do(http.MethodPut, n.topic+"/"+seq(id)+"/clear", "", nil)
}

func (n ntfy) do(method, to, body string, h map[string]string) error {
	req, err := http.NewRequest(method, to, strings.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	if n.token != "" {
		req.Header.Set("Authorization", "Bearer "+n.token)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		// net/http names the URL, which holds the topic: say only what failed.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("ntfy %s: %w", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("ntfy %s: %s: %s", method, resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// command hands each item to a local command, one JSON line on its stdin,
// so whatever wakes the agent a person works through (a dispatch, a pane
// message) gets the same items a phone does. tafereel only records; what
// the command does is the caller's.
type command string

type sinkLine struct {
	Action string `json:"action"` // send or clear
	ID     string `json:"id"`
	Seq    string `json:"seq"`
	Kind   string `json:"kind,omitempty"`
	Line   string `json:"line,omitempty"`
}

func (c command) send(it view.InboxItem) error {
	kind, _, _ := strings.Cut(it.ID, ":")
	return c.run(sinkLine{Action: "send", ID: it.ID, Seq: seq(it.ID), Kind: kind, Line: it.Line})
}

func (c command) clear(id string) error {
	return c.run(sinkLine{Action: "clear", ID: id, Seq: seq(id)})
}

func (c command) run(l sinkLine) error {
	b, _ := json.Marshal(l)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", string(c))
	cmd.Env = kernel.Environ()
	cmd.Stdin = bytes.NewReader(append(b, '\n'))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("notify -exec: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// sinks sends each item to every sink in turn, failing on the first refusal.
type sinks []interface {
	send(view.InboxItem) error
	clear(string) error
}

func (ss sinks) send(it view.InboxItem) error {
	for _, s := range ss {
		if err := s.send(it); err != nil {
			return err
		}
	}
	return nil
}

func (ss sinks) clear(id string) error {
	for _, s := range ss {
		if err := s.clear(id); err != nil {
			return err
		}
	}
	return nil
}
