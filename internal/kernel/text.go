package kernel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"regexp"
	"sort"
	"strings"
)

// An event's free text (its text and its sections) is kept apart from the
// signed event so it can be deleted without touching what was signed. The
// event carries, in Texts, the sha256 of each text's blob; the blobs live in
// the writer's text store, refs/tafereel/lanes/<agent>/text, a chain of
// plain, unsigned commits whose trees hold them. A blob is a random salt
// line and then the text, so a short text cannot be found from its hash.
// The lane commit's signature covers the hashes, so a blob that does not
// match is never read as the event's text. Redacting rewrites the text
// store without the blobs and leaves every lane commit, and so every event
// id and signature, as it was.

// TextName is the last path element of an agent's text store ref.
const TextName = "text"

// TextRef is the agent's text store.
func TextRef(agent string) string { return LanePrefix + agent + "/" + TextName }

// isTextRef reports whether a ref under LanePrefix is a text store.
func isTextRef(ref string) bool {
	return strings.HasPrefix(ref, LanePrefix) && strings.HasSuffix(ref, "/"+TextName)
}

// RedactedText stands in for a text whose blob is gone.
const RedactedText = "[redacted]"

var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// textKey names where a text sits in an event: "text", or "sections.<name>".
func textKey(section string) string {
	if section == "" {
		return "text"
	}
	return "sections." + section
}

type textBlob struct {
	hash string
	body []byte
}

// saltKey is the key a writer salts its text blobs with, derived from its
// signing key with HKDF so the two uses never share a key. A salt is
// HMAC-SHA256 under it of where the text sits (the lane tip it follows, the
// clock, the task, its place in the event) and the text, so the same event
// written the same way gets the same blob (a batch writes what one write at
// a time would) while nobody without the key can test a guess against a
// hash that outlives the text.
func saltKey(key ed25519.PrivateKey) []byte {
	k, err := hkdf.Key(sha256.New, key.Seed(), nil, "tafereel text salt v1", 32)
	if err != nil {
		panic(err) // only for a length HKDF cannot give
	}
	return k
}

func newTextBlob(key []byte, where, text string) textBlob {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(where))
	m.Write([]byte{0})
	m.Write([]byte(text))
	body := []byte(hex.EncodeToString(m.Sum(nil)[:16]) + "\n" + text)
	h := sha256.Sum256(body)
	return textBlob{hash: hex.EncodeToString(h[:]), body: body}
}

// blobText is the text a blob holds and the hash it answers to, or ok false
// if it is not a text blob.
func blobText(body []byte) (hash, text string, ok bool) {
	salt, rest, found := bytes.Cut(body, []byte("\n"))
	if !found || len(salt) != 32 {
		return "", "", false
	}
	h := sha256.Sum256(body)
	return hex.EncodeToString(h[:]), string(rest), true
}

// externalize moves e's free text into blobs salted under key and leaves
// their hashes in e.Texts; where names the event's place (see saltKey). An
// event that already carries texts is left alone.
func externalize(e Event, key []byte, where string) (Event, []textBlob) {
	if len(e.Texts) > 0 {
		return e, nil
	}
	var blobs []textBlob
	texts := map[string]string{}
	if e.Text != "" {
		b := newTextBlob(key, where+"\x00text", e.Text)
		blobs, texts["text"] = append(blobs, b), b.hash
		e.Text = ""
	}
	if len(e.Sections) > 0 {
		names := make([]string, 0, len(e.Sections))
		for n := range e.Sections {
			names = append(names, n)
		}
		sort.Strings(names)
		secs := make(map[string]string, len(e.Sections))
		for _, n := range names {
			secs[n] = ""
			if v := e.Sections[n]; v != "" {
				b := newTextBlob(key, where+"\x00sections."+n, v)
				blobs, texts[textKey(n)] = append(blobs, b), b.hash
			}
		}
		e.Sections = secs
	}
	if len(texts) > 0 {
		e.Texts = texts
	}
	return e, blobs
}

