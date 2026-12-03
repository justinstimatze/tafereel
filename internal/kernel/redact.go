package kernel

import (
	"fmt"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"os"
	"path/filepath"
	"strings"
)

// KindRedact records that an event's free text was deleted: who did it and
// when. The deletion itself is the text store rewrite in Redact; this event
// is what the fold shows for it. Only a person's own agent may write one.
const KindRedact = "redact"

// Redaction is one redact event as the fold shows it.
type Redaction struct {
	Event string `json:"event"` // the event whose text was deleted
	By    string `json:"by"`
	At    int64  `json:"at"`
}

// Redact deletes target's free text: it rewrites the text store of target's
// writer without those blobs, records a redact event in s's lane, and moves
// both refs in one transaction, which a remote takes as one atomic push.
// Lane commits are untouched, so target keeps its id and signature and
// everything that names it still finds it. It then prunes this clone, so
// the blobs are gone from its disk too. A clone elsewhere drops them when
// it syncs; a host may keep them reachable by id until it collects them.
func (r Repo) Redact(s Signer, epoch int, target Recorded, clock int64) (string, error) {
	if len(target.Texts) == 0 {
		return "", fmt.Errorf("redact: %s keeps its text inline, written before texts could be redacted; it cannot be redacted without rewriting its lane", target.ID)
	}
	drop := map[string]bool{}
	for _, h := range target.Texts {
		drop[h] = true
	}
	ref := TextRef(target.Agent)
	tip, old, err := r.rewriteTexts(ref, drop)
	if err != nil {
		return "", err
	}
	if old == "" {
		return "", fmt.Errorf("redact: %s has no text store", target.Agent)
	}
	e := Event{V: 1, Kind: KindRedact, Task: target.Task, Redacts: target.ID}
	oid, lines, err := r.laneEvent(s, epoch, e, clock)
	if err != nil {
		return "", err
	}
	if tip == "" {
		lines = append(lines, "delete "+ref+" "+old)
	} else {
		lines = append(lines, "update "+ref+" "+tip+" "+old)
	}
	if _, err := r.git(strings.Join(lines, "\n")+"\n", "update-ref", "--stdin"); err != nil {
		return "", fmt.Errorf("redact: a lane or %s moved while redacting: %w", ref, err)
	}
	if !r.LocalOnly() {
		remoteOld := r.resolve(r.mirrorOf(ref))
		push := []string{"update " + ref + " " + tip + " " + remoteOld}
		if tip == "" {
			push = []string{"delete " + ref + " " + remoteOld}
		}
		if remoteOld == "" {
			push = nil // never pushed: the next flush carries the new store
		}
		if len(push) > 0 {
			// The redact event goes in the same atomic push, so the remote
			// never shows the text gone without saying who removed it.
			pending, err := r.pendingLanes()
			if err != nil {
				return oid, err
			}
			if err := r.pushTransact(append(pending, push...)); err != nil {
				return oid, fmt.Errorf("redact: redacted here, but the remote still holds the text: %w", err)
			}
		}
	}
	return oid, r.prune(false)
}

// prune drops every object no ref reaches, now, so deleted text leaves this
// clone's disk. Other clones' copies and a host's are outside its reach.
// Only tafereel's own reflogs are expired, never a person's branch history.
// onSync is a prune a fetched rewrite asked for, not this person's own
// redact: it runs only in a bare repository, so a sync never collects
// garbage in someone's working checkout, whose dangling objects (a dropped
// stash, a reset commit) may be all that is left of their work there. Such
// a checkout keeps the redacted text until git's own collection.
func (r Repo) prune(onSync bool) error {
	if onSync {
		if bare, err := r.git("", "rev-parse", "--is-bare-repository"); err != nil || strings.TrimSpace(bare) != "true" {
			return err
		}
	}
	refs, err := r.git("", "for-each-ref", "--format=%(refname)", "refs/tafereel/")
	if err != nil {
		return err
	}
	gitDir, err := r.git("", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	var names []string // tafereel refs that keep a reflog, which git keeps only if configured to
	for _, ref := range strings.Fields(refs) {
		if _, err := os.Stat(filepath.Join(strings.TrimSpace(gitDir), "logs", ref)); err == nil {
			names = append(names, ref)
		}
	}
	if len(names) > 0 {
		if _, err := r.git("", append([]string{"reflog", "expire", "--expire=now", "--expire-unreachable=now"}, names...)...); err != nil {
			return err
		}
	}
	_, err = r.git("", "gc", "--quiet", "--prune=now")
	return err
}

// redactedEvents is every event an authorized redact names on its own task.
// The fold shows their text as RedactedText even where a copy of it is still
// on this clone's disk, so a redaction reads the same everywhere at once.
func redactedEvents(evs []Recorded, taskOf map[string]string, auth Auth) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		if e.Kind != KindRedact || taskOf[e.Redacts] != e.Task {
			continue
		}
		if auth != nil && !canAny(auth, e.Agent, RolesFor[KindRedact], e.At) {
			continue
		}
		out[e.Redacts] = true
	}
	return out
}

// redacted is e with every free text it holds read as RedactedText.
func (e Event) redacted() Event {
	if e.Text != "" {
		e.Text = RedactedText
	}
	if len(e.Sections) > 0 {
		secs := make(map[string]string, len(e.Sections))
		for n, v := range e.Sections {
			if v != "" {
				v = RedactedText
			}
			secs[n] = v
		}
		e.Sections = secs
	}
	return e
}

// EventByID reads one lane event by its id, checked as a read would check
// it: signed by its lane owner's key, with its texts filled in from the
// owner's text store.
func (r Repo) EventByID(id string, keys Auth) (Recorded, error) {
	if !oidRe.MatchString(id) {
		return Recorded{}, fmt.Errorf("no event %q: an event is named by its id", id)
	}
	objs, err := r.readObjects([]string{id, id + ":event.json"})
	if err != nil {
		return Recorded{}, err
	}
	if len(objs) != 2 || objs[0].typ != "commit" {
		return Recorded{}, fmt.Errorf("no event %s in this workspace", id)
	}
	_, _, committer, _ := sshsig.SplitCommit(objs[0].body)
	agent, _ := parseIdent(committer)
	rec, reason := checkCommit(agent, objs[0], objs[1], keys, r.verified())
	if reason != "" {
		return Recorded{}, fmt.Errorf("event %s: %s", id, reason)
	}
	if len(rec.Texts) > 0 {
		texts, err := r.readTexts(TextRef(agent))
		if err != nil && r.resolve(TextRef(agent)) != "" {
			return Recorded{}, err
		}
		rec.Event = inflate(rec.Event, texts)
	}
	return rec, nil
}
