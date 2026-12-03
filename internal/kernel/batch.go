package kernel

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AppendBatch writes events to s's lane in order. Each commit is the one
// Append would write with the same clock, and the whole batch costs three
// git processes (one pack, one ref update) against Append's five an event. The ref moves only if no one else moved it,
// so a batch lands whole or not at all. It is for bulk writers such as an
// importer; a repository not using SHA-1 object names gets one Append per
// event instead.
func (r Repo) AppendBatch(s Signer, epoch int, events []Event, clock int64) ([]string, error) {
	if len(events) == 0 {
		return nil, nil
	}
	if !idRe.MatchString(s.Agent) && !agentRe.MatchString(s.Agent) {
		return nil, fmt.Errorf("lane: agent id %q invalid", s.Agent)
	}
	for _, e := range events {
		if err := e.Validate(); err != nil {
			return nil, err
		}
	}
	if clock == 0 {
		clock = time.Now().Unix()
	}
	if f, err := r.git("", "rev-parse", "--show-object-format"); err != nil || strings.TrimSpace(f) != "sha1" {
		oids := make([]string, 0, len(events))
		for _, e := range events {
			oid, err := r.Append(s, epoch, e, clock)
			if err != nil {
				return oids, err
			}
			oids = append(oids, oid)
		}
		return oids, nil
	}
	ref := LaneRef(s.Agent, epoch)
	first := r.resolve(ref)
	clock = max(clock, r.commitTime(first))
	var p pack
	parent := first
	oids := make([]string, 0, len(events))
	key := saltKey(s.Key)
	texts := map[string]string{} // sha256 -> blob oid, for the text store's one commit
	for _, e := range events {
		if len(e.Texts) > 0 {
			return nil, fmt.Errorf("lane: texts are set by the writer, never passed in")
		}
		e, blobs := externalize(e, key, textPlace(ref, parent, clock, e))
		for _, b := range blobs {
			texts[b.hash] = p.add(objBlob, b.body)
		}
		blob := p.add(objBlob, e.canonical())
		raw, _ := hex.DecodeString(blob)
		tree := p.add(objTree, append([]byte("100644 event.json\x00"), raw...))
		parent = p.add(objCommit, []byte(laneCommit(s, tree, parent, e, clock)))
		oids = append(oids, parent)
	}
	lines := []string{"update " + ref + " " + parent + " " + orZero(first)}
	if len(texts) > 0 {
		names := make([]string, 0, len(texts))
		for h := range texts {
			names = append(names, h)
		}
		sort.Strings(names)
		var tree []byte
		for _, h := range names {
			raw, _ := hex.DecodeString(texts[h])
			tree = append(append(tree, "100644 "+h+"\x00"...), raw...)
		}
		old := r.resolve(TextRef(s.Agent))
		tip := p.add(objCommit, []byte(textCommit(p.add(objTree, tree), old, clock)))
		lines = append(lines, "update "+TextRef(s.Agent)+" "+tip+" "+orZero(old))
	}
	if _, err := r.git(string(p.bytes()), "index-pack", "--stdin"); err != nil {
		return nil, err
	}
	if _, err := r.git(strings.Join(lines, "\n")+"\n", "update-ref", "--stdin"); err != nil {
		return nil, fmt.Errorf("lane: %s moved while writing: %w", ref, err)
	}
	return oids, nil
}

// Pack object types (gitformat-pack).
const (
	objCommit = 1
	objTree   = 2
	objBlob   = 3
)

// pack builds a version 2 git pack of whole objects, no deltas. An object
// added twice is in it twice, which index-pack and fsck --strict accept.
type pack struct {
	body bytes.Buffer
	n    uint32
}

// add puts an object in the pack and returns its name: the SHA-1 of "<type> <size>\0" and the content.
func (p *pack) add(typ int, content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "%s %d\x00", [...]string{objCommit: "commit", objTree: "tree", objBlob: "blob"}[typ], len(content))
	h.Write(content)
	oid := hex.EncodeToString(h.Sum(nil))
	p.n++
	size := len(content)
	b := byte(typ<<4) | byte(size&0x0f)
	size >>= 4
	for size > 0 {
		p.body.WriteByte(b | 0x80)
		b = byte(size & 0x7f)
		size >>= 7
	}
	p.body.WriteByte(b)
	z := zlib.NewWriter(&p.body)
	z.Write(content)
	z.Close()
	return oid
}

// bytes is the whole pack: header, objects and the SHA-1 trailer.
func (p *pack) bytes() []byte {
	var out bytes.Buffer
	out.WriteString("PACK")
	binary.Write(&out, binary.BigEndian, uint32(2))
	binary.Write(&out, binary.BigEndian, p.n)
	out.Write(p.body.Bytes())
	sum := sha1.Sum(out.Bytes())
	out.Write(sum[:])
	return out.Bytes()
}

// Queued is every task with a ready ref, read in one process.
func (r Repo) Queued() (map[string]bool, error) {
	out, err := r.git("", "for-each-ref", "--format=%(refname)", ReadyPrefix)
	if err != nil {
		return nil, err
	}
	q := map[string]bool{}
	for _, l := range strings.Fields(out) {
		q[strings.TrimPrefix(l, ReadyPrefix)] = true
	}
	return q, nil
}

// QueuedBy maps each ready task to the agent whose marker made it ready.
func (r Repo) QueuedBy() (map[string]string, error) {
	out, err := r.git("", "for-each-ref", "--format=%(refname) %(authorname)", ReadyPrefix)
	if err != nil {
		return nil, err
	}
	q := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if ref, by, ok := strings.Cut(l, " "); ok {
			q[strings.TrimPrefix(ref, ReadyPrefix)] = by
		}
	}
	return q, nil
}
