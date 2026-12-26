package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// exportCache keeps an export's output in the clone, for export -cache: views
// polling one clone with the same flags share one fold per window, whoever
// writes meanwhile. An entry counts for the caller's window and no longer, so
// the window is how far behind a view may be. It does not end when the
// workspace's refs move: where several agents write, they move faster than
// views poll, and nearly every poll would fold. The key covers the arguments,
// the TAFEREEL_ settings and the binary, so another build or another filter
// never reads it.
type exportCache struct{ path string }

func openExportCache(r kernel.Repo, args []string) (exportCache, error) {
	dir, err := r.GitDir()
	if err != nil {
		return exportCache{}, err
	}
	h := sha256.New()
	for _, a := range args {
		fmt.Fprintf(h, "%q\n", a)
	}
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TAFEREEL_") {
			env = append(env, kv)
		}
	}
	sort.Strings(env)
	for _, kv := range env {
		fmt.Fprintf(h, "%q\n", kv)
	}
	if exe, err := os.Executable(); err == nil {
		if fi, err := os.Stat(exe); err == nil {
			fmt.Fprintf(h, "%d %d\n", fi.ModTime().UnixNano(), fi.Size())
		}
	}
	name := hex.EncodeToString(h.Sum(nil))[:32]
	return exportCache{path: filepath.Join(dir, "tafereel", "export-cache", name)}, nil
}

// lock waits until no other process is folding for this entry, so views that
// find it expired at the same moment fold once between them: read the entry
// again once it returns. The lock goes with the process that holds it.
func (c exportCache) lock() (unlock func()) {
	none := func() {}
	if os.MkdirAll(filepath.Dir(c.path), 0o755) != nil {
		return none
	}
	f, err := os.OpenFile(c.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return none
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		f.Close()
		return none
	}
	return func() { f.Close() }
}

// get is the cached output if its fold began within window.
func (c exportCache) get(window time.Duration, now time.Time) ([]byte, bool) {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return nil, false
	}
	head, body, ok := bytes.Cut(b, []byte("\n"))
	if !ok {
		return nil, false
	}
	made, err := strconv.ParseInt(string(head), 10, 64)
	if err != nil || now.Sub(time.Unix(made, 0)) > window || made > now.Unix() {
		return nil, false
	}
	return body, true
}

// put saves out, whose fold began at from, replacing the entry whole.
func (c exportCache) put(out []byte, from time.Time) {
	if os.MkdirAll(filepath.Dir(c.path), 0o755) != nil {
		return
	}
	tmp := fmt.Sprintf("%s.%d", c.path, os.Getpid())
	data := append([]byte(fmt.Sprintf("%d\n", from.Unix())), out...)
	if os.WriteFile(tmp, data, 0o644) != nil {
		os.Remove(tmp)
		return
	}
	if os.Rename(tmp, c.path) != nil {
		os.Remove(tmp)
	}
}
