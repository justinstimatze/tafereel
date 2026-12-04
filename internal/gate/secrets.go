package gate

import (
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// ErrKeyShaped: a write holds text shaped like a credential. Every event is
// published when the workspace opens, so a pasted key would be too.
var ErrKeyShaped = errors.New("holds a key-shaped string")

// keyShapes are well-known credential formats, by kind, written as data
// after the shapes gitleaks matches. A shape needs the key's body, not just
// its prefix, so prose that names a prefix passes. JWTs, Bearer headers and
// KEY=value lines are left out on purpose: specs quote them as examples,
// and a false refusal blocks a write outright.
var keyShapes = []struct {
	kind string
	re   *regexp.Regexp
	// real, when set, is false for a match that is a placeholder (a
	// connection string whose password reads "password").
	real func(m []string) bool
}{
	{"GitHub token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36}\b`), nil},
	{"GitHub token", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}`), nil},
	{"GitLab token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20}\b`), nil},
	{"Anthropic key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`), nil},
	{"OpenAI key", regexp.MustCompile(`\bsk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{40,}`), nil},
	{"OpenAI key", regexp.MustCompile(`\bsk-[A-Za-z0-9]{48}\b`), nil},
	{"Stripe live key", regexp.MustCompile(`\b[sr]k_live_[A-Za-z0-9]{16,}`), nil},
	{"Linear key", regexp.MustCompile(`\blin_api_[A-Za-z0-9]{40}\b`), nil},
	{"AWS access key id", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), nil},
	{"AWS secret key", regexp.MustCompile(`(?i)(?:aws_secret_access_key|secret_?access_?key)["']?\s*[=:]\s*["']?[A-Za-z0-9/+=]{40}(?:[^A-Za-z0-9/+=]|$)`), nil},
	{"Slack token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}`), nil},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`), nil},
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`), nil},
	{"password in a connection string", regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s:/@]+:([^\s@/]{3,})@`), func(m []string) bool {
		return !placeholder.MatchString(m[1])
	}},
}

// placeholder is a password a document writes to show where one goes.
var placeholder = regexp.MustCompile(`(?i)^(?:pass(?:word)?|passwd|pwd|secret|changeme|example|x+|\*+|\.+|<.*>|\$.*|\{.*\}|\[.*\])$`)

// base64Run is a run long enough to wrap a key.
var base64Run = regexp.MustCompile(`[A-Za-z0-9+/_-]{40,}={0,2}`)

// shapeOf is the kind of key text holds, looking inside base64 runs one
// level deep, or "" for none.
func shapeOf(text string) string {
	if k := shapeIn(text); k != "" {
		return k
	}
	for _, run := range base64Run.FindAllString(text, -1) {
		// A hex sha or an image decodes to bytes no key shape matches.
		if plain, ok := unbase64(run); ok {
			if k := shapeIn(plain); k != "" {
				return k + " (base64)"
			}
		}
	}
	return ""
}

func shapeIn(text string) string {
	for _, k := range keyShapes {
		for _, m := range k.re.FindAllStringSubmatch(text, -1) {
			if k.real == nil || k.real(m) {
				return k.kind
			}
		}
	}
	return ""
}

// unbase64 decodes run in whichever base64 alphabet it is written in.
func unbase64(run string) (string, bool) {
	trimmed := strings.TrimRight(run, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(trimmed); err == nil {
			return string(b), true
		}
	}
	return "", false
}

// keyShaped refuses when any of fields (name to text) holds a key-shaped
// string, naming each kind and field and never the value.
func keyShaped(fields map[string]string) error {
	var why []string
	for name, text := range fields {
		if k := shapeOf(text); k != "" {
			why = append(why, fmt.Sprintf("%s holds what looks like a %s; take it out (a real one should be revoked)", name, k))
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
