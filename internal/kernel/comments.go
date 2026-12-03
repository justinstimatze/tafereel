package kernel

import (
	"fmt"
	"strings"
)

// A comment is plain discussion on a task: neither evidence a verifier can
// check nor a handoff to the next worker. It is Markdown text, may mention
// people, members or agents by id, and may reply to an earlier comment on
// the same task. Comments are append-only: there is no edit and no delete.
const KindComment = "comment"

// MaxMentions caps the ids one comment may name.
const MaxMentions = 20

// Comment is a comment as folded, in fold order.
type Comment struct {
	ID       string   `json:"id"`
	By       string   `json:"by"`
	At       int64    `json:"at"`
	Text     string   `json:"text"`
	Mentions []string `json:"mentions,omitempty"`
	ReplyTo  string   `json:"reply_to,omitempty"` // the comment it answers
}

func validateComment(e Event) error {
	if strings.TrimSpace(e.Text) == "" {
		return fmt.Errorf("event: comment needs text")
	}
	if len(e.Mentions) > MaxMentions {
		return fmt.Errorf("event: a comment names at most %d ids, not %d", MaxMentions, len(e.Mentions))
	}
	seen := map[string]bool{}
	for _, m := range e.Mentions {
		if !toRe.MatchString(m) {
			return fmt.Errorf("event: mention %q is not an id", m)
		}
		if seen[m] {
			return fmt.Errorf("event: mention %q is named twice", m)
		}
		seen[m] = true
	}
	if e.ReplyTo != "" && !oidRe.MatchString(e.ReplyTo) {
		return fmt.Errorf("event: reply_to names the comment it answers by its id, not %q", e.ReplyTo)
	}
	return nil
}

// CheckComment refuses a comment the workspace cannot hold, with every
// reason at once: under a policy each mention must be a person, member or
// agent in it, or an entry in the directory, and a reply must name a comment
// already on the task. dir reads the directory; it is called only when the
// policy does not know a mention, and may be nil. The gate runs this before
// writing; the fold checks the reply again (a policy may change later, so
// mentions are checked only when written).
func CheckComment(t *Task, a Auth, e Event, dir func() (*Directory, error), now int64) error {
	var bad []string
	if p, ok := a.(*Policy); ok {
		var unknown []string
		for _, m := range e.Mentions {
			if !p.Doc.Known(m) {
				unknown = append(unknown, m)
			}
		}
		if len(unknown) > 0 {
			var d *Directory
			var err error
			if dir != nil {
				d, err = dir()
			}
			if err != nil {
				bad = append(bad, fmt.Sprintf("the directory could not be read: %v", err))
			}
			for _, m := range unknown {
				if _, ok := d.Entry(m); !ok {
					bad = append(bad, mentionRefusal(m, p.Doc, d, now))
				}
			}
		}
	}
	if err := CheckReply(t, e.ReplyTo); err != nil {
		bad = append(bad, err.Error())
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s", strings.Join(bad, "; "))
	}
	return nil
}

// mentionRefusal says why m names no one: who is nearest, among the
// policy's people and members and the directory's entries, and how old the
// directory is and who synced it.
func mentionRefusal(m string, doc PolicyDoc, d *Directory, now int64) string {
	msg := fmt.Sprintf("mention %q is not a person, member or agent in this workspace's policy", m)
	names := map[string][]string{}
	for id := range doc.People {
		names[id] = nil
	}
	for id, mb := range doc.Members {
		names[id] = []string{mb.Name}
	}
	if d == nil {
		msg += ", and no directory is synced (tafereel directory sync makes one)"
	} else {
		at := d.SyncedAt
		if at == 0 {
			at = d.At
		}
		msg += fmt.Sprintf(", nor in its directory, synced %s ago by %s (tafereel directory sync refreshes it)", Age(now-at), d.By)
		for _, en := range d.Entries {
			names[en.ID] = []string{en.Name, en.LinearName}
		}
	}
	if near := NearestIDs(m, sortedIDs(names), names, 3); len(near) > 0 {
		msg += "; nearest: " + strings.Join(near, ", ")
	}
	return msg
}

// Age is a span of seconds as its largest whole unit: 40s, 5m, 3h, 2d.
func Age(s int64) string {
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", max(s, 0))
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	case s < 86400:
		return fmt.Sprintf("%dh", s/3600)
	}
	return fmt.Sprintf("%dd", s/86400)
}

// CheckReply refuses a reply to a comment t does not have.
func CheckReply(t *Task, replyTo string) error {
	if replyTo == "" {
		return nil
	}
	for _, c := range t.Comments {
		if c.ID == replyTo {
			return nil
		}
	}
	return fmt.Errorf("reply_to names no comment on %s: %s", t.ID, replyTo)
}

// applyComment folds a comment into t, or says why it cannot.
func applyComment(t *Task, e Recorded) string {
	if err := CheckReply(t, e.ReplyTo); err != nil {
		return err.Error()
	}
	t.Comments = append(t.Comments, Comment{ID: e.ID, By: e.Agent, At: e.At, Text: e.Text, Mentions: e.Mentions, ReplyTo: e.ReplyTo})
	return ""
}
