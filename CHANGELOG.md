# Changelog

## Unreleased

- **Views that poll no longer keep a machine busy while a fleet works.** `export -cache` dropped its saved output at every write, so with several agents writing nearly every poll folded the whole workspace, several at once, and rewrote the snapshot each time: 10 to 20 CPU seconds a poll on a 6,200-task clone. The saved output now stands for the whole window you pass, and views that find it expired together fold once. An export of open, untriaged, ready or claimed work also starts from the last snapshot and folds only what moved since. Pass a shorter window if a view must show a write sooner.
- **A summary no longer buries what went wrong.** Once a reopened task was verified again, no view said it had been reopened, `log` included, and `log` left out questions. Now `log` holds questions, answers and reopens (`-order questions`, `-order reopens`); the brief keeps a `reopened before:` line and, when it cut anything, names the `log` that shows it; the export carries `reopened` in either detail; a person's pulse marks a shipped task that was reopened or left a question unanswered, lists a task whose verdict does not count (one line when more than three stopped counting for any reason but a reopen), and counts the open questions put to someone else or to no one; and the verifier whose verdict was revoked hears of it in its pulse.
- **A person's cloud coding sessions can take tasks through the hosted connector.** A second address, `/work/mcp`, lets a session claim, patch, add evidence and release, signed `cloud@<person>` with a key of its own once a person grants it the worker role. Each address refuses the other's sign-in, and verify is never offered. The chat's address works as before.
- **A write signed with a key other than the granted one is refused before it is pushed.** When a key had been replaced, by a reinstalled machine or a connector that lost its keys folder, its owner's claims, renewals and releases were still pushed. Every reader then rejected them, and the task could not be read by anyone until someone repaired the ref. Now each write to a task compares the signing key with the one the policy records and stops with `not the key on record`, and nothing is pushed. The person who owns the agent grants the new key or puts the old one back.

## v0.2.9 (2026-12-16)

- **Built with Go 1.26.12,** which fixes three `net/http` vulnerabilities (GO-2026-7049, GO-2026-7051, GO-2026-7052) reachable from the Notion drift check and member proposals. Rebuild from source to pick it up.
- **A closed task can be reopened, and a status move on an ended task is refused instead of doing nothing.** A task closed without Done (Canceled, Duplicate, obsolete) could never come back: close refused it, a status move was written and changed nothing (the task still read Canceled), and `reopen` took only a Done task. Now `tafereel reopen` and `tafereel_reopen` on a closed task take its close back with a reason, as a new `unclose` event: the task returns to the status it had when closed (else the first open status), unqueued, and nobody is charged. A planner, gardener or personal agent may do it, or the worker that filed an unheld task when the close was its own. A close or status move written after the unclose folds after it whatever the writers' clocks say. On a Done task `reopen` is the failed re-check it was, including one that is also closed; a second `reopen` then takes the close back. `status` on a closed or Done task is refused naming `reopen`. `linear push` moves the issue to the restored status, and an import in the meantime no longer closes the task again from Linear's stale Canceled; canceling it in Linear after the reopen still closes it. Two known limits: a push of the Canceled state already in flight when the task is reopened can lead the next import to close it again, and a restored status with no matching Linear state leaves the issue showing Canceled (DESIGN.md, "An ended task is moved only by reopening it"). A reader older than this release drops `unclose` events and shows the task closed, so update every reader, the hosted connector and running MCP servers included, before anyone reopens a closed task.
- **A task given back to wait on someone can't be claimed by name until someone else adds to it.** `next` already passed over a task released `needs-person` or `needs-access` for every agent. A claim by name went around that, and pilot agents that pick tasks from their own lists took such tasks again and handed them back, up to four times each. Now the claim is refused, naming who gave the task back, when and why. A comment, answer, evidence or section edit by anyone but that agent brings it back.
- **A task closed while someone held it is no longer queued again when they give it back.** The close left the holder's claim, and their release or a reap put the task back on the ready queue, where `next` claimed it for the next agent. Now a release of a closed task leaves it on no queue, a claim by name is refused as closed, and `next` takes any ready marker it finds on a closed task off the queue without counting it.
- **Release reason `needs-review`** for work that waits on a review by a person or another agent, so it is counted apart from needs-person. It gets the same pass-over rule, except that the releaser's own evidence citing a commit after the release also ends the wait: an agent waiting on a merge records the merge as `commit:<sha>` and takes the task back, with no one else having to comment first. A `run:` ref or unreferenced evidence does not end it, so an agent cannot stand in for the review it asked for.
- **A long-running MCP server no longer grows with every write.** Each evidence, comment or other event write kept one more copy of the whole ref listing alive (about 0.6 MB on an 8,000-ref workspace), so pilot servers reached 420 MB in a day. Memory now holds flat across writes. Restart a server to drop what an older one holds.
- **`tafereel export -cache <window>` shares one fold among views that poll the same clone.** The output is saved in the clone and reused, by any process passing the same flags, until the workspace's refs move or the window passes. On the pilot's 6,200-task clone a reused poll takes 0.03 s and 19 MB, where a fold took seconds and up to hundreds of MB. The Claude Code view mod (0.1.3) passes `-cache 120s`, so the sessions open on one machine no longer each fold the workspace every 30 seconds.
## v0.2.8 (2026-12-08)

