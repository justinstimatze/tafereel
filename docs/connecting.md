# Connecting clients

The README connects a Claude Code session with `tafereel mcp`. This page
covers the other ways in. Every one needs a workspace made as the README
describes.

## Claude Code plugins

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

## Claude Desktop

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

## Hosted chats (claude.ai)

People with nothing installed reach a workspace through the connector, a
remote MCP server in its own Go module, `connector/`. A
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

A coding session in the cloud gets a connector of its own: add
`https://your.host/work/mcp` as a second one, and switch that one on in the
session and the chat's one off. It can claim a task, patch it, add evidence and
release it, signed `cloud@<person>`, after someone runs the line
`tafereel_whoami` gives: `tafereel grant -agent cloud@<person> -agent-key <key>
-roles worker`. It is never offered verify, so someone else checks its work. All
of a person's cloud sessions share this identity, which holds one task at a
time. Each address refuses the other's sign-in.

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
systemd unit, a Caddyfile and `deploy.sh`, which builds the binary and hands
it to the host's `receive-connector`, which swaps it in (keeping the previous
one); `deploy.sh` then checks `/mcp`. Give a deploy key a forced command
(`restrict,command="sudo /opt/tafereel/receive-connector"`) and it can deploy
and do nothing else; tafereel's own release workflow deploys
mcp.tafereel.dev that way on every tag.
