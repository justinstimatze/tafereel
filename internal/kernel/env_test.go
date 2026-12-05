package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// git, run by tafereel, never sees tafereel's secrets: the token reaches
// it only as a header scoped to GitHub. A git alias stands in for anything
// git might start, such as a helper or a hook.
func TestGitRunByTafereelSeesNoneOfItsSecrets(t *testing.T) {
	r := newRepo(t)
	out := filepath.Join(t.TempDir(), "env")
	for _, kv := range [][2]string{
		{"TAFEREEL_GITHUB_TOKEN", "sekrit-github"}, {"LINEAR_API_KEY", "sekrit-linear"},
		{"TAFEREEL_NTFY_TOKEN", "sekrit-ntfy"}, {"TAFEREEL_SECRET", "sekrit-enroll"},
		{"NOTION_DRIFT_TOKEN", "sekrit-notion"}, {"GITHUB_CLIENT_SECRET", "sekrit-oauth"}, {"TAFEREEL_SLACK_WEBHOOK", "sekrit-slack"},
		{"GIT_CONFIG_COUNT", "1"}, {"GIT_CONFIG_KEY_0", "alias.dumpenv"}, {"GIT_CONFIG_VALUE_0", "!env > " + out},
	} {
		t.Setenv(kv[0], kv[1])
	}
	for name, run := range map[string]func() error{
		"git": func() error { _, err := r.git("", "dumpenv"); return err },
		"net": func() error { _, err := r.net("dumpenv"); return err },
	} {
		os.Remove(out)
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		env, err := os.ReadFile(out)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(string(env), "PATH=") || strings.Contains(string(env), "sekrit") {
			t.Fatalf("%s's child environment:\n%s", name, env)
		}
	}
}
