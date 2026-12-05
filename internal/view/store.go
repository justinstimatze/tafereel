package view

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Store keeps one agent's local read state under <git-dir>/tafereel/agents/<agent>/:
// the tip vector its last pulse saw, and a cursor per task it has read. It is
// that agent's alone and never shared, so it lives in a file. Making it a ref
// would add the shared mutable state tafereel forbids.
type Store struct{ dir string }

var agentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,127}$`)

// OpenStore names the agent's directory; nothing is created until a write.
func OpenStore(gitDir, agent string) (Store, error) {
	if !agentRe.MatchString(agent) {
		return Store{}, fmt.Errorf("agent id %q cannot name a state directory", agent)
	}
	return Store{dir: filepath.Join(gitDir, "tafereel", "agents", agent)}, nil
}

// Tips returns the vector the last pulse saw, or nil if there was none.
func (s Store) Tips() (map[string]string, error) { return s.readTips("tips") }

func (s Store) SaveTips(tips map[string]string) error { return s.saveTips("tips", tips) }

// LastLook is when this reader last read a person's pulse, 0 before the
// first.
func (s Store) LastLook() (int64, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, "look"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}

// SaveLastLook records when a person's pulse was read.
func (s Store) SaveLastLook(at int64) error {
	return s.write("look", []byte(strconv.FormatInt(at, 10)+"\n"))
}

// ClaimTips are the claim refs the last tangle check saw. They are kept
// apart from Tips because the hook, which reads no lease, moves Tips: a
// tangle must not be lost to a pulse that could not look for it.
func (s Store) ClaimTips() (map[string]string, error) { return s.readTips("claims") }

func (s Store) SaveClaimTips(tips map[string]string) error { return s.saveTips("claims", tips) }

func (s Store) readTips(name string) (map[string]string, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tips := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if ref, oid, ok := strings.Cut(line, " "); ok {
			tips[ref] = oid
		}
	}
	return tips, nil
}

func (s Store) saveTips(name string, tips map[string]string) error {
	lines := make([]string, 0, len(tips))
	for ref, oid := range tips {
		lines = append(lines, ref+" "+oid)
	}
	sort.Strings(lines)
	return s.write(name, []byte(strings.Join(lines, "\n")+"\n"))
}

// Cursor returns what this agent last read of a task, or nil.
func (s Store) Cursor(task string) (*Cursor, error) {
	raw, err := os.ReadFile(filepath.Join(s.dir, "seen", task+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Cursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("cursor for %s: %w", task, err)
	}
	return &c, nil
}

func (s Store) SaveCursor(task string, c Cursor) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.write(filepath.Join("seen", task+".json"), b)
}

// write replaces a file whole, so a reader never sees half of one.
func (s Store) write(rel string, b []byte) error {
	path := filepath.Join(s.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