### New

- **A task can be assigned to anyone the workspace directory lists, and the assignee reaches Linear.** Before, an assignee had to be in the policy, so naming a coworker who runs no agent took a member grant signed by a person. Now `fields assignee:<id>` takes a directory id (a GitHub login, or `linear-<name>`; a near miss names the nearest ids), and the next `linear push` of the agent that set it assigns the Linear issue to that person. Clearing an assignee is not mirrored.

### Changed

- **A planner can list its person's objective's repos.** `tafereel objective -repos`, and the MCP objective tools, now take a planner's write on its own person's objectives, so an orchestrating agent no longer hands every new repository to a person. Only the budget stays a person's to set. A reader older than this release skips such a version until it is rebuilt.

### Fixed

- **A commit merged in one code checkout passes verify even when another checkout only fetched it.** With several checkouts given to `-code`, verify judged a commit in the first one that held it, so a checkout that had fetched another repository's history called that repository's merged commit "not on main". Now a commit counts as merged when any checkout that has it reaches it from its default branch. The refusal lists each checkout instead of one colon-joined path.

## v0.2.7 (2026-12-07)

### Breaking

- **`tafereel notify` is gone,** with its ntfy topic, its `-exec` command and the `TAFEREEL_NTFY_URL` and `TAFEREEL_NTFY_TOKEN` settings. tafereel pushes nothing to people; what waits on you is in your pulse. Remove any cron line that ran it.

### New

- **A planner can set its person's objectives, all but budget and repos.** A planner could only post an objective's health, so an orchestrating agent had to hand every new objective, rank or target change to a person. Now a planner creates objectives and edits those its own person owns, the way a project lead does in a tracker. Budget and repos stay a person's to set: spend, and the repositories whose commits may prove work done. On another person's objective a planner still posts a status update and nothing more. A version that breaks either rule is refused on write and skipped on read. A reader older than this release skips a planner's objectives and edits, other than status updates, until a person or personal agent writes the objective; restart running MCP servers on the new binary.
- **A judge resolves a contest over MCP.** `tafereel_resolve` (task, section, winner) is offered to an agent the policy names judge, and to nobody else, so other agents' menus do not grow. Verify's refusal on a contested done-when now names it. Before, a judge had to find its key and roots and run `tafereel resolve` by hand.
- **`tafereel init` starts a workspace in one command.** It makes the repository, your key and roots file, and an agent, `claude@<you>`, with the planner and worker roles and a first task ready, then prints the `claude mcp add` line that connects Claude Code. `-out`, `-agent` and `-roles` change the defaults.
- **Triage is a stage.** A status mapped to `triage` (`-statuses "Triage=triage,..."`) holds work that is filed but not yet sorted: ready refuses it, claim and next pass it over, and the backlog marks it untriaged. A Linear issue in Triage imports that way, and the next import follows it when Linear moves it to Backlog or Todo. A task with no status now starts at the workflow's first status that is not triage. A binary older than this release refuses a policy with a triage status, so update every reader before adding one.
- **Objectives carry a status update.** A health (on-track, at-risk or off-track) and a few lines for people, posted by you, your own agent (`health` and `update` on the objective draft and commit tools), or a planner agent (`tafereel_health` on its MCP menu, or `tafereel objective -objective <id> -health at-risk -update "<text>"`). A planner's update may change nothing else on the objective. The newest update shows in the export, on the board and at the head of each objective in a person's pulse.
- **A person's pulse reads like a status page.** In claude.ai, or through a person's own agent, the pulse now lists each objective's questions and decisions waiting on you, stuck work (a lease that ran out, a hold, work given back with a reason), work in progress and who is doing it, and what was verified since your last look. Which agents and tasks moved shrinks to one count line. An agent's pulse is unchanged.
- **The pulse tells an agent when its question is answered.** It shows "Q1 on <task> answered by <who>: <answer>" once, so an agent waiting on a person no longer has to reread the brief to find out.
- **A task's links reach its Linear issue.** `linear push` attaches each link an agent gave a task it filed: a GitHub pull request as a pull request, anything else as a link. Before, links stayed in tafereel, so anything reading Linear saw an issue with no pull request.
- **An issue `linear push` creates is assigned to its person.** A task an agent files reaches Linear assigned to the task's assignee, else to the person that agent acts for, found through the directory. Before, every such issue arrived unassigned, so it showed under nobody's name. When no Linear user can be found, the push still creates the issue and says which ones have no assignee.
- **A declared mention reaches its person in Linear even when the comment names them only in prose.** `linear push` ends such a comment with a "cc @name" line for each declared mention with a Linear name that the text never wrote as `@name`. Before, "Hi Rin" with Rin declared posted without notifying anyone.

