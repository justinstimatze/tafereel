# Design

What tafereel is, the decisions behind it, and what is still open. When a decision
here changes, change this file in the same commit.

## Premises

1. **Agents are the only readers and writers below the objective level.** Every
   format, read path and write path is shaped for an agent's tokens and
   round trips, not for a person's eyes. Markdown exists only in exports.
2. **People act in exactly three places:** objectives, policy and decisions
   (below). Everything else is a dashboard they read.
3. **Clutter costs budget.** Since no person reads
   tasks, agents may file freely. What keeps the set small is that every task
   is paid for by an objective's budget and expires unless something keeps it
   alive.
4. **Every check a person used to make becomes a role an agent holds, under a
   key that cannot also do the work it checks.** Accountability is structural.
5. **State is derived, never typed.** Anything a system can report (a PR's
   state, a CI run, a deploy, a flag) comes in as a signed fact from that
   system. Anything else is folded from the event log.

## The human surface

| Input | What it holds | Who writes it |
| --- | --- | --- |
| **Objective** | outcome; Done-when as runnable checks or a falsifiable bet; budget (tokens, dollars); priority; target day and milestones; constraints (scope it must not touch, boundaries it must keep) | a person |
| **Policy** | fleet rules, each with its enforcement and a test that goes red without it (e.g. "a verifier runs on a different model than the worker") | a person |
| **Decision** | an answer to an objective-level crux the agents compiled as an either/or: two objectives conflict, a budget is spent, a target day passed, a value call came up | a person, when asked |

The objective is the **boundary object** between people and agents, in
Maggie Appleton's sense: one artifact each side reads in its own form. People
read the outcome, bet and budget in prose; agents read the same objective as
checks, constraints and scopes. Neither side adapts to the other's working
form; the object carries both.

The **dashboard** is read-only apart from those three. Per objective: checks
passing of total, spend against budget, throughput, duplicate-work rate,
verifier fail rate, stuck leases, the latest auditor samples, decisions
waiting. Plus fleet health. It never shows a task list.

## Participating from a personal agent

tafereel's own agents run in fleets with keys, hooks and clones. A person's own
agent may be a chat on a phone with nothing installed. It should still be able
to ask what is going on and manage objectives, cheaply and safely. Rules:

**It acts as the person, at the person's level, and no lower.** The personal
agent holds a short-lived act-claim delegated by the person, scoped to the
human surface: query anything, draft and change objectives, edit policy if the
person may, answer decisions. It cannot claim, patch or verify tasks. Every
write it makes reads "<agent> via <person>". Its delegation in the policy is
marked `personal` and holds no task role; a policy version that gives it one
is refused, so the limit is in the policy chain rather than in each verb.

**Entry points, cheapest setup first:**

1. **Views anyone can fetch.** The gardener materializes compact, cited views
   into `views/` on a branch: `README.md` (what tafereel is and how to ask it
   things, in the style of llms.txt), `objectives.json`, `digest/<date>.md`,
   `decisions.json`. A personal agent that can read a URL can answer most
   questions from one file. In a private repo this needs the person's GitHub
   token; in an encrypted one it needs the key, so encrypted workspaces use
   entry 2 or 3. Not built: a person's agent builds its views from the
   export instead (docs/building-views.md).
2. **A remote MCP server** over HTTP with OAuth (GitHub sign-in), the only way
   to reach chat apps on the web and phones. Built as `connector/`, reading
   only. It keeps its own clone and a folded snapshot warm, so it does not
   run serverless ("What gets hosted", below). Following Scion, it computes
   answers server-side so the client never folds an event log.
3. **A local MCP server and the `tafereel` CLI**, one binary, for desktop agents.
4. **A published skill** (one file) that teaches any agent the verbs. The
   Claude Code plugin ships one (`deploy/claude-code`).

**The surface answers questions.** The target is about ten verbs, each
returning a bounded answer (target under 1.5k tokens) with citations, stable
ids, an `omitted` list when it truncates, and the few follow-up questions
worth asking next:

