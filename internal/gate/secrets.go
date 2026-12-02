package gate

import (
	"errors"
	"fmt"
	"regexp"
	"sort"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// ErrKeyShaped: a write holds text shaped like a credential. Every event is
// published when the workspace opens, so a pasted key would be too.
var ErrKeyShaped = errors.New("holds a key-shaped string")

// keyShapes are the well-known credential formats gitleaks also matches,
// by kind. A shape needs the key's body, not just its prefix, so prose that
// names a prefix passes.
var keyShapes = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"GitHub token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36}\b`)},
	{"GitHub token", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}`)},
	{"Anthropic key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{"Linear key", regexp.MustCompile(`\blin_api_[A-Za-z0-9]{40}\b`)},
	{"AWS access key id", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"Slack token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`)},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
}

// keyShaped refuses when any of fields (name to text) holds a key-shaped
// string, naming each kind and field and never the value.
func keyShaped(fields map[string]string) error {
	var why []string
	for name, text := range fields {
		for _, k := range keyShapes {
			if k.re.MatchString(text) {
				why = append(why, fmt.Sprintf("%s holds what looks like a %s; take it out (a real one should be revoked)", name, k.kind))
				break
			}
		}
	}
	if len(why) == 0 {
		return nil
	}
	sort.Strings(why)
	return &kernel.Refusal{Kind: ErrKeyShaped, Reasons: why}
}

// eventTexts is every free text an event carries, by where it sits.
func eventTexts(e kernel.Event) map[string]string {
	out := map[string]string{"text": e.Text}
	for n, v := range e.Sections {
		out["section "+n] = v
	}
	for n, v := range e.Set {
		out["field "+n] = v
	}
	return out
}
