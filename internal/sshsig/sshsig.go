// Package sshsig signs and verifies OpenSSH signatures (PROTOCOL.sshsig) for
// ed25519 keys in process, so checking a lane's events costs microseconds
// rather than one ssh-keygen process per commit. The output is the armored
// form git writes into a commit's gpgsig header, so `git verify-commit` with
// gpg.format=ssh accepts what this package signs.
package sshsig

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	magic      = "SSHSIG"
	keyType    = "ssh-ed25519"
	hashAlg    = "sha512"
	armorBegin = "-----BEGIN SSH SIGNATURE-----"
	armorEnd   = "-----END SSH SIGNATURE-----"
)

// PublicKeyBlob is the SSH wire encoding of an ed25519 public key.
func PublicKeyBlob(pub ed25519.PublicKey) []byte {
	var b bytes.Buffer
	putString(&b, []byte(keyType))
	putString(&b, pub)
	return b.Bytes()
}

// AuthorizedKey renders a public key as an authorized_keys / allowed-signers
// line body: "ssh-ed25519 AAAA...".
func AuthorizedKey(pub ed25519.PublicKey) string {
	return keyType + " " + base64.StdEncoding.EncodeToString(PublicKeyBlob(pub))
}

// ParseAuthorizedKey reads "ssh-ed25519 AAAA... [comment]".
func ParseAuthorizedKey(line string) (ed25519.PublicKey, error) {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != keyType {
		return nil, errors.New("sshsig: not an ssh-ed25519 key")
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return nil, fmt.Errorf("sshsig: key: %w", err)
	}
	return parseKeyBlob(blob)
}

func parseKeyBlob(blob []byte) (ed25519.PublicKey, error) {
	r := bytes.NewReader(blob)
	t, err := getString(r)
	if err != nil || string(t) != keyType {
		return nil, errors.New("sshsig: unsupported key type")
	}
	k, err := getString(r)
	if err != nil || len(k) != ed25519.PublicKeySize || r.Len() != 0 {
		return nil, errors.New("sshsig: malformed ed25519 key")
	}
	return ed25519.PublicKey(k), nil
}

func signedData(namespace string, message []byte) []byte {
	h := sha512.Sum512(message)
	var b bytes.Buffer
	b.WriteString(magic)
	putString(&b, []byte(namespace))
	putString(&b, nil) // reserved
	putString(&b, []byte(hashAlg))
	putString(&b, h[:])
	return b.Bytes()
}

// Sign returns the armored signature of message under namespace.
func Sign(priv ed25519.PrivateKey, namespace string, message []byte) string {
	sig := ed25519.Sign(priv, signedData(namespace, message))
	var s bytes.Buffer
	putString(&s, []byte(keyType))
	putString(&s, sig)

	var b bytes.Buffer
	b.WriteString(magic)
	_ = binary.Write(&b, binary.BigEndian, uint32(1))
	putString(&b, PublicKeyBlob(priv.Public().(ed25519.PublicKey)))
	putString(&b, []byte(namespace))
	putString(&b, nil)
	putString(&b, []byte(hashAlg))
	putString(&b, s.Bytes())
	return armor(b.Bytes())
}

// armor is the one armored form of a signature blob: OpenSSH's, base64 in
// lines of 70, ending in a newline.
func armor(raw []byte) string {
	enc := base64.StdEncoding.EncodeToString(raw)
	var out strings.Builder
	out.WriteString(armorBegin + "\n")
	for len(enc) > 70 {
		out.WriteString(enc[:70] + "\n")
		enc = enc[70:]
	}
	out.WriteString(enc + "\n" + armorEnd + "\n")
	return out.String()
}

