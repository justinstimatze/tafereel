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

// lazyClone is a partial clone, lacking the tree it returns, whose remote
// answers every request by asking for credentials: reading that tree makes
// git fetch it and ask for a username. Every prompt source the environment
// could supply starts unset.
func lazyClone(t *testing.T) (Repo, string) {
	t.Helper()
	for _, name := range []string{"GIT_ASKPASS", "SSH_ASKPASS", "GIT_TERMINAL_PROMPT", "http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "") // restored after the test
		os.Unsetenv(name)  // git reads an empty GIT_TERMINAL_PROMPT as false
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="store"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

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
	return Repo{Dir: clone}, tree
}

// readFails reads tree through both of tafereel's local read paths and
// requires each to fail within five seconds; it returns the git path's error.
func readFails(t *testing.T, r Repo, tree string) error {
	t.Helper()
	var gitErr error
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
			if name == "git" {
				gitErr = err
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("%s is still waiting after 20s", name)
		}
	}
	return gitErr
}

// With the global credential helper off, git would ask for a username on
// the terminal and wait. tafereel's local git calls fail at once instead,
// saying terminal prompts are disabled.
func TestALazyFetchFromARemoteThatAsksForCredentialsFailsWithoutPrompting(t *testing.T) {
	r, tree := lazyClone(t)
	if err := readFails(t, r, tree); err == nil || !strings.Contains(err.Error(), "terminal prompts disabled") {
		t.Errorf("want a refusal that names disabled prompts, got %v", err)
	}
}

// Before the terminal, git asks a program: GIT_ASKPASS, else core.askPass,
// else SSH_ASKPASS. A GUI askpass would pop a dialog and wait, so none of
// them may run.
func TestALazyFetchRunsNoAskpassProgram(t *testing.T) {
	for _, source := range []string{"GIT_ASKPASS", "core.askPass", "SSH_ASKPASS"} {
		t.Run(source, func(t *testing.T) {
			r, tree := lazyClone(t)
			marker := filepath.Join(t.TempDir(), "asked")
			askpass := filepath.Join(t.TempDir(), "askpass")
			if err := os.WriteFile(askpass, []byte("#!/bin/sh\necho asked > '"+marker+"'\necho user\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if source == "core.askPass" {
				cmd := exec.Command("git", "-C", r.Dir, "config", "core.askPass", askpass)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git config: %v: %s", err, out)
				}
			} else {
				t.Setenv(source, askpass)
			}
			if err := readFails(t, r, tree); err == nil {
				t.Error("the read succeeded against a remote that refuses it")
			}
			if _, err := os.Stat(marker); err == nil {
				t.Errorf("git ran the askpass program from %s", source)
			}
		})
	}
}
