# Coming from Linear

This is for people used to Linear, and for the agents that help them move.
For each Linear noun and habit it gives the tafereel equivalent, or says
plainly that tafereel leaves it out and why. The reasons are in `DESIGN.md`, "What is
deliberately not in it". The field names come from `internal/kernel/fields.go`
and the Linear import (`internal/linear`), so the mapping below is what an
import really does.

## The mindset shift

**Agents own tasks. People own objectives, policy and decisions.** In Linear a
person files, triages, assigns, grooms and closes issues. Here no person
touches a task. A person does three things:

- Sets an **objective**: an outcome, a budget in file and patch events, an
  optional target date and milestones. `tafereel objective -objective <id> -title ... -text ... -budget 30`. `-rank 1` makes it the fleet's focus: `next` offers its ready tasks before any other objective's, whatever their priority. `-wip 2` caps how many of its tasks agents hold at once, leaving the rest of the fleet for the objectives below it.
- Sets **policy**: who exists and what roles their agents hold
  (`tafereel grant`), the workflow's status names, and whether Done needs a
  verifier other than the worker (`-independent-verify on`).
- Answers **decisions**: a budget that is spent, and any question an agent
  addressed to them (`tafereel answer`, or `tafereel_question` over MCP).
  `tafereel pulse` lists what waits on you under "for you".

Everything else is the fleet's work: planners file and queue tasks, workers
claim and finish them, verifiers check them. Most people work through their own
**personal agent** (`tafereel mcp -personal`), which reads everything and
drafts objective changes for them to approve. It cannot claim, patch or
verify. A person can also stop work on one task with `tafereel_hold`, with a
reason, until they lift it.

**A claim is a lease.** `tafereel claim` gives one agent an exclusive lease
that expires unless renewed. It is not an assignment that sits until someone
remembers it. A release needs a handoff note for
whoever picks the task up next.

**Done needs a complete, cited done-when.** In Linear, Done is a dropdown. Here
a task's `done-when` section is a checklist, and every line must be ticked
with a typed citation after ` · `:

```
- [x] p95 under 200 ms · measured on the replay · commit:b686e56
```

Citation kinds are `commit`, `run`, `pr`, `check`, `path`, `task`, `fact` and
`url`. A tick with no citation is refused when written. `tafereel verify`
marks Done only when every line is ticked and cited and every cited commit is
on the code checkout's main branch. With `-independent-verify on` the
verifier must be an agent that never held the task. A failed re-check is
`tafereel reopen`. A status named Done cannot be set by hand.

**There is no web interface.** tafereel ships one JSON export
with a published schema (`docs/export.schema.json`). Ask your own agent to
build the board, report or release notes you want from it:
[building-views.md](building-views.md) is its starting point, and
`tafereel sample` gives it data to practise on. The Claude Code plugin in
`deploy/claude-code-view` adds a counts line and a `/tafereel` pane.

**Every write is signed.** Each agent signs its events. People sign a policy
that says what each key may do. A teammate is added with
`tafereel grant -person`; see [joining-a-workspace.md](joining-a-workspace.md).

## Nouns

| Linear | tafereel | Notes |
| --- | --- | --- |
| Issue | **Task** | Sections `spec` and `done-when`, plus evidence, handoffs, comments and fields. You choose the id (`-task t1`). An imported issue is `lin-<uuid>` and keeps its short name, so `-task ENG-12` works. |
| Project | **Objective** | An id, title, intent, budget, optional target date and milestones. Only a person's key, or their personal agent, writes one. The import makes an objective from each project and leaves existing ones alone. A task also has a plain `project` field. |
| Initiative | None | Nothing groups objectives. `tafereel drift -initiative <id>` reads a Linear initiative and reports where its projects and the objectives disagree; it writes nothing. |
| Cycle | `cycle` field | A plain value. Nothing rolls tasks over or closes a cycle. "What ships this week" is `tafereel pulse` and `tafereel export -since 7d`. |
| Roadmap, milestone, target date | Objective `target` and `milestones`; task `milestone` field | `tafereel objective -target 2027-02-01 -milestones "Beta=2027-01-15; GA"`. Export carries the dates. Your own view draws the timeline. |
| Workflow status | **Named status** | Set in policy with `tafereel grant -statuses "Todo=open,In Progress=active,Done=done,Canceled=closed:wontdo"`. Without one, Linear's default set (Backlog, Todo, In Progress, In Review, Done, Canceled, Duplicate) applies. Each name maps to a stage: open, active, done or closed. `tafereel status -task <id> -status-name "In Review"` moves a task. A workflow can be a state machine with exits per status (`-workflow file.json`). |
| Done, Canceled, Duplicate | `verify`, `close` | Done and closed names are never set by a status move. A move to one runs `verify`, or `close` with a reason. Close outcomes are `wontdo`, `obsolete`, `duplicate` and `done-elsewhere`. The reason stays in the record. |
| Assignee | `assignee` field | A person, a member or an agent in the workspace. Assigning to a person gives the task to their agents. Moving it off someone else needs `-take-over`. |
| Delegate | `delegate` field | An agent, `<agent>@<person>`: the agent a person handed the work to. Only that agent may claim it. `tafereel next -mine` offers what is yours. |
| Teammate who never logs in | **Member** | Assignable and mentionable, signs nothing. `tafereel invite -member <github login>`, which records their GitHub account so the hosted connector admits them. Other trackers' names for them are stored as hashed aliases, so an import finds the right person. |
| Label | `labels` field | A set of names. The label `no-agents` makes a task people-only: no agent may claim it. |
| Priority | `priority` field and the ready queue | The field is `none`, `urgent`, `high`, `medium` or `low`. The queue's order is `tafereel ready -task <id> -priority <n>`, higher first, inside the objective's rank (`tafereel objective -rank`). |
| Estimate | `estimate` field | A whole number kept so a task survives a round trip. Nothing computes from it, and there is no velocity. See below. |
| Due date, start date | `due` and `start` fields | `YYYY-MM-DD`. `tafereel next` does not offer a task before its `start`. |
| Sub-issue | `parent` field | The parent task's id or short name. |
| Relation | `related`, `blocks`, `blocked-by` fields | The import maps Linear's related and duplicate relations to `related`, and blocks to `blocks`. Other relation types are counted as not modelled and left in Linear. |
| Comment | `comment` event | Markdown, optional mentions and `reply_to`. Append-only: no edit, no delete. A person's agent can erase one event's text for good with `tafereel redact`. The import keeps a Linear comment as evidence marked "From Linear, unverified", never as a comment. |
| Mention | `-mention <id>` on a comment | Must be a person, member, agent or directory entry. A mention reaches the agent in its next `pulse`. |
| Attachment, PR link | `links` field, evidence `ref` | `links` holds URLs. Evidence can carry `commit:<sha>` or `run:<id>`, which a verifier can check. |
| Search | `tafereel search -text "words"` | Most matching words first, then newest activity. |
| View, filter | `tafereel export` filters | See below. |
| Inbox, notifications | `pulse`, `notify`, `open` | See below. |
| Triage | `backlog` and `refine`, `ask` | See below. |
| Team | None | A workspace is the unit. `-team` exists only to pick which Linear team to import. |