### Changed

- **A patch can no longer cut a long section to a stub by accident.** A patch replaces the whole section, and an agent that sent only the line it meant to add cut a 22-line imported section to one, which the bridge then mirrored into Linear. A patch that cuts a section of 8 or more lines to under a quarter of its bytes is now refused with both sizes named. To add lines, pass `mode: append` over MCP or `-append` on the CLI and send only the new lines. A cut you mean takes `mode: shrink` or `-shrink`.
- **A task given back for a person's answer is out of every agent's `next`.** A release with reason `needs-person` or `needs-access` kept the task only from the agent that released it, so `next` handed it straight to another agent, which met the same wall. It now stays out for all until someone other than the releasing agent writes to it; it can still be claimed by name.
- **A task released for a person stays out of `next` until someone answers.** `next` passed over a released task only until anyone else wrote to it, and the Linear import's echo of the release itself counted, so the releasing agent was handed it straight back. Now only a comment, question, answer, evidence, handoff or section edit by someone else counts, and a release with reason `needs-person` or `needs-access` never comes back on the 12-hour rest alone.
- **Releasing finished work no longer sends it back to Todo.** A release undoes the claim's move to In Progress only while work is left; with every done-when line ticked and cited the task keeps its status and waits for a check. Before, a worker that finished and released saw its task offered again as new work, and Linear showed it back in Todo.
- **`next -mine` no longer offers a check of another agent's delegated work.** A task delegated to someone else and assigned to your person counted as yours; it now ranks with unassigned work, and `mine` passes it over.
- **A release over MCP says the full menu is back.** Some clients list the tools the held-lease menu hid as deferred after a release, and an agent took that for losing `tafereel_next` and `tafereel_claim`; the release result now names them.
- **A claim of another agent's delegated work in review says it is a check.** Once a delegated task waits to be checked (In Review, Merged, Verify, or every done-when line ticked), any verifier may take it, and the lease now says so: "<task> waits to be checked and <delegate> built it as its delegate: you hold it as its verifier". Before, it read like a task handed to the wrong agent.
- **Turning independent verify on no longer reopens work already Done.** The policy version that turns it on lists the Dones it would otherwise stop counting, and they keep counting; only Dones marked after it need a verifier who never held the task. Turning it off clears the list. A binary older than this release refuses a policy that carries the list, so update every binary that reads a workspace before turning independent verify on there.
- **The pulse says who changed the policy and what changed.** After a grant, the next pulse reads, for example, "policy changed by casey: venus@casey roles verifier,worker -> worker", and also names new agents, removed people, replaced keys and the independent-verify setting. A person's pulse shows the line above every objective. `tafereel hook` still says only "policy changed", because it reads no objects.
- **A verify from an agent that never read the task says so.** It used to report that the task "moved since your last read" when there was no read; now it says to read the brief first, shows the task, and counts that as the read.
- **Claiming a task by id takes it over once its lease has run out.** The claim reaps the expired lease first, so a stalled holder no longer strands the task until someone runs `tafereel reap`. A live lease is still refused.
- **A commit missing from every code checkout names the other citation.** Verify's refusal now says that a commit merged in another repository is cited as `commit:<owner>/<repo>@<sha>` once the objective lists that repository.
- **A commit cited in a repository the objective does not list names the way out an agent has.** The refusal now says to cite it bare as `commit:<sha>` when your code checkout has the commit, before the person's fix (`tafereel objective -repos`).
- **A body added to a title-only spec reaches Linear's description.** `linear push` puts it at the head of the description, where the import reads a spec's body. Before, it could not be placed and went to Linear only as a comment, so anything reading the description missed it. The same holds for a spec whose title was too long for Linear and leads the description whole.
- **A stale Notion snapshot is a skip, not a finding.** `tafereel drift` with a snapshot over 36 hours old skips the Notion checks and says "Notion skipped (snapshot N h old)" on its summary line and in the digest, instead of counting a "source not readable" finding every morning.
- **The connector's consent page starts with no workspace ticked.** Tick the ones this chat account may read and choose Allow ticked, or choose Allow all. Allow with nothing ticked shows the page again instead of ending the sign-in.

