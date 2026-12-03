package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A personal agent's key is made on first run, private to the person, and
// never replaced once it exists: a second run keeps the agent's identity.
func TestEnsureKeyMakesAPrivateKeyOnceAndNeverReplacesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys", "desk.key")
	ensureKey("desk@you", path)
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v, want 0600", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(path)); fi.Mode().Perm() != 0o700 {
		t.Fatalf("key dir mode %v, want 0700", fi.Mode().Perm())
	}
	if _, err := keySeed(path); err != nil {
		t.Fatalf("made key does not load: %v", err)
	}
	ensureKey("desk@you", path)
	if again, _ := os.ReadFile(path); !bytes.Equal(first, again) {
		t.Fatal("a second run replaced the key")
	}
}
