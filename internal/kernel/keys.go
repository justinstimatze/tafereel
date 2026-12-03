package kernel

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// KeyPrefix holds one ref per short task name (refs/tafereel/ids/ACME-4132),
// pointing at a blob holding the task id. Creating it is a ref transaction
// conditioned on its absence, so two filers never get the same name, and
// reading it finds the task without folding the workspace.
const KeyPrefix = "refs/tafereel/ids/"

// ValidKey reports whether k is a short task name such as ACME-4132.
func ValidKey(k string) bool { return keyRe.MatchString(k) }

// ValidKeyPrefix reports whether p can start a short name, such as ACME.
func ValidKeyPrefix(p string) bool { return prefixRe.MatchString(p) }

// KeyTask is the task a short name was reserved for, or "" if none was.
func (r Repo) KeyTask(key string) string {
	if !keyRe.MatchString(key) {
		return ""
	}
	out, err := r.git("", "cat-file", "blob", KeyPrefix+key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// TakeKey reserves the next free name under prefix for task: one past the
// highest number taken, tried again higher if another filer got there first.
func (r Repo) TakeKey(prefix, task string) (string, error) {
	if !prefixRe.MatchString(prefix) {
		return "", fmt.Errorf("key prefix %q invalid: capitals and digits, starting with a capital", prefix)
	}
	blob, err := r.git(task+"\n", "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	blob = strings.TrimSpace(blob)
	n, err := r.highestKey(prefix)
	if err != nil {
		return "", err
	}
	var last error
	for try := 1; try <= 20; try++ {
		key := prefix + "-" + strconv.Itoa(n+try)
		if last = r.transact("create " + KeyPrefix + key + " " + blob); last == nil {
			return key, nil
		}
		if r.resolve(KeyPrefix+key) == "" {
			return "", last // failed for another reason than the name being taken
		}
	}
	return "", fmt.Errorf("no free %s name after 20 tries: %w", prefix, last)
}

// highestKey is the highest number taken under prefix, 0 if none.
func (r Repo) highestKey(prefix string) (int, error) {
	out, err := r.git("", "for-each-ref", "--format=%(refname)", KeyPrefix+prefix+"-*")
	if err != nil {
		return 0, err
	}
	high := 0
	for _, ref := range strings.Fields(out) {
		if n, err := strconv.Atoi(strings.TrimPrefix(ref, KeyPrefix+prefix+"-")); err == nil && n > high {
			high = n
		}
	}
	return high, nil
}

// ReserveKeys reserves each given name for its task in one transaction, as
// an import does with names it brings along. A name already reserved for the
// same task is left alone; one reserved for another task refuses them all.
func (r Repo) ReserveKeys(keys map[string]string) error {
	names := make([]string, 0, len(keys))
	for k, task := range keys {
		if !keyRe.MatchString(k) {
			return fmt.Errorf("key %q invalid", k)
		}
		if !idRe.MatchString(task) {
			return fmt.Errorf("task id %q invalid", task)
		}
		names = append(names, k)
	}
	sort.Strings(names)
	held, err := r.git("", "for-each-ref", "--format=%(refname)", KeyPrefix)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, ref := range strings.Fields(held) {
		have[strings.TrimPrefix(ref, KeyPrefix)] = true
	}
	var p pack
	var lines []string
	for _, k := range names {
		if have[k] {
			if got := r.KeyTask(k); got != keys[k] {
				return fmt.Errorf("key %s already names %s", k, got)
			}
			continue
		}
		lines = append(lines, "create "+KeyPrefix+k+" "+p.add(objBlob, []byte(keys[k]+"\n")))
	}
	if len(lines) == 0 {
		return nil
	}
	if _, err := r.git(string(p.bytes()), "index-pack", "--stdin"); err != nil {
		return err
	}
	if err := r.transact(lines...); err != nil {
		return err
	}
	if len(lines) >= packKeysAt {
		// An import names thousands of tasks at once. As loose files, every
		// for-each-ref (the hook's, on each prompt) opens each one; packed,
		// it reads one file.
		_, err := r.git("", "pack-refs", "--include", KeyPrefix+"*")
		return err
	}
	return nil
}

// packKeysAt is how many new names in one reservation get them packed.
const packKeysAt = 64