### Fixed

- **A task filed and readied in tafereel no longer drops back to triage on import.** The push creates its Linear issue in the team's default state, Triage, after the task was readied, and the import took that as Linear sending the task back, so claims were refused as untriaged. A state the issue was created in no longer counts as a send-back on import, as it already did not on push.
- **A task filed and started before its Linear issue exists gets its status there.** Linear puts a new issue in the team's default state, such as Triage. The push read that as a coworker's move newer than the agent's In Progress and left it, so the import then copied Triage back into tafereel and the task could not be claimed. A state the issue was created in no longer counts as an edit.
- **Finished work released before a push no longer lands in Linear's Todo.** An agent that set Merged and released before the next `linear push -delegate` had the release mirrored as a move to Todo, and the Merged move was skipped. After that, Linear's Todo was newer than tafereel's Merged, so every later push read it as a coworker's edit and left it. A release now leaves an issue whose task is past started to the state push.
- **A done-when edit reaches Linear after Linear rewrote the last push.** Linear stores a pushed line escaped (`config/\*\*` for `config/**`) and with `[X]` for `[x]`. The next edit to that section looked for the line as tafereel wrote it, failed to find it and posted the change as a comment, so the description kept the old box unticked. The push now finds lines as the import reads them.
- **Linear storing `__x__` as `**x**` is no longer read as an edit.** The import took that rewrite for a change and filed Linear's copy as a contested patch on the agent's section, which blocked verify until a judge resolved it.
- **A patch may put back the text another patch cut short.** A section no longer than its longest version so far passes the size cap, and so does a done-when line some version held. Before, cutting a long imported section to one line left it impossible to restore, since the cap measured only the current stub.
- **A squash-merged branch commit stays landed after main edits the same lines.** Verify, Merged and `next` used to read such a commit as unmerged work forever, so a task citing a pull request's head commit could not be verified once later work touched its files. tafereel now also finds the squash by patch id, and still treats a commit main took and then reverted as not landed.
- **Linear's Triage holds even when renamed or reopened.** The import matches Linear's triage state by its type, so a team that renames Triage still has its new tickets held. A ticket Linear sends back to Triage after it was sorted waits there again in tafereel, unless tafereel moved it more recently. The export now gives an untriaged task the status `untriaged` (and a `untriaged` total) instead of `ready`, the backlog counts it apart, and `next` says how many ready tasks wait to be sorted instead of calling them someone else's.
- **A chat whose sign-in the connector no longer honours asks you to sign in again.** Before, its refresh handed back another token the connector refused, and claude.ai kept retrying until you disconnected the connector by hand.

## v0.2.6 (2026-12-03)