// inflate puts back the texts e names, from store; one whose blob is gone
// reads as RedactedText.
func inflate(e Event, stores ...map[string]string) Event {
	if len(e.Texts) == 0 {
		return e
	}
	get := func(h string) string {
		for _, store := range stores {
			if t, ok := store[h]; ok {
				return t
			}
		}
		return RedactedText
	}
	if h, ok := e.Texts["text"]; ok {
		e.Text = get(h)
	}
	if len(e.Sections) > 0 {
		secs := make(map[string]string, len(e.Sections))
		for n, v := range e.Sections {
			if h, ok := e.Texts[textKey(n)]; ok {
				v = get(h)
			}
			secs[n] = v
		}
		e.Sections = secs
	}
	return e
}

// filled is e with a placeholder wherever it names a text by hash, so the
// checks that want a text find one.
func (e Event) filled() Event {
	if len(e.Texts) == 0 {
		return e
	}
	if _, ok := e.Texts["text"]; ok && e.Text == "" {
		e.Text = RedactedText
	}
	if len(e.Sections) > 0 {
		secs := make(map[string]string, len(e.Sections))
		for n, v := range e.Sections {
			if _, ok := e.Texts[textKey(n)]; ok && v == "" {
				v = RedactedText
			}
			secs[n] = v
		}
		e.Sections = secs
	}
	return e
}

// checkTexts refuses a texts map that names a place the event has no room
// for, holds a text in both places, or is not a sha256.
func (e Event) checkTexts() error {
	for k, h := range e.Texts {
		if !hashRe.MatchString(h) {
			return fmt.Errorf("event: texts[%s] is not a sha256", k)
		}
		switch {
		case k == "text":
			if e.Text != "" {
				return fmt.Errorf("event: text is both inline and stored")
			}
		case strings.HasPrefix(k, "sections."):
			v, ok := e.Sections[strings.TrimPrefix(k, "sections.")]
			if !ok {
				return fmt.Errorf("event: texts names %s, which the event lacks", k)
			}
			if v != "" {
				return fmt.Errorf("event: %s is both inline and stored", k)
			}
		default:
			return fmt.Errorf("event: texts names %q, not text or sections.<name>", k)
		}
	}
	return nil
}

// textCommit is a text store commit: a tree of blobs named by their sha256,
// on top of parent ("" for the first). It is unsigned; the lane commits
// that name the hashes are what is signed.
func textCommit(tree, parent string, clock int64) string {
	ident := fmt.Sprintf("tafereel <text@tafereel> %d +0000", clock)
	var b strings.Builder
	fmt.Fprintf(&b, "tree %s\n", tree)
	if parent != "" {
		fmt.Fprintf(&b, "parent %s\n", parent)
	}
	fmt.Fprintf(&b, "author %s\ncommitter %s\n\ntafereel text\n", ident, ident)
	return b.String()
}

// writeTexts adds blobs to agent's text store as one commit and returns
// the new tip and the one it was built on ("" if none). The ref is not
// moved; the caller moves it with the lane, in one transaction.
func (r Repo) writeTexts(agent string, blobs []textBlob, clock int64) (tip, old string, err error) {
	old = r.resolve(TextRef(agent))
	var tree strings.Builder
	for _, b := range blobs {
		oid, err := r.git(string(b.body), "hash-object", "-w", "--stdin")
		if err != nil {
			return "", "", err
		}
		fmt.Fprintf(&tree, "100644 blob %s\t%s\n", strings.TrimSpace(oid), b.hash)
	}
	t, err := r.git(tree.String(), "mktree")
	if err != nil {
		return "", "", err
	}
	tip, err = r.git(textCommit(strings.TrimSpace(t), old, clock), "hash-object", "-t", "commit", "-w", "--stdin")
	return strings.TrimSpace(tip), old, err
}

// treeEntry is one entry of a tree object.
type treeEntry struct{ mode, name, oid string }

// parseTree reads a raw tree object.
func parseTree(body []byte) ([]treeEntry, error) {
	var out []treeEntry
	for len(body) > 0 {
		sp := bytes.IndexByte(body, ' ')
		nul := bytes.IndexByte(body, 0)
		if sp < 0 || nul < sp || len(body) < nul+21 {
			return nil, fmt.Errorf("tree: malformed")
		}
		out = append(out, treeEntry{mode: string(body[:sp]), name: string(body[sp+1 : nul]), oid: hex.EncodeToString(body[nul+1 : nul+21])})
		body = body[nul+21:]
	}
	return out, nil
}

