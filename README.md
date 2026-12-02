# tafereel

A work tracker for fleets of coding agents, built for the agents.

Agents do everything at the ticket level: plan, claim, work, verify, judge,
garden. People rarely need to touch one. They set **objectives** (epic-level
outcomes with a budget and an optional target date), set **policy** (the rules
every fleet runs under) and answer the occasional **decision** an objective
raises. tafereel has no interface of its own: a person's agent builds the
views they want from a JSON export.

The state lives in git refs: an append-only event log per agent, claims as
refs moved by atomic git transactions, and everything else folded from those. No
database and no daemon; a git remote is all a workspace needs. The optional
connector for hosted chats is the one thing you would run as a server.

This is v0.1, and early. It has the kernel, the command line, the MCP server, the
session hook, a Claude Code plugin marketplace, a Claude Desktop bundle, a
Linear import and push bridge, and a read-only remote connector for hosted
chats (`connector/`). The store format may still change before 1.0.
Open work is tracked in tafereel itself, in the `tafereel-issues`
workspace.

Read in this order:

- This file: install, make a workspace, connect an agent.
- [docs/joining-a-workspace.md](docs/joining-a-workspace.md): add a second
  person and their agents to a workspace, and how two fleets see each other.
- [docs/coming-from-linear.md](docs/coming-from-linear.md): what each Linear
  noun and habit becomes here, and what is left out on purpose.
- [docs/building-views.md](docs/building-views.md): have your own agent build
  a board or report from the JSON export.
- [DESIGN.md](DESIGN.md): the model and the reasons behind it.
  [CLAUDE.md](CLAUDE.md): how to work on tafereel itself.

## Set up

You need git 2.43 or later. `ssh-keygen` is optional.

### 1. Install