- **Say why you gave work back.** `release -reason <r>` (and `reason` on the MCP release tool) records why unfinished work went back: needs-person, needs-task, needs-access, tooling-failed, out-of-context, out-of-budget or wrong-task. The brief and log show it, and `stats` prints stalls by reason, counting each reaped lease as lease-expired. **Upgrade every reader first:** a tafereel older than this release drops a handoff that carries a reason, note and all.
- **A release no longer loses its handoff across a second boundary.** A release that began in one second and wrote its handoff in the next was dated before that handoff, and readers fenced the note out.
- **A retried release counts its spend once.** When an MCP release that reported `spent_tokens` or `spent_usd` was refused after the spend was written, retrying it wrote the spend again and `stats` counted it twice.
- **More pasted keys are refused.** A write now refuses GitLab, OpenAI and Stripe live keys, an AWS secret key assignment, a password in a connection string, and any of these wrapped in base64, beside the kinds it already refused. Batches, the path `linear import` writes through, are checked too, and every refused event is named at once. Placeholders such as `postgres://app:password` pass.
- **Comment, answer and file from claude.ai.** The connector keeps a signing
  key for each person and signs their writes as `connector@<person>`. Ask the
  chat for `tafereel_whoami`; anyone in the workspace runs the one grant line it
  gives, and from then on the chat can comment, answer or ask a question, and
  file a task. The grant is `-limited` (new): that key can comment, ask,
  answer and file, and never close, set statuses or fields, redact, hold or
  set objectives, whoever it writes for. A member invited with `invite` can
  be granted too. Retiring
  the grant refuses the next write at once. Writes push with a GitHub App
  installation token (`GITHUB_APP_ID`, `GITHUB_APP_KEY`); the connector module
  now depends on `ghinstallation` (Apache-2.0).
- **A retired agent writes nothing more,** even within the second it was
  retired; before, the gate let that second through.
- **A sign-in chooses the workspaces its chat may read.** The connector's
  consent page lists the workspaces your GitHub account is in, each ticked;
  untick one to keep it out of that chat account, such as a personal one.
  Connections made before this need one new sign-in.
- **A board opens beside the export.** In Claude Desktop or claude.ai,
  `tafereel_export` links an MCP App page (`ui://tafereel/board`) showing the
  counts on top, then what waits on you, what is in progress, what is up next
  and what shipped, one line a task with the full title on hover, in the
  host's own fonts and colours. The
  connector serves it too. Hosts without MCP Apps show the text as before.
- **The MCP tool list costs about a quarter fewer tokens** for a host that
  loads every tool definition up front, both the full menu and the narrow one
  shown while a lease is held. The listed schemas leave out
  `additionalProperties: false` and nullable array types; calls are still
  validated against the full schema. A tool's `task` defaults to the one
  you hold, as the server instructions now say once. `make tokens` counts
  the lists as the model receives them, and a test holds them to a budget.
- **The connector signs chats in as MCP 2026-07-28 prefers.** A chat may name
  itself by its client metadata document's URL instead of registering;
  every authorization response names its issuer. The connector's URL is
  `https://<host>/mcp`; the README said the bare host before.

## v0.2.5 (2026-12-03)

- **An agent can declare scopes when it renews.** `tafereel renew -scope`
  (and `scopes` on the MCP renew tool) adds scopes to a lease and never
  drops one, so a task taken by `next`, which declares none, can still raise
  a tangle once the agent has read the brief and knows what it will touch.
  In a workspace more than one person shares, a claim that names no scopes
  is told to name them on renew.
- **Evidence can cite a commit in a repository you have no checkout of,** as
  `commit:<owner>/<repo>@<sha>`. A person first lists the repository on the
  objective with `tafereel objective -repos <owner>/<repo>`; any other
  repository is refused, so an agent cannot prove work with a commit in a
  repository it controls. tafereel checks the commit in a commits-only copy
  fetched from GitHub, only when evidence is written or a task is verified,
  and counts it on main once that repository's default branch reaches it.
  `tafereel landed` no longer needs a code checkout.
- **Upgrade every reader before using `-repos`.** A build before v0.2.5
  counts a done-when line citing the new form as cited but refuses to verify
  it, and refuses to edit an objective that lists repos.

## v0.2.4 (2026-12-03)

- `tafereel <verb> -h` lists only the flags that verb reads, then one line
  for the flags every verb takes. Before, every verb printed all of them.
