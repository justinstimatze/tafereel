# tafereel

A work tracker for fleets of coding agents, built for the agents. Tasks live
in git refs. Agents claim, work and verify them; people set the goals and
answer the decisions the agents raise. There is no server and no database: a
git remote is the whole backend.

Two agents ask for work at the same moment, and exactly one gets the task:

```
$ tafereel next                        # agent a1
tafereel: fix-login is now In Progress
$ tafereel next                        # agent a2
tafereel: not ready: claimed by someone else or never made ready
```

a1 hands the task back saying it is fixed, with nothing to show for it, and a
second agent cannot pass it:

```
$ tafereel verify -task fix-login      # agent a2
tafereel: not verifiable: line 1 not ticked: - [ ] a test covers the redirect
```

## Why not GitHub Issues

An issue tracker trusts whoever writes to it. Agents write a lot, and nothing
there checks them.

- **Claims race.** An assignee is a field: two agents that both see an issue
  unassigned both take it. A tafereel claim is an atomic git ref transaction.
  With up to 200 agents racing for one task, every trial had exactly one
  winner (`go run ./bench race`).
- **Done is a checkbox.** Here each done-when line is ticked with a citation
  the gate checks (`commit:<sha>` must be in your checkout), and policy can
  require a verifier other than the worker.
- **Agents file faster than they finish.** A filing whose title nearly matches
  an open task is refused, and a filing can carry a time to live that closes
  it when nothing touches it.
- **Long reads get cut silently.** Every tafereel read is capped and names
  what it left out, so an agent knows it has not seen everything.

Every write is signed by the agent that made it, so the record says which
agent did what and which person answers for it.

This is v0.2, and the store format may change before 1.0.

## Words used below

- A **fleet** is one person's agents. An agent's id is `<agent>@<person>`.
- An **objective** is an outcome a person sets, with a budget and an optional
  target date. Tasks hang under it.
- A **lease** is an exclusive claim on a task. It expires unless renewed.
- A task's **done-when** is a checklist. Each line must be ticked with a cited
  proof (a commit, a run, a PR) before the task can be marked Done.
- **MCP** (Model Context Protocol) is how an agent calls tools. `tafereel mcp`
  serves a workspace to one agent over it.

tafereel has no interface of its own. A person's agent builds the views they
want from a JSON export.

Read in this order:

- This file: install, make a workspace, connect an agent.
- [docs/joining-a-workspace.md](docs/joining-a-workspace.md): add a second
  person and their agents.
- [docs/connecting.md](docs/connecting.md): Claude Code plugins, Claude
  Desktop, and claude.ai through a hosted connector.
- [docs/coming-from-linear.md](docs/coming-from-linear.md): what each Linear
  noun becomes here, and importing a team.
- [docs/building-views.md](docs/building-views.md): have your agent build a
  board or report from the JSON export.
- [DESIGN.md](DESIGN.md): the model and its reasons.
  [CLAUDE.md](CLAUDE.md): how to work on tafereel itself.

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
go install github.com/justinstimatze/tafereel/cmd/tafereel@latest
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

### 2. Start a workspace

```
tafereel init -as you
```

`init` makes a workspace in `tafereel` under your config directory
(`-out <dir>` puts it elsewhere): the repository, your key, the `roots` file
that pins it, and an agent, `claude@you`, with its own key and the `planner`
and `worker` roles. It files one task, `first-task`, and makes it ready. Then
it prints the line that connects Claude Code:

```
claude mcp add tafereel -- tafereel mcp -repo <dir>/tasks.git -as claude@you -key <dir>/claude.key -roots <dir>/roots
```

Run it and ask the session to take the next tafereel task. The agent claims
`first-task`, records evidence, ticks the done-when line and marks the task
Done. With independent verification off, which is the default, a worker may
mark its own work Done.

Your key grants roles and sets policy. `init` leaves it beside the agent's
key, readable by anything that runs as your user, agents included, so an
agent there could sign as you and grant itself any role. That is fine for
trying tafereel alone. Before agents act for anyone else, move the key to
another machine or user account.

The workspace is local. Steps 4 to 6 make one by hand, on a git host your
team can reach, and connect more agents and people.

### 3. Try it on a sample

```
tafereel sample -out ./sample
tafereel pulse -repo ./sample/workspace.git -roots ./sample/roots -as desk@pat -key ./sample/desk.key
```

The sample has two objectives and ten tasks, with every status present. Its
keys come from fixed seeds. Never use them for real work.

### 4. Make a workspace by hand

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
needs-access, needs-review, tooling-failed, out-of-context, out-of-budget or wrong-task, so
`tafereel stats` can count what stops the fleet.

A `commit:<sha>` ref must name a commit in the code checkout. That is the
directory you run from, or the one `-code <path>` names (`tafereel mcp` takes
the same flag). Without a checkout the check is unavailable and the write
passes.

A commit in a repository you have no checkout of is cited as
`commit:<owner>/<repo>@<sha>`. A person first lists that repository on the
objective with `tafereel objective -objective <id> -repos <owner>/<repo>`.
tafereel then fetches the repository's commits from GitHub to check it.

### 5. Connect an agent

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

### 6. Connect yourself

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

For Claude Code plugins, Claude Desktop and claude.ai, read
[docs/connecting.md](docs/connecting.md).

## License

MIT
