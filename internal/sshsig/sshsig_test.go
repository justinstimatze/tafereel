package sshsig

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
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

// A signature has one encoding that verifies. Re-armored copies of a valid
// signature (other line breaks, a blank line, CRLF, bytes after the armor)
// and re-encoded blobs (a reserved field filled in, bytes after the
// signature) carry the same ed25519 signature but are refused, so a signed
// commit cannot be given a second id by someone without the key.
func TestAReArmoredOrReEncodedCopyOfASignatureIsRefused(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	msg := []byte("tree abc\n\nan event\n")
	sig := Sign(priv, "git", msg)
	for _, ok := range []string{sig, strings.TrimSuffix(sig, "\n")} {
		if _, err := Verify(ok, "git", msg); err != nil {
			t.Fatalf("canonical form refused: %v", err)
		}
	}
	lines := strings.Split(strings.TrimSuffix(sig, "\n"), "\n")
	body := strings.Join(lines[1:len(lines)-1], "")
	raw, _ := base64.StdEncoding.DecodeString(body)
	rewrap := func(enc string, width int) string {
		var b strings.Builder
		b.WriteString(armorBegin + "\n")
		for len(enc) > width {
			b.WriteString(enc[:width] + "\n")
			enc = enc[width:]
		}
		return b.String() + enc + "\n" + armorEnd + "\n"
	}
	// reencode rebuilds the blob with reserved and the signature blob's tail.
	reencode := func(reserved, sigTail []byte) string {
		r := bytes.NewReader(raw[len(magic)+4:])
		key, _ := getString(r)
		ns, _ := getString(r)
		_, _ = getString(r)
		alg, _ := getString(r)
		sb, _ := getString(r)
		var b bytes.Buffer
		b.WriteString(magic)
		_ = binary.Write(&b, binary.BigEndian, uint32(1))
		putString(&b, key)
		putString(&b, ns)
		putString(&b, reserved)
		putString(&b, alg)
		putString(&b, append(append([]byte{}, sb...), sigTail...))
		return armor(b.Bytes())
	}
	if reencode(nil, nil) != sig {
		t.Fatal("the test's re-encoding does not round-trip")
	}
	variants := map[string]string{
		"a blank line in the body":   strings.Replace(sig, "\n", "\n\n", 2),
		"lines of 64":                rewrap(base64.StdEncoding.EncodeToString(raw), 64),
		"CRLF line ends":             strings.ReplaceAll(sig, "\n", "\r\n"),
		"a trailing space":           strings.TrimSuffix(sig, "\n") + " \n",
		"bytes after the armor":      sig + "x",
		"a second final newline":     sig + "\n",
		"leading whitespace":         " " + sig,
		"a filled reserved field":    reencode([]byte("x"), nil),
		"bytes after the signature":  reencode(nil, []byte{0}),
		"base64 with no padding cut": strings.Replace(sig, "=\n", "\n", 1),
	}
	for name, v := range variants {
		if v == sig {
			t.Fatalf("%s: variant is the original", name)
		}
		if _, err := Verify(v, "git", msg); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
}

// What ssh-keygen signs, this package verifies: the canonical form is
// OpenSSH's own.
func TestWeAcceptOpenSSHsSignature(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not installed")
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "k")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("keygen: %v %s", err, out)
	}
	msg := []byte("tree abc\n\nan event\n")
	cmd := exec.Command("ssh-keygen", "-Y", "sign", "-f", key, "-n", "git")
	cmd.Stdin = bytes.NewReader(msg)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := Verify(string(out), "git", msg); err != nil {
		t.Fatalf("ssh-keygen's signature refused: %v\n%s", err, out)
	}
}
