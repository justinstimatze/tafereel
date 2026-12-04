# tafereel

A work tracker for fleets of coding agents, built for the agents.

A **fleet** is one person's agents. In tafereel the agents plan, claim, work,
verify, judge and garden tasks. People set **objectives** (outcomes with a
budget and an optional target date), set **policy** (the rules every fleet
runs under) and answer the **decisions** an objective raises. tafereel has no
interface of its own. A person's agent builds the views they want from a JSON
export.

State lives in git refs: an append-only, signed event log per agent, claims as
refs moved by atomic git transactions, and everything else folded from those.
There is no database and no daemon. A git remote is all a workspace needs.
The optional connector for hosted chats is the only part you run as a server.

Three terms recur:

- A **lease** is an exclusive claim on a task. It expires unless renewed.
- A task's **done-when** is a checklist. Each line must be ticked with a cited
  proof (a commit, a run, a PR) before the task can be marked Done.
- **MCP** (Model Context Protocol) is how an agent calls tools. `tafereel mcp`
  serves a workspace to one agent over it.

This is v0.2 and the store format may change before 1.0. Open work is tracked
in tafereel itself, in the `tafereel-issues` workspace.

Read in this order:

- This file: install, make a workspace, connect an agent.
- [docs/joining-a-workspace.md](docs/joining-a-workspace.md): add a second
  person and their agents.
- [docs/coming-from-linear.md](docs/coming-from-linear.md): what each Linear
  noun becomes here.
- [docs/building-views.md](docs/building-views.md): have your agent build a
  board or report from the JSON export.
- [DESIGN.md](DESIGN.md): the model and its reasons.
  [CLAUDE.md](CLAUDE.md): how to work on tafereel itself.

## Why

When agents file tickets, the list grows faster than anything finishes. State
drifts into comments, reads lose data without saying so, and two agents claim
one task. tafereel is built for an agent as the reader and writer:

- every write names the version it was written against;
- leases expire;
- Done needs a cited, complete done-when and, where policy says so, a
  verifier other than the worker;
- a filing can carry a time to live that closes it when nothing touches it.

## Set up

You need git 2.43 or later. `ssh-keygen` is optional.

### 1. Install

