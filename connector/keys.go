package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The connector writes for a person as connector@<person>, a personal agent
// whose key it makes on that person's first sign-in and keeps in its state
// directory, readable by the connector alone. The key signs nothing that
// counts until a person in the workspace grants it (tafereel grant -agent
// connector@<person> -agent-key <its key> -personal); retiring that grant
// ends its writes. No person's own key is ever on the connector's host
// (DESIGN.md "Signing through the connector").

// A person's coding sessions in the cloud sign as cloud@<person>, a task
// agent with a key of its own, so what a session did never reads as what
// the person said, and either grant is retired without the other.
const (
	chatAgent = "connector"
	workAgent = "cloud"
)

// safeName is what a workspace name or a person id must be to name a file.
var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// personKey is the connector's key for person's agent in workspace, made on
// first use. Two sign-ins racing to make it agree on whichever was written first.
func personKey(stateDir, workspace, agent, person string) (ed25519.PrivateKey, error) {
	if !safeName.MatchString(workspace) || !safeName.MatchString(person) {
		return nil, fmt.Errorf("no key for %q in %q: not a plain name", person, workspace)
	}
	dir := filepath.Join(stateDir, "keys", workspace)
	if agent != chatAgent { // the chat's keys came first and keep their place
		dir = filepath.Join(dir, agent)
	}
	path := filepath.Join(dir, person+".key")
	if k, err := readKey(path); err == nil {
		return k, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	// Written whole under a temporary name, then linked into place, so a
	// reader never sees half a key and a second writer never replaces one.
	f, err := os.CreateTemp(dir, ".key-*")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if err := os.Link(tmp, path); errors.Is(err, fs.ErrExist) {
		return readKey(path)
	} else if err != nil {
		return nil, err
	}
	return priv, nil
}

// readKey reads a key file in tafereel's encoding: the base64 seed.
func readKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s: not a tafereel key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