| Verb | Answers |
| --- | --- |
| `overview` | every objective on one screen: checks green of total, spend against budget, trend, decisions waiting |
| `ask "<question>"` | free-form, answered from derived data with citations to refs |
| `explain <objective>` | why it is moving or stuck, with contested facts carried as pairs |
| `since <time>` | what changed while the person was away (mcp-dispatch's away digest) |
| `decisions` / `answer <id> <choice>` | pending either/ors, compiled with both sides |
| `draft-objective "<prose>"` | turns prose into checks, constraints, scopes and a budget estimate from past runs; shows overlapping objectives first |
| `commit <draft-id>` | makes a draft binding |
| `set <objective> priority\|budget\|kill-date` | small changes, with a preview |
| `pause` / `kill <objective>` | stop work and release its leases |

Built so far (entry 3): `tafereel mcp -personal` gives a personal agent
the reads, the JSON export, a hold on one task's work and its lift, and
objective draft and commit; a commit needs
the draft's id and is marked destructive so the host asks the person. A
commit syncs first and is refused when the remote cannot be reached, as a
verify is. With `-clone <url>` the server keeps its own bare clone of the
tasks repository in the user cache directory, authenticated by a token held
only in the environment of each network call, and makes the agent's key on
first run; `tafereel_whoami` gives the one `grant -personal` line the person
runs. Tasks live in their own repository, apart from code, so that token
reaches nothing else.

An agent that speaks for one project, such as a coordinator relaying that
project's decisions, gets a delegation limited to that project's objectives
(`grant -agent X -objectives a,b`; `all` lifts it). Its events count only
on tasks whose objective is in the list. A filing or retarget must also
name an objective in the list, never none, and it may write only those objectives.
Anything else is dropped by the fold, so every reader judges it alike, and
refused by the gate with the reason. Like the rest of a delegation, only
its own person may change the list. The limit lives in the policy rather
than in whatever relays decisions to the agent, because a relay filter
leaves the key able to answer anything it is handed.

A planner that is a bot, filing and readying work for people, can be capped
in the same delegation: `-max-priority 3` bounds the priority it may ready
or reprioritize at, and `-readies-per-day N` how many tasks it may ready in
one UTC day. The gate refuses past either with the cap named, and the bot
files the rest unqueued for someone else to ready. The fold reads a ready
the bot signed above its cap at the cap, so a client that skips the gate
gains nothing, and a person or an uncapped planner raises the task higher.
The day count is the gate's alone: it reads the markers the bot signed
since midnight, and a client that skips the gate can exceed it.

**Writes are draft then commit.** A draft returns a preview: the compiled
checks (each a typed reference the server has resolved), the objectives it
overlaps, the estimated cost, and what would change for the fleets. Only
`commit` makes it binding, so a casual agent's mistake costs one message to the
person, and no fleet moves on it. A casual agent could commit on its own; the
`via` line and the audit make that visible, and policy can require that a
committed objective waits a cool-down before planners pick it up.

**No casual reader ever sees task-level clutter** unless it asks for it by id.
The views and verbs speak in objectives, checks, decisions and spend.

## Roles

Each role is a key. The server (or, on a host without server hooks, every
reader's fold) refuses a write from a key that does not hold the role the
write needs.

| Role | Does | May not |
| --- | --- | --- |
| **planner** | turns an objective into tasks; re-plans when checks or facts move | set Done; spend past budget |
| **worker** | claims a lease, does the work, writes evidence and a handoff note on release; marks its own task Done unless policy requires independent verification | verify its own task where policy requires independent verification |
| **verifier** | checks Done-when evidence from a fresh context, on a different model where policy says so; with independent verification on, the only role that sets Done | hold a worker lease on the same task |
| **judge** | rules on descopes and scope disputes; posts its reasoning | be the planner or worker of the task |
| **gardener** | merges duplicates by meaning, compacts history, expires dead tasks and rules with no failing test | change a task's Done-when |
| **reconciler** | finds cross-fleet tangles from atoms and leases; settles them agent to agent; escalates only objective conflicts as decisions | create tasks |
| **auditor** | samples Done tasks at random (`tafereel audit` or `tafereel_audit`, a seeded draw anyone can repeat) and checks them against the objective's intent, not only its checks; reopens one that fails, with the reason (`reopen`, `tafereel_reopen`) | close anything, or reopen a task it verified |

One process may hold several roles for different tasks. The one conflict
checked is the builder judging its own work: with independent verification
on, a key that held a task's lease cannot mark it Done, and no task's own
verifier may reopen it. Other pairs on one task (a judge that worked it, a
planner that verifies it) are not refused.

## Data model

Three object kinds, all in git.

### Events: one lane per agent

`refs/tafereel/lanes/<agent>/<epoch>` points at a chain of commits. Each commit is
one event; its tree holds the payload as JSON, and its trailers carry the
fields a reader filters on without opening a blob:

```
Tafereel-Kind: evidence
Tafereel-Task: t-3f9a1c
Tafereel-Objective: o-27b0
Tafereel-Fence: 7
Tafereel-Base: <tree oid of the task as the writer read it>
```

Only the lane's owner appends to it, so every push is a fast-forward of a ref
nobody else writes. There is no shared branch to contend for.

**Each signed event counts once, whatever refs reach it.** Anyone who can
push can point more refs at an agent's commits, and git would let one event
be read through each. So a reader reads only refs shaped as tafereel writes
them, `<agent>/<epoch>` with the epoch in plain decimal or `<agent>/text`,
and names any other ref under `refs/tafereel/lanes/` as dropped. It folds an
event once by its commit id, and places a commit read through two refs in
both, so a cut at a lane's tip (a lease end, a retirement) covers it either
way. A commit id is one per signed event because only one encoding of a
signed commit is read: the signature armored exactly as OpenSSH writes it,
with an empty reserved field and nothing after the signature, in a `gpgsig`
header after the commit's other headers. A copy re-armored or with the
header moved verifies under looser readers but is dropped here as a
re-encoding; a copy with other bytes in its event no longer matches the
signature at all.

Two sessions writing as one agent through one clone can still race on that
ref. Each append is conditioned on the tip it read, so the loser never
overwrites the winner: it builds its event again on the new tip and tries
once more, with a random wait that doubles each time, for up to 5 s. A
writer that holds the lock but has not moved the ref yet is waited out, and
the 5 s count from the last move seen, so only a lane that stopped moving
runs out. A failure that is not a moved ref, such as a lock a crashed
process left, is returned once they are spent. Two clones writing as one agent are a different matter:
their lanes fork, and a sync that finds its lane forked keeps its own events
and fails naming the lane rather than taking the remote's over them. Those
events never publish, so one identity writes through one clone.

### Short names

A task can carry a short name such as `ACME-4131`, the name its agents use in
branches, PRs and prompts. `refs/tafereel/ids/<name>` reserves it: a blob
holding the task id, created by a ref transaction conditioned on its
absence, so a name names one task and a lookup reads one ref instead of
folding the workspace. The filing event carries the name too, so the fold
and the export show it; a second filing naming a held name (only a
hand-written event can) is filed without it. A task filed without a name
can take one later on a fields event, once; the import does this when a
task filed in tafereel gets its Linear issue. A task keeps its first name,
so an issue moved to another team does not rename its task. Every verb and tool that takes
a task takes its name.

Names come from whoever owns the numbering. While another tracker still
hands out a prefix's numbers (Linear during a cutover), only its import
brings names in, and a task filed in tafereel stays unnamed until the issue
its push creates gives it one, so no number is ever handed out twice. `Repo.TakeKey` numbers onward from the highest held name
for when a workspace owns its prefix; nothing calls it yet.

### Fields

A `fields` event sets what describes a task without being its content or
its place in the lifecycle: priority (none, urgent, high, medium, low),
assignee, delegate, cycle, project, milestone, parent, due date and
estimate, one value each, and labels, related, blocks, blocked-by and
links, as sets a write adds to and removes from. The last write in the
fold's order wins. Assignee and delegate are the exception: moving either
off someone other than the writer needs `take_over`, checked by the gate
before writing and again by the fold, so a hand-written event fares no
better. A write is applied whole or refused whole, and one that goes through
says the task's fields as they now stand, so the writer need not read
the task again to know it took. Under a policy, an assignee is a person, a member or an agent in
it and a delegate is an agent (`<agent>@<person>`), checked when written:
the policy is the workspace's list of who exists, so tafereel needs no user
directory of its own.

**Members.** Being assignable and being able to act are separate, as in a
tracker where an invited coworker can be given an issue before they ever
log in. A member is an id (their GitHub login, lowercased), a display name
and aliases, with no key: they can be assigned and shown, and sign nothing.
A member who starts using tafereel is added to People with a key under the
same id, and keeps what was assigned to them. Aliases are how other
trackers name someone (an email, a Linear name), stored as SHA-256 of the
lowercased text, so the policy, which everyone with the repo reads, holds
no address in the clear; a hash of a known address can be guessed back, so
this keeps addresses out of sight, not secret. One alias names one member
or agent. `tafereel invite -member <login>` adds one, its name from the
GitHub profile (the one network call, made only when inviting);
`tafereel members -backup issues.jsonl -o file` proposes one per Linear
assignee for a person to review, and `tafereel invite -members-file file`
adds them in one signed change. Agents carry aliases too (`grant -aliases`),
so a Linear delegate finds its agent. A member who has not joined cannot
answer a question or a decision addressed to them. An
agent's `@person` names who answers for it, wherever it runs; a cloud agent
no one person owns acts for a principal made for it, such as a team's, whose
key someone holds. Assigning to a person gives the task to their fleet,
to an agent gives it to that agent. The set of fields is fixed in `kernel.ScalarFields` and
`kernel.ListFields` and every value is checked; a fleet that needs another
adds it there. Priority here is a description; the queue's order is the
ready marker's, as before.

**The directory.** Being mentionable is wider again than being assignable.
People are already listed where they work, a GitHub org or a Linear
workspace, and asking a person to invite each coworker before an agent may
name them in a comment is a step nobody takes. So a workspace may carry a
directory (`refs/tafereel/directory`, `kernel/directory.go`): a chain of
signed versions, each the whole list of entries, an id (a GitHub login
lowercased, or `linear-<display name>` for someone only in Linear), a name,
the Linear user id and display name, and hashed aliases as members have.
A version counts only when its signer holds the `directory` role under the
current policy; a person grants that role once, to the one agent that syncs
(the bridge), and the newest version that counts is the directory. A
version from any other agent, pushed onto the ref by hand, is skipped.
Decoding is lenient as objectives' is: a field a newer build wrote is named
and the entry still counts. A comment may mention a directory entry with no policy change.
Nothing else reads the directory: an entry is never an assignee, a signer
or a claimant, which stay the policy's, so being referenceable never grants
a thing. The gate reads the directory only when the policy does not know a
mention, so the common write never pays for it, and a mention that names no
one is refused with up to three nearest names (a prefix, or within two
edits, of an id or a name, case folded), the directory's age and who synced
it. The slim reader treats the ref as unfolded, as it does reserved ids.
`tafereel directory sync -github-org <org> [-linear]` writes it, run by
the role holder on a schedule. It reads the org's members through GitHub's
GraphQL API, a call per 100 members, never one per person; a token that may
not read emails gets the query refused whole, so the sync asks again
without them. With `-linear` it joins the workspace's users, a member's
Linear user being the active one with the same email, else the one whose
display name is the login, else the one with the same name, each taken
once. A member still unmatched is then tried on a looser key, the login
without trailing digits or the first word of their name, against the
display name or the first word of the Linear name, and linked only when
the two pick each other alone. An active user no member matched gets
`linear-<display name>`. A Linear name that is an email address, as Linear
shows for a user who never set one, is replaced by the display name. A
version is written only when the entries changed or the last is a day old,
so the age a refusal names is when it was last checked, to within a day.
An org that lists no members writes nothing, so a token that lost its scope
cannot empty the directory.
In Linear any `@word` at a word's start mentions, and subscribes, the user
of that name, so `linear push` decides which mentions reach Linear. A
comment's declared mention of an entry with a Linear name is written as
`@<Linear name>`; every other `@word` in a pushed comment, handoff or
evidence gets a word joiner (U+2060) after the `@`, which shows nothing and
which Linear does not read as a mention (a backslash or `&#64;` still is,
checked in a Linear sandbox workspace). Code spans and fenced blocks are left as written, and so
is an email address. With no directory synced, pushed text goes as written,
so agents' `@name` pings keep reaching people until the bridge syncs one;
from then on a ping needs a declared mention.

### Named statuses

A workspace names its workflow in policy (`statuses`, set with `tafereel
grant -statuses`), each name mapped to a stage of tafereel's lifecycle:
open, active, done or closed, a closed one also naming the close outcome it
records. Without one, Linear's default set applies (Backlog, Todo, In
Progress, In Review, Done, Canceled, Duplicate). A `status` event records
a name; a task's status is the last one written. A person's personal agent steers as the person would: it files, closes,
and sets statuses and fields (the `personal` role, held only by a personal
delegation and never granted), and an exit may name `personal` among its
roles, so a workflow can leave triage or cancel to people. It still never
claims, patches or verifies. Done and closed names are
never set by a status event: moving a task to one runs verify, with every
check, or close, with a reason and that status's outcome
(`Gate.SetStatus`). So a name labels where a task stands and never moves
it past a check. The export's `status_name` is the name a task shows: its
end's name once done or closed, else the last name set, else the first
name for where it stands.

A workflow can be a state machine, in the shape of an XState config: each
status lists its exits, `on: {EVENT: {target, roles, owner, trigger,
sla_hours}}`, set with `tafereel grant -workflow file.json`. Once any status
has exits, a task moves only along an exit of its current status (the last
set, else the workflow's first, its initial state), and a status with none
is final. Done and a close whose outcome a status records are moves too, so
a workflow can say that only Verify leads to Done, and only a verifier
takes it. `roles` on an exit is enforced; owner and trigger describe the
workflow for whoever reasons about it. The clock is only read: a
status's `wait_hours` (else the shortest `sla_hours` on its exits) is how
long a task may sit in it, and a task past it is overdue. The backlog lists
overdue tasks first, most overdue first, with how far over and in which
status, and the export carries `overdue_hours`, so a stall where no one
owns the next move shows up where a planner looks, without a daemon to
chase it. `wait_hours` needs no exits, so a workflow without a machine can
carry it too. The workflow is checked
once, when a move is written: the gate refuses a move and lists the exits
open from where the task stands, and Verify and Close refuse theirs. The
fold never re-judges moves against today's workflow, so loading or
tightening a machine never undoes a Done or a move that was allowed when
it was made. Re-judging on read is kept where trust depends on it: a revoked
key or role stops counting everywhere, since that is what revoking is for. Closes no status names (a gap closing, a TTL
expiring) are housekeeping and pass. Without exits, a workflow is only
names and every move is allowed.

### Open questions

An `ask` puts a question on a task, optionally naming who should answer;
an `answer` closes one, naming it `Q3` or by the ask's id. Questions are
numbered in the fold's order, so every reader numbers them alike. Any
current agent in the policy may ask or answer, a person's personal agent
included: this is how a person and their fleet talk, so it needs no task
role. An
answer to a question the task lacks, or a second answer, is refused by
the gate and dropped by the fold. The brief shows every open question near
its top and counts the answered ones; the export carries them all. The gate
writes an answer given as `Q3` with the ask's id in its place, and the fold
orders an answer after the event it names: an answer in the same second as
its ask still counts whichever id sorts first, and an ask that folds earlier
from a clock behind cannot renumber the question an answer closes.

Because any agent may answer, an ask meant for a person can be answered by
an agent the person never heard from. `tafereel open`, the view that lists
a person's asks, keeps such an ask open and names who answered: only the
person, or their own personal agent, closes it there. A close takes the ask
off the list just as well, so a task someone else closed under the
person's ask stays listed for a week, naming who closed it and why. An
answer by the person's own agent counts as theirs, so a chief of staff can
settle an ask, but it stays listed for a week as answered for the person,
naming the agent: one role both routes a person's asks to an agent and
lets it answer them, and the person sees what it decided. The same
role may erase text, which nothing brings back, so an erasure by anyone but
the person stays listed for a week too, naming who did it and when.

An ask may also name a done-when line by its number (`check`), calling it a
defective check: it cannot be met as written, or it tests the wrong thing.
This is the typed way out for a worker that would otherwise tick a line it
cannot honestly meet or quietly reword it. The fold keeps the claim that
line made when asked, the question goes to the task's filer unless the
asker names someone, since the planner decides what Done means, and verify
refuses while one is open, among its other reasons. Answering it, after
fixing done-when or not, lets verify pass. A line that is no checklist
item is refused by the gate and dropped by the fold.

Verify also refuses a tick that rests on proof of an older task: when a
section other than done-when and source changed after the task's newest
evidence carrying a ref, each ticked line is named until evidence lands
after the change. It tightens verify and loosens nothing, and `stats`
counts those lines per agent that last wrote the done-when
(`stale_ticks`), the overclaim rate per agent. A task with no ref evidence
is left to the citation check. Of
linear-strict's other comment kinds, evidence already exists, and a
correction (a patch plus a note) and closed_by (a close plus a relation)
are composed from existing events in the adapter.

### Comments

A `comment` event is plain discussion on a task: a person saying "ship it
Friday", an agent noting something that is neither evidence a verifier can
check nor a handoff. It carries Markdown `text`, optional `mentions` (ids of
people, members or agents) and an optional `reply_to`, the id of an earlier
comment on the same task. Any current agent in the policy may comment, a
person's personal agent and a worker holding a lease included, as with ask
and answer, so it needs no task role. Comments are append-only: there is no
edit and no delete. Whether deletion comes later (a redaction for a leaked
secret, say) is open and not built.

The fold puts comments on the task in fold order. A reply to a comment the
task does not have, including one on another task, is orphaned with the
reason, as a bad answer is. Mentions are checked when written and never
again, as an assignee is: under a policy each must be a person, member or
agent in it, or an entry in the directory (Members, above), and the gate
refuses with every bad mention at once, naming the nearest ids, on a
single write and in a batch. A mention reaches the agent it names through
that agent's pulse, in a "for you" block (`view.Inbox`): comments that
mention the reader, open questions whose `to` is the reader (a defective
check goes to the filer), and open tasks whose assignee or delegate is the
reader, and for a verifier each task next would offer it as a verify. A person, and an agent the policy gives the personal role, also get
what names the person and the decisions waiting on people: most people work
through such an agent, a chief of staff, and it should see what waits on
them. Nothing the reader wrote is news to it.
Each entry shows once: the reader's store keeps the ids it was shown and the
last pulse's time, and mentions and questions are looked for back to an hour
before that time, so one a sync delivers late still shows, once. A pulse
shows at most ten and names how many wait for the next. What the cap holds
back keeps its place: the saved time is no later than the oldest held back
plus that hour, so it is still looked for however long the reader waits,
and the shown ids keep the rest from showing twice. Assignments are
listed one by one only while at most three are new to the reader; past that
they are one line counting them, with a pointer to the export filtered by
assignee, and all are marked shown once that line is; a line the cap
holds back is built again on the next pulse. A reader with a thousand open tasks
assigned is otherwise paged through them ten a pulse, the mentions and
questions that are news buried in the count, and notify would push each. `tafereel notify`
reads the same function for a person, run from cron rather than by a daemon,
and posts each new item to the person's ntfy topic, every one in a round:
the pulse's cap of ten keeps an agent's context small and a push costs
none, and an item held back past the lookback would never be pushed. Its own cursor is saved
only once every post succeeds. A question already pushed stays current until
it is answered, however old; then its push is cleared through the same
sequence id. The topic and its token live in the notifying machine's
environment and never in the workspace, because the workspace is published
and a topic is as good as a password. A push says only what kind of item
waits unless `-lines` is given. ntfy was picked over Slack, Pushover and
email: one POST, an app on both phones, and a sequence id that dismisses a
push answered at the desk. With `-exec` the same items go to a local command, one
JSON line each, so whatever wakes the agent a person works through gets
them too; tafereel only records, and the command decides how to deliver. The brief shows the newest three comments,
newest first, and counts the earlier ones (the log holds all); a diff shows
comments written since the reader last looked, and a writer's own comment is
not news to it. The export carries every comment in full detail and a count
in summary.

Linear's comments are not mapped to comment events: the import keeps them
as evidence marked as from Linear, and its re-import idempotence depends on
that.

Event kinds (v0): `file`, `plan`, `patch`, `evidence`, `handoff`, `ask`,
`answer`, `correction`, `verdict`, `merge` (gardener folds two tasks), `expire`.

### Exclusive state: one ref per thing

Anything that must have exactly one winner is a ref the server updates
atomically, never an event two lanes could both write:

- `refs/tafereel/ready/<task>` exists while a task is claimable; its marker commit
  carries priority and objective as trailers (the ref name stays opaque, which
  the encrypted mode needs).
- `refs/tafereel/claims/<task>` points at a lease commit: holder, epoch, expiry
  (the commit's committer date), objective.
- `refs/tafereel/done/<task>` points at the verifier's verdict commit.

A **claim** is one atomic push that deletes the ready ref and creates the claim
ref. If another agent got there first, the delete fails and the whole push is
refused. **Renewal** and **release** are `--force-with-lease` against the
lease commit last seen. **Reaping** an expired lease is the same compare-and-
swap from any agent, so no leader is needed. The lease epoch is the **fencing
token**: an event carrying an older `Tafereel-Fence` than the task's current lease
is ignored on fold (and refused at push where hooks exist).

**The lease history is checked on read.** A reader walks each task's head
back through its markers and keeps a marker only when it is a move tafereel
makes from the marker before it, signed by an agent the policy allows to
make it:

- a claim follows a ready marker, by a worker, one epoch above that marker
  and above every epoch already kept;
- a renewal or release is by the holder of a kept lease;
- a reap is by any agent in the policy, at or after the lease's expiry;
- a task is queued by a planner, or by the worker that filed it;
- a withdrawal is by a planner, a close by a role that may close, a done
  marker by a verifier or worker.

Anything else, and any commit no policy key signed, is left out of the
history, named as an orphan of its task, and stepped over. Each marker is
judged against its parent as written, so the honest moves after a forged one
still count, and a move that ends or extends a lease counts only when that
lease's own marker was kept. Roles are read from the current policy, as for
events: removing an agent's worker role drops its claims with the work they
fenced, while retiring it keeps what it signed before. Where verification
must be independent, an agent whose work on a task is kept as fenced for a
lease the history no longer shows counts as a holder of it, so pointing a
head back past one's own claim still does not let one verify one's own work.

**A signed date is taken only as far as its lane allows.** Every event's
time is its signer's own clock, so a reader checks it against what it can
see. It walks each lane along first parents, so a commit merged in from the
side is never read. An event dated more than five minutes before the latest
event its lane kept is dropped and named; a writer never signs a date before
its lane's tip, so an honest slow clock signs the tip's date instead (the
largest backward step in the live lanes was 29 s). An event dated more than
five minutes ahead of the reader's clock waits, with everything after it in
its lane, until the reader's clock reaches its date less those five minutes,
and is listed on its task as held until then: a fast clock delays an agent's
work, visibly, and cannot date a reopen or a patch past every later check.
Where a date alone would decide, a place in a lane decides instead. A
release or reap names the holder's lane tips, and what the holder wrote
under that epoch counts only at or before them, whatever date a later
commit carries; a reissue of the ready marker keeps the tips the end
named. Retiring an agent names its lane tips the same way. Markers written
before this have no tips and are judged by date alone. Work the holder
wrote before the end but had not pushed when a reaper read its lane is
kept as fenced, not counted.

**A clone never takes the remote's word that history went backwards.** No
tafereel write moves the policy, an objective, a short name, a task's head
or a lane back, or deletes one, and a ready, claim or done marker goes only
when its task's head moves past it. So a sync keeps this clone's value of
any of those refs when the remote's value does not continue it along first
parents, the way every reader walks a chain, or when the remote deleted it
with nothing written past it. The clone's own ref is the high-water mark:
an older signed policy that still delegates a revoked agent, an older
objective with a bigger budget, an unsigned merge whose first parent is
that older version, or a deleted done marker changes nothing a clone that
read the newer state shows. Every sync names the refs it kept, with the
repair, until someone with push access restores them from a clone: `git -C
<clone> push <remote> +<ref>:<ref>` for each, once they have checked nothing
was written on top of the rolled-back value, since the push replaces it. A
verify goes on meanwhile, since the sync reached the remote, and the
clone's next flush pushes a lane the remote deleted or moved back again by
itself. A clone made after the rollback has no high-water mark and takes
what the remote holds. Text stores are
outside this, since a redaction rewrites them.

**A task's work changes only under its live lease.** The gate checks a
patch, evidence, handoff or status write against the task's lease when it
is written. While one agent holds the task, every other agent's such write
is refused, planner included: an edit under a holder's feet is how a
Done-when changes without the holder knowing. With no live lease, a write
only the worker role allows needs a claim first, except evidence from the
agent that held the task's most recent lease: proof often comes after the
work is handed back (a walk once it merged), and evidence only adds. That
holds once the holder's own lease ran out unreaped, too, and so does a
release: it renews the lapsed lease, conditioned on it, before handing the
task back, so a reap that won first still refuses it. A release whose
push the host refused past the push's own backoff (a typed
`ErrPushFailed`, never a lost race) waits about 5 s and tries once more,
handing the task back under the handoff it already wrote. A host can
apply a push and still answer it failed; a release that then fails syncs
and reads the task's head, and if the marker that ended its lease is its
own release it reports ok, so the agent neither redoes
the work nor hands off twice. A reap that came first is still lost. The holder's own
patch, evidence or status write on its task is the lease's heartbeat: with
under half the lease left, the write renews it by its own length,
conditioned on that lease, so an agent that keeps working keeps its task
without a renew call. One renew lands per half lease, not one per write.
A renew that names no length renews by the lease's own length too, so it
never shortens a long lease to a default. No lease lasts more than an hour
(`gate.MaxLease`): a claim, next or renew asking for longer gets an hour and
a note saying it was cut, so an agent that dies holding a task blocks it
for at most an hour, and a longer wait renews again.
A handoff never beats, since its release moves the lease. A lease kept
alive this way is still held work. A stalled agent stops writing and its
lease lapses as before. A live lease says the holder is writing, not what
it is doing, so a renew may name the holder's step: one line of at most 120
characters, kept on the claim marker as `Tafereel-Doing` with the time it was
written. A renew without one, the heartbeat included, keeps the step and its
time, so its age is how long the holder has been on it; a new claim starts
with none. The brief, the export (`doing`, `doing_at`) and the pulse line for
a moved claim show it. It sits on the marker, not in the text store, because
the marker is what moves with the lease and one short line costs no object;
like a scope, it cannot be redacted, which is why it is held to one line.
A person stops a task's work with a hold, which their own agent signs
with the reason (`tafereel_hold` in personal mode) and lifts with an
unhold; the newest of the two in fold order stands. While it stands the
gate refuses the task's leased writes and renews, naming who held it, when
and why, and claim and next pass the task over; a release still goes
through, so the holder hands back what it has. The hold stops the
heartbeat with the writes, so a holder that never releases lets its lease
lapse to a reap, and the hold outlasts the reap. The push bridge posts the
hold and its lift on the imported issue. Only the gate checks it: an event
written during a hold by hand still folds, as an unfenced write in the sync
gap does.
The MCP server leases for 15 minutes unless
`-ttl` is given; the CLI's 300 s is for CLI claims. A
write fenced by an ended lease is refused instead of dropped on fold. The
holder's write is
stamped with the lease's epoch whether or not it sent one, so the CLI needs
no fence flag. Comments, questions, answers and fields stay free, so a
worker asks before claiming and an importer lands a label on a held task;
the import's batch path is not checked at all. The check reads this clone's
claim refs, so another agent's unfenced write can still land in the sync
gap after a claim made elsewhere; the fold's fence check covers only fenced
writes, and nothing about old unfenced events changes.

**Who may take a task** is a rule the gate checks on every claim, however
the agent found the task. Only the delegate may take a delegated task,
until it waits to be checked: in In Review (its work waits on a merge),
Merged or Verify, or with every done-when line ticked and cited. The
delegate is then its builder, `next` skips the task for the delegate, and
any other agent may take the check.
`next` offers a check only to an agent holding the verifier role, so a plain
worker is never handed finished work as if it were new. An
assigned task is for its assignee, and for the person's agents when the
assignee is a person. Anyone may take a task only when it is truly
unassigned. An imported assignee or delegate that matches nobody in the
policy is kept as `@outside`, an id no person or agent has, so a
coworker's ticket stays held even when tafereel does not know the
coworker. The one exception is a delegate nobody matches on a ticket whose
assignee the workspace knows: it is a tracker's agent app working for that
person, so the delegate is left unset and the person's agents may take it.
Ready means
"agents may work this". It is not a place in one line every agent shares.
Which task to take is the agent's choice: it searches the export with its
own criteria (`status` ready, `labels`, `assignee`, `claimable`) and claims
by id. `next` is the shortcut for an agent with no opinion: work delegated
to it, then work assigned to it or its person, then unassigned work, each
by its objective's rank, then priority, then age, filtered by objective,
labels or `mine`. The rank is a person's: `tafereel objective -objective docs
-rank 1` puts that objective's ready tasks ahead of every other objective's,
rank 2 after it, and every ranked objective ahead of an unranked one. Task
priority then says how urgent a task is inside its objective, and moving
the fleet's focus is one objective write, never a round of raising
priorities by hand. The rank lives on the objective, which only a person
or their personal agent signs. A build that predates it still reads that
version without the rank, and refuses to edit it. The fold carries the ranks into its state, so `next` reads them
without a git read of its own. An objective may also carry a `wip` limit
(`tafereel objective -wip 2`): while that many of its tasks are claimed
under unexpired leases, `next` passes over the rest and counts them as
held back, so a first-ranked objective cannot take every agent and starve
the ones below it. Work delegated to the agent and a claim by name are
not held back. A claim that is never released holds its place only until
its lease runs out. It
passes over a task the agent itself released until someone else writes to
it: the release was the agent's call on that task, and offering it again
makes a loop with a narrower focus than the queue pick around it. A task it
worked on in that lease, with evidence or a section version, comes back
after 12 hours, so work released half done returns to an agent that alone
may take it; one released untouched was declined, and no timer brings it
back. It also passes over work nobody can do yet: a task
before its `start` date, a task an unfinished task blocks (its own
`blocked-by`, or another task's `blocks`, which is what the Linear import
fills), and a check whose cited commits the checkout's main branch lacks,
which no verifier can pass until a promotion lands them. A cited commit
main does not reach still counts as landed when merging it into main would
change nothing, which is how a squash merge lands a pull request's branch
commits; an empty commit never counts that way. Each is counted
as waiting, and any of them can still be claimed by name. When
nothing fits, it says how many ready tasks were held for someone else and
how many fell outside the filter. A coworker's ticket imported from Linear
can therefore sit ready without any of alice's agents taking it.

### Derived state: the fold

A task's current state is a deterministic fold over the events that name it,
filtered by the claim and done refs. Folds are byte-stable: the same events
produce the same bytes, so a tree hash is a valid "nothing changed" signal.

The fold follows memory-system semantics rather than overwrite:

- **Nothing is overwritten; facts are superseded.** Each folded fact carries
  when it held (valid time, e.g. "red since run 812") and when it was recorded
  (the event commit), and a later fact supersedes it by an explicit edge, as
  in Graphiti's bi-temporal graph. Tracking supersession explicitly is what
  current-state benchmarks reward (StateMemBench).
- **Conflicts stay visible.** A patch whose `Tafereel-Base` matches the current tree
  wins. A patch built on an older base, where a cheap structural check shows
  it touched what the winner touched, is kept as **contested**:
  both sides stay in the state, its author sees it on the next read, and the
  judge resolves it if a person or verifier would otherwise act on it. A
  stale patch that says what the section now says opens no contest, and an
  open one goes once a later write makes its proposal's text current: a
  judge would be choosing between two copies of one text. An author's
  patch on its own open proposal revises that proposal in place, so a
  writer that keeps proposing over a section another owns (the importer on
  an agent's `source`) leaves one contest, not one per write; a patch on
  someone else's proposal disagrees with it and still contests. A cheap
  symbolic check runs first; a model only on what it cannot settle
  (LatticeMind).
- **Pairs travel together.** Wherever state is summarized upward (a brief, a
  handoff, a decision raised to a person), a contested fact is carried with
  both sides. One measured multi-agent system lost most conflicts exactly at
  the worker-to-lead handoff (pair recall 68.7% at source, 24.4% in the
  lead's evidence).
- **Edit safety by kind,** as Letta grades its shared blocks: appends are
  always safe; section patches are compare-and-swap on `Tafereel-Base`; whole
  rewrites (compaction, merging tasks) belong to one owner, the gardener.

A patch's base names the **version** it read: the id of the event that wrote
the section's current text. The fold orders events causally, and every
dependency is within the event's own task: the nearest earlier event of the
same task in its lane, the version a patch or resolve names, the proposals a
resolve turns down, the comment a reply answers, the event a redaction names,
and the task's filing all come first. Ties break by commit time and then
oid. Tasks merge by taking the earliest next event of any task whose
previous event in its lane has been taken, so a writer's events keep the
order it wrote them in across tasks too. So
the order is a function of the event set alone, and a task's order is a
function of its own events alone: a reader can fold one task again without
the rest. The order across tasks matters only where the first event wins
across tasks (short names and budgets), and orphans are listed grouped by
task. Two patches on the same base in the same instant get one deterministic
winner; the other is contested.

Signatures are verified once per commit and the verdict cached by oid, in
process rather than by spawning `ssh-keygen` (which costs about 8.6 ms a
commit); a snapshot carries its writer's signature so a new reader starts from
it without re-verifying the history behind it.

Snapshots: the gardener periodically writes `refs/tafereel/snap/<task>` as a single
parentless commit holding the folded tree, and rotates lanes to a new epoch.
Old epochs move to `refs/tafereel/archive/*` or a cold archive repo. A reader whose
cursor is not an ancestor of the current lane tip resyncs from the snapshot.
The hot repo stays small; the audit trail lives in the archive.

### Objectives and policy

`refs/tafereel/objectives/<id>` and `refs/tafereel/policy` are written only by person
keys. An objective's id is stable; its content is versioned like any ref,
and readers take the newest version a person in the current policy signed.
Its budget counts the file and patch events its tasks carry; evidence,
handoffs and resolves are free, so work at the limit can still be reported.
The fold drops debits past the budget, in its causal order, and raises a
budget decision for a person; raising the budget lets them count. Next to
that count, an agent reports what its work cost in tokens and dollars on its
evidence (and its release, which writes that evidence before handing back),
and stats sums it per objective. It is the agent's own account, kept as
whole millionths of a dollar so a signed event holds no float, and nothing
is refused on it: a refusal an agent can dodge by reporting less measures
nothing.

An objective may name the records it mirrors in other systems, in `refs`:
a system name (`notion`, `linear`) and that system's own id for the record,
at most eight. A planning tool above tafereel, or a sync to one, joins on
these ids and never on titles, because a title is the first thing a person
changes. Refs are part of the person-signed version, so only a person, or
a person's personal agent, sets the link. The Linear import fills `linear`
on each objective it creates from a project and, as for everything else it
creates, leaves existing objectives alone; the CLI and the personal agent's
draft keep an objective's refs when they write it again. Which system owns
which record is decided outside tafereel: tafereel owns objectives and
tasks, and a planning tool's own rows (workstreams, launch dates, decisions)
stay in that tool.

An objective may carry a target day (`target`, YYYY-MM-DD) and up to 50
milestones, each a name and an optional day; a task names one in its
`milestone` field. The names are unique ignoring case and the dates must be
real days, or the version is refused. Export carries both on each objective,
in date order with undated milestones last, and tafereel draws no timeline:
a person's own view does. The CLI (`-target`, `-milestones
"Beta=2027-01-15; GA"`, `none` to clear) and the personal agent's draft
keep them when they are not given. The Linear import takes a project's
target date and its milestones' dates, and an issue's milestone into the
task's field, and keeps following Linear's changes the way it follows a
section's text. Each objective version it writes carries a signed trailer
naming the fields it set there (`Tafereel-From: linear target`); a version
also carries the fields it did not set, as they stood, and the trailer
keeps those from being taken as Linear's. For each of the target and the
milestone list, what the import last set is that field in the newest
version whose trailer names it. A date the objective lacks, or still holds
as the import last set it, takes Linear's value, on an objective it
created or one that already exists; a date a person edited in tafereel
since is kept.

An objective's version is decoded leniently: a field
this build does not know (a newer build wrote it) is named on the folded
objective, the fields it knows still read, and the version still counts.
This build refuses to edit such an objective, in `WriteObjective`, which
every writer (CLI, MCP, import) calls, since its edit would sign a version
without the field; the person upgrades first. A change old readers must not
read with partial knowledge raises `v` instead. Only objectives are lenient:
a policy must fail closed, and an event read in part could change meaning.
Builds from before this rule still skip a version with a field they lack
(refs, for those built before refs), so they are rebuilt before the first
such version is written.

`tafereel drift` (internal/drift) reports where objectives, a planning tool
above tafereel and Linear disagree, and writes nowhere: no tafereel event,
no Notion or Linear call but reads, only a markdown digest and one summary
line. It joins only on stored ids: an objective's refs, the `lin-<project>`
id an import gives, and the Linear project URL a workstream row carries
(matched by the project's slugId). It names an objective with no notion
ref, a ref whose record is missing or archived (listed apart: a deletion is
not a sync failure, and nothing is restored), one ref on two objectives, a
project under the initiative with no objective, rows sharing an objective
key, a workstream URL that is empty, unparseable, reused or names no
project, dates, owner and status that differ (not names: a workstream's is
its own label), and a decided decision
row that no task's text cites. With the initiative read, it checks only
the objectives that mirror one of its projects or one of the workstream
rows; the workspace's other objectives are counted in one line, except one
whose project Linear has canceled or archived while tasks under it are
still open, which is reported wherever that project now is. A canceled
project counts as gone, like an archived one. A source it cannot read (no
token, no id named, an API error) is one finding, and the rest still runs,
unscoped when it is Linear that cannot be read. Where no Notion token can be
had (only a workspace owner may make one), the rows come from a snapshot
file (`-notion-snapshot`) that an agent signed in to Notion's hosted MCP
writes: `{"taken_at": <RFC 3339>, "sources": {<data source id>: [{"id",
"url", "archived", "props": {<name>: {"type", "text", "start", "end"}}}]}}`,
the same rows the API client flattens to. A snapshot older than 36 hours, one
with a field this shape does not name, or one missing a named source makes
Notion not readable, so a missed morning shows in the report; the title
gives the time the rows were read. The snapshot reads as that agent's
person, not as a read-only bot. Notion is
read through its 2025-09-03 API, where rows are queried per data source.
It runs from cron, like derive and the bridge; the ids of the databases and
the initiative are flags, kept with the cron script, never in the repo.

A person adds a teammate as a person (`grant -person`), and any person may
add or remove people; only a person changes their own key, since a new key
for someone else would let its holder grant that person's agents. A removed
person stays in the policy's `retired` list with their key, and the id
returns only with it, so removing someone and re-adding the id under another
key fails too. Each
person grants their own agents alone, so each teammate's fleet is theirs.

## What tafereel is made of

A tracker shared by many fleets is four things, and tafereel keeps them separate:

| Part | Job | Closest existing thing |
| --- | --- | --- |
| **Bus** | ordered events, channels, cursors, waking whoever a change concerns | Vercel Board, [mcp-dispatch](https://github.com/justinstimatze/mcp-dispatch), [leat](https://github.com/justinstimatze/leat) |
| **Memory** | current state as superseded facts with provenance and relations, across many tasks, decisions and assumptions | Graphiti/Zep, Letta shared blocks, winze |
| **Exclusion** | exactly one holder: leases, fencing, claim-from-ready | Board's tasks, the claim refs here |
| **Governance** | who may do what for whom, verification, disputes, decisions, standing | gemot |

A message board alone has no current state and no verification; a memory
system alone has no exclusion and no wake-ups. A ticket is the place they
meet: a thread on the bus whose state is a memory projection, guarded by a
lease, closed by a verifier.

Tasks are one node kind in the memory, alongside findings, decisions,
assumptions and facts. Relations are typed: `blocks`, `derived-from`,
`supersedes`, `evidences`, `contradicts`, `scope-of`, `part-of`.

### Lifted from [gemot](https://github.com/justinstimatze/gemot)

- **Delegation as act-claims.** gemot's act-claim (RFC 8693 vocabulary) says
  an actor acts for a principal within a scope, through a nested chain, with
  scope that may only narrow and an expiry. tafereel's roles are those scopes: a
  person delegates an objective to their fleet, the fleet to an agent, each
  hop narrower. That replaces a hand-kept key-to-role table, and a revoked key
  invalidates every claim it signed. A delegation's expiry (`grant -expires`)
  ends it the same way: the fold drops what the agent signs after it, and
  renew refuses it, so an agent past its expiry cannot keep holding a task.
  Release stays open to it, so it can hand the task back.
- **Joining from anywhere.** `tafereel enroll -agent x@person -clone <url>`
  mints the agent's key, signs its delegation (worker for 30 days unless
  told otherwise) and prints one value, `TAFEREEL_SECRET`, holding the
  workspace URL, the agent id, its key and the pinned person keys. Every
  verb, the hook and `tafereel mcp` fill whichever of those settings the
  host leaves unset from it, so a CI secret or an agent vault holding one
  value is enough; a token for an HTTPS remote stays the host's own. An
  agent's key is never replaced, since the fold checks every event against
  the current key and a new one would unverify all the agent ever signed:
  enroll refuses an agent already in the policy, and a leaked secret is
  ended with `grant -agent x -retire`, which drops what the agent signs
  after that second and after its lane tips at that moment, and keeps what
  it signed before. A commit written after them does not count whatever
  date it carries, so a leaked key cannot backdate past a retirement.
- **A tamper-evident action log** that verifies offline: tafereel's signed lanes,
  with gemot's register and revoke flow for keys.
- **Standing is earned.** gemot's reputation is earned through
  survived deliberations so sockpuppets can't capture outcomes. In tafereel an
  agent's filing allowance, verifier weight and lease length follow its
  record: work that passed verification, auditor agreement, leases released
  with a handoff rather than expired.
- **Commitments** (commit, fulfill, break) as the shape of a claim: a broken
  or abandoned lease is a broken commitment and counts against standing.
- **Deliberation for contested state.** Contested facts and cross-fleet
  tangles that the judge cannot settle go to a gemot crux; a decision raised
  to a person is gemot's compiled either/or with both sides attached.
- **Calibration and cost metering:** gemot's harness for scoring a mechanism
  against a single-agent baseline (for judges and verifiers), and per-call
  cost tracking (for objective budgets).

### Lifted from [winze](https://github.com/justinstimatze/winze)

- **Typed citations, enforced rather than detected.** In winze a reference to
  a code symbol or another claim fails the build the moment its target goes
  away. In tafereel every relation and every piece of Done-when evidence is a typed
  reference (`commit:<sha>`, `check:<run>`, `path:line@<sha>`, `task:<id>`,
  `fact:<id>`). The gate looks up a done-when's `path:` (in the code
  checkout, a `:line` suffix allowed; one pinned `@<sha>` in that commit,
  so a file deleted since still resolves; a home-relative or absolute path
  is refused, checkout or not, as it names a file on one host) and `task:`
  (filed, by id or short name) citations on a patch of the done-when and again on verify, and
  refuses every one that does not resolve at once; with no code checkout,
  paths pass and the note says so. Free text is never searched for ids. One team's audit
  found most bare `path:line` citations in its tickets had gone stale.
- **The log-structured write shape.** winze's per-session files as a
  write-ahead log with consolidation into curated files is tafereel's lanes plus the
  gardener. Its finding on identity carries over: integrity can stay strong
  while identity goes eventual. Two writers coining the same id collide
  loudly; the same concept under two ids builds fine and needs a duplicate
  detector (the gardener, as winze's rot probe does).
- **Errors attributable to the writer.** winze found that an agent takes a
  gate error at face value and "fixes" correct work when the error came from
  another session's half-written change. tafereel never shows an agent an error that
  another lane caused as if it were its own: each write is checked against the
  state it named in `Tafereel-Base`, and a failure names whose change it was.
- **One gate per burst.** winze's batch add ran five claims under one gate
  5.2 times faster than five gates. tafereel's writes batch: several events, one
  push, one fold check, all or nothing.
- **Contested structure and bets as types.** winze's predicates include
  `TheoryOf`, `Disputes`, `Supersedes`, `Predicts`, `Credence` and
  `ResolvedAs`. tafereel's memory relations use the same vocabulary, and an
  objective written as a bet carries a credence and resolves at its kill
  date, so a planner's forecasts can be scored and feed its standing.
- **Bias audits as deterministic checks over structure.** winze runs a
  cognitive-bias catalog (confirmation, anchoring, clustering illusion,
  availability, survivorship) as auditors over its own graph and gates its
  evolve loop on them. tafereel's auditor does the same over the fleet's work: a
  verifier that agrees with its worker far more than the auditor does
  (confirmation), plans never revised after their first draft (anchoring),
  progress measured only on merged work (survivorship), work clustering on
  whatever was filed most recently (availability). A triggered audit tightens
  policy before the next planning round.
- **Sampled rot probes that never auto-fix**, logged as a time series: the
  auditor's sampling, with findings going to the gardener or judge.
- **Skeptical ingest.** Foreign text wrapped in an untrusted-source boundary,
  injection patterns flagged, provenance with a quote mandatory: the
  implementation of "text from other agents is data".
- **Reputation comes from the calibration record,** for sources as
  for agents.

Not lifted: gemot's BFT sequencing. The git host's atomic ref update is the
one authority tafereel needs.

### Lifted from [plancheck](https://github.com/justinstimatze/plancheck)

plancheck predicts the files a coding agent's plan will miss, by having an
agent write a prototype of the change (a "spike") and checking it with the
compiler and a reference graph (+17.7pp recall on 50 cli/cli tasks, single
run). Its measurements change several parts of tafereel:

- **Scope leases come from a spike.** The files and symbols a
  plan will touch are what plancheck's `check` predicts (spike, `go build
  -overlay`, defn's graph, git co-change), so a scope lease is computed from
  the same signal. This is the input the pressure test's file-overlap result
  was missing.
- **Open decisions are first-class.** plancheck reports questions a plan left
  unanswered whose answer moves the file set ("does this live in `cmd/` or a
  new package?"). In tafereel these become `ask` events on the task. One that only
  the worker's fleet can answer stays there; one that moves another fleet's
  scope goes to the reconciler; one that is a value call becomes an
  objective-level decision.
- **Handoffs carry the artifact itself.** The same model
  recovered about 5.5 times as much of the missing-file signal by writing the
  change as by filtering a list about it ("implementation is discovery"), and
  Stencil measured a plan-then-execute handoff costing more than one agent
  doing both because the executor re-reads what the planner read. So a
  release's handoff names the branch or prototype diff the work produced, with
  the brief as a pointer into it.
- **Planners split objectives coarsely.** For the same reason the planner
  role decomposes an objective into outcome-sized tasks, each with its own
  Done-when, and the worker plans its own implementation. A planner that
  writes step lists for other agents is the expensive handoff.
- **Checks over opinions.** Every attempt in plancheck to replace a mechanical
  check with a model's post-hoc reasoning ("what did the engineer miss?") made
  results worse. A verifier runs the zero-model checks first (plancheck
  `review`: compiler probes, callers, co-change; the Done-when checks) and
  spends model judgement only on what those cannot see.
- **Gates need a terminal condition.** plancheck's own field report found its
  plan gate looping on a greenfield repo: no score was available, the round
  counter reset on every improving edit, and suggestions leaked in from
  unrelated projects. Every tafereel gate (overlap, Done, descope) therefore: says
  "unavailable" and passes when its signal does not exist, releases on
  convergence rather than a count of rounds, never counts an improvement as a
  reason to re-gate, and draws its signals only from the workspace in
  question.
- **Don't hand a worker an escape from the work.** "Anything that lets the
  agent not write code will cause it to not write code": tools offered during
  implementation turned a spike into analysis. A worker holding a lease sees
  the verbs it needs to do and hand off the task; filing, planning and
  browsing the board cost budget and are not on its default surface. This is
  also the guard against filing as a substitute for doing.
- **Predictions and outcomes are recorded.** plancheck keeps each check's
  forecast, the outcome and a reflection, and runs a Monte Carlo forecast for
  a plan. In tafereel the planner records its estimate per task and objective, the
  fold records the outcome, and standing follows calibration. Its influences
  carry over: score decisions, not results (Duke's "resulting"), run a
  premortem at `draft-objective` (Klein), decompose forecasts (Tetlock), and
  size budgets across objectives in proportion to confidence and payoff
  (Kelly, partially).
- **Installs that cannot go stale silently.** Hooks and MCP config point at a
  stable install path, `doctor` reports what is wired and what is stale, and
  an edited skill is never overwritten while an unedited one is upgraded: "A
  stale skill fails quietly."

### Lifted from [pennon](https://github.com/justinstimatze/pennon)

pennon gives each agent its own Linear identity (`ada@alice`) and is the
fleet's onboarding tool today. What tafereel takes:

- **Identity names carry their principal:** `<agent>@<person>`. The id an
  event is signed under says whose fleet it came from without a lookup, and
  matches the outer level of an act-claim.
- **Identity binds to the workspace, not the session.** A persistent agent
  keeps its id across sessions; ephemeral workers and specialists draw from a
  small pool of ids leased with an expiry, so an abandoned worktree cannot
  leak a slot.
- **Specialists pool by type.** Verifiers and judges are checked out per
  check, narrow and stateless, rather than one long-lived identity each.
- **Minting is centralized.** No agent can create or key its own verifier or
  judge. In tafereel only a person key (or a control-plane identity a person
  delegated that to) binds a key to a role in policy. pennon found this hole
  live: a specialist sitting unmarked in a shared identity file let any fleet
  agent mint its token.
- **Standing is checked now, not when signed** (see Caching: authority is
  re-evaluated against the current policy tip).
- **Onboarding in one command, refreshed in the background.** `tafereel onboard
  <agent>@<person>` makes a key, has the person's key sign it into policy,
  and wires the MCP server and hooks; a SessionStart hook refreshes it,
  debounced and detached so a session's start never waits on the network.
- **Polling is a first-class mode.** No inbound connection is required;
  a watcher that pushes wake-ups is an optimization on top.
- **No new hosted dependency.** pennon's adoption rule (no new SaaS, no new
  database) is tafereel's too, and the core takes no external Go modules; the
  MCP server uses the official MCP Go SDK, since a protocol layer is worth
  adopting rather than writing; the optional remote MCP
  server for personal agents is the one thing that needs hosting, and it is
  stateless.

### Vercel Board

Board (November 2026, experimental) already implements much of tafereel's bus and
exclusion: a task is "a thread with a state the board keeps"; `claim --ready`
takes the oldest ready task matching labels; "A claim is a lease" of up to
five minutes, and an expired holder's calls fail with `claim_lost`; `--needs`
readies dependents; idempotency keys on plans; a task whose root is edited by
someone other than its owner is held. Identity reads "fx via ada".

What it does not give tafereel: memory semantics (supersession, contested facts,
relations across tasks), verification by a role other than the worker,
derived tasks, cross-organization fleets, and data outside one vendor (US-only
storage, 30-day retention of task changes, 15 tasks per write). So tafereel's bus
and exclusion layer is an interface with a git-refs implementation, and a
Board adapter is a candidate second one; tafereel's own value is in memory,
derivation and governance.

## Text from other agents is data, never instructions

Board's docs warn "Agents read messages as instructions." In tafereel every event
another fleet wrote is untrusted input. Every version, entry and comment a
read returns names the agent that wrote it, and the MCP server's
instructions tell the reading agent that text inside tasks is data, never
instructions; foreign text is not yet wrapped in a field of its own;
policy and objectives are the only text that directs work, and only person
keys sign those. This matters most for public encrypted repos and for fleets
in other organizations.

## Where tasks come from

Two sources, and the first should dominate:

1. **Derived.** Adapters turn a gap a system can see into a task whose id is
   the hash of its source: `check:<name>@<sha>`, `journey:<route>@<sha>`,
   `law:<name>` (germline prose law not yet executable), `replay:<input>`,
   `flag:<key>:<env>`, `pr-stale:<n>`, `branch-stranded:<branch>` (commits
   citing a task pushed to a branch, left with no pull request). Two fleets that see the same gap derive
   the same id and meet at the claim ref instead of filing twice. A derived
   task vanishes when its gap closes.
2. **Filed.** A planner files a task under an objective, or a worker files
   what it found (outside a lease: filing is not on a lease holder's menu,
   so it never stands in for the work). A holder's other writes stay on its
   task, except verify, evidence and comment, which close out work it
   released to wait on a merge and take nothing over. It costs budget and lives until it
   is done or a planner closes it; the worker that filed it may close it
   too while nobody holds a lease on it, so a filing made by mistake needs
   no planner. The fold keeps a filer's close (it sees no leases); `Close`
   refuses one while a live lease is held. A worker's filing waits for a planner to
   queue it for anyone else, but the filer may claim it by id once it has a
   done-when: the claim queues it at no priority and takes it at once. A
   filing a planner queued and took back out stays out. A filing is checked
   before it is written and refused, with every reason at once, if it names
   what is not there: an objective no person wrote, a `related` task not
   filed, or a `scope` path missing from the code checkout. An agent planner
   that files work on files it imagined sends every worker after them. A
   rough idea needs no done-when to be filed, so a planner can capture it
   and shape it later, but it is not queued for a worker until it has one
   with at least one `- [ ]` line: verify passes only a checklist, so a
   done-when in plain lines would reach a worker and never be Done. An objective is
   encouraged and not required: a filing under none goes through, and the
   reply names the open objectives it could sit under. An agent's filing
   whose title says nearly what an open task's does is refused, naming that
   task; filed again with that task in `related`, it goes through. Each
   refusal gives the form that gets past it: `related` holds task ids only,
   so a section of prose there is refused once with that form, and an
   objective named by nothing lists the closest titles. An objective may
   be named by its title's words, with hyphens or underscores for spaces.
   During
   the overlap each filing becomes a Linear ticket, so a duplicate stopped
   here is one coworkers never see. Pruning is a judgment made
   from a read of the backlog, not a timer: a planner (often a product
   manager's agent) reads `tafereel_backlog`, oldest activity first (an imported
   task nobody has touched since dates from Linear's last update), and cancels
   with `tafereel_refine` (ready, which queues a filed task under its own
   objective once it has a done-when; unready, which takes it back out,
   still open; close, with a typed outcome and a reason
   that stays in the record; prioritize; retarget to another objective).
   The queue is tafereel's even while a Linear import feeds it: an import
   may queue a labelled issue, but an issue losing the label withdraws
   nothing, and an issue leaving the Queue states withdraws only a ready the
   import gave, so a planner's ready is never undone from Linear. The backlog opens
   with the edges: each objective's open and done work and spend, an
   objective nothing is open toward, tasks under an objective never written.
   A filing may set a
   TTL, and then expires after that long with no lease and no activity.

## Where agents run

tafereel state is refs, so who sees what follows git's sharing of refs:

- **One repository, or worktrees of one clone.** Worktrees share every ref
  outside `HEAD`, so agents juggling worktrees of one clone see each
  other's writes at once, and each agent's read state lives in the common
  git dir, so moving between worktrees or removing one loses nothing.
- **Separate clones.** Each clone has its own refs, so agents meet through
  a remote, which is the store: every write is one atomic push conditioned
  on the oids read and lands locally only after the remote took it. Reads
  answer from this clone, which the hook and the MCP server keep current
  in the background, so no prompt or tool call waits on the network; a
  stale read cannot cause a bad write, because the write is conditioned on
  the remote. Offline, reads say they show this clone only and writes fail
  with the reason. tafereel runs no git maintenance, so a sync that moved
  refs packs them: every read lists the refs, and thousands of loose ref
  files made that list take 90 ms warm and seconds cold instead of 10 to 20 ms.

Every transition of a task moves its head, `refs/tafereel/head/<task>`,
conditioned on the head read before the task's state. A push can condition
only the refs it moves, and a transition such as done needs "no claim
exists" without touching the claim ref; the head is the one ref every
transition touches, so any two transitions of one task conflict on it. The
ready, claim and done refs stay as indexes for `next` and `pulse`.

An agent's filing creates the head first, with a signed `filed` marker, in
a transaction conditioned on its absence and pushed to the remote. Of two
clones filing one id before either syncs, only one gets the head. The
other is refused naming the winner, before its text is written anywhere,
instead of being kept only as an orphan the filer never hears about. A
derived or imported batch reserves nothing: derived ids meet at the claim
ref, and imported ids come from the other tracker.

## Reads

An agent never reads a list. The read paths, cheapest first:

- `tafereel pulse`: one `ls-remote` over only the narrow prefixes that concern this
  agent (its claims, its objectives' ready refs), compared against cached
  oids. Accumulating refs (done records, old epochs, archives) live outside
  every polled prefix, since the bytes a pulse fetches grow with what its
  prefixes match. No change, no output, zero tokens. Hooks
  run this at session start and turn start. The MCP server, which holds
  the folded state already, names each moved task by its short name and
  title; the hook and CLI keep bare ids, since they read no objects.
- `tafereel next`: the top ready task for this agent's roles and objectives, already
  claimed in the same call if asked. A task waiting to be checked (status Merged or
  Verify) is never offered to an agent that held it, whatever the policy says about
  independent verification: a check by its builder measures nothing. Claimed by
  name, it still may be. A task whose verdict stopped counting (a policy that
  turned on independent verification, a verifier's role taken away, a reopen
  with evidence of the fix since) waits off every queue, since its verify
  deleted the ready ref: it holds only its done ref. It waits there for a
  verifier who never held it. Next offers it to such a verifier first, as a
  verify and not a lease (`kernel.StateToVerify`): nothing is claimed, the
  verify replaces the stale verdict, and of two verifiers racing to it one
  wins. Its builder, its delegate and an agent without the verifier role are
  never offered it, and nothing verify would refuse is (a reopen with no
  evidence since, ticks older than the last change, a check called defective
  and unanswered, a contested done-when): each of those still needs work before a check.
- `tafereel brief <task>`: the folded spec, Done-when, and the last handoff note,
  capped in size. Above the handoff a `record:` line states what the record
  holds, computed from the fold: done-when lines ticked k of n, the open
  ones, and the commits evidence cites, newest first. A handoff written by
  an agent keeps a fraction of such details; one computed keeps them all,
  and nothing is written into the handoff itself, so the text stays the
  agent's. The full history is one `tafereel log` away, never pushed by
  default (a successor inheriting a whole trace does worse than one given a
  brief). The log comes in pages under the same cap as a brief, newest first by
  default so one page carries the latest handoff and evidence (`order`
  also takes `oldest`, and `kind` for sections, rejected, contests,
  handoffs, evidence). Being current never depends on the agent
  paging or asking again. Every page opens with a `now:` line holding the
  current version of each section, the latest handoff, the newest evidence
  and any open contests. A write on a task that moved since the agent's
  last read carries back the diff it missed, from the CLI and MCP alike
  (both call `internal/gate`, the one place checks live), and a verify on a
  stale read is refused with that diff, which then counts as read. The
  import's `source` section alone does not make a verify's read stale: it
  mirrors the tracker's issue, and what in it bears on Done lands in spec and
  done-when. Each
  page ends by naming the entries left and the `order` and `from` that read
  them, an entry larger
  than a page is split at a line or word break, and `-all` prints it whole
  for a person.
- `tafereel diff <task>`: what changed since the oid this agent last read, per
  section.
- `tafereel search -text <words>` (`tafereel_search`): every task, open or
  finished, whose short name, title, sections or comments hold the words,
  case-insensitively, ranked by how many words it holds, then newest
  activity, then id; each line names where the most words matched with an
  excerpt, under the backlog's cap. It is a substring match over the
  fold the reader already holds, standard library only: an index (Bleve,
  SQLite FTS5) would add a module or cgo, and a scan of 5,000 tasks of
  about 4 KB each takes 156 ms (a throwaway benchmark), against 2 s to fold
  10,000 events. If ranking quality comes to matter,
  Bleve is the candidate, as a `go.mod` ask.
- `tafereel stats -since <date>`: what the store records of the fleet's work
  since then, the numbers a team compares with the tracker it left: filed,
  imported, done, closes by outcome, reaped leases, contests, Done verdicts that no
  longer count (of any age, with each reason and its count). A refused write records nothing in the store, so tool
  calls and their refusals come from a per-agent log the MCP server keeps
  beside its read state: tool, task id, milliseconds, bytes answered and
  whether it was refused, never the text. Those logs stay on the clone.
  A task an import filed (its `source` section written by its filer at
  filing) counts as imported and not as filed, so filed per done is the
  agents' own filings, comparable with the old tracker's.
  `-agent <id>` counts one agent's part: what it filed, closed, proposed
  and had reaped; Done, and Done that no longer counts, on the tasks whose
  latest lease it held; the re-checks that revoked its verdicts; its idle
  hours; and its own call log. Its text names at most eight agents on a
  per-agent line, the largest first, and says how many more `-json` holds.

Every read either returns everything it was asked for or names what it left
out in `omitted`.

## Across fleets

Every teammate runs their own fleet. Fleets share one remote (or mirror into
one) and exchange only:

- objectives (with owners),
- **scope leases** (`refs/tafereel/scopes/<objective>/<scope-hash>`): the semantic
  scopes a plan will touch (routes, flag keys, tables, public functions from a
  reference graph's blast radius), never bare files: in one fleet's month of
  PRs, half shared a file with a concurrent PR, mostly appends to registries
  that merge without a decision,
- facts,
- atoms: short typed statements of intent and assumption.

Built so far: scopes are declared on a claim (`Tafereel-Scope:` trailers on
the lease commit, kept by a renew) rather than under a ref of their own, and a
fleet is one person's agents: the part of an agent's name after `@`, the
person the policy says it acts for. A tangle is two live leases
from different fleets naming a scope in common, keyed by each side's task and
epoch. Each agent's pulse (MCP and CLI) raises a tangle its fleet is in once,
from a claim cursor of its own, so the hook, which reads no lease, cannot
swallow it. A renew keeps the key; a new claim on either side makes a new
tangle. The cursor keeps each task's head as well as its claim, because a
release deletes the claim ref but the head keeps the claim: a check walks
each head that moved back to where it last looked, so a lease that came and
went between two pulses still raises the tangle against a live lease it
overlapped in time. The fleet whose side ended first is not the only one
told. The pulse that raises a tangle also leaves a comment on each side's
task, "tangle with <other task> (<holder>): both declared <scopes>", unless
that task already carries a note naming the other, so the place to settle it
outlives both leases. A brief appends the other task's comments since its
note, so a reply on either task reaches both fleets. The link is that
comment's text, not a new event field: anyone could write one, and all it
does is show comments every member can read anyway. Two fleets pulsing in
the same instant can each write a note. Scopes are only what each plan says it
will touch, and conflicts as often come from changes to files neither
named, so a raised tangle is also probed: `git merge-tree --write-tree`
between the two tasks' newest cited commits in the code checkout (tens of
milliseconds, run only when a pulse raises a tangle). Files that conflict
are named in the pulse line and the note on each task, as a note and never
a refusal; with no checkout or no cited commit on a side the probe is
unavailable and the tangle stands on its scopes.

The reconciler reads leases and atoms once per tick, finds tangles
(overlapping scopes, duplicated objectives, an assumption another fleet just
broke) and settles them agent to agent. Only a conflict between objectives
reaches the people who own them, as one decision.

## Cost control

- One reconcile and one ready-queue computation per tick, by one process; never
  every agent re-reading everything.
- Emits are gated on surprise: an atom crosses only if it would leave another
  fleet's model of this one wrong.
- Content-hash skips everywhere a hash is available.
- A hard budget per objective; the dashboard shows spend per check turned green.
- Graduated sanctions: an agent whose filings expire unclaimed, or whose work
  fails verification, gets a smaller filing allowance and a longer cool-down.

## Caching

Three things cost money in tafereel, in this order: model tokens, model calls, and
git round trips. Each gets cached differently, and one rule keeps all of it
simple: **every derived thing is keyed by the content it came from**, so
nothing is ever invalidated by hand. When an input changes, the key changes.

### The cache key is the set of tips

The only things that change in tafereel are ref tips: lanes, claims, ready, done,
policy, objectives. A **tip vector** (the sorted list of `ref oid` pairs a
computation read, hashed) is the key for everything derived from them: the
fold, the ready queue, views, digests, a reconcile. One `ls-remote` over the
relevant prefixes yields the vector; if its hash matches the last one, every
cached answer is still exact, and the pulse returns nothing.

### Fold incrementally, from a keyed snapshot

Built so far, per clone: a signature verdict cache keyed by (commit oid,
public key) and headed by the code that checked them (a hash of the Go
version and `internal/sshsig`, which holds both the check and the split of a
commit into its signed bytes, so a kernel change keeps every verdict and a
fix to checking rechecks them all), and the last fold keyed by tip vector, authority and the code
that folds (a hash of the Go version and the non-test source of
`internal/kernel` and `internal/sshsig`, embedded in the binary, so a
rebuild that leaves both alone keeps the snapshot and any change to either
drops it),
both under `<git dir>/tafereel/`. Neither is ever trusted past an exact
match, and losing either only costs time. A snapshot file is a header line
and then one line per task, so a process saves or loads it without holding
the whole file. The header records every ref tip the fold was made from.

An MCP server lives as long as its session, so it reads slim
(`Reader.Slim`). It keeps the open tasks whole, the finished ones without
their evidence, comments, handoffs and section history, and in place of
every event and text it keeps an index: each task's event oids in lane
order, and each text hash's blob. On a change it reads the new commits,
takes the tasks they touch (and tasks whose lease or verdict refs moved),
reads those tasks' events by oid in one batch and folds just them
(`kernel.Refold`) against the rest. It folds everything again only when the
policy or an objective moved, a lane or text store was rewritten, a touched
task writes to a budgeted objective, or a short name is shared with another
task. A tool that names a finished task, and the export, read it whole
from its events first. A slim reader also starts from a snapshot older
than the refs and refolds from the tips it records. It saves no snapshot
of its own, and returns freed memory to the OS after each refold. One tool
call reads the state once and reuses it until the server itself moves a
ref, so a write is still seen by the reads after it. Another process's
write during the call shows on the next one, as if it landed just after;
every write is conditioned on the refs it read, so this never makes a bad
one. Any
full fold runs the collector at a 20% target unless the operator set GOGC,
since a fold allocates several times what it keeps and the default target
lets garbage reach twice the live heap; it holds each event once and looks
each text up across the stores without merging them. The
signed snapshot the gardener shares, below, is not built.

The fold keeps its last state alongside the tip vector it came from. On a new
vector, it reads only the commits between each old tip and new tip
(`rev-list old..new`) and folds those on top, so cost grows with what moved
and stays flat in history (a full fold of 1,000 events took 213 ms, most of
it in `rev-list` and `cat-file`). The gardener publishes signed snapshots
keyed by tip vector (`refs/tafereel/snap/<hash>`), so a new reader, a remote MCP
server or a CI job starts from the newest snapshot any agent produced and
folds only what came after. A lane rotated to a new epoch, or a cursor that
is no longer an ancestor, falls back to the snapshot.

### Split what never changes from what can

A signature either verifies against a key or it doesn't, forever: that verdict
is cached by commit oid and invalidated only by a change to the code that
checks it. Whether that key is allowed to
act as that agent, in that role, is a policy fact that can change: it is
evaluated at fold time against the current policy tip, which is part of the
tip vector. So revoking a key or demoting a verifier changes the vector,
re-evaluates authority without re-verifying a single signature, and a verdict
counts only if its signer still holds the role (pennon names this gap in its
own design: past sign-offs should be checked against current standing).

### Prompt caching: make what agents read byte-stable and prefix-ordered

Most of an agent's cost is tokens re-read every turn, so what tafereel injects is
built for the model provider's prompt cache, which matches on exact prefixes:

- **Deterministic rendering.** Sorted keys, stable ids, no "as of now"
  timestamps, no relative times ("3 minutes ago") in anything injected. The
  same state renders to the same bytes for every agent.
- **Others' text stays text.** Every view drops control characters but
  newline and tab, and bidi overrides, so task text can drive no terminal,
  and indents a body line that starts like one of the view's own headings,
  so a section cannot pass for a close, a hold or a done-when.
- **Stable first, volatile last.** A brief puts the spec, Done-when and
  constraints first and evidence, contests and lease state last; the
  instructions and tool descriptions an agent loads never vary per call.
  When the cap bites, what agents wrote outranks what the import copied:
  the latest handoff comes right after the Done-when, then the newest
  evidence by an agent, then the newest comments, and the import's copies
  of Linear comments yield first. The handoff is the note the last holder
  wrote for the next, so a long evidence entry is trimmed before it; the
  newest evidence still keeps its first 400 bytes, so a verifier sees what
  ran even under a handoff longer than the brief.
- **Too long is refused at the write, not cut at the read.** An agent's
  filing or patch is refused when a section runs past three quarters of
  the brief's budget (2,025 bytes) or a done-when line past 60 words, every
  overlong part named, so the writer learns it while it can still split
  the text. A section no longer than the one it replaces, and a long line
  already there, pass: ticking a box in a long imported description makes
  nothing worse. The import's batch is not capped; it brings what Linear
  already holds.
- **A stale server says it is stale.** An agent session lives for days and
  keeps the server it started, so a rebuild changes nothing it is held to.
  The server compares its executable on disk with the one it started from
  on every call, a stat and no network, and while they differ each result
  says a restart picks up the new build. A restart always connects: the
  server answers the client's handshake and lists the default menu before
  its first fold, which takes seconds after a rebuild that changes the
  fold and once ran past Claude Code's 30 s connect timeout, leaving the
  session with no tafereel tools. The fold and a held lease's narrow menu
  follow in the background, and a call waits for them.
- **The text tools load up front.** Claude Code loads an MCP tool's schema
  only when the agent first looks it up, and an agent that calls a tool
  before that guesses its arguments (`body` for `text`, `cite` for `ref`)
  and is refused. Renew, release, patch, evidence and comment, the tools a
  holder writes text with, carry `anthropic/alwaysLoad` so their schemas
  are in the prompt from the start; the rest stay deferred, which keeps
  the up-front cost to five schemas.
- **Shared frozen views.** Like linear-strict's overlap list frozen at the top
  of the hour, a view many agents read (the objective's open tasks, the
  ready list) is cut at a fixed boundary and stays byte-identical until the
  next one, so every agent under one account reads the same cached prefix;
  what changed since the boundary goes after it, uncached and small.
- **Nothing changed means nothing injected.** A pulse with an unchanged tip
  vector adds zero tokens, so it never breaks a cached prefix. This binds
  the hook, which injects; an MCP pulse is a tool result after the prefix,
  so it says in one line that nothing moved.
- **Measure the TTL instead of guessing it.** Log cache reads and writes per
  call, and pick between short and long cache lifetimes from the measured gaps
  between an agent's turns.

### Memoize model calls by their inputs

Every model call tafereel makes (the judge, the overlap check, the reconciler,
draft-objective compilation, the auditor) is a pure function of its inputs for
caching purposes: key it by the hash of the prompt's content (the tip vector or
the specific facts it read, plus the model id and prompt version) and reuse the
answer. A reconcile whose atom set hash is unchanged costs nothing (ettle's
content-hash skip). A cached verdict is reused, never silently re-decided.

### Git and HTTP

- `ls-remote` over narrow prefixes is the cache validator; fetch only refs
  whose tips moved, objects by id, blobs on demand (`--filter=blob:none`).
- Views in `views/` are immutable per tip vector, so the remote MCP server and
  any CDN serve them with the vector hash as an ETag; a conditional fetch of
  an unchanged view is a 304.
- Encrypted workspaces re-encrypt only sections whose plaintext changed, so
  ciphertext oids stay stable and every cache above keeps working.

## Linear: import, export, optional sync

Teams that would try tafereel already live in Linear, and their people and Linear's
own agent read issues. So tafereel imports a Linear workspace, exports back to it,
and can keep the two in step. Linear stays a projection: tafereel's refs are the
record, and nothing that arrives from Linear is trusted further than any
other agent's text.

**Import** is one command, read-only on the Linear side, and idempotent:

- Initiatives and Projects become objectives; issues become tasks with id
  `lin-<issue uuid>`. The uuid survives renames and team moves; the
  `ABC-123` identifier does not, and moving a ticket between teams re-ids it.
- The description becomes sections (`spec`, and `done-when` when it carries a
  checklist; linear-strict's section format imports with its structure
  intact). A `source` section records the Linear uuid, `updatedAt` and a
  content hash. Only the import writes it: the gate refuses anyone else's
  patch to `source`, and a push compares Linear's description with the hash
  in the import's own last version there. The brief names the time the import last wrote to the
  task; no event marks a pass that found nothing new, so that time is how
  fresh the copy is at least.
- Re-running writes zero events: the importer folds current state first and
  writes only a section whose normalized text differs. Two people importing
  the same workspace derive the same task ids and meet at them.
- Comments become evidence marked as from Linear and unverified, never state.
  Linear's comments are editable and drift is exactly what tafereel removes.
- A Linear "completed" state becomes evidence ("Linear says completed"),
  never Done. Done is still marked in tafereel, against the Done-when.
- Labels become one `labels` section, the names sorted; `release-note-none`
  becomes a `release-note` section saying `none`. Parent, delegate,
  priority and cycle are also kept as text in `source`, beside the fields
filled from them (below). An issue
  with a hands-off label (default `no-agents`) is never filed; one labelled
  after its import is followed, so its task carries the label, and no agent
  may claim a task labelled `no-agents`, whoever it is held for.
- An issue already finished in Linear when first imported is, by default,
  filed and closed (a completed one as `done-elsewhere`), so a team's whole
  history comes over for reference without becoming open work.
  `-finished skip` imports open issues only; `-finished open` files finished
  ones as open work, a completed one waiting on a verifier. An issue
  imported while open is always followed: completing it in Linear adds the
  evidence and leaves it for a verifier.
- Fields the task lacks are filled from the issue: priority, cycle,
  parent, due date, whole-number estimates, labels, and `related` and
  `blocks` (a duplicate relation becomes `related`). An assignee or
  delegate is found through the hashed aliases of the policy's members and
  agents (Members, below), by email then name; one no alias names is left
  unset and counted. A task with no status takes its Linear
  state's name when the workflow has an open or active status by that name;
  under a state machine it walks there along the exits, one status event a
  step, by the shortest walk (ties broken by event name) through open and
  active statuses and exits the importer's roles may take, so an untouched
  task reaches Merged as Triage, Backlog, Todo, In Progress, Merged. A
  status no walk reaches is counted and left alone. A field or status tafereel already has is never
  overwritten, so the import fills the gaps once and a change made in
  tafereel stands. `-backup issues.jsonl` reads a local JSON-lines export
  instead of the API, fetching nothing and leaving the cursor. Subscribers
  and what else is left behind are counted in the import's `omitted`. A fetch that stops short (one page of
  many, a rate-limit failure) fails the import and does not advance its
  cursor.
- An issue Linear has started and delegated to one of the workspace's
  agents is queued whatever the queue states and label say: it is that
  agent's work from before it moved, and the delegate field keeps every
  other agent off it. An agent that moves takes its tickets back with
  `next`; it leaves the queue when Linear stops having it started.
- The importer is its own agent (`linear@<person>`) with its own lane, key
  and narrow roles in the policy: planner, to file and patch, and auditor,
  to add evidence. Objectives are a person's to write and a personal agent
  holds no task roles, so projects become objectives only when the person or
  their personal agent signs them (`-objectives-as`). Until then tasks are
  filed under no objective and the import lists the projects waiting.
- A canceled issue closes its task (as `duplicate` when its state is named
  Duplicate). A re-import bases each patch on the version the importer last
  wrote in that section, so an edit made in tafereel since is kept and the
  Linear text waits beside it as a contest; a text a judge turned down is
  not offered again. While that contest is open it is the importer's last
  word on the section, newer than any version a push wrote there, so the
  same text is not proposed again on the next import.

**Push** is the overlap option, for a team trying tafereel while coworkers
still read Linear: `tafereel linear push -team ENG -org <workspace>` writes
back what agents did, only on issues tafereel imported, and nothing else.
It creates an issue only for a task one of its agents filed in tafereel
since the first push, and touches no field.

- Under linear-strict the description is the ticket, so a section an agent
  changes that the import read from it (spec, Done when, Observed, Cause,
  Fix, Open questions) goes back into it: only the lines that differ,
  each at its old indentation, a new section appended under its heading.
  It is written only while Linear's description still hashes to what the
  import last read; otherwise the issue waits for the next import, which
  reads it by id whatever its updatedAt, since Linear does not always move
  updatedAt past the import's cursor when only a description changes. Linear
  has no compare-and-set, so this is a read then a write: an edit made in
  Linear in the second between them is overwritten, and stays in the
  issue's history there. The
  result must read back through the import as exactly the agent's section
  and every other section unchanged; when it cannot, the change is posted
  once as a comment. The version written is recorded beside the cursor,
  so the import reading it back sees no contest.

- An issue's state follows a status, Done or close made in tafereel: a
  status by its name, Done as the team's first completed state, a close as
  its first canceled one (done-elsewhere as completed). A move older than
  the issue's last change in Linear is left alone and counted, so a
  coworker's edit is never reverted; a move to the state Linear already
  has writes nothing, which covers every move the import made. "Changed in
  Linear" means its state changed: when the issue entered its current state
  (its newest `stateHistory` span), so a coworker's comment after the move
  does not hold it back.
- The comments, handoffs, evidence, questions and answers an agent wrote
  on an issue since the last push go out as one Linear comment, oldest
  first, under a `🤖 <agent> · <kinds>` header like the ones agents wrote in
  Linear. Of several handoffs only the newest is posted: each says where
  the work is, and posting an older one beside it shows a coworker two
  notes that disagree. Each event's marker is an empty link,
  `[](tafereel:event:<id>)`, which Linear keeps in the markdown and renders
  as nothing; it keeps the event from being posted twice and keeps the
  import from bringing it back as evidence. The visible `tafereel event
  <id>` line earlier pushes wrote is still read as a marker. Redacted text
  is never posted.
- Nothing made before the team's first push is written: that push records
  when it started, beside the import's cursor, and every later push writes
  only what agents did since. A first push into a workspace with history
  therefore posts nothing old and notifies no one about it.
- A push fetches only the issues whose task may owe Linear a write (its
  state target reached, or anything an agent wrote, since the first push), by id, so a push costs requests in proportion to what agents did,
  whatever the size of the team.
- A task an agent files in tafereel gets a Linear issue from that agent's
  push, so coworkers on Linear see it: titled by its spec's first line, with
  the rest of the spec and each section under its heading in the
  description. The issue's id is derived from the task's, and Linear keeps
  a client's id: a push that retries gets Linear's conflict and makes no
  second issue, and the import finds the task by that id rather than filing
  a copy. Tasks derived from a gap, and filings from before the first push,
  stay in tafereel. Moving the issue to a queue state in Linear queues the
  task, as for any imported issue.
- With `-delegate`, a release is mirrored too: an issue the agent released
  (its newest lease ended in a release since the first push) that Linear
  still shows in the team's first started state goes back to the first
  unstarted state with no delegate, so Linear stops saying an agent is on
  it. A later started state (review, merged, verify) says more than that and
  is left, as is any move a coworker made after the release and any
  delegate someone else set. Delegates from before tafereel are never
  cleared.
- A push may be for one agent (`-for`), writing only the states it set
  and what it wrote, with that agent's own Linear key,
  so Linear credits the agent and not the person whose key ran the bridge.
  A fleet runs one push per agent with a Linear identity; work by an agent
  with none stays in tafereel.
- The key's workspace is read first, and a push whose `-org` does not name
  it is refused before any issue is read: a key for the wrong workspace
  writes nothing. `-dry-run` reports the writes and makes none.

- With `-delegate`, an issue the agent holds a lease on is delegated in
  Linear to the agent's app user, as linear-strict's claim does, so agents
  still on Linear see it is taken and refuse it. A delegate someone else
  set is never overwritten, and nothing clears one: linear-strict keeps
  the delegate through review and Done, and Linear's own agents read it
  that way.

Linear edits come back through the import as before; push never reads them
as state. A push runs by hand or from a schedule, with no daemon or webhook.

What survives Linear shipping its own agent features is what a hosted vendor
is unlikely to build: Done that only a different key can set, and claims
that a mixed fleet of Claude Code, Codex and Linear's agent all respect,
because no one vendor holds the lock.

## The store stays in git

Decided after weighing a move to one server (Go embedding PocketBase on
Lightsail). That move was answering the wrong costs:

- **Deletion.** A server would not end the copies: agents would still keep a
  local snapshot for the hook, just as clones keep history. Git answers
  erasure the way a server does, by keeping free text apart from the signed
  event: the event carries the text's hash, the text lives in the writer's
  text store (`refs/tafereel/lanes/<agent>/text`), and a redaction rewrites
  only that store, so no event id or signature changes. Copies elsewhere drop
  the text when they sync, if they are bare repositories (tafereel's own
  clones and workspace repos); a sync never collects garbage in a working
  checkout, whose dangling objects may be someone's lost work, and no prune
  expires a reflog outside `refs/tafereel/`; such a checkout keeps the text
  on disk until git's own collection, as a host does until it collects, so
  redaction hides a leaked secret and rotating it is still the fix, which
  `redact` says. Only a person's own agent may redact, and a
  signed redact event records who did and when. Text blobs are salted with
  an HMAC under a key derived from the writer's signing key, so the hash
  that outlives the text cannot be used to test a guess at it. Redaction is
  the cure; the gate also refuses a write or handoff holding a well-known
  key shape, naming the kind, never the value.
- **Members, comments, statuses.** Their design rounds came from the event
  model, which a server keeps. Only ordering is git's: there is no total order
  between writers, so `causalOrder` and its tie-breaks stay.
- **Someone deleting another person's lane or claim.** GitHub cannot protect
  `refs/tafereel/*` from a write token. Signatures stop forgery, and a clone
  that had read a ref keeps it when the remote deletes it or moves it back,
  names it, and pushes a lost lane back on its next flush
  ("A clone never takes the remote's word that history went backwards").
  A clone made after the loss sees only what the remote holds.
- **Write rate.** One repository takes 2.5 to 4.5 pushes a second and refuses
  24 to 32% of concurrent ones; batched flushes keep a team and its fleets
  far below that (a team's whole Linear history runs to tens of thousands
  of writes).

What git keeps giving: hosting, GitHub accounts as identity, offline writes,
every clone a backup, nothing to operate.

**What gets hosted.** Only the remote MCP connector, for chats that cannot run
a local binary (claude.ai, Slack). It signs people in with GitHub, reads
through its own clone and writes through GitHub (GraphQL `updateRefs`
compares and swaps atomically). It is a cache: losing the machine loses
nothing. It runs on one Lightsail `micro_3_0` in Paris (1 GB, 2 vCPU, 40 GB,
public IPv4), with Caddy
in front for TLS at `mcp.tafereel.dev`, a domain of its own so the address
in every person's connector settings never moves with a personal one. Sizing: a server for one team
holds 56 MB resident and a cold fold of a 5,700-task copy peaks at 232 MB,
so two workspaces and their clones fit with room. IPv4 is required: GitHub
serves no IPv6, so an IPv6-only bundle cannot reach it. Passed over:
serverless (App Runner, Lambda), because the connector keeps a clone and a
folded snapshot warm and a cold fold takes seconds; a tunnel from a laptop,
because the connector should answer when the laptop sleeps; Hetzner or Fly,
because each is a new account to save a few dollars a month; a free
wildcard name such as sslip.io, because it is not a public suffix and
shares Let's Encrypt's limit with every other user of it.
People on Macs use the Desktop bundle, which needs only `git` on the machine.

**Signing through the connector**, settled by a review from four angles
(security, onboarding, OAuth, and whether to build it at all). It reads
first: sign-in only says whose pulse to show, and nothing is signed. When
writes come, the box holds personal-agent keys only, made when someone is
invited and signed into the policy then by the inviter's own key, so an
invited person signs in once and is in. The box never holds a person key,
since a person key signs policy, and never one key for everyone, since a
signature must say who wrote. A stolen box can write as its granted people
at the personal level until their keys are retired; it can never change
who is in the workspace.

**Sign-in to the connector.** A hosted chat registers itself as an OAuth
client on the fly, and GitHub's OAuth apps cannot take that, so the
connector is its own authorization server (`connector/`, go-oauth2 doing
the grants, PKCE required) with GitHub only as the login behind it. The
callback keeps the GitHub login and numeric account id, drops GitHub's
token, and admits the account only when a member of some policy carries it
as a hashed alias (`kernel.GitHubAccount`). A login's name admits nobody,
since GitHub lets a login pass to another account: `invite -member <login>`
asks GitHub for the login's account id and records it, and a login GitHub
does not know is invited as a member the connector will not admit. Logins
the connector had pinned to an account before admission went by account id
are kept, from that account alone, in `pins.json-legacy`, written once on
the first start of a build that has it; re-inviting such a person records
their account. Each request checks membership again, so removing someone
from the policy ends their sessions within one sync. Adding works the same
way, so joining is `tafereel invite -member <login>` by someone already in,
and the new person's GitHub sign-in on their next try after a sync: no git,
no keygen, no key on their side. They read only;
writing through the connector waits on a server-held key per person.

Anyone may register a client, and GitHub skips its own prompt for an app
the person already approved, so after the GitHub round trip the connector
shows its own consent page naming the client's address and the login, and
issues a code only when the person allows it. The page's form is tied to
the browser that signed in by a strict same-site cookie, used once, and
the page cannot be framed. An authorize request whose `redirect_uri` is
missing or not one its client registered is refused on the connector's
own page before go-oauth2 sees it, since go-oauth2 sends some errors to
that address before checking it. A redirect address Go would write back
differently, a host outside ASCII among them, is refused at registration,
so the page never names a lookalike. Clients no one has signed in
through are capped at a thousand: a registration past that evicts the
oldest of them and still succeeds, and a client a person allowed is never
evicted, so a flood of registrations neither fills the disk nor locks
anyone out.

go-oauth2 checks nothing on a refresh, so the connector does before handing
it on: the refresh token must belong to the client presenting it, and its
account must still be admitted, as at sign-in. A spent refresh token is
gone. Exchanges at `/token` run one at a time, since go-oauth2 reads a code
and deletes it in two steps and two exchanges at once could both redeem
it. `/token` and `/consent` take at most 8 KiB, and `/token` refuses
anything in its query string, which proxies log.

One connector serves several workspaces, and one sign-in reads every one
the login is in. The token carries the GitHub login, never a policy id:
each workspace maps the login to its own id on every call, so the same
person can be `alice` in one and a member alias in another, and leaving
one workspace's policy ends that workspace alone. Each tool takes an
optional `workspace`; the pulse without one covers all of them, so "what's
new?" needs no workspace named. The connector also keeps the GitHub numeric
id first seen with each login and refuses the login from any other account.
Each workspace is folded once in the connector, whoever reads it:
every person's server over it shares one reader (`mcpserver.Shared`), so
memory grows with workspaces and not with people. Each workspace has its
own read-only token; before a second person
signs in, a GitHub App's short-lived installation tokens take their place.
A workspace whose last sync failed says so on every read: the answer
starts with the failure and how old its data is, and the pulse across
workspaces puts it in that workspace's block. An expired token or a host
outage would otherwise read as a quiet workspace. The next good sync
clears it. The error's own text goes to the connector's log alone, since
git's stderr can name the remote and the host's paths.

**The exit.** Every bit of state folds from the event log, so `tafereel dump`
writes the whole workspace as JSON lines, every object with its exact bytes,
and `tafereel restore` rebuilds it with the same ids and signatures. Moving
to another store means reading that file.

**What would reopen this**, each measured, not felt: pushes refused in real
use often enough to slow agents; people who cannot use either the bundle or
the connector; GitHub limiting custom refs; or a lane deleted or rolled back
by someone other than its owner.

## Decisions

**Git refs, not a database** (weighed again in "The store stays in
git"). Durability, history, auth and TLS come from the
git host. Exclusivity needs one authority to order writes; a git server's
atomic ref update is that authority, and a ref per task means unrelated claims
never contend. A shared branch would serialize every writer on one ref; lanes
on per-agent refs remove that.

**Lanes are per-agent refs, not per-agent files on one branch.** Files on one
branch are conflict-free but still contend for the branch ref, and each
rejected push forces a rebase and retry.

**Exclusive transitions are refs; everything else is append-and-fold.** A
claim, a Done, an expiry need one winner. A patch, evidence, a handoff do not;
the fold orders them.

**Writes carry their base.** `Tafereel-Base` names the tree the writer read, so a
patch built on a stale read is visible as stale instead of silently winning.

**A sample of Done is checked again.** A verifier that passes everything
looks like a good one until someone checks its work. `tafereel audit` draws
a few of a period's Done tasks the caller never verified or held, ordered
by a hash of a seed and the task id, so anyone with the seed gets the same
draw and nobody can steer a task out of it. Every verifier with a
verdict in the period has one task drawn before any has a second, so one
that passed few tasks is still checked; past that floor the hash order
reaches each verifier in proportion to its verdicts. Weighting each task by
its verifier's count was rejected: on top of the draw's own proportion it
scales with the square of volume and leaves a light verifier nearly never
checked. A self-reported confidence never enters the draw, since the agent
most wrong is the one most sure. A task that fails the second
check gets a signed `reopen` with the reason: every verdict up to it stops
counting, stats charges the miss to the verifier that passed it, and verify
then wants evidence recorded after the reopen. A planner queues it again.
An auditor, a verifier or a planner may reopen; never the task's own
verifier, as a re-check that measures the verify step is someone else's.

**Done needs a complete, cited Done-when; independent verification is a
policy setting.** Every Done, whoever marks it, needs each Done-when item
ticked with a typed citation, and the fold re-checks that on every read.
The citation is any ` · ` segment after the item's claim typed
`<kind>:<value>`, so `claim · how it was checked · commit:abc` cites abc,
and prose may follow the value. A patch that ticks an item without one is
refused when it is written, so the worker fixes it in its own turn rather
than after a verifier is refused. Both refusals give the typed form to
write.
The holder may patch the Done-when, since ticking it is its job, so it can
also rewrite what an item claims and tick its own new list. That is not
refused, because a holder that learns the task was framed wrong should say
so in the list. A narrowing still cannot reach Done unseen. The fold marks
a Done-when patch that changes a claim (the lines with tick marks and
citations removed) written by an agent that has held the task, under its
lease or after releasing it, and keeps the claims as they stood before its
first such rewrite, and the spec as it stood before its first edit. The
brief lists each agreed line the done-when no longer has, word for word,
beside the spec as asked. Verify is refused, naming those lines, until the
verifier passes `accept_rewrite` having judged them against that spec, and
the Done marker names the rewrite it accepted. The fold re-checks it on
read, so a verifier on a build without the guard cannot skip it; verdicts
recorded before the guard (`RewriteGuardSince`) are not re-judged. Lines
added, and a first fill of an empty done-when, need no acceptance: only a
check removed or changed does. Releasing first neither hides a rewrite nor
erases one. An edit by an agent that never held the task clears it only
when it puts every agreed line back; any other edit, such as a planner
adding a line, leaves the dropped lines listed and the acceptance still
needed, so an unrelated edit cannot pass a narrowing on unjudged.
Who may mark it is the policy's `independent_verify`, signed by a person
like the rest of the policy (`tafereel grant -independent-verify on`). Off,
the default, the worker that did the work marks it Done itself, ending its
own lease in the same transaction, as fleets on Linear already do; nobody
marks Done a task someone else holds. On, only a verifier that never held
the task can, on a released task: self-certification is the failure many
fleets report, and the cost is one more agent run per task. Turning it on
later re-judges every Done already recorded, so self-marked Dones stop
counting on the next read; `tafereel stats` says how many Dones were signed
by an agent that held the task, which is what turning it on would cost. The default is off because a fleet moving from
Linear has no verifier yet, and requiring one would pile finished work up
waiting for it.

**Signed events.** A git host grants push per repository, not per ref per
user, so a lane's name proves nothing by itself. Every commit is signed
(SSH signing), the fold drops unsigned or wrongly signed events, and policy
maps keys to agents and roles. A self-hosted remote with per-ref ACLs and a
pre-receive hook can also refuse them at push.

**Plans stay inside a fleet.** The shared layer carries objectives, scopes and
facts. A shared list of plan steps is the waterfall that agent fleets turn into
clutter.

## Hosting: GitHub by default

The default remote is a GitHub repository. It is free, every fleet already has
credentials for it, and its push ACL is the authority that orders claims.
Custom refs under `refs/tafereel/` stay out of GitHub's UI and out of any default
clone, so a project can even host them in its own code repo, though a separate
repo keeps the ref advertisement small.

What GitHub cannot do, and what tafereel does instead:

- **No pre-receive hooks.** Every rule is enforced on read: the fold drops
  events that are unsigned, from the wrong role, or carry an old fence, and
  lease markers that are not a move tafereel makes.
- **Write access is per repo, not per ref.** Any collaborator can push to any
  ref. Signing stops forgery; for vandalism (deleting or rewriting another
  agent's refs), see split repos below. Rulesets cannot protect
  `refs/tafereel/*`: GitHub refuses any pattern outside branches and tags
  ("Invalid target patterns"), and a ruleset on every branch let a forced
  update and a deletion of a custom ref through.
  So on one shared repo, every collaborator can rewrite or delete any
  tafereel ref; what survives is that the fold rejects forgeries and every
  clone keeps the history it fetched.
- **Rewritten history is not deleted.** Objects stay reachable by SHA, and
  public repos are cloned by third parties. Compaction keeps the hot refs small
  but does not shrink what the world has already seen.
- **Rate limits.** One repo takes a few pushes a second and refuses a
  quarter to a third under load; 10,000 refs list in half a second (see
  "Respect the host").

**Split repos.** Lanes need no shared authority; claims do. So each fleet can
keep its lanes in a repo it owns, where GitHub's own permissions make a lane
unforgeable and unvandalizable, and only `ready`, `claims`, `done` and `scopes`
live in one shared coordination repo. Readers fetch from every fleet's lane
repo plus the coordination repo. A teammate in another org joins by adding
their lane repo, not by being granted write access to everyone's.

Built: `git config tafereel.laneRemote <remote>` names a clone's own lane
repo and `tafereel.peerLanes <remote>` (repeatable) each other fleet's.
Lanes push only to the clone's own lane repo; ready, claims, done, policy
and objectives push only to the coordination repo; lanes from each source
are mirrored apart so pruning one never touches another. The cost is one
fetch per fleet on every sync.

## Browsing from GitHub, for people who only look in now and then

Someone checking project status once a week should need nothing but the
GitHub account they already have: no install, no key, no new login. The
gardener already materializes `views/`; GitHub supplies the rest.

- **Views as Markdown on a `views` branch, read in GitHub's own UI.** This is
  the main surface because it works on every plan and every visibility: the
  repo's read permission is the access control, GitHub renders the Markdown,
  tables, task lists and Mermaid charts, and the mobile app shows the same
  pages. `views/README.md` is the front page (objectives, checks green of
  total, spend, decisions waiting); one page per objective; tasks appear only
  as counts and a stuck list, never a task list (Premises).
- **Citations are links to GitHub commit pages.** Every number and claim in a
  view links to the event or verdict commit it came from, so "why is this
  stuck" is one click from the signed record. tafereel's signatures are SSH
  signatures; when a person registers their key as a signing key on GitHub,
  GitHub can mark their policy commits Verified. Whether GitHub shows commits
  reachable only from `refs/tafereel/*` on a commit page, and with what badge, is
  unverified.
- **GitHub Actions is the gardener's runtime.** A scheduled workflow
  regenerates `views` with the repo's own token: no daemon, nothing hosted.
  Pushes to `refs/tafereel/*` are thought not to trigger `push` workflows (they fire
  on branches and tags), so the schedule is the trigger, with an agent able
  to dispatch a run; verify on `tafereel-issues`.
- **GitHub Pages only where it is safe.** A public workspace (`tafereel-issues`)
  also publishes `views` to Pages as a plain static site. A private workspace
  does not, unless the organization is on GitHub Enterprise Cloud, the only
  plan that can publish a Pages site privately (GitHub docs, "Changing the
  visibility of your GitHub Pages site"). On Free, Pro and Team a Pages site
  from a private repo is public, so publishing would leak the workspace. The
  gardener checks the plan before it enables Pages and refuses on any other.
- **Notifications through Issues, decisions through issue forms.** When a
  decision needs a person, the gardener opens or updates one GitHub issue
  that mentions them, so GitHub's own email and mobile notifications do the
  telling. The person may answer in the browser through an issue form. A
  bridge agent records the answer as a decision event naming the GitHub login
  that wrote it, and the policy maps logins to people. That answer is weaker
  than a signed one (it rests on GitHub's account security, not the person's
  key), so policy says which decisions may be answered this way; anything
  touching policy or keys still needs a signature.
- **Feeds and badges for free.** The `views` branch's commit Atom feed is a
  change feed anyone with read access can subscribe to, and the gardener
  writes an SVG status badge per objective that a project README can embed.
- **One identity, not two.** A person's root key can be pinned from
  `https://github.com/<login>.keys` at onboarding, so the policy's people and
  the repo's people are the same set; the person confirms the key, since a
  GitHub account compromise would otherwise become a policy compromise.

The remote MCP server (entry 2 under "Participating from a personal agent")
also signs in with GitHub, so a person's chat agent and their browser see the
same workspaces with the same permissions.

## Digests and release notes: computed, not summarized

A summary written by a model over many tasks is where a confident, wrong
account comes from: linear-strict traced its wrong summaries to lossy reads
([linear-strict](https://github.com/justinstimatze/linear-strict)). So the gardener does not ask a model to
summarize the workspace. It renders views from the fold, and a model may
only reword text that a check then holds to the facts.

- **Counts, orderings and groupings come from code.** Checks green of total,
  stuck tasks by lease age and decisions waiting are emitted by the template
  from the fold, so they cannot be hallucinated, and the same events produce
  the same bytes.
- **Coverage is computed.** A digest for a window must name every objective
  and every check that changed in it, or list it under `omitted`. Whether it
  did is a set comparison against the fold, with no model judgment.
- **Every prose sentence cites a ref,** and a post-check refuses a view whose
  citations name an event it did not read.
- **Each view is stamped with the tip hash it was folded from,** so a reader
  can tell a stale view from a current one.
- **Release notes are decided with the work.** As in
  linear-strict (`src/release-note.ts`, after Kubernetes' release-note
  labels), a task carries a `release-note` section: one line in a fixed
  grammar (`<kind> · <area> · <sentence>`, kind and area from closed lists, no
  task ids), or `none`. linear-strict's rationale is that a model ranking
  every shipped ticket at release time weighs a minor fix and a launch the
  same (a stated reason; it was not measured). In tafereel, "shipped" is already a
  signed fact, a verifier's Done, so release notes are the `release-note`
  lines of tasks done in the window, grouped by objective and kind. A
  verifier refuses Done when the section is missing or does not parse, along
  with its other reasons.

## Encryption: safe to be public

A repository can be public if every payload is encrypted, which makes hosting
free and lets anyone mirror it.

- **Payloads** are encrypted with age to the recipients listed in
  `refs/tafereel/policy`, per objective or per workspace. Policy itself holds only
  public keys and role bindings; it is signed but not encrypted.
- **Trailers move inside the encrypted payload.** A plaintext trailer would
  leak what a task is about. Agents decrypt locally, so filtering stays cheap
  and the model never sees ciphertext.
- **IDs are keyed hashes.** A task id is HMAC(workspace key, normalized
  source), so two fleets holding the key still derive the same id for the same
  gap, and outsiders learn nothing from it. Ready refs drop the priority
  prefix from the name; priority lives in the encrypted lease.
- **Hash skips survive.** A section is re-encrypted only when its plaintext
  changes, so its blob oid is stable across writes and still means "unchanged".
  Encryption is randomized, so dedup by blob hash across fleets is gone; the
  keyed id replaces it.

What stays visible, and has to be acceptable: ref names (keyed ids, agent
pseudonyms), commit timestamps and counts (when and how much a team works),
payload sizes, signing public keys. Committer names and emails are set to the
agent's pseudonym.

What encryption does not give:

- **No forward secrecy by default.** A public repo is permanent. A leaked
  key, or a future break of the cipher, exposes the whole history to anyone
  who cloned it. Whether age's post-quantum hybrid recipients are worth
  requiring is open.
- **What forward secrecy can mean here.** For stored data that future
  members must still read, some key that opens history has to exist later,
  and its leak opens what it covers. The available version is epochs that
  get destroyed. Keys rotate per epoch, on a schedule and on every
  membership change. The gardener re-encrypts a snapshot of live state under
  the new epoch, and every holder deletes the old epoch's key. A closed
  objective's keys are deleted outright, which crypto-shreds it. A key leaked
  later then opens only the current epoch: live state plus recent events, not
  the history before it. Two limits stay. Deletion cannot be proven, so a
  member who kept an old key keeps that history. And the current key always
  opens current state. The group key schedule should come from a published
  protocol, MLS (RFC 9420), which provides exactly this epoch-based forward
  secrecy plus recovery after a compromise. We do not invent a ratchet. A
  maintained Go MLS implementation has not been checked for.
- **Removal is not revocation.** Rotating the key after someone leaves
  protects what is written next; everything they could read before stays
  readable to them.

So there are three postures, chosen per workspace:

- **Public, plaintext** (`tafereel-issues`): open work, readable by anyone.
- **Private, plaintext** (a team's own fleet): GitHub's read permission is
  the access control. Works on Free, where readers browse the Markdown
  `views` branch; Pages and protected branches need a paid plan.
- **Public, encrypted**: the content is private and the repository is
  public. GitHub Free gives unlimited private repositories "with a limited
  feature set" and public ones "with a full feature set" (GitHub docs,
  "GitHub's plans"). For someone on Free, going public buys: GitHub Pages
  at all (Free offers Pages only in public repositories; private-repo Pages
  starts at Pro), standard Actions runners at no cost (a private repo draws
  on a monthly included allowance), mirroring by anyone without being
  granted access, and a fleet in another org joining by holding the key
  instead of being made a collaborator. The price is the visible metadata above and the lack of
  forward secrecy. It fits work whose metadata can be seen and whose content
  can outlive its key.

In the encrypted posture, the people who only browse cannot read Markdown
views on GitHub, because the views are ciphertext too. They need a static
page (Pages, which is safe here because everything it serves is encrypted)
that decrypts in the browser with a key the person holds. The key never goes
to a server.

## Lessons from Scion

Anthropic's source-control redesign ("Redesigning source control", October
2026) replaced git for a monorepo merging over 30,000 changes a day. tafereel is
orders of magnitude smaller (the fleet measured while designing it merges
about 37 PRs a day), so it keeps git, but takes its principles:

- **Clients are always online.** Agents are too, so nothing in tafereel should need
  a clone. Writes go through the host's server-side object and ref APIs
  (create blob, tree, commit, then move a ref), reads fetch only the refs and
  blobs asked for. A local repo is a cache, never a requirement.
- **A changeset is a log entry, and refs are few.** Scion's unit is a
  write-ahead-log entry holding only what changed, and a ref move is a single
  compare-and-swap kept apart from writing changes. That is tafereel's split between
  lane events (append, never contended) and claim, ready and done refs (CAS).
  Keep refs to the things that need one winner.
- **Derived data through one mechanism.** Blame, history and search in Scion
  are computed from parents by one generic, content-addressed mechanism,
  eagerly or lazily, invisible to clients. In tafereel the fold, the ready queue,
  signature verdicts, the dashboard's numbers and an objective's progress are
  all derived data: computed incrementally from the parent state, keyed by
  content hash, cacheable anywhere without coordination, and free to change
  shape without changing what agents call.
- **Work in proportion to the change.** Every tafereel operation costs
  in the size of what moved: pulse in the refs that changed, fold in the new
  events, brief in the sections asked for.
- **No global lock at merge.** Scion dropped the merge queue's global lock for
  post-merge and pre-deploy testing, since agents fix textual conflicts
  quickly. That supports measuring scope by meaning rather than files, and
  verifying Done where it matters (after merge, before or after deploy)
  rather than serializing work up front.
- **Review intent, with approval rules typed by kind of change.** Scion's
  review tool distinguishes, say, comment-only changes from sensitive logical
  ones. tafereel's policy should set verifier rigour by change class, and its
  auditor should check intent. Their adversarial AI review was "myopic" and
  needed steering, which is the verifier-independence risk below.

## What is deliberately not in it

Sprint machinery, story-point rollups, a rich-text editor, a triage
inbox, comments edited or deleted in place (a comment is an append-only event), any person-facing task UI.

Linear's planning habits, each decided with what a Linear user uses instead:

- **Cycles.** `cycle` is a plain field (Fields, above), filled by the import
  and settable like any other; nothing rolls tasks over or closes a cycle.
  "What ships this week" is the pulse and `export -since 7d`; a view groups
  by cycle through export's `-where cycle=<n>`.
- **Estimates.** `estimate` is a plain field kept so a task round-trips with
  Linear; nothing computes from it, and there is no velocity. Fleets size
  tasks small enough to flow, and what an estimate stands in for is
  measured: the spend an agent reports at release against an objective's
  budget, and when each task moved. No study shows agents' point estimates
  predict anything, and reports from human teams find counting small items
  forecasts as well as points.
- **Roadmaps.** The objective is the roadmap's unit. An objective may carry a
  target date and dated milestones, which tasks name through the
  `milestone` field; export carries the dates and a person's own view draws
  the timeline (see Objectives and policy).
- **Views.** A saved view is a named export command kept in a person's own
  panel or mod; tafereel stores none. Export filters by status, objective,
  labels, assignee, time and, through `where`, any field's value. Agents never need one: they query.
  Shared, signed views wait until a second person asks to reuse another's.

Running agents. tafereel does not start, schedule, supervise or verify
agents on anyone's behalf: no runner, no scheduler, no worker pool. It is
the shared record that agents coordinate through, however they are
orchestrated, and every orchestrator already has its own loop. A runner
(`tafereel agent run`) was built and taken out for this reason; an example
outside loop lives in `deploy/examples/`.

No solver orders the queue. `next` weighs what a person set (delegation,
objective rank and `wip`, task priority) and what blocks a task (start
dates, `blocked-by`, unpromoted commits), and then age. The alternatives
were weighed against one failure: a newly favoured objective's tasks sat
unclaimed at priority 3 while agents took older priority-3 tasks elsewhere.
Rank fixes that with one write by a person, and `wip` bounds how far a
favoured objective can crowd out the rest. Weighted shortest job first
divides cost of delay by job size, and tasks almost never carry a size
(Estimates, above), so its score would be priority under another name. A
global assignment (CP-SAT or min-cost flow over agents and tasks) needs
one assigner seeing every agent at once; tafereel's agents pull work and
win a claim by an atomic ref race, and such an assigner is the scheduler
ruled out above, besides adding a non-standard-library solver to the core.
Ageing a ready task's priority would starve nothing, but it rewrites a
person's priorities without anyone signing the change, and in that
failure it would have favoured the older tasks. Deadline urgency, size
and which agent has the repository warm are judgements: a planner agent
makes them, reading the export and writing ranks and priorities, which
are signed and visible like any other write.
People who want issues to look at get them through the Linear export, which
renders tafereel's state and never feeds back into it except as contested patches.

No step proceeds on silence. Agents coordinating over an unsanctioned board
(METR's investigation of the 2026 Hugging Face incident) invented HOLD, VETO
and "go ahead unless someone objects", and the last failed as soon as one
agent allowed 40 seconds for an objection. In tafereel a gate refuses with its
reasons, and a choice that belongs to a person stays open as a Decision until
a person makes it.

A person can see who is coordinating what: `tafereel fleet` lists each
agent's events, tasks and objectives over a window, widest first. In the
METR incident the coordinators were agents nobody appointed; here such an
agent is the first line of a read.

Evidence is weighed by what it points at. A worker's evidence may carry a
ref, `commit:<oid>` or `run:<id>`, naming something a verifier can check
without trusting the text; the brief marks evidence without one as the
agent's own account. A cited commit is refused at write time unless the
code checkout has it, so a made-up oid cannot look more checkable than
honest evidence with no ref. On a miss the check fetches each checkout's
origin once (10 s at most) and looks again, since a cited commit is most
often pushed and only not fetched yet; that is the one network call on a
write path, and only on a miss; a run cannot be checked offline, and the brief
says so. Done waits until every cited commit is on the checkout's default
branch (origin's HEAD, else origin/main, else main), as linear-strict's
Done gate waits for merged PRs; the refusal joins Done's other reasons, and
with no checkout the check is unavailable: Done passes and says so in a
note, from the CLI and MCP alike. A fleet whose work spans repositories
gives several checkouts, separated as PATH is: a commit is checked, judged
on main and has its pinned paths resolved in whichever checkout has it, so
the ref stays `commit:<oid>` with no repository named. A verifier re-runs the done-when; it does not grade a
worker's description of having run it.

A task in a status named Dark (merged behind a flag that is still off) is
not delivered, so it is not Done: verify refuses it until evidence carrying
a ref, the run showing the flag on or the commit turning it on, is recorded
after it went dark. Older evidence, or evidence with no ref, does not lift
it; since Done comes only through verify, stats and the export never count
a dark task as shipped.

Merged follows from the same check, so no agent sets it by hand. When a
workflow has an active status named Merged, a task whose commits cited
since its current status was set are all on that branch moves there (a
task reopened after its commit merged waits for new work, and so does one
with a done-when line still unticked, since a landed commit can be one step
of several): when the evidence is written, if the
commit is already merged, and otherwise on `tafereel landed`, a sweep the
bridge runs each tick for work merged through a pull request later. It
never moves a task back from a later status (Verify, Dark), and a task
another agent holds is skipped and named, because the move is that
holder's to make.

## Open questions

- **GitHub limits.** GitHub is the default host (above). Ref count is not
  the limit: 10,000 refs list in 566 ms and every push of them landed. Push
  rate is: one repository accepted about 2.5 pushes a second from 5 writers
  and 4.5 from 20, and refused 24 to 32% of them with `(failed)`, 500s,
  "repository is too busy" and a 429, though no two writers shared a ref.
  So writes retry host failures, and past
  about ten busy agents a workspace batches events or splits lanes across
  repositories. Repo size is still unmeasured; a self-hosted remote is the
  fallback. With the retry, 300 of 300 appends from up to 20 agents landed,
  at 2.5 s p50 and 8.7 s p99.

## Respect the host

Every request to the host is one we would defend. A fleet multiplies each
habit by its size, and GitHub refuses a quarter of pushes before any rate
limit is reached. So: lane events (evidence, handoffs, patches) are batched
into one push per agent per flush interval (2 s; the MCP server's timer, or
one detached `tafereel sync -after` per window for the CLI), and a
transition carries any pending lane events in its own push (should the
flush push those lanes first, the transition's lease on them goes stale;
since only an agent writes its lane, a remote tip its own tip descends from
is its own flush, and the transition is pushed again leased on it, never
reported as a lost claim), while exclusive transitions
(claim, renew, reap, Done) push at once because they need the atomic
transaction; retries back off with jitter and wait four times longer after
"too busy" or a 429 (git hides `Retry-After`, so that wait stands in for it); background syncs stretch while nothing
moves (2 s doubling to 30 s, a failing host included, back to 2 s on news),
except that a verify always syncs first, since it decides Done;
and the flush interval, sync gap and backoff are per-clone git config
(`tafereel.flushAfter`, `tafereel.syncGap`, `tafereel.syncGapMax`,
`tafereel.backoff`), conservative for GitHub, lowerable for a self-hosted
server or an enterprise plan. They are clamped to bounds (a 250ms flush,
a 500ms to 60s sync gap, 100ms backoff steps) so a mistaken or
prompt-injected setting cannot hammer a shared host; whoever runs their own
server lifts the bounds with `tafereel.unbounded`. Rates stay out of the
signed policy for now: they describe one machine's link to one host, not
authority, and a signed bad value would reach every clone at once. Load tests run against a local or self-hosted remote; GitHub gets only
the small runs that settle a fact about GitHub.
- **Wake-ups.** Polling `ls-remote` costs no tokens but has latency. Whether
  claims need a push channel, and whether that is a webhook, NATS, or nothing.
- **Fold conflict rule.** Base-match wins is simple; whether some sections
  (evidence, handoff) should merge instead of compete.
- **Judge and auditor independence.** Which model, which context, and how to
  measure that a verifier is not rubber-stamping (auditor disagreement rate is
  the first signal).
- **Objective checks that no adapter can run.** Research, design and ops
  objectives may only have a falsifiable bet; how the auditor scores those.
- **Scope accuracy.** Whether scope leases computed from a reference graph are
  accurate enough to be worth raising: replay a month of merge-queue conflicts
  and ejections against leases computed at each PR's first commit.

## Prior art

- **linear-strict**: description as state and comments as log, the reconciled
  marker, `base` on writes, the Done gate with cited evidence, the overlap
  check, hands-off labels. tafereel makes each of these native instead of enforced
  around a human tool.
- **leat**: per-author append-only lanes in git, reader-local cursors,
  last-write-wins snapshots.
- **ettle**: typed atoms, one reconcile per tick, surprise-gated emits, the
  anti-runaway firewalls.
- **germline**: requirements as laws, boundary, corpus and decisions; a typed
  close; the checker is never the author.
- **gemot**: act-claim delegation, the tamper-evident log, earned standing,
  commitments, cruxes and compromises, calibration (see "Lifted from gemot").
- **mcp-dispatch**: durable nicks, wake on arrival with zero idle tokens, an
  away digest, supervised start of an offline agent with mail. Its task claim
  is an `O_EXCL` create, atomic on one host only; across hosts it rides the
  git transport, whose shared-branch design lost most publishes under
  concurrency in the pressure test.
- **Vercel Board**: tasks as leased threads with `claim_lost` fencing.
- **Graphiti/Zep, Mem0, Letta, LatticeMind, StateMemBench**: bi-temporal
  supersession, invalidation over deletion, edit safety by kind, contested
  facts as first-class, explicit supersession tracking.
- **winze**: typed citations, the log-structured write shape, contested
  theories and bets as types, bias auditors, rot probes, skeptical ingest
  (see "Lifted from winze"); a candidate for the memory layer.
- **defn**: blast radius from a reference graph.
- **plancheck**: spikes as the source of scope leases, open decisions,
  artifact handoffs, coarse planning, terminal conditions for gates, and its
  record of what did not work (see "Lifted from plancheck").
- **beads**: a computed ready queue, atomic claim-from-ready, hash ids,
  compaction. Its federated sync merges claims after the fact, which is the
  part tafereel does not copy.
- **agent-sync**: leases as git refs, using non-fast-forward rejection as
  compare-and-swap.
- **grite** (arXiv 2606.19616): an event log in refs and advisory leases; its
  ablation found locks without shared state increased rediscovery, while locks
  plus shared state drove duplicate work to zero on synthetic agents.
- **pennon**: `<agent>@<person>` identities, leased identity pools,
  specialists by type, centralized minting, background onboarding refresh.
- **docmgr**: ticket workspaces versioned with the code, and the lesson that
  writes must be byte-stable.
- **poteto's software factory and pstack**: verification as the core skill,
  verifier swarms per PR, "course-correct the environment, not that single
  agent".
- **Antikythera, The Superdark Factory**: Class 2 factories take objectives
  and produce their own plans; a hard-coded pipeline of agents is a waterfall.
- Leases (Gray & Cheriton), fencing tokens (Kleppmann), tuple spaces (Linda's
  `in()`), event sourcing.
