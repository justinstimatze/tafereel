package sshsig

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignVerifyRoundTrip(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sig := Sign(priv, "git", []byte("hello"))
	got, err := Verify(sig, "git", []byte("hello"))
	if err != nil || !got.Equal(pub) {
		t.Fatalf("verify: %v", err)
	}
	if _, err := Verify(sig, "git", []byte("hellO")); err == nil {
		t.Fatal("tampered message verified")
	}
	if _, err := Verify(sig, "file", []byte("hello")); err == nil {
		t.Fatal("wrong namespace verified")
	}
}

func TestAuthorizedKeyRoundTrip(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	got, err := ParseAuthorizedKey(AuthorizedKey(pub) + " agent@tafereel")
	if err != nil || !got.Equal(pub) {
		t.Fatalf("parse: %v", err)
	}
}

// TestOpenSSHAcceptsOurSignature proves the wire format against the reference
// implementation: ssh-keygen -Y verify must accept a signature made here.
func TestOpenSSHAcceptsOurSignature(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	dir := t.TempDir()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	msg := []byte("tree abc\n\nan event\n")
	sigPath := filepath.Join(dir, "msg.sig")
	allowed := filepath.Join(dir, "allowed")
	os.WriteFile(sigPath, []byte(Sign(priv, "git", msg)), 0o600)
	os.WriteFile(allowed, []byte("a@tafereel "+AuthorizedKey(pub)+"\n"), 0o600)
	cmd := exec.Command("ssh-keygen", "-Y", "verify", "-f", allowed, "-I", "a@tafereel", "-n", "git", "-s", sigPath)
	cmd.Stdin = strings.NewReader(string(msg))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen rejected our signature: %v\n%s", err, out)
	}
}

func BenchmarkVerify(b *testing.B) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	msg := []byte(strings.Repeat("x", 600))
	sig := Sign(priv, "git", msg)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Verify(sig, "git", msg); err != nil {
			b.Fatal(err)
		}
	}
}