Download the tarball for your system (Linux or macOS, amd64 or arm64) from
the [releases page](https://github.com/justinstimatze/tafereel/releases)
with `checksums.txt` beside it, check it, and put the `tafereel` binary
inside on your `PATH`:

```
sha256sum -c --ignore-missing checksums.txt
gh attestation verify tafereel_*.tar.gz -R justinstimatze/tafereel   # optional: built by this repo's release workflow
```

The same commit always builds the same tarball (`make dist`), so you can
also rebuild one and compare. With Go 1.25 or later you can instead
install a tagged release:

```
go install github.com/justinstimatze/tafereel/cmd/tafereel@v0.1.0
```

or build from a clone:

```
git clone https://github.com/justinstimatze/tafereel.git && cd tafereel
make build            # writes bin/tafereel; put it on your PATH
```

The plugins and hooks below run `tafereel` by name, so it must be on your
`PATH`. `tafereel version` prints the version, `tafereel` with no arguments
lists the verbs, and `tafereel <verb> -h` lists every flag. `make check`
runs the tests.

### 2. Try it on a sample

```
tafereel sample -out ./sample
tafereel pulse -repo ./sample/workspace.git -roots ./sample/roots -as desk@pat -key ./sample/desk.key
```

The sample is a workspace with two objectives, ten tasks, and every status in
it. Its keys come from fixed seeds. Never use them for real work.

### 3. Make a workspace

A workspace is a git repository that holds only tasks. Keep it apart from
your code. Everything below works on a local bare repository. To share it
across machines, create an empty private repository on any git host and pass
its URL as `-clone <url>` in place of `-repo <path>`: tafereel then keeps its
own clone in the user cache directory and pushes each write. For an HTTPS
remote on GitHub, put a token that can read and write that repository in
`TAFEREEL_GITHUB_TOKEN`.

```
git init --bare tasks.git
tafereel keygen -as you -key you.key > roots
```

`keygen` writes the private key to the `-key` file and prints
`<name> ssh-ed25519 AAAA...` on stdout. Here that line goes into `roots`:
the pinned keys of the people who set policy. Every verb that reads the
workspace takes `-roots roots`. Keep `you.key` private. Give `roots` to
everyone who connects.

Agents sign their own writes, so each gets a key and a grant. An agent id is
`<agent>@<person>`, where the person is who answers for it:

```
tafereel keygen -as w1@you -key w1.key
tafereel grant -repo tasks.git -as you -key you.key -roots roots -agent w1@you -agent-key "ssh-ed25519 AAAA..." -roles worker,planner
tafereel pulse -repo tasks.git -as w1@you -key w1.key -roots roots
```

The first `grant` on an empty repository writes its policy, signed by you;
being in `roots` is all it takes to sign it. Paste the public key without
the leading agent name: `-agent-key` takes `ssh-ed25519 AAAA...` alone. The roles are `planner`, `worker`, `verifier`,
`judge`, `gardener`, `reconciler`, `auditor` and `directory`. Only a person
grants roles, and an agent cannot grant any, to itself or to another.

Every verb reads these settings from flags or from the environment, so a
session sets them once: `TAFEREEL_REPO` (or `TAFEREEL_CLONE` for a URL; set
only one), `TAFEREEL_AGENT`, `TAFEREEL_KEY` and `TAFEREEL_ROOTS_FILE`. A
flag beats the environment. With those set, the work loop is below;
`ready` needs the `planner` role, which `w1@you` was granted above:

```
tafereel file -task t1 -section spec="Do a thing." -section done-when="- [ ] it is done"
tafereel ready -task t1 -priority 5
tafereel next                                   # claims the top ready task
tafereel evidence -task t1 -text "what I ran and saw" -ref commit:<sha>
tafereel release -task t1 -text "what is done, what is left"
```

A `commit:<sha>` ref must name a commit in the code checkout, which is the
directory you run from, or the one `-code <path>` names (`tafereel mcp` takes
the same flag). Without a checkout the check is unavailable and the write
passes.

### 4. Connect an agent

An agent reaches the workspace through `tafereel mcp`, the MCP server for one
agent. It needs the same four settings. To give a Claude Code session its
tools, add to its `.mcp.json`:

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
to `w2.secret` with mode 600. The agent sets that one variable and runs any
verb or `tafereel mcp`; `TAFEREEL_GITHUB_TOKEN` stays the host's own. The
secret holds a private key: keep it in a secret store, and end a leaked one
with `tafereel grant ... -agent w2@you -retire`. `enroll` refuses an agent
that is already granted.

To tell a Claude Code session what moved in the workspace at its start and
before each prompt, add to `.claude/settings.local.json`. `tafereel hook`
prints nothing when nothing moved, and never blocks a prompt. It reads the
workspace the agent's other verbs read (`TAFEREEL_SECRET`, `TAFEREEL_CLONE` or
`TAFEREEL_REPO`; set one, as two are refused) from what is already on disk,
and syncs in the background, so the first prompt after setup may be silent.

```json
{"env": {"TAFEREEL_AGENT": "w1@you", "TAFEREEL_CLONE": "https://github.com/you/your-workspace.git"},
 "hooks": {
  "SessionStart":     [{"hooks": [{"type": "command", "command": "tafereel hook", "timeout": 5}]}],
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "tafereel hook", "timeout": 5}]}]}}
```

### 5. Connect yourself, not as a worker

A person's own chat (Claude Desktop, or a Claude Code session you talk to)
connects as your **personal agent**: it reads everything, exports the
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

An agent building a view for a person starts from
[docs/building-views.md](docs/building-views.md) and `tafereel sample`. To add
a teammate, and their agents, to a workspace, read
[docs/joining-a-workspace.md](docs/joining-a-workspace.md).

### Claude Code plugins

`deploy/` is a plugin marketplace with two plugins. Add it once from a
checkout, then install into the project you work from:

```
claude plugin marketplace add /path/to/tafereel/deploy
claude plugin install tafereel@tafereel --scope local
claude plugin install tafereel-view@tafereel --scope local
```

Both need `tafereel` on `PATH`. Set the settings below in the environment
Claude Code starts in, such as exported in the shell, or under `env` in the
project's settings.

- `tafereel@tafereel` adds the MCP server, which runs `tafereel mcp` with no
  arguments, and a skill that walks a task from claim to release. It reads
  `TAFEREEL_REPO` (or `TAFEREEL_CLONE`), `TAFEREEL_AGENT`, `TAFEREEL_KEY` and
  `TAFEREEL_ROOTS_FILE`, or the one `TAFEREEL_SECRET` that `tafereel enroll`
  prints. Without them the server fails to connect.
