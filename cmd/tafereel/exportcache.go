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
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// exportCache keeps an export's output in the clone, for export -cache: views
// polling one clone with the same flags share one fold for each change of the
// workspace's refs. An entry counts while the refs it was made from stand,
// for at most the caller's window, which bounds how long a lease that lapsed
// with no write still shows as held. The key covers the arguments, the
// TAFEREEL_ settings and the binary, so another build or another filter never
// reads it.
type exportCache struct{ path, tip string }

func openExportCache(r kernel.Repo, args []string) (exportCache, error) {
	dir, err := r.GitDir()
	if err != nil {
		return exportCache{}, err
	}
	_, tip, err := r.Tips("refs/tafereel/")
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
	return exportCache{path: filepath.Join(dir, "tafereel", "export-cache", name), tip: tip}, nil
}

// get is the cached output if it was made from these refs within window.
func (c exportCache) get(window time.Duration, now time.Time) ([]byte, bool) {
	b, err := os.ReadFile(c.path)
	if err != nil {
		return nil, false
	}
	head, body, ok := bytes.Cut(b, []byte("\n"))
	if !ok {
		return nil, false
	}
	tip, at, ok := strings.Cut(string(head), " ")
	made, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || tip != c.tip || now.Sub(time.Unix(made, 0)) > window || made > now.Unix() {
		return nil, false
	}
	return body, true
}

// put saves out as made from c's refs at now, replacing the entry whole.
func (c exportCache) put(out []byte, now time.Time) {
	if os.MkdirAll(filepath.Dir(c.path), 0o755) != nil {
		return
	}
	tmp := fmt.Sprintf("%s.%d", c.path, os.Getpid())
	data := append([]byte(fmt.Sprintf("%s %d\n", c.tip, now.Unix())), out...)
	if os.WriteFile(tmp, data, 0o644) != nil {
		os.Remove(tmp)
		return
	}
	if os.Rename(tmp, c.path) != nil {
		os.Remove(tmp)
	}
}