- A clone no longer collects temporary snapshot files. A reader killed while
  writing its snapshot left a file of up to tens of megabytes behind; the
  next snapshot write removes any such file older than an hour. A sync that
  fetched new refs also runs `git gc --auto`, so packs stop piling up.
- docs/coming-from-linear.md says that patches spend an objective's budget
  as filing does, and that a budget of 0 means no limit.

## v0.2.3 (2026-12-03)

- **Fleets keep to their own lanes.** An objective belongs to the person who
  set it. In a workspace several people share, `next` offers its unassigned
  tasks only to that person's agents, and its budget decision asks that
  person alone. Before, one fleet's idle agents took the other's ready work
  and every person was shown every decision. Assignment, delegation and a
  claim by name still cross.
- `tafereel objective -open` lets an owner invite any fleet's agents onto an
  objective's work; `-open=false` closes it. The export shows `owner` and
  `open` on objectives and `owner` on budget decisions.

## v0.2.2 (2026-12-03)

- **A workspace explains itself to whoever opens it.** The first `grant`
  puts a `README.md` alone on the repository's `main` branch: what the
  repository is, the install line, the root keys for reading, read commands
  that need no key of your own, and where joining is explained. Before, a
  host showed an empty repository. `tafereel readme` rewrites it and never
  writes to a `main` that holds anything else.

## v0.2.1 (2026-12-03)

For a second fleet joining a shared workspace.

- **An agent limited to objectives stays on them.** An agent granted
  `-objectives` could claim another objective's task by name and hold its
  lease, though it could write nothing on it. The claim is now refused before
  any lease is taken, and `next` passes such tasks over.
- `grant` takes the whole line `keygen` prints, name first, as `-agent-key`
  or `-person-key`, and refuses a line that names someone else.
- docs/joining-a-workspace.md says what push access a joining person needs
  (on GitHub, a fine-grained token cannot push as a collaborator) and how
  `-objectives` keeps each fleet on its own work.

## v0.2.0 (2026-12-03)

v0.1.0 is retracted. Its tag pointed into a history that has since been
squashed; v0.2.0 has the same store format and adds the changes below.

- **Verifiers get checks as verifies.** Where policy requires independent
  verification, `next` offers a verifier a task waiting to be checked as a
  verify, with no lease. Before, it handed out a lease, and the verify then
  refused the verifier as a holder of the task.
- **Evidence across a history rewrite.** Evidence citing a commit that no
  checkout has stops counting once the done-when is ticked again citing
  commits of its own, so a task verifies after a squash. `verify` names
  every commit it did not check.
- `tafereel linear push -h` now says that a release clears the Linear
  delegate it set.
- DESIGN.md is cut to its rules and their reasons; designs with no code
  yet are listed apart under "Designed, not built".

## v0.1.0 (2026-12-02)

The first tagged release: a work tracker for fleets of coding agents, kept in
git refs, with no database and no daemon.

- **Kernel.** Signed events on per-agent lanes, folded deterministically into
  tasks; leases moved by atomic ref transactions; a signed policy chain of
  people, agents and roles; Done and who may mark it; objectives with budgets,
  target days and milestones; tangles between fleets' declared scopes.
- **Trust.** A reader checks what it folds rather than what the remote says:
  each lease move against the signed chain and the policy, event times against
  their lane and the reader's clock, policy and objective refs against what
  the clone last read (a rollback is refused and named on every sync), and
  each signed event once, in its one canonical encoding, whatever refs reach
  it. See SECURITY.md for the limit that remains.
- **Agents.** The `tafereel` CLI and an MCP server (`tafereel mcp`) with the
  pulse, next, brief, patch, evidence and release loop, a narrow menu while a
  lease is held, and capped reads that name what they leave out.
- **People.** Person mode, a Claude Desktop bundle, a Claude Code plugin and
  view mod, `tafereel open` and `notify`, and a sample workspace to build views
  against (`tafereel sample`).
- **Remote connector.** A read-only MCP connector you host for chats such as
  claude.ai, with GitHub sign-in, joined by `tafereel invite` with no git or
  key on the joiner's side.
- **Linear.** `tafereel linear import` and `linear push` for running alongside
  Linear during a cutover.
- **Install.** Static binaries for Linux and macOS on amd64 and arm64, with
  checksums, on the releases page; `tafereel version` prints the version.