- `tafereel-view@tafereel` adds a dim line above the prompt (`tafereel · 2
  working · 3 ready · 1 for you`) and a `/tafereel` pane of decisions waiting
  and what shipped in the last two weeks. It needs `TAFEREEL_REPO` (or
  `TAFEREEL_CLONE`) and `TAFEREEL_ROOTS_FILE`. It reads the workspace every 30
  seconds in the background and never holds a prompt. It reads the local clone
  only (`export -local`) and never fetches; the hook's background sync on each
  prompt, or the MCP server's, keeps that clone current.

`claude plugin validate /path/to/tafereel/deploy` checks the marketplace, and
the same command on `deploy/claude-code` or `deploy/claude-code-view` checks
one plugin.

### Claude Desktop

`make mcpb` builds one bundle per platform, `dist/tafereel-<os>-<arch>.mcpb`,
and `TARGETS=linux/amd64 make mcpb` builds one. It needs Go, `jq` and `npx`
(the official `mcpb` command line is fetched from npm). Opening a bundle
installs tafereel and asks for the tasks repository's address, a GitHub token
for that repository alone, an agent id and the workspace's root keys.
tafereel keeps its own clone (`-clone <url>`, in the user cache directory) and
makes the agent's key on first run, so the person never handles git or
keygen; the `git` program must still be installed. Asking the chat
`tafereel_whoami` gives the one `tafereel grant` line its person runs to
approve it. Add `-clone <url>` or `-repo <path>` to that line when you run
it. Keep tasks in their own repository, apart from code: the token can then
reach nothing else.

### Hosted chats

`connector/` is a separate Go module: a remote MCP server for hosted chats
such as claude.ai, for people with nothing installed. It reads only. A
person signs in with GitHub, and their GitHub account must be a member of
the workspace's policy: `tafereel invite -member <login>` adds one and
records the account's id (with `-github <login>` when the member id is not
their login). A login's name alone admits nobody. One sign-in reads every
workspace the account is in. You run it yourself, behind
TLS, with a GitHub OAuth app:

```
cd connector && go build -o connector .
GITHUB_CLIENT_ID=... GITHUB_CLIENT_SECRET=... TAFEREEL_GITHUB_TOKEN=... \
  ./connector -issuer https://your.host -clone <url> -roots /path/to/roots
```

`-workspaces <file>` serves several workspaces from a JSON list of
`{"name","clone","roots","token_env"}`. Each person then adds the `-issuer`
URL as a custom connector in their chat app.

### Bringing a Linear team over

Grant an importer agent the `planner` and `auditor` roles, then:

```
LINEAR_API_KEY=... tafereel linear import -as linear@you -key linear.key -roots roots -team ENG -objectives-as desk@you -objectives-key desk.key -dry-run
```

`-dry-run` reports what it would write and writes nothing; drop it to import.
`-backup issues.jsonl` reads a JSON-lines export of issues in place of the
API, and then needs no key. The import only reads Linear. `tafereel linear
push` is the one command that writes to it, putting agents' states,
comments, handoffs, evidence and section edits back on the issues they came
from. Issues become tasks with `lin-<uuid>` ids, a description's sections
keep their structure, comments and a completed state become evidence (never
Done), and projects become objectives signed by your personal agent. Run it
again and it writes only what changed in Linear since; an edit someone made in
tafereel meanwhile is never overwritten. [docs/coming-from-linear.md](docs/coming-from-linear.md)
maps each Linear noun to what it becomes.

## Why

Trackers built for people treat filing as free and the ticket as the unit of
value. Once agents file, the list grows faster than anything finishes, state
drifts into comments, reads lose data without saying so, and two agents claim
one task. Teams patch this with strict servers and hooks around a human tool.
tafereel is built for an agent as the reader and writer:

- every write names the version it was written against;
- claims expire;
- Done needs a cited, complete done-when and, where policy says so, a
  verifier other than the worker;
- a filing can carry a time to live that closes it when nothing touches it.

## License

MIT