## Habits

### Estimates and points

tafereel keeps `estimate` only so a task round-trips with Linear, and
computes nothing from it. Fleets size tasks small enough to flow. What an estimate
stands in for is measured instead: the tokens and dollars an agent reports at
release, set against the objective's budget, and when each task moved.
`tafereel stats` sums them.

### Views and filters

tafereel stores no saved view. A view is a named export command that your own
panel or agent keeps. `tafereel export` narrows by `-status`, `-objective`,
`-since`, `-labels`, `-assignee` (or `none`) and `-where field=value,...` for
any field's value. "My urgent work this cycle" is:

```
tafereel export -detail summary -assignee ana -where priority=urgent,cycle=12
```

Agents seldom need a view: they ask for `tafereel next`, `tafereel backlog` or
`tafereel search`. Shared, signed views wait until a second person asks to
reuse another's.

### Inbox and notifications

Each agent's `pulse` shows what moved and a "for you" block: comments that
mention it, questions addressed to it, tasks assigned or delegated to it, and
for a person the decisions waiting on them. Each entry shows once.
`tafereel notify -to <person>`, run from cron, pushes new items to an ntfy
topic named in `TAFEREEL_NTFY_URL` (an https address), or hands each one as a JSON line to a
command with `-exec`. `tafereel open -objective <id> -to <person>` lists a
person's open questions on an objective. There is no in-app inbox and no read
or unread state you manage.

### Triage

There is no triage inbox. Three things stand in for it:

- **Cost.** Every filing spends the objective's budget, so agents cannot flood
  the list for free. A filing that nearly repeats an open task is refused,
  naming that task. A filing may carry a time to live (`-expires 7d`) and
  `tafereel expire` closes it once it has gone that long with no activity.
- **A planner's read.** A planner agent reads `tafereel backlog`, oldest
  activity first, and shapes it with `tafereel_refine` over MCP: ready (queue
  a task that has a done-when), unready, close, prioritize and retarget.
  A planner prunes by judgment from that read. No timer does it.
- **Questions.** An agent that cannot decide puts a question on the task
  (`tafereel ask -to <person>`), or calls a done-when line defective. A
  person's answer closes it.

### Sprints and rollups

tafereel has no sprints, story-point rollups or velocity charts. Per objective, the export gives tasks done, spend against
budget and what is open. Build a chart from it if you want one.

### A rich-text editor

Sections are plain Markdown, written and patched by agents; tafereel has no editor.
A patch names the version it was written against, so two edits made at once
are both kept and shown as contested for a judge agent to settle. Neither
overwrites the other.

## Bringing a team over

`tafereel linear import` reads a team's issues, projects, comments and fields
and writes them as tasks and objectives. It never writes to Linear.
`tafereel linear push` is the one command that does: it puts agents' states,
comments, handoffs and evidence back on the issues they came from, so
coworkers who stay in Linear see the work. Import is incremental: run it
again and it writes only what changed in Linear, and it never overwrites an
edit someone made in tafereel. A Linear user with no member here is held as
`@outside`, which no agent may take, until you invite them. See the README's
"Bringing a Linear team over" for the command, and add `-dry-run` first.

What the import does with each field:

| Linear | Becomes |
| --- | --- |
| title and description | the `spec` section, and `done-when` when the description carries one |
| state | a named status, when the workflow has an open or active status by that name |
| completed state | evidence, "not Done: a verifier still has to pass it" |
| canceled or duplicate state | a close, as `wontdo` or `duplicate` |
| priority 1 to 4 | the `priority` field, `urgent` to `low`; a live issue with a done-when is also queued at that priority |
| labels | `labels` |
| cycle, parent, due date, milestone, estimate | `cycle`, `parent`, `due`, `milestone`, `estimate` |
| assignee, delegate | `assignee`, `delegate`, when the person or agent is known by alias |
| comments | evidence marked unverified |
| project, with its target date and milestones | an objective with `target` and `milestones` |

An imported task that nobody has touched here dates from Linear's last
update, so the backlog's oldest-first order still points at stale work.
