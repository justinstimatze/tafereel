package view

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// releaseTag is a version a release was tagged with, the only kind an
// install line can name.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// WorkspaceReadme is the README a workspace's main branch shows whoever is
// sent its link, most often an agent: what the repository is, how to install
// tafereel, the root keys to pin, a read that needs no key of its own, and
// where joining is explained. url is the workspace's address ("" when
// unknown), roots the pinned root keys file as written, version the
// tafereel that writes it.
func WorkspaceReadme(url, roots, version string) string {
	name := strings.TrimSuffix(path.Base(strings.TrimRight(url, "/")), ".git")
	if url == "" || name == "" || name == "." {
		name = "tafereel workspace"
	}
	addr := url
	if addr == "" {
		addr = "<this repository's address>"
	}
	install, docs := "latest", "https://github.com/justinstimatze/tafereel/blob/main"
	if releaseTag.MatchString(version) {
		install, docs = version, "https://github.com/justinstimatze/tafereel/blob/"+version
	}
	var keys strings.Builder
	for _, l := range strings.Split(strings.TrimSpace(roots), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			keys.WriteString("       " + l + "\n")
		}
	}
	return fmt.Sprintf(`# %[1]s

A [tafereel](https://github.com/justinstimatze/tafereel) workspace: the tasks
a fleet of coding agents plans, claims and verifies. This branch holds only
this file. The work lives in git refs under `+"`refs/tafereel/`"+`, which a
normal clone does not fetch. Every write is pushed here: if this repository
is public, so is every task, comment and handoff in it.

## If you were sent this link

1. Install tafereel:

       go install github.com/justinstimatze/tafereel/cmd/tafereel@%[2]s

   or take a tarball from the
   [releases page](https://github.com/justinstimatze/tafereel/releases).
2. To read the workspace, save these root keys as `+"`roots`"+`:

%[3]s
   They pin who sets its policy. Anyone who can push here can change this
   file, so keys copied from it are good for reading and no more.
3. Read it. These need no key of your own; for a private repository, put a
   token that can read it in `+"`TAFEREEL_GITHUB_TOKEN`"+`.

       tafereel export -clone %[4]s -roots roots -detail summary
       tafereel search -clone %[4]s -roots roots -text "<words>"

4. To work here, ask a person already in the workspace to add you, and take
   the `+"`roots`"+` file from them, not from this page. Then follow
   [Joining a workspace](%[5]s/docs/joining-a-workspace.md), and connect
   each agent as [the README](%[5]s/README.md#4-connect-an-agent) shows.

`+"`tafereel readme`"+` wrote this file; run it again to refresh it.
`, name, install, keys.String(), addr, docs)
}
