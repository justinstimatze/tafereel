package main

import (
	"slices"
	"strings"

	"github.com/go-oauth2/oauth2/v4"
)

// A sign-in chooses the workspaces its chat may read: the consent page
// lists the ones the login is in, and the ticked ones become the token's
// scope, "workspace:<name>" each. The connector cannot tell one chat
// account from another (every claude.ai chat signs in as the same client),
// so this is where a person keeps a workspace out of a given account. A
// token without a workspace scope predates the choice and is refused, so
// it cannot read a workspace added later.

const scopePrefix = "workspace:"

// workScope marks a sign-in made at /work/mcp, the address a person gives
// their cloud coding sessions. Its token signs as cloud@<person> and does
// tasks; one without it signs as connector@<person> and takes none. Each is
// refused at the other's address, so a coding session cannot answer as its
// person, nor a chat take work.
const workScope = "work"

// forWork says whether a scope is a coding session's.
func forWork(scope string) bool { return slices.Contains(strings.Fields(scope), workScope) }

// scopeOf is the scope that lets a token read the named workspaces.
func scopeOf(names []string) string {
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i] = scopePrefix + n
	}
	return strings.Join(parts, " ")
}

// workspacesIn is the set of workspaces a scope names.
func workspacesIn(scope string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.Fields(scope) {
		if n, ok := strings.CutPrefix(f, scopePrefix); ok && n != "" {
			out[n] = true
		}
	}
	return out
}

// chosen is the ticked workspaces the login is really in, in the order it
// is in them; a name it is not in is dropped, whatever the form says.
func chosen(ticked, in []string) []string {
	var out []string
	for _, n := range in {
		if slices.Contains(ticked, n) {
			out = append(out, n)
		}
	}
	return out
}

// narrowOnly lets a refresh keep or narrow its token's workspaces, never widen
// them or drop the work mark, which would turn a coding session's token into
// its person's chat: go-oauth2 otherwise takes whatever scope the refresh request names.
func narrowOnly(tgr *oauth2.TokenGenerateRequest, old string) (bool, error) {
	had := strings.Fields(old)
	if forWork(old) && tgr.Scope != "" && !forWork(tgr.Scope) {
		return false, nil
	}
	for _, f := range strings.Fields(tgr.Scope) {
		if !slices.Contains(had, f) {
			return false, nil
		}
	}
	return true, nil
}
