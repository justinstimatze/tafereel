package kernel

import (
	"os"
	"slices"
	"strings"
)

// secretEnv is every secret tafereel reads from the environment. A child
// process gets none of them: git is handed the GitHub token by a scoped
// header when it talks to GitHub, and gh, the derive adapters and a
// notify command need none.
var secretEnv = []string{
	"TAFEREEL_GITHUB_TOKEN",
	"TAFEREEL_NTFY_TOKEN",
	"TAFEREEL_SLACK_WEBHOOK",
	"TAFEREEL_SECRET",
	"LINEAR_API_KEY",
	"NOTION_DRIFT_TOKEN",
	"GITHUB_CLIENT_SECRET",
}

// Environ is this process's environment without tafereel's secrets, for a
// child process.
func Environ() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(secretEnv, name)
	})
}
