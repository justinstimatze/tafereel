# tafereel: guide for coding agents

`AGENTS.md` is a symlink to this file. Edit this one.

## What tafereel is

tafereel is a work tracker for fleets of coding agents, built for the agents.
Agents hold every role at the task level: planner, worker, verifier, judge,
gardener, reconciler and auditor. People set objectives, set policy, answer
decisions and read a dashboard. All state lives in git refs:

- **Per-agent lanes** hold signed events.
- **Claim refs** are moved by atomic transactions.
- **A signed policy chain** says who may do what.

Everything else is folded from those. There is no database and no daemon;
the store stays in git (DESIGN.md "The store stays in git").

Read `DESIGN.md` before changing anything: the model and every decision
behind it. Start with "Premises" and "What is deliberately not in it".
Open work is tracked in tafereel itself, in the `tafereel-issues` workspace.

## Layout

```
cmd/tafereel/            CLI over the kernel (version, keygen, grant, readme, file, patch, fields, status, ask, answer, comment, redact, dump, restore,
                   evidence, handoff, resolve, ready, claim, next, renew, release, reap, landed, audit, reopen, stats,
                   verify, show, pulse, brief, diff, log, open, notify, search, export, sample,
                   enroll, invite, members, directory sync, linear import, linear push, mcp, hook)
internal/sshsig/   in-process OpenSSH signatures (ed25519), and the split of a
                   git commit into its signed bytes; git and ssh-keygen
                   accept them
internal/kernel/   members and their hashed aliases (members.go); events and lanes (event.go, lane.go; batch.go writes many
                   events in one pack), the fold (fold.go) and its per-task
                   order (order.go), folding only touched tasks again (refold.go),
                   objectives and budgets (objective.go), leases (lease.go),
                   tangles between fleets' declared scopes (tangle.go),
                   the cached reader (reader.go) and its slim mode for the
                   MCP server (slim.go), the README a workspace's main branch shows (readme.go), policy and roles
                   (policy.go), Done and who may mark it (done.go), task fields
                   (fields.go), named statuses (status.go), open
                   questions (questions.go), comments (comments.go), who a comment may mention beyond the policy (directory.go), a person's hold on a task's work (hold.go), reopening Done after a failed re-check (reopen.go), free
                   text kept apart from signed events and its redaction
                   (text.go, redact.go), the workspace as JSON lines
                   (dump.go), git plumbing
                   (git.go), remotes and sync (remote.go)
internal/derive/   adapters that turn red checks, stale PRs, stranded branches or a gaps file
                   into gaps for kernel.Derive, read through gh
internal/linear/   the Linear import: a GraphQL client (client.go,
                   fetch.go), the writes worked out from the fold (plan.go),
                   and the gate-checked apply with its cursor (apply.go);
                   push.go writes agents' work back to imported issues
internal/gate/     every check on a write, verify or ready, shared by the CLI
                   and MCP so both refuse the same things
internal/mcpserver/ the MCP server over stdio for one agent; the narrow menu
                   while it holds a lease
internal/view/     what agents read: capped, deterministic pulse, brief, diff
                   and log with omitted; the export a view is built
                   from (export.go, schema in docs/export.schema.json; as
                   JSON lines on the CLI, lines.go);
                   per-agent read state (store.go) and what is addressed to each
                   reader, and pushed to a person by notify (inbox.go); search over every task (search.go); what stands open under an objective for a person (open.go); the audit draw (audit.go)
connector/         the remote MCP connector for hosted chats: its own
                   module (go-oauth2 for sign-in, GitHub as the login),
                   serving the hosted menu per signed-in person
                   across the workspaces its sign-in ticked (route.go, scope.go),
                   signing writes with a key it keeps for each person (keys.go)
                   and pushing them with a GitHub App token (app.go)
bench/             the git-mechanics benchmark behind docs/pressure-test-*,
                   and render, which writes what each verb shows an agent
bench/tokencount/  counts those tokens (its own module, so tafereel's go.mod stays
                   free of the Anthropic SDK)
```

## Commands

```
make check          # gofmt check, go vet, go test
make test           # go test ./... -count=1
make big            # the 10,000-event incremental-read measurement (about 2 min)
make tokens         # per-verb token counts; key in ~/.config/tafereel/.env (mode 600)
make build          # bin/tafereel, its version from the git tag
make dist           # release tarballs for linux and darwin, amd64 and arm64
go run ./bench race -k 50 -trials 20      # see bench/main.go for every test
```

You need Go 1.25 or later and git 2.43 or later. `ssh-keygen` is optional:
the tests that check interop with OpenSSH and `git verify-commit` skip
without it.

## Conventions

- **The core is Go standard library only.** `internal/kernel`,
  `internal/view` and `internal/sshsig` import nothing outside the standard
  library and each other, and `TestCoreImportsOnlyTheStandardLibrary` fails
  if they do. The one outside module is the official MCP Go SDK
  (`github.com/modelcontextprotocol/go-sdk`), confined to
  `internal/mcpserver` and the binary that links it, because MCP is a
  protocol layer we should adopt and not write. Add nothing else to
  `go.mod` without the maintainer's agreement.
- **Git through plumbing only.** Use `hash-object`, `mktree`, signed commit
  objects, `index-pack` for a batch and `update-ref` transactions; never a
  worktree or the index. Every
  git call goes through `Repo.git`, which sets `GIT_CONFIG_GLOBAL=/dev/null`
  so the machine's signing program, hooks and aliases cannot touch tafereel's
  commits. Every child process (git, gh, a notify command) gets
  `kernel.Environ()`, never `os.Environ()`, so no secret tafereel reads
  reaches it; a new secret variable goes in `secretEnv`.
- **Exclusive transitions are ref transactions.** Each is conditioned on the
  exact oid that was read, and each moves the task's head
  (`refs/tafereel/head/<task>`), read before the task's state. A new marker's
  parent is that head, so the lease history stays whole. Write them through
  `transact`, which pushes to the remote when there is one; outside
  `lease.go` and `remote.go`, never call `update-ref` directly. Everything
  else is append-and-fold. Do not add a shared ref that moves outside such a
  transaction.
- **The fold is deterministic in the set of events.** Same events, same
  bytes, whatever the order. Never overwrite: supersede, keep conflicts as
  contested, and check authority against the current policy.
- **Test names state the contract.** A guard counts only if its test turns
  red when the guard is removed. Every guard so far was mutation-checked by
  hand. Do the same for new ones, and name the test and the mutants killed
  in the commit message and the task's evidence.
- **CLI tests never see the runner's tafereel settings.** `TestMain` in
  `cmd/tafereel/main_test.go` clears every `TAFEREEL_` variable; a test sets
  the ones it needs on its own command, never relies on what the shell has.
- **Checks live in `internal/gate`.** A check on a write, a verify or a
  ready goes there, never in the CLI or the MCP server alone, so how tafereel
  is reached never changes what is refused.
- **Gates refuse with every reason at once.** They say "unavailable" and pass
  when their signal does not exist. They never count rounds.
- **File known gaps.** A gap worth closing becomes a task in the tracker; a
  limit kept on purpose is said in `DESIGN.md`. Neither is left for someone
  to find.
- **Docs change with the code.** When a decision in `DESIGN.md` changes,
  change it in the same commit. Tick a task's done-when line only with the
  test name or the measured number that proves it.