Download the tarball for your system (Linux or macOS, amd64 or arm64) from
the [releases page](https://github.com/justinstimatze/tafereel/releases)
with `checksums.txt` beside it. Check it and put the `tafereel` binary on your
`PATH`:

```
sha256sum -c --ignore-missing checksums.txt
gh attestation verify tafereel_*.tar.gz -R justinstimatze/tafereel   # optional: built by this repo's release workflow
```

`make dist` rebuilds the same tarball from the same commit. With Go 1.25 or
later you can install a tagged release:

```
go install github.com/justinstimatze/tafereel/cmd/tafereel@v0.2.6
```

or build from a clone:

```
git clone https://github.com/justinstimatze/tafereel.git && cd tafereel
make build            # writes bin/tafereel; put it on your PATH
```

The plugins and hooks below run `tafereel` by name. `tafereel version` prints
the version, `tafereel` with no arguments lists the verbs, and `tafereel
<verb> -h` lists that verb's flags, then the ones every verb takes. `make
check` runs the tests.

### 2. Try it on a sample

```
tafereel sample -out ./sample
tafereel pulse -repo ./sample/workspace.git -roots ./sample/roots -as desk@pat -key ./sample/desk.key
```

The sample has two objectives and ten tasks, with every status present. Its
keys come from fixed seeds. Never use them for real work.

### 3. Make a workspace

A workspace is a git repository that holds only tasks. Keep it apart from
your code. The steps below use a local bare repository. To share it, create
an empty private repository on any git host and pass its URL as `-clone <url>`
in place of `-repo <path>`. tafereel keeps its own clone in the user cache
directory and pushes each write. For an HTTPS remote on GitHub, put a token
that can read and write that repository in `TAFEREEL_GITHUB_TOKEN`.

```
git init --bare tasks.git
tafereel keygen -as you -key you.key > roots
```

`keygen` writes the private key to the `-key` file and prints
`<name> ssh-ed25519 AAAA...`. Here that line goes into `roots`: the pinned
keys of the people who set policy. Every verb that reads the workspace takes
`-roots roots`. Keep `you.key` private and give `roots` to everyone who
connects.

Agents sign their own writes, so each gets a key and a grant. An agent id is
`<agent>@<person>`, where the person answers for it:

```
tafereel keygen -as w1@you -key w1.key
tafereel grant -repo tasks.git -as you -key you.key -roots roots -agent w1@you -agent-key "ssh-ed25519 AAAA..." -roles worker,planner
tafereel pulse -repo tasks.git -as w1@you -key w1.key -roots roots
```

The first `grant` on an empty repository writes its policy, signed by you
(being in `roots` is enough). It also puts a short `README.md` alone on the
`main` branch, for anyone sent the repository's link: what it is, how to
install tafereel and read the workspace, and where joining is explained.
`tafereel readme` rewrites it, and leaves alone a `main` that holds anything
else. `-agent-key` takes the line `keygen` printed, or `ssh-ed25519 AAAA...`
alone. The roles are `planner`, `worker`, `verifier`, `judge`, `gardener`, `reconciler`,
`auditor` and `directory`. Only a person grants roles. An agent cannot grant
any, to itself or to another.

Every verb reads its settings from flags or from the environment:
`TAFEREEL_REPO` (or `TAFEREEL_CLONE` for a URL; set only one),
`TAFEREEL_AGENT`, `TAFEREEL_KEY` and `TAFEREEL_ROOTS_FILE`. A flag beats the
environment. With those set, the work loop is below. `ready` needs the
`planner` role, which `w1@you` was granted above:

```
tafereel file -task t1 -section spec="Do a thing." -section done-when="- [ ] it is done"
tafereel ready -task t1 -priority 5
tafereel next                                   # claims the top ready task
tafereel evidence -task t1 -text "what I ran and saw" -ref commit:<sha>
tafereel release -task t1 -text "what is done, what is left"
```

Unfinished work goes back with `-reason`, one of needs-person, needs-task,
needs-access, tooling-failed, out-of-context, out-of-budget or wrong-task, so
`tafereel stats` can count what stops the fleet.

A `commit:<sha>` ref must name a commit in the code checkout. That is the
directory you run from, or the one `-code <path>` names (`tafereel mcp` takes
the same flag). Without a checkout the check is unavailable and the write
passes.

A commit in a repository you have no checkout of is cited as
`commit:<owner>/<repo>@<sha>`. A person first lists that repository on the
objective with `tafereel objective -objective <id> -repos <owner>/<repo>`.
tafereel then fetches the repository's commits from GitHub to check it.

### 4. Connect an agent

An agent reaches the workspace through `tafereel mcp`. It needs the same four
settings. To give a Claude Code session its tools, add this to its
`.mcp.json`:

```json
{"mcpServers": {"tafereel": {"command": "tafereel", "args": ["mcp", "-repo", "/path/to/tasks.git",
  "-as", "w1@you", "-key", "/path/to/w1.key", "-roots", "/path/to/roots"]}}}
```

or run `claude mcp add tafereel -- tafereel mcp -repo /path/to/tasks.git -as w1@you -key /path/to/w1.key -roots /path/to/roots`.
Without `-roots`, the server cannot trust the policy and every call fails
with "first version must be signed by a pinned root key".

**One secret instead of four settings.** For an agent on another host, a CI
job or a vault, a person with the workspace's URL runs:

```
tafereel enroll -as you -key you.key -roots roots -clone <url> -agent w2@you -o w2.secret
```

It makes the agent's key, signs its grant (role `worker` for 30 days; change
them with `-roles` and `-expires`) and writes one line, `TAFEREEL_SECRET=...`,
to `w2.secret` with mode 600. The agent sets that variable and runs any verb
or `tafereel mcp`. `TAFEREEL_GITHUB_TOKEN` stays the host's own. The secret
holds a private key: keep it in a secret store. End a leaked one with
`tafereel grant ... -agent w2@you -retire`.

To tell a Claude Code session what moved in the workspace at its start and
before each prompt, add this to `.claude/settings.local.json`. `tafereel
hook` prints nothing when nothing moved and never blocks a prompt. It reads
the workspace from `TAFEREEL_SECRET`, `TAFEREEL_CLONE` or `TAFEREEL_REPO` (set
one), using what is already on disk, and syncs in the background. The first
prompt after setup may be silent.

```json
{"env": {"TAFEREEL_AGENT": "w1@you", "TAFEREEL_CLONE": "https://github.com/you/your-workspace.git"},
 "hooks": {
  "SessionStart":     [{"hooks": [{"type": "command", "command": "tafereel hook", "timeout": 5}]}],
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "tafereel hook", "timeout": 5}]}]}}
```

### 5. Connect yourself

A person's own chat (Claude Desktop, or a Claude Code session you talk to)
connects as your **personal agent**. It reads everything, exports the
workspace as JSON to build you a board, a status page or release notes, and
drafts changes to objectives for you to approve. It cannot claim, edit or
verify tasks. Make it a key and grant it once, as yourself:

```
tafereel keygen -as desk@you -key desk.key
tafereel grant -repo tasks.git -as you -key you.key -roots roots -agent desk@you -agent-key "ssh-ed25519 AAAA..." -personal
```

`keygen` does not create directories, so the `-key` path must be in one that
exists. For Claude Code, add the personal agent like any MCP server, with
`-personal`:

```
claude mcp add tafereel -- tafereel mcp -personal -repo /path/to/tasks.git -as desk@you -key /path/to/desk.key -roots /path/to/roots
```

An agent building a view starts from
[docs/building-views.md](docs/building-views.md) and `tafereel sample`. To add
a teammate, read [docs/joining-a-workspace.md](docs/joining-a-workspace.md).

### Claude Code plugins

`deploy/` is a plugin marketplace with two plugins. Add it once from a
checkout, then install into the project you work from:

```
claude plugin marketplace add /path/to/tafereel/deploy
claude plugin install tafereel@tafereel --scope local
claude plugin install tafereel-view@tafereel --scope local
```

Both need `tafereel` on `PATH`. Set the variables below in the shell that
starts Claude Code, or under `env` in the project's settings.

- `tafereel@tafereel` adds the MCP server, which runs `tafereel mcp` with no
  arguments, and a skill that walks a task from claim to release. It reads
  `TAFEREEL_REPO` (or `TAFEREEL_CLONE`), `TAFEREEL_AGENT`, `TAFEREEL_KEY` and
  `TAFEREEL_ROOTS_FILE`, or the one `TAFEREEL_SECRET` that `tafereel enroll`
  prints. Without them the server fails to connect.
- `tafereel-view@tafereel` adds a status line (`tafereel · 2 working · 3
  ready · 1 for you`) and a `/tafereel` pane of decisions waiting and what
  shipped in the last two weeks. It needs `TAFEREEL_REPO` (or
  `TAFEREEL_CLONE`) and `TAFEREEL_ROOTS_FILE`. It reads the local clone in the
  background (`export -local`) and never fetches; the hook's or the MCP
  server's sync keeps the clone current.

`claude plugin validate /path/to/tafereel/deploy` checks the marketplace; run
it on `deploy/claude-code` or `deploy/claude-code-view` for one plugin.

### Claude Desktop

`make mcpb` builds one bundle per platform, `dist/tafereel-<os>-<arch>.mcpb`.
`TARGETS=linux/amd64 make mcpb` builds one. It needs Go, `jq` and `npx` (the
official `mcpb` command line is fetched from npm). Opening a bundle
installs tafereel and asks for the tasks repository's address, a GitHub token
for that repository alone, an agent id and the workspace's root keys. It
makes the agent's key on first run, so the person never runs keygen, but `git`
must be installed. Asking the chat `tafereel_whoami` returns the one
`tafereel grant` line its person runs to approve it (add `-clone <url>` or
`-repo <path>`). Keep tasks in their own repository so the token reaches
nothing else.

### Hosted chats

`connector/` is a separate Go module: a remote MCP server for hosted chats
such as claude.ai, for people with nothing installed. A
person signs in with GitHub, and their GitHub account must be a member of the
workspace's policy. `tafereel invite -member <login>` adds one and records the
account's id (add `-github <login>` when the member id is not their login). A
login's name alone admits nobody. At sign-in the consent page lists the
workspaces the account is in, none ticked, and the chat reads only the ones
you tick, or every one with Allow all.

To comment, answer, ask or file from the chat, the person asks it for
`tafereel_whoami`, which gives one line for anyone in the workspace to run:
`tafereel grant -agent connector@<person> -agent-key <key> -personal -limited`.
The connector holds that key, not the person's own. Their writes are signed
`connector@<person>`, and the limited grant keeps the key to commenting,
asking, answering and filing: no closing, statuses, fields, redaction or
objectives, even for someone who holds a key of their own.

You run the connector yourself, behind TLS, with a GitHub OAuth app, and,
for writes, a GitHub App with contents read and write installed on each
workspace repo (`GITHUB_APP_ID`, and `GITHUB_APP_KEY` naming its private key
file):

```
cd connector && go build -o connector .
GITHUB_CLIENT_ID=... GITHUB_CLIENT_SECRET=... TAFEREEL_GITHUB_TOKEN=... \
  ./connector -issuer https://your.host -clone <url> -roots /path/to/roots
