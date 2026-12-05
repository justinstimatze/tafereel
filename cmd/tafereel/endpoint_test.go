package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A service address set in the environment carries a key or token, so one
// that is not https is refused before anything is sent, unless it is http on
// this machine's loopback, where a test's stand-in runs.
func TestAServiceAddressThatIsNotHTTPSIsRefusedBeforeAnyKeyIsSent(t *testing.T) {
	root := t.TempDir()
	bin := root + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	s := root + "/s"
	if out, err := exec.Command(bin, "sample", "-out", s).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v %s", err, out)
	}
	ws := []string{"-repo", s + "/workspace.git", "-roots", s + "/roots"}
	run := func(env string, args ...string) string {
		c := exec.Command(bin, append(args, ws...)...)
		c.Env = append(os.Environ(), env, "LINEAR_API_KEY=lin_x")
		out, _ := c.CombinedOutput()
		return string(out)
	}
	for _, tc := range []struct {
		env  string
		args []string
	}{
		{"TAFEREEL_GITHUB_API=http://api.example", []string{"invite", "-member", "newbie", "-as", "desk@pat", "-key", s + "/desk.key"}},
		{"TAFEREEL_LINEAR_URL=http://linear.example/graphql", []string{"linear", "import", "-team", "X", "-as", "desk@pat", "-key", s + "/desk.key"}},
	} {
		name, _, _ := strings.Cut(tc.env, "=")
		if out := run(tc.env, tc.args...); !strings.Contains(out, name+" must be an https address") {
			t.Errorf("%s: %s", tc.env, out)
		}
	}
	if out := run("TAFEREEL_LINEAR_URL=http://127.0.0.1:1/graphql", "linear", "import", "-team", "X", "-as", "desk@pat", "-key", s+"/desk.key"); strings.Contains(out, "must be an https address") {
		t.Errorf("a loopback stand-in was refused: %s", out)
	}
}
