# Design

What tafereel is, the rules it keeps and the reason each holds. When a decision
here changes, change this file in the same commit. History of how the design
got here lives in git and `CHANGELOG.md`.

## Premises

1. **Agents are the only readers and writers below the objective level,** and a
   planner agent may write its own person's objectives too, all but the budget. Every
   format, read path and write path is shaped for an agent's tokens and round
   trips. Markdown exists only in exports.
2. **People act in exactly three places:** objectives, policy and decisions.
   Everything else is a dashboard they read.
3. **Clutter costs budget.** No person reads tasks, so agents may file freely.
   Every task is paid for by an objective's budget and expires unless something
   keeps it alive.
4. **Every check a person used to make becomes a role an agent holds, under a
   key that cannot also do the work it checks.** Accountability is structural.
5. **State is derived, never typed.** Anything a system can report (a PR's
   state, a CI run, a deploy, a flag) comes in as a signed fact from that
   system. Anything else is folded from the event log.

## The human surface

| Input | What it holds | Who writes it |
| --- | --- | --- |
| **Objective** | outcome; Done-when as runnable checks or a falsifiable bet; budget (tokens, dollars); priority; target day and milestones; constraints | a person, or their planner for all but the budget |
| **Policy** | fleet rules, each with its enforcement and a test that goes red without it | a person |
| **Decision** | an answer to an objective-level either/or the agents compiled: two objectives conflict, a budget is spent, a target day passed, a value call | a person, when asked |

The objective is the **boundary object** between people and agents (Maggie Appleton): people read its outcome, bet and budget as prose; agents read the same objective as checks, constraints and scopes. The dashboard is read-only apart from the three inputs and never shows a task list.

## Participating from a personal agent

A person's own agent may be a chat on a phone with nothing installed. It can ask
what is going on and manage objectives, cheaply and safely.

**It acts as the person, at the person's level, and no lower.** It holds a
delegation from the person, marked `personal`, scoped to the human surface:
query anything, draft and change objectives, edit policy if the person may,
answer decisions, file, close, set statuses and fields, hold and unhold a task.
It cannot claim, patch or verify. Every write reads `<agent> via <person>`. A
policy version that gives a personal delegation a task role is refused, so the
limit sits in the policy chain and not in each verb.