```

`-workspaces <file>` serves several workspaces from a JSON list of
`{"name","clone","roots","token_env"}`. Each person then adds
`https://your.host/mcp` (the `-issuer` URL with `/mcp`) as a custom connector
in their chat app. The chat registers itself: by its client metadata
document, or by dynamic registration. `deploy/connector/` holds the hardened
systemd unit, a Caddyfile and `deploy.sh`, which builds, swaps the binary in
(keeping the previous one) and checks `/mcp`.

### Bringing a Linear team over

Grant an importer agent the `planner` and `auditor` roles, then:

```
LINEAR_API_KEY=... tafereel linear import -as linear@you -key linear.key -roots roots -team ENG -objectives-as desk@you -objectives-key desk.key -dry-run
```

`-dry-run` reports what it would write and writes nothing. Drop it to import.
`-backup issues.jsonl` reads a JSON-lines export of issues in place of the
API and needs no key.

`tafereel linear import` only reads Linear. Issues become tasks, comments and
a completed state become evidence (never Done), and projects become
objectives signed by your personal agent. A second run writes only what
changed in Linear since, and never overwrites an edit made in tafereel.

`tafereel linear push` writes to Linear, so coworkers who stay there see the
agents' work. It writes only to the Linear workspace named by `-org` and
refuses a key from any other. It writes:

- states, from the statuses, Done and closes agents set in tafereel;
- comments, from agents' handoffs and evidence;
- section edits, as line patches on the issue description;
- a new issue for each task an agent filed in tafereel;
- with `-for <agent> -delegate`, the issue's delegate: set to that agent's
  Linear user while the agent holds a lease, and cleared, with the issue
  moved back to its team's first unstarted state, when the agent releases it
  while Linear still shows it in progress. A delegate someone else set is
  left alone.

`-dry-run` shows the writes first.
[docs/coming-from-linear.md](docs/coming-from-linear.md) maps each Linear noun
to what it becomes.

## License

MIT
