package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"github.com/justinstimatze/tafereel/internal/view"
)

// initWorkspace makes a working local workspace in dir in one step: the
// repository (dir/tasks.git), the person's key and the roots file that pins
// it, one agent's key with its grant, and a first task ready for that agent.
// It returns the agent's key path. It refuses a dir that already holds a
// workspace, so it never replaces a key.
func initWorkspace(dir, person, agent string, roles []string, now time.Time) (string, error) {
	ws := filepath.Join(dir, "tasks.git")
	if _, err := os.Stat(ws); err == nil {
		return "", fmt.Errorf("%s already exists", ws)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name, _, _ := strings.Cut(agent, "@")
	personKey, agentKey := filepath.Join(dir, person+".key"), filepath.Join(dir, name+".key")
	keys := map[string]ed25519.PrivateKey{}
	for id, path := range map[string]string{person: personKey, agent: agentKey} {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		if err := writeKey(path, priv); err != nil {
			return "", err
		}
		keys[id] = priv
	}
	pub := func(id string) string { return sshsig.AuthorizedKey(keys[id].Public().(ed25519.PublicKey)) }
	if err := os.WriteFile(filepath.Join(dir, "roots"), []byte(person+" "+pub(person)+"\n"), 0o644); err != nil {
		return "", err
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git init: %v %s", err, out)
	}
	r := kernel.OpenRepo(ws)
	p, a := kernel.Signer{Agent: person, Key: keys[person]}, kernel.Signer{Agent: agent, Key: keys[agent]}
	roots := []ed25519.PublicKey{keys[person].Public().(ed25519.PublicKey)}
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{person: pub(person)},
		Agents: map[string]kernel.Delegation{agent: {Key: pub(agent), Roles: roles}}}
	if _, err := r.WritePolicy(p, doc, roots, now.Unix()); err != nil {
		return "", err
	}
	if _, err := r.WriteReadme(p, view.WorkspaceReadme(r.RemoteURL(), person+" "+pub(person)+"\n", version()), true, now.Unix()); err != nil {
		return "", err
	}
	pol, err := r.LoadPolicy(roots)
	if err != nil {
		return "", err
	}
	if _, err := r.Append(a, 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: "first-task", Sections: map[string]string{
		"spec": "Walk the loop once on a task that needs no code: read this brief, record evidence of what you read, " +
			"tick the line below with a fact: citation, and verify the task.",
		"done-when": "- [ ] the brief was read and evidence recorded",
	}}, now.Unix()); err != nil {
		return "", err
	}
	if err := r.MakeReady(pol, a, "first-task", "", 5, now.Unix()); err != nil {
		return "", err
	}
	return agentKey, nil
}

// shellWord quotes s for a POSIX shell when it needs it.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./@:=+,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
