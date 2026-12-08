package kernel

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// DirectoryRef holds the workspace directory: a chain of versions, each the
// whole list of people a comment may mention, synced from where they
// already are (a GitHub org, a Linear workspace). A version counts only when
// its signer holds RoleDirectory; the newest that counts is the directory.
// Being in it makes someone mentionable and assignable, never a signer,
// claimant or delegate: those stay the policy's.
const DirectoryRef = "refs/tafereel/directory"

// MaxDirectory is how many entries one version may hold.
const MaxDirectory = 5000

// DirectoryEntry is one person the directory names.
type DirectoryEntry struct {
	// ID is what a mention names: a GitHub login lowercased, or
	// "linear-<display name>" for someone only in Linear.
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	LinearID   string `json:"linear_id,omitempty"`
	LinearName string `json:"linear_name,omitempty"` // the Linear display name a pushed mention uses
	// Aliases are hashes (AliasOf) of other names for them, such as an
	// email, so the directory never holds an address.
	Aliases []string `json:"aliases,omitempty"`
}

// Directory is one version of the workspace directory.
type Directory struct {
	V        int              `json:"v"`
	SyncedAt int64            `json:"synced_at"`
	Entries  []DirectoryEntry `json:"entries"`
	// By and At are who signed this version and when; never written.
	By string `json:"-"`
	At int64  `json:"-"`
	// Unknown names the fields of this version a newer build wrote. The
	// version still counts with what this build knows of it.
	Unknown []string `json:"-"`
}

// Entry is the entry named id, if any.
func (d *Directory) Entry(id string) (DirectoryEntry, bool) {
	if d == nil {
		return DirectoryEntry{}, false
	}
	for _, e := range d.Entries {
		if e.ID == id {
			return e, true
		}
	}
	return DirectoryEntry{}, false
}

func (d Directory) validate() error {
	if d.V != 1 {
		return fmt.Errorf("directory: version %d, want 1", d.V)
	}
	if len(d.Entries) > MaxDirectory {
		return fmt.Errorf("directory: %d entries, at most %d", len(d.Entries), MaxDirectory)
	}
	seen := map[string]bool{}
	for _, e := range d.Entries {
		switch {
		case !personRe.MatchString(e.ID):
			return fmt.Errorf("directory: id %q is not 1 to 32 of a-z, 0-9 and -", e.ID)
		case seen[e.ID]:
			return fmt.Errorf("directory: %s is named twice", e.ID)
		}
		seen[e.ID] = true
		for _, s := range []string{e.Name, e.LinearName, e.LinearID} {
			if strings.TrimSpace(s) != s || len(s) > 64 || strings.ContainsAny(s, "\n\r") {
				return fmt.Errorf("directory: %s: a name or id is one trimmed line of at most 64 bytes", e.ID)
			}
		}
		for _, a := range e.Aliases {
			if !aliasRe.MatchString(a) {
				return fmt.Errorf("directory: %s: alias %q is not sha256:<64 hex>", e.ID, a)
			}
		}
	}
	return nil
}

// WriteDirectory appends a version of the directory, signed by an agent
// holding RoleDirectory, and returns its oid.
func (r Repo) WriteDirectory(s Signer, d Directory, a Auth, now int64) (string, error) {
	if now == 0 {
		now = time.Now().Unix()
	}
	d.V = 1
	sort.Slice(d.Entries, func(i, j int) bool { return d.Entries[i].ID < d.Entries[j].ID })
	if err := d.validate(); err != nil {
		return "", err
	}
	if k, ok := a.Key(s.Agent); !ok || !k.Equal(s.Key.Public()) || !a.Can(s.Agent, RoleDirectory, now) {
		return "", fmt.Errorf("directory: %s does not hold the %s role; a person grants it to the one agent that syncs the directory", s.Agent, RoleDirectory)
	}
	body, _ := json.Marshal(d)
	blob, err := r.git(string(body), "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	tree, err := r.git("100644 blob "+strings.TrimSpace(blob)+"\tdirectory.json\n", "mktree")
	if err != nil {
		return "", err
	}
	parent := r.resolve(DirectoryRef)
	oid, err := r.signedCommit(s, strings.TrimSpace(tree), parent, "tafereel directory\n", now)
	if err != nil {
		return "", err
	}
	old := parent
	if old == "" {
		old = zeroOID
	}
	if err := r.transact("update " + DirectoryRef + " " + oid + " " + old); err != nil {
		return "", fmt.Errorf("directory moved while writing: %w", err)
	}
	return oid, nil
}

// ReadDirectory is the newest version of the directory whose signer holds
// RoleDirectory under the current policy, or nil when none does.
func (r Repo) ReadDirectory(a Auth) (*Directory, error) {
	tip := r.resolve(DirectoryRef)
	if tip == "" {
		return nil, nil
	}
	list, err := r.git("", "rev-list", "--first-parent", tip)
	if err != nil {
		return nil, err
	}
	oids := strings.Fields(list)
	specs := make([]string, 0, 2*len(oids))
	for _, o := range oids {
		specs = append(specs, o, o+":directory.json")
	}
	objs, err := r.readObjects(specs)
	if err != nil {
		return nil, err
	}
	for i := 0; i+1 < len(objs); i += 2 {
		if d, ok := checkDirectory(objs[i], objs[i+1], a); ok {
			return &d, nil
		}
	}
	return nil, nil
}

func checkDirectory(c, blob object, a Auth) (Directory, bool) {
	payload, sig, committer, _ := sshsig.SplitCommit(c.body)
	signer, at := parseIdent(committer)
	key, err := sshsig.Verify(sig, "git", payload)
	if err != nil {
		return Directory{}, false
	}
	want, ok := a.Key(signer)
	if !ok || !want.Equal(key) || !a.Can(signer, RoleDirectory, at) {
		return Directory{}, false
	}
	var d Directory
	if json.Unmarshal(blob.body, &d) != nil || d.validate() != nil {
		return Directory{}, false
	}
	d.By, d.At = signer, at
	d.Unknown = unknownKeys(blob.body, directoryFields)
	return d, true
}

// directoryFields are the json names Directory knows.
var directoryFields = jsonFields(reflect.TypeFor[Directory]())

// NearestIDs is up to n of ids closest to want: those want is a prefix of,
// or within two edits of, ignoring case, nearest first, then by id. names
// gives other names to match for an id (a display name), shown after it.
func NearestIDs(want string, ids []string, names map[string][]string, n int) []string {
	want = strings.ToLower(want)
	type near struct {
		id   string
		dist int
	}
	var ns []near
	for _, id := range ids {
		best := -1
		for _, s := range append([]string{id}, names[id]...) {
			s = strings.ToLower(s)
			d := editDistance(want, s)
			if strings.HasPrefix(s, want) || strings.HasPrefix(want, s) && s != "" {
				d = min(d, 1)
			}
			if d <= 2 && (best < 0 || d < best) {
				best = d
			}
		}
		if best >= 0 {
			ns = append(ns, near{id, best})
		}
	}
	sort.Slice(ns, func(i, j int) bool {
		if ns[i].dist != ns[j].dist {
			return ns[i].dist < ns[j].dist
		}
		return ns[i].id < ns[j].id
	})
	var out []string
	for i := 0; i < len(ns) && i < n; i++ {
		s := ns[i].id
		if nm := names[ns[i].id]; len(nm) > 0 && nm[0] != "" {
			s += " (" + nm[0] + ")"
		}
		out = append(out, s)
	}
	return out
}

// editDistance is the Levenshtein distance between a and b, by rune.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