// readTexts reads the text blobs in the commits rng (a rev-list range) of
// a text store, keyed by the sha256 each actually has. A blob whose name
// and content disagree is keyed by its content, so it can only ever stand
// for the text it holds.
func (r Repo) readTexts(rng string) (map[string]string, error) {
	list, err := r.git("", "rev-list", rng)
	if err != nil {
		return nil, err
	}
	commits := strings.Fields(list)
	specs := make([]string, len(commits))
	for i, c := range commits {
		specs[i] = c + "^{tree}"
	}
	trees, err := r.readObjects(specs)
	if err != nil {
		return nil, err
	}
	var blobs []string
	for _, t := range trees {
		if t.typ != "tree" {
			continue
		}
		es, err := parseTree(t.body)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if hashRe.MatchString(e.name) {
				blobs = append(blobs, e.oid)
			}
		}
	}
	objs, err := r.readObjects(blobs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(objs))
	for _, o := range objs {
		if o.typ != "blob" {
			continue
		}
		if h, t, ok := blobText(o.body); ok {
			out[h] = t
		}
	}
	return out, nil
}

// rewriteTexts rebuilds the text store at ref without the named hashes,
// keeping every other blob and the order of commits. A commit left empty is
// dropped. It returns the new tip ("" if nothing is left) and the old one;
// the ref is not moved.
func (r Repo) rewriteTexts(ref string, drop map[string]bool) (tip, old string, err error) {
	old = r.resolve(ref)
	if old == "" {
		return "", "", nil
	}
	list, err := r.git("", "rev-list", "--reverse", old)
	if err != nil {
		return "", "", err
	}
	commits := strings.Fields(list)
	specs := make([]string, 0, 2*len(commits))
	for _, c := range commits {
		specs = append(specs, c, c+"^{tree}")
	}
	objs, err := r.readObjects(specs)
	if err != nil {
		return "", "", err
	}
	for i := 0; i < len(objs); i += 2 {
		_, _, committer, _ := sshsig.SplitCommit(objs[i].body)
		_, at := parseIdent(committer)
		es, err := parseTree(objs[i+1].body)
		if err != nil {
			return "", "", err
		}
		var tree strings.Builder
		for _, e := range es {
			if !drop[e.name] {
				fmt.Fprintf(&tree, "%s blob %s\t%s\n", e.mode, e.oid, e.name)
			}
		}
		if tree.Len() == 0 {
			continue
		}
		t, err := r.git(tree.String(), "mktree")
		if err != nil {
			return "", "", err
		}
		c, err := r.git(textCommit(strings.TrimSpace(t), tip, at), "hash-object", "-t", "commit", "-w", "--stdin")
		if err != nil {
			return "", "", err
		}
		tip = strings.TrimSpace(c)
	}
	return tip, old, nil
}

// replayTexts puts the text commits in from..to (this clone's, not yet on
// the remote) on top of onto, as new commits with the same trees. A
// redaction elsewhere rewrote the store under them; their blobs are the
// texts of events this clone wrote since, and must not be lost with it.
func (r Repo) replayTexts(from, to, onto string) (string, error) {
	rng := to
	if from != "" {
		rng = from + ".." + to
	}
	list, err := r.git("", "rev-list", "--reverse", rng)
	if err != nil {
		return "", err
	}
	tip := onto
	for _, c := range strings.Fields(list) {
		objs, err := r.readObjects([]string{c})
		if err != nil {
			return "", err
		}
		_, _, committer, _ := sshsig.SplitCommit(objs[0].body)
		_, at := parseIdent(committer)
		t, err := r.git("", "rev-parse", c+"^{tree}")
		if err != nil {
			return "", err
		}
		n, err := r.git(textCommit(strings.TrimSpace(t), tip, at), "hash-object", "-t", "commit", "-w", "--stdin")
		if err != nil {
			return "", err
		}
		tip = strings.TrimSpace(n)
	}
	return tip, nil
}
