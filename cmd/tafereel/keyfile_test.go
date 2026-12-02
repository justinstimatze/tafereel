package main

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"
)

// A key file is made new, owner-only: keygen never replaces a key that
// exists and never writes through a symlink planted at the path, and an
// enroll secret replaces its file but not the target of a link there.
func TestKeygenNeverReplacesAKeyOrWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(nil)

	key := filepath.Join(dir, "a.key")
	if err := writeKey(key, priv); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(key); fi.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v, want 0600", fi.Mode().Perm())
	}
	before, _ := os.ReadFile(key)
	_, other, _ := ed25519.GenerateKey(nil)
	if err := writeKey(key, other); err == nil {
		t.Fatal("writeKey replaced an existing key")
	}
	if after, _ := os.ReadFile(key); string(after) != string(before) {
		t.Fatal("the existing key changed")
	}

	victim := filepath.Join(dir, "victim")
	os.WriteFile(victim, []byte("keep"), 0o644)
	link := filepath.Join(dir, "link.key")
	os.Symlink(victim, link)
	if err := writeKey(link, priv); err == nil {
		t.Fatal("writeKey wrote through a symlink")
	}
	if err := writeSecretFile(link, "TAFEREEL_SECRET=x\n"); err == nil {
		t.Fatal("writeSecretFile wrote through a symlink")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatalf("the link's target changed: %q", b)
	}

	out := filepath.Join(dir, "secret.env")
	os.WriteFile(out, []byte("old"), 0o644)
	if err := writeSecretFile(out, "new\n"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret mode %v, want 0600", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(out); string(b) != "new\n" {
		t.Fatalf("secret = %q", b)
	}
}
