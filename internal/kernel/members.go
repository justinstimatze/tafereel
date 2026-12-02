package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var aliasRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// AliasOf is how the policy records another tracker's name for someone (an
// email, a display name): a hash of it, trimmed and lowercased, so the
// policy, readable by everyone with the repo, never holds the address. A
// hash of a known address can be guessed back; it keeps addresses out of
// sight, not secret.
func AliasOf(name string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(name))))
	return "sha256:" + hex.EncodeToString(h[:])
}

// GitHubAccount is the name a member's GitHub account goes by among their
// aliases: its numeric id, which stays with the account when the login is
// renamed or given up and taken by someone else. invite records it, and the
// connector admits a GitHub sign-in by it.
func GitHubAccount(id int64) string {
	return "github-id:" + strconv.FormatInt(id, 10)
}

func (d PolicyDoc) validateMembers() error {
	owner := map[string]string{}
	claim := func(who string, aliases []string) error {
		for _, a := range aliases {
			if !aliasRe.MatchString(a) {
				return fmt.Errorf("policy: %s: alias %q is not sha256:<64 hex>; tafereel hashes it for you", who, a)
			}
			if o, ok := owner[a]; ok && o != who {
				return fmt.Errorf("policy: one alias names both %s and %s", o, who)
			}
			owner[a] = who
		}
		return nil
	}
	for _, id := range sortedIDs(d.Members) {
		m := d.Members[id]
		switch {
		case !personRe.MatchString(id):
			return fmt.Errorf("policy: member id %q is not 1 to 32 of a-z, 0-9 and -, such as a GitHub login lowercased", id)
		case strings.TrimSpace(m.Name) != m.Name || len(m.Name) > 64 || strings.ContainsAny(m.Name, "\n\r"):
			return fmt.Errorf("policy: member %s: name is one line of at most 64 bytes", id)
		}
		if err := claim(id, m.Aliases); err != nil {
			return err
		}
	}
	for _, id := range sortedIDs(d.Agents) {
		if err := claim(id, d.Agents[id].Aliases); err != nil {
			return err
		}
	}
	return nil
}

func sortedIDs[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Known reports whether id names someone in the policy: a person, a member
// or an agent.
func (d PolicyDoc) Known(id string) bool {
	_, p := d.People[id]
	_, m := d.Members[id]
	_, a := d.Agents[id]
	return p || m || a
}

// ByAlias is the member or agent another tracker's name stands for, by any
// of names (an email, then a display name), or "".
func (d PolicyDoc) ByAlias(names ...string) string {
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			continue
		}
		a := AliasOf(n)
		for _, id := range sortedIDs(d.Members) {
			for _, x := range d.Members[id].Aliases {
				if x == a {
					return id
				}
			}
		}
		for _, id := range sortedIDs(d.Agents) {
			for _, x := range d.Agents[id].Aliases {
				if x == a {
					return id
				}
			}
		}
	}
	return ""
}