**Entry points.** A remote MCP server for hosted chats (`connector/`, GitHub sign-in; reads, and a person's comments, answers and filings once granted), a local MCP server and the CLI, and a one-file skill (`deploy/claude-code`). A person's agent can build its own views from the export (`docs/building-views.md`). One page ships with the servers, as an MCP App: `tafereel_export` names `ui://tafereel/board` in its `_meta.ui.resourceUri`, and a host that renders MCP Apps (Claude Desktop, claude.ai) shows the decisions waiting, what shipped and the totals beside the result. The host hands the page the tool's result; the page fetches nothing and sets agent text as text, never HTML. Hosts without MCP Apps ignore the link.

`tafereel mcp -personal` gives the reads, the export, hold and unhold, and objective draft and commit. **Writes are draft then commit**: only `commit` binds, it needs the draft's id, is marked destructive so the host asks the person, and syncs first, refusing when the remote is unreachable. `-clone <url>` keeps a bare clone with a token held only in the environment of each network call; tasks live in their own repository so that token reaches nothing else.

**Delegations can be narrowed.**

- `grant -agent X -objectives a,b` limits an agent that speaks for one project (`all` lifts it). Its events count only on tasks whose objective is listed, and a filing or retarget must name one; the fold drops anything else and the gate refuses with the reason. A claim is refused before its lease is taken, and `next` passes such tasks over, so a limited agent never holds a task it could not work. Only the agent's own person changes the list. The limit lives in policy because a relay filter leaves the key able to answer anything it is handed.
- A bot planner can be capped: `-max-priority N` bounds the priority it may ready or reprioritize at, `-readies-per-day N` how many tasks it may ready per UTC day. The gate refuses past either with the cap named; the bot files the rest unqueued.

## Roles

Each role is a key. The server (or, on a host without server hooks, every
reader's fold) refuses a write from a key that does not hold the role it needs.

| Role | Does | May not |
| --- | --- | --- |
| **planner** | turns an objective into tasks; re-plans when checks or facts move | set Done; spend past budget |
| **worker** | claims a lease, does the work, writes evidence and a handoff note on release; marks its own task Done unless policy requires independent verification | verify its own task where policy requires independent verification |
| **verifier** | checks Done-when evidence from a fresh context, on a different model where policy says so; with independent verification on, the only role that sets Done | hold a worker lease on the same task |
| **judge** | rules on descopes and scope disputes; posts its reasoning | be the planner or worker of the task |
| **gardener** | merges duplicates by meaning, compacts history, expires dead tasks and rules with no failing test | change a task's Done-when |
| **reconciler** | finds cross-fleet tangles from atoms and leases; settles them agent to agent; escalates only objective conflicts as decisions | create tasks |
| **auditor** | samples Done tasks at random (`tafereel audit`, a seeded draw anyone can repeat) and checks them against the objective's intent, not only its checks; reopens one that fails, with the reason (`reopen`) | close anything, or reopen a task it verified |

The kernel also knows `directory` (writes the mention directory) and `personal` (held only by a personal delegation, never granted). With independent verification on, a key that held a task's lease cannot mark it Done, and no task's own verifier may reopen it.

## Data model

Events live in lanes, exclusive state in refs, and everything else is folded.

### Events: one lane per agent

`refs/tafereel/lanes/<agent>/<epoch>` points at a chain of commits. Each commit
is one event; its tree holds the JSON payload, and trailers (`Tafereel-Kind`,
`-Task`, `-Objective`, `-Fence`, `-Base`) carry the fields a reader filters on.
Only the lane's owner appends, so every push is a fast-forward of a ref nobody
else writes.

**Each signed event counts once, whatever refs reach it.** A reader reads only refs shaped `<agent>/<epoch>` (plain decimal) or `<agent>/text`, names any other ref under `refs/tafereel/lanes/` as dropped, and folds an event once by commit id. Only one encoding of a signed commit is read, so a re-armored copy is dropped.

**One identity writes through one clone.** Appends are conditioned on the tip read, so a loser rebuilds on the new tip and retries with a doubling random wait for up to 5 s. Two clones writing as one agent fork the lane: a sync that finds its lane forked keeps its own events, fails naming the lane, and never publishes them.

### Short names

A task can carry a short name such as `ACME-4131`. `refs/tafereel/ids/<name>` holds the task id, created by a ref transaction conditioned on its absence, so a name names one task and a lookup reads one ref. A second filing naming a held name is filed without it. Every verb that takes a task takes its name.

### Fields

A `fields` event sets what describes a task apart from its content and lifecycle: priority, assignee, delegate, cycle, project, milestone, parent, due date and estimate (one value each), and labels, related, blocks, blocked-by and links (sets). The set is fixed in `kernel.ScalarFields` and `kernel.ListFields` and every value is checked. The last write in fold order wins, applied whole or refused whole. Moving an assignee or delegate off someone other than the writer needs `take_over`. Under a policy an assignee is a person, member or agent in it and a delegate is an agent (`<agent>@<person>`).

**Members.** A member is an id (a lowercased GitHub login), a display name and aliases, with no key: it can be assigned and shown and signs nothing. Aliases (an email, a Linear name) are stored as SHA-256 of the lowercased text so a policy everyone reads holds no address in the clear. One alias names one member or agent.

**The directory.** Being mentionable is wider than being assignable. `refs/tafereel/directory` is a chain of signed versions of the whole entry list, written by `tafereel directory sync` under the `directory` role. A comment may mention an entry, and a task may be assigned to one, with no policy change; an entry is never a signer, claimant or delegate. An entry assigned a task is someone who runs no agent here, such as a coworker on Linear: no agent takes that task by `next`, and the push mirrors the assignee to Linear. The sync writes nothing for an org that lists no members, so a token that lost its scope cannot empty the directory.

### Named statuses

A workspace names its workflow in policy (`grant -statuses`), each name mapped to a lifecycle stage (triage, open, active, done or closed; a closed one names its close outcome). Without one, Linear's default set applies. A `status` event records a name and the last stands. A task whose status is in the triage stage is filed but not yet sorted (`Task.Untriaged`): ready refuses it, and claim and next pass it over, until a move takes it to another status. A task with no status starts at the first status that is not triage, so only an explicit move, such as the Linear import of an issue in Triage, puts work there. The import matches Linear's triage state by its type, since a team has one and may rename it, and every other state by name. It follows Linear's state out of a triage status; once a task has left triage, its status is tafereel's, except that Linear sending it back to triage after tafereel last moved it puts it in triage again (an agent holding it keeps its lease). The export gives such a task the status untriaged rather than ready, and `next` counts it apart, so no reader offers it as work.

**A name never moves a task past a check.** Done and closed names are never set
by a status event: moving to one runs verify, with every check, or close, with a
reason and that status's outcome (`Gate.SetStatus`).

**An ended task is moved only by reopening it.** A status event on a closed or
Done task is refused when written, naming `reopen`, because the fold shows a
task that has ended by how it ended and the move would change nothing a reader
sees. `reopen` (CLI and `tafereel_reopen`) takes either kind back, as two events:
on a Done task it is the failed re-check below (`reopen`, charging the
verifier); on a closed task it writes an `unclose` naming the close it takes
back (its `base`), with a reason. The fold clears the close, keeps it in the
task's `uncloses`, and puts the task back in the status it had when closed
(else the workflow's first open status), dated to the unclose; that status is
chosen when the unclose is written. Nobody is charged: a close is a planner's
call, not a check that missed. A planner, gardener or personal agent may
unclose; the worker that filed a task may take back only its own close, and
only while nobody holds the task, both when written and in the fold, so a
filer never undoes a planner's, gardener's or expiry's close. The task comes
back unqueued, for a planner to ready again. An unclose naming a close that no
longer stands is dropped, so a stale one never undoes a later close. A close or
status move written on a task that has been unclosed names the latest unclose
as its `base` (`kernel.AfterUnclose`; `base` means nothing else on those
kinds), so the fold orders it after the unclose whatever the clocks say: a
writer whose clock is behind, or a tie in the same second, never has its close
dropped as "already closed" or its move overwritten by the restored status. A
task both Done and closed (a verify that raced a close) is reopened as Done
first, revoking the verdict; it is then closed without Done, and a second
reopen takes the close back. A reader older than this change drops unclose
events, so update every reader, the hosted connector included, before anyone
writes one.

Two limits of the Linear mirror are kept, not fixed. A push already in flight
when a task is unclosed, writing Canceled for the close, lands after the
unclose; the next import then reads Canceled as newer than the unclose and
closes the task again. And a restored status that names no Linear workflow
state is not pushed (the push counts it as having no state), so the issue
keeps showing Canceled while the task is open; the import still does not
close it again, since that Canceled predates the unclose.

A workflow can be a state machine in XState's shape: each status lists exits, `on: {EVENT: {target, roles, owner, trigger, sla_hours}}`, set with `grant -workflow file.json`. Once any status has exits, a task moves only along an exit of its current status, a status with none is final, and `roles` on an exit is enforced. A status's `wait_hours` (else its shortest `sla_hours`) marks a task overdue, and the backlog lists overdue tasks first.

**Moves are judged once, when written.** The gate refuses a move and lists the open exits. The fold never re-judges moves against today's workflow, so tightening a machine never undoes a Done. Closes no status names (a gap closing, a TTL expiring) pass.

### Open questions

An `ask` puts a question on a task, optionally naming who answers; an `answer` closes it by number (`Q3`) or the ask's id. Questions are numbered in fold order and an answer is ordered after its ask, so a clock behind cannot void it. Any current agent may ask or answer, personal agents included, so it needs no task role. An answer to a missing question, or a second answer, is refused by the gate and dropped by the fold.

**A question for a person stays open until the person closes it.** `tafereel open` keeps an ask addressed to a person listed, naming who answered; only the person or their own personal agent closes it there.

**A defective check has a typed way out.** An ask may name a done-when line by number (`check`), saying it cannot be met as written. This stops a worker ticking a line it cannot honestly meet or quietly rewording it. It goes to the task's filer unless the asker names someone, and verify refuses while it is open.

**Stale ticks.** Verify refuses a tick resting on older proof: when a section other than done-when and source changed after the task's newest evidence carrying a ref, each ticked line is named until newer evidence lands.

### Comments

A `comment` is plain discussion that is neither evidence nor a handoff, with Markdown `text`, optional `mentions` and optional `reply_to`. Any current agent may comment, including a lease holder. Comments are append-only. Mentions are checked when written and never again.

**What reaches an agent.** A pulse carries a "for you" block (`view.Inbox`): comments that mention the reader, open questions addressed to it, open tasks assigned or delegated to it, and for a verifier each task `next` would offer as a verify. A person's personal agent also gets what names the person and the decisions waiting on people. Nothing the reader wrote is news to it, each entry shows once, and a pulse shows at most ten and names how many wait. A person reading through the connector or their own agent gets a different pulse (`view.PersonPulse`): per objective, what waits on them, what is stuck, what is in progress and by whom, and what was verified since their last look, with ref movement as one count line. The questions and decisions it lists are left out of the "for you" lines under it.

tafereel pushes nothing to people: no notifications, no messages, no email. Something should rarely need a person, and when it does, their pulse is where they see it.

### Exclusive state: one ref per thing

Anything that must have exactly one winner is a ref updated atomically, never an
event two lanes could both write:

- `refs/tafereel/ready/<task>` exists while a task is claimable; its marker
  commit carries priority and objective as trailers.
- `refs/tafereel/claims/<task>` points at a lease commit: holder, epoch, expiry
  (the committer date), objective.
- `refs/tafereel/done/<task>` points at the verifier's verdict commit.
- `refs/tafereel/head/<task>` moves on every transition of the task.

A **claim** is one atomic push that deletes the ready ref and creates the claim
ref; if another agent got there first, the delete fails and the push is refused.
**Renewal** and **release** are `--force-with-lease` against the lease commit last
seen. **Reaping** an expired lease is the same compare-and-swap from any agent, so
no leader is needed. A claim by id on a task whose lease expired reaps it first,
so naming the task is enough to take over stalled work. The lease epoch is the **fencing token**: an event carrying
an older `Tafereel-Fence` than the task's current lease is ignored on fold.

**Every transition moves the task's head.** A push can condition only the refs it moves, and a transition such as done needs "no claim exists" without touching the claim ref, so the head is the one ref every transition touches and any two transitions of one task conflict on it. A new marker's parent is the head, so lease history stays whole. A filing creates the head first, with a signed `filed` marker, in a transaction conditioned on its absence: of two clones filing one id, one wins and the other is refused naming the winner. Derived and imported batches reserve nothing.

**A push can land in part.** git's receive-pack drops from an atomic push every command its connectivity check failed and commits the rest, and since git 2.34 that check fails when another push deletes a ref while it scans them. A claim can so delete the ready marker and create nothing. The push reads which refs landed and sends the rest again, still conditioned on the head, so the task is claimed or another clone moved it. A process that dies between the two leaves the task on no queue: `tafereel torn` lists every task whose head and marker disagree on the remote, writes nothing, and prints for each the command that puts the marker back. A withdrawal torn the same way looks identical, so read the task before running it. A self-hosted server avoids the cause with `GIT_REF_PARANOIA=0` in receive-pack's environment.

**The lease history is checked on read.** A reader walks each task's head back
through its markers and keeps a marker only when it is a move tafereel makes from
the marker before it, signed by an agent the policy allows to make it:

- a claim follows a ready marker, by a worker, one epoch above that marker and
  every epoch already kept;
- a renewal or release is by the holder of a kept lease;
- a reap is by any agent in the policy, at or after the lease's expiry;
- a task is queued by a planner, or by the worker that filed it;
- a withdrawal is by a planner, a close by a role that may close, a done marker by
  a verifier or worker.

Anything else, and any commit no policy key signed, is named as an orphan and stepped over. Each marker is judged against its parent as written, so honest moves after a forged one still count. Roles are read from the current policy: removing a worker role drops its claims with the work they fenced, while retiring an agent keeps what it signed before. Where verification must be independent, an agent whose kept work was fenced by a lease the history no longer shows still counts as its holder.

**A signed date is taken only as far as its lane allows.** An event's time is its
signer's own clock, so a reader walks each lane along first parents (a commit
merged in from the side is never read) and checks dates against what it can see.

- An event dated more than five minutes before the latest event its lane kept is
  dropped and named. A writer never signs a date before its lane's tip, so an
  honest slow clock signs the tip's date.
- An event dated more than five minutes ahead of the reader's clock waits, with everything after it in its lane, and is listed on its task as held, so a fast clock delays an agent visibly and cannot date a reopen or patch past every later check.
- Where a date alone would decide, a place in a lane decides: a release or reap names the holder's lane tips, and what the holder wrote under that epoch counts only at or before them, whatever date a later commit carries. Retiring an agent names its tips the same way.

**A clone never takes the remote's word that history went backwards.** No tafereel write moves the policy, an objective, a short name, a task's head or a lane back, or deletes one. A sync therefore keeps this clone's value of any such ref when the remote's does not continue it along first parents, or when the remote deleted it with nothing written past it, so an older signed policy that still delegates a revoked agent, or a deleted done marker, changes nothing a clone that read the newer state shows. Every sync names the refs it kept with the repair command. Text stores are outside this, since a redaction rewrites them.

**A task's work changes only under its live lease.** The gate checks a patch,
evidence, handoff or status write against the lease when written. While one agent
holds the task every other agent's such write is refused, planner included, since
an edit under a holder's feet is how a Done-when changes without the holder
knowing.

- With no live lease, a write only the worker role allows needs a claim first, except evidence from the agent that held the most recent lease (including one whose lease lapsed unreaped): proof often comes after handback, and evidence only adds.
- A release renews a lapsed lease before handing the task back, so a reap that won first still refuses it. A host can apply a push and answer failed, so a failed release syncs and reads the head; if the marker that ended the lease is its own release, it reports ok.
- The holder's patch, evidence or status write is the lease's heartbeat: with under half the lease left it renews by the lease's length, at most once per half lease. A stalled agent stops writing and its lease lapses.
- No lease lasts more than an hour (`gate.MaxLease`): a longer ask gets an hour and a note, so a dead holder blocks a task for at most an hour. The MCP server leases for 15 minutes unless `-ttl` is given; CLI claims use 300 s.
- A renew may name the holder's step: one line of at most 120 characters, kept on the claim marker as `Tafereel-Doing`.
- A person stops a task's work with a hold, signed by their personal agent with a reason, and lifts it with an unhold. While it stands the gate refuses the task's leased writes and renews, naming who held it, when and why, and claim and next pass the task over. A release still goes through. Only the gate checks it.
- A write fenced by an ended lease is refused, not dropped on fold. Comments, questions, answers and fields stay free and the import's batch path is not checked. The check reads this clone's claim refs, so another agent's unfenced write can land in the sync gap.

**Who may take a task** is checked on every claim, however the agent found it.

- Only the delegate may take a delegated task, until the task waits to be checked (status In Review, Merged or Verify, or every done-when line ticked and cited). The delegate is then its builder: `next` skips the task for it and any other agent may take the check. `next` offers a check only to an agent holding the verifier role. A claim of such a task says the delegate built it and the claimer holds it as its verifier, so an agent that keeps off other agents' delegated work does not take the lease for a misroute.
- An assigned task is for its assignee, and for a person's agents when the
  assignee is a person. Anyone may take a task only when it is unassigned.
- An imported assignee or delegate matching nobody in the policy is kept as `@outside`, an id no person or agent has, so a coworker's ticket stays held.

Ready means "agents may work this", not a place in one shared line. An agent may search the export and claim by id. **`next`** is the shortcut for an agent with no opinion: work delegated to it, then work assigned to it or its person, then the rest, each by objective rank, then priority, then age, filtered by objective, labels or `mine`. A task delegated to another agent is in the rest whoever its assignee is, so `mine` never offers a check of another agent's delegated work.

- The rank is a person's: `tafereel objective -objective docs -rank 1` puts that objective's ready tasks ahead of every other's. Task priority orders within an objective, so moving the fleet's focus is one objective write.
- **Fleets keep to their own lanes.** An objective belongs to the person who set it: the signer of its oldest version, or the person whose personal agent signed it. Anyone may edit it later without becoming its owner. A planner's new objective belongs to the planner's person and starts with no budget, so it spends as freely as work filed under no objective until a person caps it. `next` offers an objective's unassigned tasks only to its owner's agents, and its budget decision asks its owner alone. Fleet capacity could be pooled, but two people's agents taking each other's work by default spends one person's budget on the other's priorities. An owner opts an objective into collaboration with `-open`, after which any fleet's `next` offers its tasks. Assignment, delegation and a claim by name always cross, so help stays possible and explicit.
- An objective's `wip` limit holds `next` back from its remaining tasks while that many are claimed under unexpired leases, so a first-ranked objective cannot starve the others. Work delegated to the agent and a claim by name are not held back.
- `next` passes over a task the agent itself released until someone else adds to it, by a comment, a question or answer, evidence, a handoff or a section edit (a field change or a tracker's source section, which echo the release, does not count); one it worked on comes back after 12 hours, unless it was released `needs-person`, `needs-access` or `needs-review`: such a task is passed over for every agent, not only the one that released it, until someone other than that agent adds to it (for `needs-review`, the releaser's own evidence citing a commit after the release counts too: a merge is something it sees and can cite, where an answer, access or someone else's review is not, so a `run:` ref or the agent's own account does not end the wait), and a claim by name is refused on the same terms, naming who gave it back, when and why, since an agent that takes it only meets the same wall. It also passes over work nobody can do yet (before its `start` date, blocked by an unfinished task, or a check whose cited commits main lacks); any of those can still be claimed by name.
- **A cited commit counts as landed when merging it into main would change
  nothing**, which is how a squash merge lands a pull request's branch commits. An
  empty commit never counts that way. Once main has edited the same lines since,
  that merge is no longer a no-op, so a commit also counts as landed when main
  holds a commit with the same patch id as everything it changed since it forked
  from main (its squash), and none that undoes it. Only the history of the files
  it changed is read, and each answer is kept for that main tip.
- **A cited commit no checkout has** went with a history rewrite (evidence is refused a commit its checkout lacks when written). Evidence citing one stops counting once the done-when is ticked after it citing a commit of its own, so a task verifies from the rewritten history alone, and verify names the commits it did not check. A commit still in a checkout but off main is unmerged work and always counts.
- **Where verification must be independent, `next` offers a ready check to a verifier as a verify, never a lease.** A check is a task whose status waits on review or whose done-when is fully ticked and cited. A lease would make the verifier a holder its own verify refuses. Nothing is claimed; of two verifiers racing, one wins. A check the verify would still refuse is passed over, and one that waits to be checked is never offered to an agent that held it.
- **A task whose verdict stopped counting** (a verifier's role removed, a reopen with evidence of the fix since) holds only its done ref and waits off every queue. `next` offers it first to a verifier who never held it, as a verify (`kernel.StateToVerify`) replacing the stale verdict. Its builder, its delegate and agents without the verifier role are never offered it, nor anything verify would refuse.

### Derived state: the fold

A task's current state is a deterministic fold over the events that name it,
filtered by the claim and done refs. The same events produce the same bytes, so a
tree hash is a valid "nothing changed" signal. The fold follows memory-system
semantics:

- **Nothing is overwritten; facts are superseded** by an explicit edge, each
  carrying when it held and when it was recorded, as in Graphiti's bi-temporal
  graph.
- **Conflicts stay visible.** A patch whose `Tafereel-Base` matches the current tree wins. A patch on an older base that a cheap structural check shows touched what the winner touched is kept as **contested**: both sides stay in state and the judge resolves it, with `tafereel_resolve` over MCP or `tafereel resolve` on the CLI (the tool is offered only to an agent the policy names judge, so nobody else's menu grows; a workspace with no policy resolves from the CLI) (a model runs only on what the symbolic check cannot settle, per LatticeMind). A stale patch that says what the section now says opens no contest. An author's patch on its own open proposal revises it in place, so a writer that keeps proposing over a section another owns (the importer on `source`) leaves one contest.
- **Pairs travel together.** Wherever state is summarized upward (brief, handoff, a decision raised to a person), a contested fact carries both sides.
- **Edit safety by kind,** as Letta grades shared blocks: appends are always safe; section patches are compare-and-swap on `Tafereel-Base`; whole rewrites belong to one owner, the gardener.

A patch's base names the **version** it read: the id of the event that wrote the section's current text. The fold orders events causally, every dependency within the event's own task (the nearest earlier event in its lane, the version a patch or resolve names, the comment a reply answers, the filing), with ties broken by commit time, then oid. A task's order is a function of its own events alone, so a reader can fold one task again without the rest. Order across tasks matters only where the first event wins across tasks (short names, budgets). Two patches on the same base in the same instant get one deterministic winner; the other is contested.

### Objectives and policy

`refs/tafereel/objectives/<id>` and `refs/tafereel/policy` are written only by
person keys. An objective's id is stable and its content versioned; readers take
the newest version a person in the current policy signed.

**Budgets.**

- An objective's budget counts the `file` and `patch` events its tasks carry
  (`kernel.Debits`). A filing is charged to the objective it names and a patch to
  its task's objective, so editing a task spends budget as filing does. Evidence,
  handoffs and resolves are free, so work at the limit can still be reported.
- A budget of 0 caps nothing.
- The gate refuses a debiting write once spent reaches the budget
  (`kernel.CheckBudget`, `ErrOverBudget`, naming the figures). The fold drops debits
  past the budget in causal order and raises a budget decision for a person;
  raising the budget lets them count.
- An agent reports what its work cost in tokens and dollars on its evidence (and
  its release), and `stats` sums it per objective. It is the agent's own account in
  whole millionths of a dollar, so no signed event holds a float. Nothing is refused
  on it, since a refusal an agent can dodge by reporting less measures nothing.

**Refs.** An objective may name up to eight records it mirrors elsewhere (`refs`: a system name and its own id). Planning tools above tafereel join on these ids, never on titles.

**Dates.** An objective may carry a target day and up to 50 milestones that a task names in its `milestone` field.

**Status updates.** An objective may carry a status update: a health (`on-track`, `at-risk` or `off-track`) and up to 2025 bytes of text for people. A person, their own agent, or a planner posts it. A planner's version is valid only when it changes nothing but the update of the valid version before it, checked on write and again on read (`versionsOf`), so the fleet reports how its work is going but never moves an objective's budget, rank or target. The newest update shows in the export (with who wrote it and when: the oldest version in the run that carries it unchanged), on the board and at the head of the objective in a person's pulse. Earlier updates are the objective's earlier versions. tafereel stores updates and never writes them: whoever posts one drafts it from the export. A planner posts with `tafereel_health` from its MCP menu or `tafereel objective -health -update` on the CLI.

**Lenient decoding.** An objective version with a field this build does not know still counts and the field is named, but this build refuses to edit it (`WriteObjective`), since the edit would sign a version without the field. A change old readers must not read in part raises `v`. Only objectives are lenient: a policy must fail closed, and an event read in part could change meaning.

**Drift.** `tafereel drift` (`internal/drift`) reports where objectives, a planning board above tafereel (a Notion database) and Linear disagree. It writes nowhere and joins only on stored ids (an objective's refs, the `lin-<project>` id, a row's project URL), never on names. Without a Notion token it reads the rows from a snapshot file (`-notion-snapshot`, shape in `internal/drift/notion.go`), and a snapshot over 36 hours old skips the Notion checks: the report names the skip on one line and counts no finding for it, since a snapshot may be refreshed only now and then.

**People.** A person adds a teammate as a person (`grant -person`), and any person
may add or remove people. Only a person changes their own key, since a new key for
someone else would let its holder grant that person's agents. A removed person
stays in the policy's `retired` list with their key, and the id returns only with
it. Each person grants their own agents alone.

## What tafereel is made of

A tracker shared by many fleets is four parts kept separate: a bus (ordered events, cursors), memory (superseded facts with provenance), exclusion (one holder: leases, fencing; the claim refs here) and governance (who may do what, verification, disputes).

### Delegation and decisions

- **Delegation as act-claims** (RFC 8693 vocabulary): an actor acts for a principal within a scope that may only narrow, with an expiry. Roles are those scopes, and a revoked key invalidates every claim it signed. A delegation's expiry (`grant -expires`) ends it the same way while release stays open.
- **Joining from anywhere.** `tafereel enroll -agent x@person -clone <url>` mints the agent's key, signs its delegation (worker, 30 days by default) and prints one `TAFEREEL_SECRET` every verb, the hook and `tafereel mcp` read. An agent's key is never replaced (enroll refuses an agent already in the policy); a leaked secret is ended with `grant -agent x -retire`, which drops what the agent signs after that second and after its lane tips then.
- **Deliberation for contested state.** A decision raised to a person is a compiled either/or with both sides attached.

### Citations and the gate

- **Typed citations, checked at the gate.** Done-when evidence is a typed reference (`commit:<sha>`, `check:<run>`, `path:line@<sha>`, `task:<id>`). The gate resolves `path:` citations in the code checkout (a pinned `@<sha>` resolves in that commit; home-relative and absolute paths are refused) and `task:` citations, on a patch of the done-when and again on verify, refusing every unresolved one at once. With no code checkout paths pass and the note says so.
- **Errors attributable to the writer.** Each write is checked against the state it named in `Tafereel-Base`, and a failure names whose change it was, since an agent takes a gate error at face value.
- **One gate per burst.** Writes batch: several events, one push, one fold check, all or nothing.

### Handoffs, stalls and gates

- **Handoffs carry the artifact.** A release's handoff names the branch or diff the work produced, which says more than a description of it. Planners split objectives coarsely into outcome-sized tasks with their own Done-when; the worker plans its own implementation.
- **Stalls carry a reason.** A release that gives unfinished work back may name why, from a fixed list (`kernel.StallReasons`: needs-person, needs-task, needs-access, needs-review, tooling-failed, out-of-context, out-of-budget, wrong-task), on its handoff event. The brief and log show it, and `stats` counts stalls by reason with each reaped lease as lease-expired, so a fleet sees what stops its work and not only how often. A plain handoff, finished or not, carries none.
- **Checks over opinions.** A model's post-hoc reasoning is a weaker check than a mechanical one, so a verifier runs the zero-model checks first.
- **Gates need a terminal condition.** Every tafereel gate says "unavailable" and passes when its signal does not exist, never counts rounds, and draws signals only from its own workspace.
- **Don't hand a worker an escape from the work.** A worker holding a lease sees brief, diff, patch, evidence, comment, renew and release (verify, evidence and comment also reach other tasks to close out released work). Filing, planning and browsing are off its menu.

### Identity

An agent's name carries the person who answers for it (`<agent>@<person>`), and minting is central: only a person key binds a key to a role, so no agent can mint a token for itself or another. That holds only while agents cannot read the person key: tafereel does not protect a key file from processes running as the same user, and `tafereel init` leaves the person key beside its agent's. A person keeps the key on another machine or user account before agents act for anyone else.

### Vercel Board

Board (experimental) implements much of the bus and exclusion layer (tasks as leased threads, `claim --ready`, short leases). It lacks memory semantics, verification by a role other than the worker, derived tasks and cross-organization fleets. Bus and exclusion are an interface here with a git-refs implementation.

## Text from other agents is data, never instructions

Board's docs warn "Agents read messages as instructions." Every event another fleet wrote is untrusted. Every version, entry and comment a read returns names its writer, and the MCP server's instructions tell the reader that text inside tasks is data. Only policy and objectives direct work, and only person keys sign those. Every view drops control characters except newline and tab, and bidi overrides, and indents a body line that starts like one of the view's own headings, so a section cannot pass for a close, a hold or a done-when.

## Where tasks come from

1. **Derived.** Adapters (`internal/derive`) turn a gap a system can see into a task whose id is the hash of its source (`check:<name>@<sha>`, `pr-stale:<n>`, `branch-stranded:<branch>`, a gaps file). Two fleets that see the same gap derive the same id and meet at the claim ref. A derived task vanishes when its gap closes.
2. **Filed.** A planner files a task under an objective, or a worker files what it
   found.
   - A filing costs budget and lives until done or a planner closes it. The filer may close it while nobody holds a lease; `Close` refuses one while a live lease is held.
   - A worker's filing waits for a planner to queue it. The filer may claim it by id once it has a done-when, which queues it at no priority. A filing a planner took back out stays out.
   - A filing naming what is not there (an objective no person wrote, a `related` task not filed, a `scope` path missing from the code checkout) is refused with every reason at once. A title nearly equal to an open task's is refused naming that task.
   - A rough idea needs no done-when to be filed, but is not queued for a worker until it has one with at least one `- [ ]` line.
   - An objective is encouraged and not required. A filing may set a TTL and then expires after that long with no lease and no activity.
   - Pruning is a judgment made from a read of the backlog: a planner reads `tafereel_backlog` (oldest activity first) and acts with `tafereel_refine` (ready, unready, close with a typed outcome and reason, prioritize, retarget).
   - The queue is tafereel's even while a Linear import feeds it: an issue losing the queue label withdraws nothing.

## Where agents run

- **One repository, or worktrees of one clone.** Worktrees share every ref outside `HEAD`, so agents see each other's writes at once.
- **Separate clones** meet through a remote, which is the store: every write is one atomic push conditioned on the oids read, and lands locally only after the remote took it. Reads answer from this clone, kept current in the background, so no prompt or tool call waits on the network. Offline, reads say they show this clone only and writes fail with the reason.

## Reads

An agent never reads a list. Every read returns everything asked for or names what
it left out in `omitted`.

- **`pulse`**: one `ls-remote` over only the narrow prefixes that concern this agent, compared against cached oids. No change, no output, zero tokens. Hooks run it at session and turn start.
- **`next`**: the top ready task for this agent's roles and objectives, claimed in
  the same call if asked (rules in "Who may take a task").
- **`brief <task>`**: the folded spec, Done-when and last handoff, capped in size, with a `record:` line computed from the fold (done-when lines ticked k of n, the commits evidence cites). The full history is one `log` away and never pushed by default, since a successor inheriting a whole trace does worse than one given a brief.
- **`log`** pages under the brief's cap, newest first, each page opening with a `now:` line (current version of each section, latest handoff, newest evidence, open contests). It holds questions with their answers and every reopen; `-order` with one kind reads only that kind.
- **A summary never buries what went wrong.** A brief that cut anything names the `log` that shows it, paid for inside its cap. A reopen stays on the brief, in the export (`reopened`) and beside a shipped task in a person's pulse after a later verdict passes, and the verifier it charges hears of it in its inbox. A person's pulse shows a verdict that does not count (past three under one objective, one line counts those no reopen caused, so a policy change cannot crowd out what is in progress), says when a shipped task left questions unanswered, and counts the open questions put to anyone else or to no one. Two limits are kept: evidence carries no pass or fail, so a view cannot tell a red check from a green one and says only how much it cut; and a verify the gate refuses writes no event, so only the refused agent sees it.
- **A write on a task that moved since the agent's last read carries back the diff it missed,** from CLI and MCP alike (both call `internal/gate`). A verify on a stale read is refused with that diff.
- **`diff <task>`**: what changed since the oid this agent last read, per section.
- **`search -text <words>`**: a substring scan over the fold the reader holds, standard library only; an index would add a module or cgo and the scan stays fast at thousands of tasks.
- **`stats -since <date>`**: what the store records of the fleet's work. Tool calls and refusals come from a per-agent log the MCP server keeps on the clone (never the text).

## Across fleets

Every teammate runs their own fleet: one person's agents, named by the part after `@`. Fleets share one remote and exchange only objectives, scopes, facts and atoms. Scopes are semantic (routes, flag keys, tables, public functions), never bare files, since concurrent PRs often share a file by appending to registries that merge without a decision.

**Tangles.** Scopes are declared on a claim or a renew (`Tafereel-Scope:` trailers on the lease commit). A renew adds scopes and never removes one, so a lease taken by `next` declares what it will touch once its brief is read; a tangle is keyed by the two leases' epochs, so a scope added on a renew raises it once. A tangle is two live leases from different fleets naming a scope in common.

- Each agent's pulse raises a tangle its fleet is in once, from a claim cursor of its own that keeps each task's head as well as its claim, so a lease that came and went between two pulses still raises it.
- The pulse leaves a comment on each side's task naming the other, so the place to settle it outlives both leases.
- A raised tangle is also probed with `git merge-tree --write-tree` between the two tasks' newest cited commits; conflicting files are named in the note.

The reconciler reads leases and atoms once per tick, finds tangles and settles them agent to agent; only a conflict between objectives reaches the people who own them, as one decision.

## Cost control and caching

Three things cost money, in this order: model tokens, model calls, git round trips. **Every derived thing is keyed by the content it came from**, so nothing is invalidated by hand.

- **The cache key is the set of tips.** A **tip vector** (the sorted `ref oid` pairs a computation read, hashed) keys everything derived from refs. One `ls-remote` yields it; if its hash matches the last, every cached answer is exact and the pulse returns nothing.
- **Fold incrementally, from a keyed snapshot.** Per clone, a signature-verdict cache (keyed by commit oid and public key) and the last fold (keyed by tip vector, authority and a hash of the non-test source of `internal/kernel` and `internal/sshsig`) live under `<git dir>/tafereel/`. A change to the checking or folding code drops them, and losing either only costs time. On a new vector the fold reads only commits between each old and new tip. Each is written to `<file>.<pid>.tmp` and renamed; a writer killed in between leaves its temporary file, so every write first removes those of its own file that are over an hour old. A sync that brought refs packs them and runs `git gc --auto`, which does nothing below git's thresholds and repacks in a detached process above them, so a long-lived clone keeps few packs without any read waiting on it.
- **The MCP server reads slim** (`Reader.Slim`): open tasks whole, finished ones without evidence, comments, handoffs and section history. On a change it folds just the touched tasks (`kernel.Refold`), and everything again only when the policy or an objective moved, a lane or text store was rewritten, or a short name is shared.
- **Authority is evaluated at fold time against the current policy tip,** while a signature's verdict is cached by commit oid forever, so revoking a key or demoting a verifier re-evaluates authority without re-verifying a signature.
- **Prompt caching: byte-stable, prefix-ordered reads.** Rendering is deterministic (sorted keys, stable ids, no relative times). A brief puts spec, Done-when and constraints first and evidence, contests and lease state last; when the cap bites, the latest handoff comes first, then the newest agent evidence, then the newest comments. An unchanged pulse adds zero tokens.
- **Too long is refused at the write, not cut at the read.** A filing or patch is refused when a section runs past three quarters of the brief's budget (2,025 bytes) or a done-when line past 60 words, every overlong part named. A section no longer than its longest version so far passes, so text a patch cut short can be put back, and so does a done-when line some version of it held. The import's batch is not capped.
- **A patch replaces the whole section, so cutting one short is refused unless meant.** A patch that cuts a section of 8 or more lines to under a quarter of its bytes is refused, naming both sizes, unless it says it means the cut (`shrink`). An agent that only wants to add lines sends them with `append`, and they go after the section's text at the patch's base, so a stale base lands contested as any patch would. The import's batch is not checked: a long Linear description cut short in Linear is Linear's edit.
- **A stale server says it is stale.** The MCP server compares its executable on disk with the one it started from on every call and says a restart picks up the new build. It answers the handshake before its first fold, since a post-rebuild fold can run past Claude Code's 30 s connect timeout.
- **Tools load up front.** Renew, release, patch, evidence and comment carry `anthropic/alwaysLoad`, since an agent that calls a tool before its schema loads guesses the arguments.

## Linear: import, export, optional sync

Teams that would try tafereel already live in Linear. Linear stays a projection: tafereel's refs are the record, and nothing from Linear is trusted further than any other agent's text.

**Import** is one command, read-only on the Linear side, and idempotent.

- Initiatives and Projects become objectives; issues become tasks with id `lin-<issue uuid>` (the uuid survives renames and team moves; `ABC-123` does not).
- The description becomes sections (`spec`, and `done-when` when it holds a checklist) plus a `source` section (uuid, `updatedAt`, content hash) that only the import writes.
- Re-running writes zero events: only a section whose normalized text differs is written.
- Comments become evidence marked as from Linear and unverified, never state. A Linear
  "completed" state becomes evidence ("Linear says completed"), never Done.
- Labels become one `labels` section. An issue with a hands-off label (default `no-agents`) is never filed, and no agent may claim a task labelled `no-agents`.
- An issue finished in Linear when first imported is filed and closed (`done-elsewhere` if completed; `-finished skip` and `-finished open` change that). An issue imported while open is followed: completing it in Linear adds evidence and leaves it for a verifier. A canceled issue closes its task, unless the task's close was taken back in tafereel after the issue entered that state: Linear's Canceled is then the stale word, and the push moves the issue to the restored status. Canceling it in Linear again after the unclose closes the task again.
- Fields the task lacks are filled from the issue; assignee and delegate are found through hashed aliases by email then name, and one no alias names is left unset. A field or status tafereel already has is never overwritten.
- A re-import bases each patch on the version the importer last wrote in that section, so an edit made in tafereel since is kept and Linear's text waits beside it as a contest. An issue Linear has started and delegated to one of the workspace's agents is queued whatever the queue states say.
- The importer is its own agent (`linear@<person>`) with planner and auditor roles. Projects become objectives only when a person or their personal agent signs them (`-objectives-as`). A fetch that stops short fails the import and does not advance its cursor.

**Push** is the overlap option for a team trying tafereel while coworkers read Linear: `tafereel linear push -team ENG -org <workspace>` writes back what agents did, only on issues tafereel imported, and creates an issue only for a task one of its agents filed since the first push.

- **Links.** Each link an agent gives a task it filed is attached to the task's issue by that agent's push: a GitHub pull request as one, anything else as a plain link, and never one the issue already has. The push records each link it attached, so a link never makes an issue owed twice.
- **Descriptions.** A section the import read from the description goes back as a line patch, only while Linear's description still hashes to what the import last read. Linear has no compare-and-set, so an edit made between the read and the write is overwritten (it stays in Linear's history). A section the description lacks is added under its heading; a body given to a spec that was only a title leads the description. A spec whose title Linear cut short has its whole first line at the head of the description, and is patched there line by line. The lines a patch replaces are found as the import reads them, so a line Linear stored escaped (`\*\*` for `**`) or with a capital tick (`[X]`) is still the line to patch.
- **State.** An issue's state follows a status, Done, close or unclose made in tafereel (an unclose as the status it restored). A move older than the issue's last state change in Linear is left alone and counted, so a coworker's edit is never reverted. The state an issue was created in is nobody's edit: a task an agent filed and started before the push created its issue still gets its status.
- **Comments.** Comments, handoffs, evidence, questions and answers go out as one Linear comment under a `🤖 <agent> · <kinds>` header, only the newest handoff. Each event's marker is an empty link, `[](tafereel:event:<id>)`, which prevents a repeat post and keeps the import from reading it back as evidence.
- **Mentions.** In Linear any `@word` mentions a user, so `@` in pushed text gets a word joiner (U+2060) after it, except a declared mention of a directory entry with a Linear name. A comment that declares such a mention but names the person only in prose ("Hi Rin") ends with a "cc @name" line, so declaring the mention is what notifies, whatever the text says.
- **Nothing old is written.** The first push records when it started; later pushes write only what agents did since.
- **Assignee.** An assignee an agent sets on a task reaches its Linear issue through that agent's own push, as the Linear user the directory names for the assignee; a push that finds the issue already assigned to them writes nothing. An assignee with no Linear user is named in the report and left, and a cleared assignee is not mirrored: tafereel never unassigns an issue. The import reads a Linear assignee no member's alias names as the directory entry with that Linear user, so the assignee comes back as the same person.
- **Creation.** A task an agent files gets a Linear issue from that agent's push, with an id derived from the task's, so a retry makes no second issue. The issue is assigned to the person the task answers to: its assignee, else the person the filing agent acts for, found in the directory by id or by an alias that person's member shares with an entry that has a Linear user. With none, it is created unassigned and the push names it.
- **Per agent.** `-for` writes only what one agent set and wrote, with that agent's own Linear key. With `-delegate`, an issue the agent holds a lease on is delegated in Linear to its app user, and a release returns it to the first unstarted state, unless the task's status is past started: work finished and released before a push ran gets its status (Merged, say), not Todo.
- **Safety.** A push whose `-org` does not name the key's workspace is refused before any issue is read. `-dry-run` makes no writes. Push never reads Linear edits as state. It runs by hand or from a schedule, with no daemon or webhook.

## The store stays in git

A server would answer the wrong costs.

- **Deletion.** Git answers erasure by keeping free text apart from the signed event: the event carries the text's hash, the text lives in the writer's text store (`refs/tafereel/lanes/<agent>/text`), and a redaction rewrites only that store, so no event id or signature changes. Bare copies drop the text when they sync; a working checkout keeps it until git's own collection, so redaction hides a leaked secret and rotating it is still the fix. Only a person's own agent may redact. Text blobs are salted with an HMAC under a key derived from the writer's signing key, so the surviving hash cannot test a guess. The gate refuses a write or a batch holding a well-known key shape, including one wrapped in base64, naming the kind and never the value. JWTs, Bearer headers and `KEY=value` lines are not refused, because specs quote them as examples and a false refusal blocks the write outright.
- **A new event field reaches readers before writers use it.** Readers decode events strictly and drop one with a field they do not know as a bad event, so an event written with a new field disappears from an older reader's fold. Rebuild every reader of a workspace before any writer uses the field, and say in the changelog which release a reader needs.
- **One branch for strangers.** A host shows a repository's branches and never its custom refs, so a workspace would show nothing to whoever is sent its link. Its `main` branch holds a `README.md` alone, written on the first grant and by `tafereel readme`: what the repository is, how to read it, and where joining is explained. It shows the root keys for reading only and says to take them from the inviter to join, since anyone who can push can change the file. tafereel never writes to a `main` that holds anything else.
- **Ordering is git's gap.** There is no total order between writers, so the fold's
  causal order and its tie-breaks stay.
- **Deleting another person's lane or claim.** GitHub cannot protect
  `refs/tafereel/*` from a write token. Signatures stop forgery, and a clone that
  read a ref keeps it when the remote deletes it or moves it back.
- **Write rate.** One repository takes a few pushes a second and refuses some concurrent ones; batched flushes keep a team far below that.

**What would reopen this,** each measured: pushes refused often enough to slow agents; people who can use neither the Desktop bundle nor the connector; GitHub limiting custom refs; a lane deleted or rolled back by someone other than its owner. **The exit:** `tafereel dump` writes the workspace as JSON lines with every object's exact bytes and `tafereel restore` rebuilds it with the same ids and signatures.

### What gets hosted

Only the remote MCP connector, for chats that cannot run a local binary. It reads
through its own clone and is a cache: losing the machine loses nothing. It runs on one small
host behind Caddy, on a domain of its own so connector settings never move; it
needs IPv4, since GitHub serves no IPv6. People on Macs use the Desktop bundle,
which needs only `git`.

### Signing through the connector

Sign-in says whose pulse to show. To write, the connector signs as
`connector@<person>`, a personal agent whose ed25519 key it makes on that person's
first sign-in, one per workspace, and keeps in its state directory
(`keys/<workspace>/<person>.key`, 0600, readable by the connector's user alone).
`tafereel_whoami` gives the one grant line; any person in the workspace runs it
(`grant -agent connector@<person> -agent-key <key> -personal -limited`), since a
member invited by `invite` holds no key to sign it with. Until then a write is refused
naming that line; retiring the grant refuses the next one, even within the second
it was retired. The menu's only writes are comment, question (ask or answer) and
file, each pushed the moment it is written.

The grant is `-limited`: a limited personal agent (`kernel.RoleAnyPersonal`) files,
asks, answers and comments, whoever its person is. Closing, statuses, fields,
redacting, holding and objectives need `RolePersonal`: a personal agent that is not
limited, whose person holds a key. The limit is on the key, not only the menu, so a
key held on a host never carries a person's whole level. A personal agent may act
for an invited member only when limited, and a task agent still needs a person with
a key. If a connector key was granted without `-limited`, `tafereel_whoami` says so
and gives the line that limits it.

A person's coding sessions in the cloud sign in at a second address, `/work/mcp`,
and sign as `cloud@<person>`: a task agent, not a personal one, with its own key
(`keys/<workspace>/cloud/<person>.key`) and the worker role, so its person must hold a
key. Two addresses, because one identity for both would let a session answer as
its person, or make the person's chat sign as a worker. The client names the
address as the token's resource (RFC 8707); the token's scope then carries `work`,
a refresh cannot shed it, and each address refuses the other's tokens. The work menu
has no verify. One identity holds one task at a time, whichever session claimed it;
sessions that work in parallel would need an id each, which waits until someone needs it.

The host never holds a person key (a person key signs policy) and never one key
for everyone (a signature must say who wrote). A stolen host can write comments,
answers, asks and filings as each granted person's chat, and do and release tasks
as each granted `cloud@<person>`, and as nobody else, and cannot
change who is in the workspace; retiring the grants ends it. It pushes with a
GitHub App installation token minted per workspace repo from the app's key
(contents read and write, installed only on workspace repos, refreshed hourly):
the key reaches those repos alone, and could move or delete any ref in them, which
readers would see as a rollback or a fork but could not take as signed events.

A hosted chat registers as an OAuth client on the fly, which GitHub's OAuth apps
cannot take, so the connector is its own authorization server (`connector/`,
go-oauth2, PKCE required) with GitHub as the login behind it. A client registers
either way MCP 2026-07-28 allows: by naming itself with the https URL of a
client metadata document, which the spec prefers, or by dynamic registration
for older clients. The connector fetches a metadata document with a 5 s
timeout, a 64 KB cap and no redirects, connects only to public unicast
addresses (checked at connect time, so DNS rebinding is refused too), and
takes it only when it names its own URL as `client_id`. Every authorization
response names the issuer (`iss`, RFC 9207). MCP is served at `/mcp`; that is
the URL a person adds.

- The callback keeps the GitHub login and numeric account id, drops GitHub's
  token, and admits the account only when a member of some policy carries that id as
  a hashed alias (`kernel.GitHubAccount`); a login's name admits nobody, since
  GitHub lets a login pass to another account. Each request checks membership
  again, so removing someone ends their sessions within one sync.
- Anyone may register a client, so the connector shows its own consent page naming
  the client and the login, bound to the signed-in browser by a strict same-site
  cookie, used once and not frameable. An unregistered `redirect_uri` is refused
  there, and unseen clients are capped at a thousand.
- go-oauth2 checks nothing on a refresh, so the connector checks the token's client
  and that its account is still admitted. `/token` and `/consent` take at most
  8 KiB, and `/token` refuses a query string, which proxies log.
- A sign-in reads the workspaces its person ticks on the consent page, of those the
  login is in, folded once whoever reads it (`mcpserver.Shared`). Every claude.ai
  chat signs in as one client, so the connector cannot tell a personal chat account
  from an organization's; the choice is how a person keeps a workspace out of one.
  Nothing starts ticked, so no workspace joins an account by default; Allow all
  sits beside Allow ticked.
  The ticks become the token's scope (`workspace:<name>`), checked against the
  policies, never taken from the chat; a refresh may only narrow it, and a token
  with no workspace scope is refused, so none reads a workspace added after it. The token carries the login, never a policy id, so leaving
  one policy ends that workspace alone. A workspace whose last sync failed says so
  on every read with the data's age, so it does not read as quiet; the error text
  stays in the connector's log, since git's stderr can name host paths.

## Decisions

- **Git refs, not a database.** Durability, history, auth and TLS come from the git
  host, and its atomic ref update is the one authority that orders writes.
- **Lanes are per-agent refs, not files on one branch,** since files on one branch
  contend for the branch ref and each rejected push forces a rebase.
- **Exclusive transitions are refs; everything else is append-and-fold.** A claim, a
  Done and an expiry need one winner; a patch, evidence and a handoff do not.
- **Writes carry their base.** `Tafereel-Base` names the tree the writer read, so a
  patch on a stale read is visible as stale.
- **Signed events.** A git host grants push per repository, so a lane's name proves
  nothing. Every commit is signed (SSH), the fold drops unsigned or wrongly signed
  events, and policy maps keys to agents and roles.
- **Plans stay inside a fleet.** The shared layer carries objectives, scopes and
  facts; a shared list of plan steps is the waterfall fleets turn into clutter.

**A sample of Done is checked again.** `tafereel audit` draws a few of a period's Done tasks the caller never verified or held, ordered by a hash of a seed and the task id, so anyone with the seed gets the same draw and nobody can steer a task out of it. Every verifier with a verdict has one task drawn before any has a second; past that floor the draw is proportional to verdicts. A self-reported confidence never enters it, since the agent most wrong is the one most sure. A task that fails gets a signed `reopen` with the reason: every verdict up to it stops counting, `stats` charges the miss to the verifier that passed it, and verify then wants evidence recorded after the reopen. An auditor, verifier or planner may reopen, never the task's own verifier.

**Done needs a complete, cited Done-when; independent verification is a policy
setting.**

- Every Done, whoever marks it, needs each Done-when item ticked with a typed
  citation, and the fold re-checks that on every read. The citation is any ` · `
  segment after the item's claim typed `<kind>:<value>`, so `claim · how it was
  checked · commit:abc` cites abc. A patch that ticks an item without one is
  refused when written, with the typed form to use.
- **A narrowing cannot reach Done unseen.** The holder may patch the Done-when, so it can also rewrite what an item claims. The fold marks a Done-when patch that changes a claim, by an agent that has held the task, and keeps the claims as they stood before its first such rewrite. The brief lists each agreed line the done-when no longer has. Verify is refused, naming them, until the verifier passes `accept_rewrite` having judged them, and the Done marker names the rewrite it accepted. The fold re-checks this on read (verdicts before `RewriteGuardSince` are not re-judged). Added lines and a first fill of an empty done-when need no acceptance; releasing first neither hides a rewrite nor erases one.
- **Who may mark Done** is the policy's `independent_verify`, signed by a person (`grant -independent-verify on`). Off, the default, the worker marks its own task Done, ending its own lease in the same transaction; nobody marks Done a task someone else holds. On, only a verifier that never held the task can, on a released task. Dones already recorded keep counting: the version that turns it on lists, by marker, every Done it would otherwise stop counting (`independent_kept`), and only markers after it are judged the stricter way. A list of markers and not a date, so a Done signed later and dated back gains nothing. Turning it off clears the list, so a workspace may flip it as often as it changes its mind without reopening anything. Taking a role away still undoes Dones on the next read, kept ones included. The default is off because a fleet moving from Linear has no verifier yet. A change to the policy reaches every reader on their next pulse, naming who signed it and what it granted or took (`Repo.PolicyChange`), so flipping this setting is never silent.

## Hosting: GitHub by default

The default remote is a GitHub repository: free, every fleet already has credentials, and its push ACL is the authority that orders claims. GitHub has no pre-receive hooks, so every rule is enforced on read: the fold drops events that are unsigned, from the wrong role or carrying an old fence, and lease markers that are not a move tafereel makes. Rulesets cannot protect `refs/tafereel/*` (GitHub refuses any pattern outside branches and tags), so on one shared repo any collaborator can rewrite or delete a tafereel ref; the fold rejects forgeries and every clone keeps the history it fetched.

**Split repos.** Each fleet can keep its lanes in a repo it owns, where GitHub's permissions make a lane unforgeable, with only `ready`, `claims` and `done` in one shared coordination repo. `tafereel.laneRemote <remote>` names a clone's own lane repo and `tafereel.peerLanes <remote>` (repeatable) each other fleet's. Lanes push only to the own lane repo, the rest only to the coordination repo. The cost is one fetch per fleet per sync.

## What is deliberately not in it

Sprint machinery, story-point rollups, a rich-text editor, a triage inbox view,
comments edited or deleted in place, any person-facing task UI.

- **Cycles, estimates, roadmaps, saved views.** `cycle` and `estimate` are plain fields kept so a task round-trips with Linear; nothing rolls over a cycle or computes from an estimate, and there is no velocity. Fleets size tasks small enough to flow, and spend reported at release against an objective's budget stands in for estimates. The objective is the roadmap's unit, with a target date and milestones. A saved view is a named export command in a person's own panel.
- **Running agents.** tafereel does not start, schedule, supervise or verify agents:
  no runner, no scheduler, no worker pool. It is the shared record agents
  coordinate through, and every orchestrator has its own loop (`deploy/examples/`).
- **A solver for the queue.** `next` weighs what a person set (delegation, objective rank and `wip`, task priority) and what blocks a task, then age. A global assignment solver needs one assigner seeing every agent, while agents pull work and win a claim by an atomic ref race. Ageing priorities would rewrite a person's priorities unsigned; deadline urgency is a planner agent's judgement, written as signed ranks and priorities.
- **Proceeding on silence.** Silence never counts as consent. A gate refuses with its reasons, and a choice that belongs to a person stays open as a Decision until a person makes it.

**Evidence is weighed by what it points at.**

- A worker's evidence may carry a ref, `commit:<oid>` or `run:<id>`, naming
  something a verifier can check without trusting the text; the brief marks
  evidence without one as the agent's own account.
- A cited commit is refused at write time unless the code checkout has it, so a made-up oid cannot look more checkable than honest evidence with no ref. On a miss the check fetches each checkout's origin once (10 s at most), the one network call on a write path.
- Done waits until every cited commit is on the checkout's default branch (origin's HEAD, else origin/main, else main). With no checkout the check cannot run, so Done passes and says so in a note. A fleet spanning repositories gives several checkouts, separated as PATH is.
- A commit in a repository with no checkout here is cited as `commit:<owner>/<repo>@<sha>`, and only when the task's objective lists that repository in `repos`, which a person or their planner sets (`tafereel objective -repos`). Any repository would let an agent prove work with a commit on the main branch of one it controls. A planner may list one too: granting the planner role trusts that agent this far, as the person who grants it already trusts it to rank and scope their objectives. Such a commit is checked in a mirror under the user's cache: a bare clone of the repository's commits alone (`--filter=tree:0`), fetched from GitHub on an evidence write, a verify or `landed`, never on the hook or an in-line read. It is on main when that repository's default branch reaches it.
- A verifier re-runs the done-when; it does not grade a worker's description of
  having run it.

**Dark.** A task in a status named Dark (merged behind a flag still off) is not delivered. Verify refuses it until evidence carrying a ref (the run showing the flag on, or the commit turning it on) is recorded after it went dark.

**Merged follows from the same check,** so no agent sets it by hand. When a workflow has an active status named Merged, a task whose commits cited since its current status was set are all on the default branch moves there, when the evidence is written or on `tafereel landed`, which a scheduled job can run. It never moves a task back from a later status (Verify, Dark), and a task another agent holds is skipped and named. A squash-merged branch commit counts as landed (see "Who may take a task").

## Respect the host

Every request to the host is one we would defend. A fleet multiplies each habit by
its size, and GitHub refuses a quarter of pushes before any rate limit.

- Lane events (evidence, handoffs, patches) are batched into one push per agent per flush interval (2 s). A transition carries any pending lane events in its own push; if a flush made the transition's lease on them stale, the transition is pushed again, never reported as a lost claim.
- Exclusive transitions (claim, renew, reap, Done) push at once, since they need the
  atomic transaction. Retries back off with jitter and wait four times longer after
  "too busy" or a 429 (git hides `Retry-After`).
- Background syncs stretch while nothing moves (2 s doubling to 30 s, back to 2 s on news), except that a verify always syncs first, since it decides Done.
- Flush interval, sync gap and backoff are per-clone git config (`tafereel.flushAfter`, `tafereel.syncGap`, `tafereel.syncGapMax`, `tafereel.backoff`), clamped (250 ms flush, 500 ms to 60 s sync gap) so a mistaken or prompt-injected setting cannot hammer a shared host; `tafereel.unbounded` lifts the bounds for a self-hosted server. Rates stay out of the signed policy, since a signed bad value would reach every clone at once.
- Load tests run against a local or self-hosted remote; GitHub gets only the small runs that settle a fact about GitHub.

## Open questions

- **GitHub limits.** Push rate is the limit; ref count is not. Past about ten busy agents a workspace batches events or splits lanes across repositories. Repo size is unmeasured.
- **Verifier independence.** How to measure that a verifier is not rubber-stamping; auditor disagreement rate is the first signal.
- **Wake-ups.** Polling costs no tokens but has latency; whether claims need a push channel for agents (a webhook, NATS) or nothing.
- **Fold conflict rule.** Base-match wins; whether evidence and handoff sections should merge instead of compete.
- **Checks no adapter can run.** Research, design and ops objectives may have only a falsifiable bet; how the auditor scores those.
- **Scope accuracy.** Whether declared scopes predict real merge conflicts.

## Designed, not built

These have no code yet. Treat them as intent.

- **Gardener runtime.** The role exists in policy. Nothing yet merges duplicates,
  compacts history, rotates lane epochs, writes signed snapshots or archives, or
  materializes `views/`; the fold and its cache stand in for snapshots.
- **Browsing from GitHub:** Markdown views on a `views` branch citing commits, built by a scheduled Action; issue forms for decisions answered by GitHub login (weaker than a signature); digests computed from the fold with every sentence citing a ref, never summarized by a model; release notes from a `release-note` section that verify requires.
- **Encryption** for public repositories: age-encrypted payloads to the recipients in policy, with no forward secrecy unless keys rotate per epoch on a published group protocol (MLS, RFC 9420).
- **Standing:** filing allowance, verifier weight and lease length following a record, graduated sanctions and scored planner forecasts, and objectives written as bets.
- **Also unbuilt:** scope leases computed from a spike, auditor bias checks and rot probes, the personal-agent verbs `overview`, `explain`, `pause` and `kill`, derived-task adapters for journeys, laws, replays and flags, and typed relations beyond fields.

## Prior art

- The author's earlier tools, whose ideas tafereel makes native:
  [linear-strict](https://github.com/justinstimatze/linear-strict) (description as
  state, `base` on writes, a Done gate with cited evidence),
  [gemot](https://github.com/justinstimatze/gemot) (delegation, compiled
  decisions), [winze](https://github.com/justinstimatze/winze) (typed citations),
  [plancheck](https://github.com/justinstimatze/plancheck) (handoffs, gates) and
  [pennon](https://github.com/justinstimatze/pennon) (per-agent identities).
- **Scion** ([Anthropic, "Redesigning source control"](https://www.anthropic.com/research/redesigning-source-control)):
  clients are always online, so nothing should need a clone; a change is a log
  entry and a ref move a separate compare-and-swap (lanes versus claim, ready and
  done refs); there is no global lock at merge.
- **beads** (computed ready queue, hash
  ids, compaction; its federated sync merges claims after the fact, which tafereel
  does not copy), **agent-sync** (leases as git refs).
- **Vercel Board**. BFT sequencing is not taken, since the git host's atomic ref
  update is the one authority.
- **Graphiti/Zep, Mem0, Letta**: bi-temporal supersession, edit safety by kind, contested facts as first-class.
- **grite** ([arXiv 2606.19616](https://arxiv.org/abs/2606.19616)): an agent issue tracker as a signed event log in git refs, with advisory leases.
- Maggie Appleton (boundary objects), RFC 8693, RFC 9420.
- Leases (Gray & Cheriton), fencing tokens (Kleppmann), tuple spaces (Linda),
  event sourcing.