// Verify checks an armored signature over message and returns the signing
// public key. The caller decides whether that key is allowed to sign.
//
// Only one encoding of a signature verifies: the armor exactly as Sign and
// ssh-keygen write it (the final newline optional), an empty reserved
// field and no bytes past the signature. A copy re-armored with other line
// breaks, blank lines or trailing bytes would otherwise verify too, and
// give a signed event a second commit id.
func Verify(armored, namespace string, message []byte) (ed25519.PublicKey, error) {
	a := strings.TrimSuffix(armored, "\n")
	if !strings.HasPrefix(a, armorBegin+"\n") || !strings.HasSuffix(a, "\n"+armorEnd) {
		return nil, errors.New("sshsig: not an armored SSH signature")
	}
	body := strings.ReplaceAll(a[len(armorBegin)+1:len(a)-len(armorEnd)-1], "\n", "")
	raw, err := base64.StdEncoding.Strict().DecodeString(body)
	if err != nil {
		return nil, fmt.Errorf("sshsig: %w", err)
	}
	if armor(raw) != a+"\n" {
		return nil, errors.New("sshsig: armor is not in its one canonical form")
	}
	r := bytes.NewReader(raw)
	m := make([]byte, len(magic))
	if _, err := r.Read(m); err != nil || string(m) != magic {
		return nil, errors.New("sshsig: bad magic")
	}
	var ver uint32
	if err := binary.Read(r, binary.BigEndian, &ver); err != nil || ver != 1 {
		return nil, errors.New("sshsig: unsupported version")
	}
	keyBlob, e1 := getString(r)
	ns, e2 := getString(r)
	reserved, e3 := getString(r)
	alg, e4 := getString(r)
	sigBlob, e5 := getString(r)
	if err := errors.Join(e1, e2, e3, e4, e5); err != nil || r.Len() != 0 {
		return nil, errors.New("sshsig: truncated signature")
	}
	if len(reserved) != 0 {
		return nil, errors.New("sshsig: reserved field not empty")
	}
	if string(ns) != namespace {
		return nil, fmt.Errorf("sshsig: namespace %q, want %q", ns, namespace)
	}
	if string(alg) != hashAlg {
		return nil, fmt.Errorf("sshsig: hash %q unsupported", alg)
	}
	pub, err := parseKeyBlob(keyBlob)
	if err != nil {
		return nil, err
	}
	sr := bytes.NewReader(sigBlob)
	st, e1 := getString(sr)
	sig, e2 := getString(sr)
	if e1 != nil || e2 != nil || string(st) != keyType || len(sig) != ed25519.SignatureSize || sr.Len() != 0 {
		return nil, errors.New("sshsig: malformed signature blob")
	}
	if !ed25519.Verify(pub, signedData(namespace, message), sig) {
		return nil, errors.New("sshsig: signature does not verify")
	}
	return pub, nil
}

func putString(b *bytes.Buffer, s []byte) {
	_ = binary.Write(b, binary.BigEndian, uint32(len(s)))
	b.Write(s)
}

func getString(r *bytes.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	if int(n) > r.Len() {
		return nil, errors.New("sshsig: length past end")
	}
	s := make([]byte, n)
	_, err := r.Read(s)
	return s, err
}

// SplitCommit separates a raw git commit into the bytes that were signed, the
// armored signature, and the committer line.
func SplitCommit(raw []byte) (payload []byte, sig, committer, parent string) {
	headers, msg, _ := bytes.Cut(raw, []byte("\n\n"))
	var keep, sigLines []string
	inSig := false
	for _, line := range strings.Split(string(headers), "\n") {
		switch {
		case strings.HasPrefix(line, "gpgsig "):
			inSig = true
			sigLines = append(sigLines, strings.TrimPrefix(line, "gpgsig "))
		case inSig && strings.HasPrefix(line, " "):
			sigLines = append(sigLines, line[1:])
		default:
			inSig = false
			keep = append(keep, line)
			if strings.HasPrefix(line, "committer ") {
				committer = strings.TrimPrefix(line, "committer ")
			}
			if strings.HasPrefix(line, "parent ") && parent == "" {
				parent = strings.TrimPrefix(line, "parent ")
			}
		}
	}
	payload = []byte(strings.Join(keep, "\n") + "\n\n" + string(msg))
	// A cached event keeps its parent id: a copy, so it does not keep the
	// whole commit header, signature and all, alive with it.
	return payload, strings.Join(sigLines, "\n"), committer, strings.Clone(parent)
}

// JoinCommit is SplitCommit's inverse: the commit whose signed bytes are
// payload, with sig in a gpgsig header after the last other header, where
// git and tafereel put it. A commit that is not exactly this is a
// re-encoding of one that is.
func JoinCommit(payload []byte, sig string) []byte {
	headers, msg, _ := bytes.Cut(payload, []byte("\n\n"))
	var b bytes.Buffer
	b.Write(headers)
	b.WriteString("\ngpgsig " + strings.ReplaceAll(strings.TrimSuffix(sig, "\n"), "\n", "\n ") + "\n\n")
	b.Write(msg)
	return b.Bytes()
}
