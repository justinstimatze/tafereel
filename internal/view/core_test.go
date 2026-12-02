package view

import (
	"os/exec"
	"strings"
	"testing"
)

// The kernel, the views and the signature code import only the standard
// library and each other. The one outside dependency tafereel takes (the MCP SDK)
// is confined to internal/mcpserver and the binary that links it.
func TestCoreImportsOnlyTheStandardLibrary(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go command unavailable")
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}",
		"github.com/justinstimatze/tafereel/internal/kernel",
		"github.com/justinstimatze/tafereel/internal/view",
		"github.com/justinstimatze/tafereel/internal/sshsig",
		"github.com/justinstimatze/tafereel/internal/gate").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, p := range strings.Fields(string(out)) {
		if !strings.HasPrefix(p, "github.com/justinstimatze/tafereel/") || strings.Contains(p, "/mcpserver") {
			t.Errorf("core depends on %s", p)
		}
	}
}
