package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// An agent's secret is everything a host needs to reach a workspace as that
// agent, in one value a CI secret store or an agent vault can hold: the
// workspace URL, the agent id, its private key and the person keys its
// delegation is checked against. A token for an HTTPS remote stays the
// host's own ($TAFEREEL_GITHUB_TOKEN).
type agentSecret struct {
	Clone string `json:"clone"`
	Agent string `json:"agent"`
	Key   string `json:"key"`   // base64 ed25519 seed, as in a key file
	Roots string `json:"roots"` // '<person> ssh-ed25519 ...' lines
}

const secretPrefix = "tafereel-secret-1:"

func (s agentSecret) encode() string {
	raw, _ := json.Marshal(s)
	return secretPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSecret(v string) (agentSecret, error) {
	var s agentSecret
	body, ok := strings.CutPrefix(strings.TrimSpace(v), secretPrefix)
	if !ok {
		return s, errors.New("TAFEREEL_SECRET does not start with " + secretPrefix + ": print a new one with tafereel enroll")
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil {
		return s, fmt.Errorf("TAFEREEL_SECRET is damaged (%v): copy it again whole", err)
	}
	var missing []string
	for name, v := range map[string]string{"workspace URL": s.Clone, "agent": s.Agent, "key": s.Key, "roots": s.Roots} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return s, fmt.Errorf("TAFEREEL_SECRET lacks its %s: print a new one with tafereel enroll", strings.Join(missing, ", "))
	}
	return s, nil
}

// workspaceConflict refuses $TAFEREEL_REPO and $TAFEREEL_CLONE both set
// with neither named on the command line: which workspace was meant is a
// guess, and a guess here writes to the wrong one.
func workspaceConflict(repoFlag, cloneFlag bool) error {
	if repoFlag || cloneFlag || os.Getenv("TAFEREEL_REPO") == "" || os.Getenv("TAFEREEL_CLONE") == "" {
		return nil
	}
	return fmt.Errorf("both $TAFEREEL_REPO and $TAFEREEL_CLONE are set; unset one, or name the workspace with -repo or -clone")
}

// applySecret fills each setting the environment leaves unset from
// $TAFEREEL_SECRET, so a flag or a variable a host sets still wins. The key
// is read from the secret itself (signer's "env:" form), never copied out.
func applySecret() error {
	v := os.Getenv("TAFEREEL_SECRET")
	if v == "" {
		return nil
	}
	s, err := decodeSecret(v)
	if err != nil {
		return err
	}
	if os.Getenv("TAFEREEL_CLONE") == "" && os.Getenv("TAFEREEL_REPO") == "" {
		os.Setenv("TAFEREEL_CLONE", s.Clone)
	}
	if os.Getenv("TAFEREEL_AGENT") == "" && os.Getenv("TAFEREEL_KEY") == "" {
		os.Setenv("TAFEREEL_AGENT", s.Agent)
		os.Setenv("TAFEREEL_KEY", "env:TAFEREEL_SECRET")
	}
	if os.Getenv("TAFEREEL_ROOTS_FILE") == "" && os.Getenv("TAFEREEL_ROOTS") == "" {
		os.Setenv("TAFEREEL_ROOTS", s.Roots)
	}
	return nil
}

// keySeed reads a key: a file holding the base64 seed, or "env:NAME" naming
// a variable that holds the seed or an agent's secret.
func keySeed(path string) ([]byte, error) {
	var raw string
	if name, ok := strings.CutPrefix(path, "env:"); ok {
		raw = os.Getenv(name)
		if strings.HasPrefix(strings.TrimSpace(raw), secretPrefix) {
			s, err := decodeSecret(raw)
			if err != nil {
				return nil, err
			}
			raw = s.Key
		}
	} else {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raw = string(b)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("key is not a tafereel key")
	}
	return seed, nil
}

// enroll mints a key for agent, writes its delegation into the policy as
// person, and returns the agent's secret. It refuses an agent already in the
// policy: retire that one and enroll another.
func enroll(r kernel.Repo, person kernel.Signer, rootsPath, clone, agent string, roles []string, expires string, now time.Time) (string, error) {
	if clone == "" {
		return "", errors.New("enroll needs -clone <workspace URL>: the agent reaches the workspace there")
	}
	if rootsPath == "" {
		return "", errors.New("enroll needs -roots (or $TAFEREEL_ROOTS_FILE): the agent checks every delegation against them")
	}
	rootsText, err := keysText(rootsPath)
	if err != nil {
		return "", err
	}
	exp, err := expiryOf(expires, now)
	if err != nil {
		return "", err
	}
	roots := rootKeys(rootsPath)
	doc := policyDoc(r, roots, person)
	if _, ok := doc.Agents[agent]; ok {
		// A new key would unverify every event the agent already signed.
		return "", fmt.Errorf("%s is already in the policy: enroll a new agent id, and if its secret leaked, end it with grant -agent %s -retire", agent, agent)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	doc.Agents[agent] = kernel.Delegation{Key: sshsig.AuthorizedKey(pub), Roles: roles, Expires: exp}
	if _, err := r.WritePolicy(person, doc, roots, 0); err != nil {
		return "", err
	}
	return agentSecret{Clone: clone, Agent: agent, Key: base64.StdEncoding.EncodeToString(priv.Seed()), Roots: rootsText}.encode(), nil
}

func keysText(path string) (string, error) {
	if name, ok := strings.CutPrefix(path, "env:"); ok {
		return os.Getenv(name), nil
	}
	b, err := os.ReadFile(path)
	return string(b), err
}
