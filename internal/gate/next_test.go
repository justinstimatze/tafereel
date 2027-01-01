package gate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Every kind of refusal the kernel declares names the call that gets an
// agent past it, so a new kind without one fails here; the verbs come out
// as the caller reaches them, and a wrapped refusal keeps its next step.
func TestEveryRefusalKindNamesTheNextCall(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(srcDir, "../kernel/*.go"))
	decl := regexp.MustCompile(`\b(Err[A-Za-z]+)\s*=\s*errors\.New`)
	var kinds []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range decl.FindAllSubmatch(b, -1) {
			kinds = append(kinds, string(m[1]))
		}
	}
	if len(kinds) < len(next) {
		t.Fatalf("found %d kinds in the kernel's source, fewer than the %d with a next call", len(kinds), len(next))
	}
	named := map[string]bool{}
	for kind := range next {
		for _, k := range kinds {
			if v := kernelErr(k); v != nil && v == kind {
				named[k] = true
			}
		}
	}
	for _, k := range kinds {
		if !named[k] {
			t.Errorf("kernel.%s has no next call in gate/next.go", k)
		}
	}
	err := fmt.Errorf("claim t1: %w", kernel.ErrNotReady)
	if got := Next(err, func(v string) string { return "tafereel_" + v }); got != "tafereel_next for a task you may take, or tafereel_backlog to see the queue" {
		t.Fatalf("next for a wrapped not-ready: %q", got)
	}
	if got := Next(errors.New("disk full"), func(v string) string { return v }); got != "" {
		t.Fatalf("an unknown error got a next call: %q", got)
	}
}

// kernelErr maps a declared name to the kernel's value.
func kernelErr(name string) error {
	return map[string]error{
		"ErrNotVerifiable": kernel.ErrNotVerifiable, "ErrBadFiling": kernel.ErrBadFiling,
		"ErrNoDoneWhen": kernel.ErrNoDoneWhen, "ErrBadRef": kernel.ErrBadRef, "ErrUntriaged": kernel.ErrUntriaged,
		"ErrRolledBack": kernel.ErrRolledBack, "ErrNotReadmeOnly": kernel.ErrNotReadmeOnly,
		"ErrNotReady": kernel.ErrNotReady, "ErrForked": kernel.ErrForked, "ErrMoved": kernel.ErrMoved, "ErrLost": kernel.ErrLost,
		"ErrNotHolder": kernel.ErrNotHolder, "ErrNotExpired": kernel.ErrNotExpired,
		"ErrNoHandoff": kernel.ErrNoHandoff, "ErrNotClaimed": kernel.ErrNotClaimed, "ErrRole": kernel.ErrRole, "ErrOtherKey": kernel.ErrOtherKey,
		"ErrLeaseRanOut": kernel.ErrLeaseRanOut, "ErrPushFailed": kernel.ErrPushFailed, "ErrTorn": kernel.ErrTorn, "ErrHeld": kernel.ErrHeld,
	}[name]
}
