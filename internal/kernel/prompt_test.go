package kernel

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A partial clone whose remote asks for credentials: reading an object the
// clone lacks makes git fetch it, and with the global credential helper off
// git would ask for a username on the terminal and wait. tafereel's local
// git calls fail at once instead, saying terminal prompts are disabled.
func TestALazyFetchFromARemoteThatAsksForCredentialsFailsWithoutPrompting(t *testing.T) {
	for _, name := range []string{"GIT_ASKPASS", "SSH_ASKPASS", "http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "")
	}
	t.Setenv("GIT_TERMINAL_PROMPT", "") // restored after the test
	os.Unsetenv("GIT_TERMINAL_PROMPT")  // git reads an empty value as false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="store"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	dir := t.TempDir()
	origin, clone := filepath.Join(dir, "origin"), filepath.Join(dir, "clone")
	sh := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.org", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.org")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	sh("init", "-q", origin)
	sh("-C", origin, "config", "uploadpack.allowFilter", "true")
	if err := os.WriteFile(filepath.Join(origin, "f"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh("-C", origin, "add", "f")
	sh("-C", origin, "commit", "-q", "-m", "one")
	tree := sh("-C", origin, "rev-parse", "HEAD^{tree}")
	sh("clone", "-q", "--bare", "--filter=tree:0", "file://"+origin, clone)
	sh("-C", clone, "remote", "set-url", "origin", srv.URL+"/store.git")

	r := Repo{Dir: clone}
	for name, read := range map[string]func() error{
		"git":         func() error { _, err := r.git("", "cat-file", "-p", tree); return err },
		"readObjects": func() error { _, err := r.readObjects([]string{tree}); return err },
	} {
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- read() }()
		select {
		case err := <-done:
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("%s took %v", name, took)
			}
			if name == "git" && (err == nil || !strings.Contains(err.Error(), "terminal prompts disabled")) {
				t.Errorf("%s: want a refusal that names disabled prompts, got %v", name, err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s is still waiting after 20s", name)
		}
	}
}
