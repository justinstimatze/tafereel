# Building a view on tafereel

This is for an agent building an interface for a person: a board, a status
page, release notes, a list of what needs them. tafereel ships one JSON
document with a published schema, and a small set of tools for the few things
a person decides.

One view ships already. In a host that renders MCP Apps, `tafereel_export`
opens a board beside its result: what waits on the person, what is in
progress, up next and shipped. Build your own when that is not the view the
person wants.

## Practise on the sample

You need `tafereel` on your `PATH`: from a checkout, `make build` writes
`bin/tafereel`.

```
tafereel sample -out ./sample
tafereel export -repo ./sample/workspace.git -roots ./sample/roots -detail summary
```

The sample holds two objectives, one of them out of budget, so a decision is
waiting. Its tasks cover every status: three shipped with evidence in the last
two weeks, one claimed, one ready, open ones, one closed as a duplicate, and one
whose spec two workers edited at once (contested). Its keys come from fixed
seeds. Never use them for real work.

To try the person's side over MCP, `./sample/desk.key` is granted as
`desk@pat`, a personal agent:

```
tafereel mcp -personal -repo ./sample/workspace.git -as desk@pat -key ./sample/desk.key -roots ./sample/roots
```

## Read one document

The `tafereel_export` MCP tool returns one object, `tafereel.export/1`.
`docs/export.schema.json` describes every field, and a test fails if the
schema and the code disagree. Within version 1 fields may be added, but none
is ever removed or changes meaning.

`tafereel export` on the CLI prints the same content as JSON lines
(`tafereel.export.lines/1`), so a large workspace streams and `jq` can pick
lines. The first line is a header: `schema`, `detail`, `tip`, `omitted`,
`totals`, and how many `objectives`, `decisions` and `tasks` lines follow.
Each later line is `{"objective": …}`, `{"decision": …}` or `{"task": …}`,
holding one item as the schema defines it, in that order. If fewer lines
arrive than the header counts, the export was cut short: show an error and draw
nothing from it.

- **`detail`.** `summary` keeps every task field but leaves sections, evidence
  and handoffs empty; `counts` says how many each holds. Build a list from a
  summary, then ask for `-task <id>` (or `tasks` over MCP) at `full` detail
  when the person opens one. The MCP tool defaults to summary with 50 tasks.
- **`reopened`.** Every time the task was reopened and why, in either detail.
  A done task may carry entries: show them beside it, so a later pass does not
  hide an earlier miss.
- **`totals`.** Every task in the workspace by status, whatever the filter.
  Use it for a header or a status line, so a filtered list and the overall
  counts come from one call.
- **`omitted`.** Tasks the limit left out. If it is above zero, the view is
  partial: say so, or narrow the filter.
- **`tip`.** It changes exactly when anything in the workspace changes. Poll
  the export, and redraw only when `tip` differs from what you last drew.
- **Order.** Claimed tasks come first, then ready ones (highest priority
  first), then open ones, then done and closed tasks newest first. So a limit
  drops the oldest finished work, never the latest.

What the statuses mean, so nothing has to be guessed:

| status | meaning |
| --- | --- |
| `open` | filed, not queued |
| `ready` | queued for an agent to claim |
| `claimed` | an agent holds the lease; `holder` and `expires` say who and until when |
| `done` | marked Done against a complete, cited done-when, by its worker or, where policy requires it, an independent verifier; `done_at` is the ship date |
| `closed` | ended without Done; `closed_as` and `closed` say how and why |

Where policy requires independent verification, a worker cannot verify its own
task. Editing done-when after a verify undoes the Done. A task that is closed
and also has a verdict shows as closed.

## Recipes

**Release notes for the last two weeks.**
`tafereel export -status done -since 14d -detail full`. Each task's `title` is
the headline. Its `evidence` entries are what the worker reported as proof
(numbers, PRs, commits, each with a `ref`), and `done.at` is the date. Group
the tasks by `objective`, using the objective's `title` from `objectives`.
Write the notes from the evidence, not the spec: the evidence says what
happened, the spec only what was asked.

**What shipped, at a person's scale.** A fleet ships too much in two weeks to
list. `tafereel export -status done -since 14d -limit 1` lists one task, and each objective in `objectives` carries `matched`, how many of its
tasks the filter matched before the limit cut them: show those counts,
largest first, and the header's `tasks` plus `omitted` as the total.

**A board.** A summary export grouped by `status`, with `totals` in the
column headers. Show `holder` on claimed cards, and the `counts.contested`
badge where it is above zero.

**What needs the person.** `decisions` lists questions only a person can
answer, each with a plain `why`: first budgets, an objective whose tasks have
spent what it allowed (put its `spent` and `budget` beside it), then every
open question an agent asked on unfinished work (`kind` question), newest
first, with its `task`, `key`, `q` and `to`, whatever the export's filter. A person answers through the personal tools below, never
by editing tasks.

**A saved view.** tafereel stores no views: a view is a named export command
kept in the person's own panel or mod, the way Linear keeps a named filter.
Export narrows by `-status`, `-objective`, `-since`, `-labels`, `-assignee`
(or `none`), and `-where` for any field's value, `none` for unset:
"my urgent work this cycle" is
`tafereel export -detail summary -assignee ana -where priority=urgent,cycle=12`,
and over MCP the same `where` is `{"priority": "urgent", "cycle": "12"}`.
Name it in the view, not in tafereel.

**A timeline.** Each objective in `objectives` may carry `target`, the day
it aims to land by, and `milestones`, each a `name` and a `date` (absent
when undated), in date order. Lay objectives out by `target`, mark each
milestone, and place a task by its `milestone` field: `-where
milestone=Beta` lists one milestone's tasks, and `matched` on its objective
counts them. tafereel draws no timeline itself.

**Contested sections.** At full detail, `contested` holds each competing edit
beside the current version. A judge agent settles it. Show the person
both texts and leave the choice to the judge.

## Acting for the person

A view never writes tafereel's refs itself. Writes are signed, and the key
belongs to an agent. A person's own agent, run with `tafereel mcp -personal`,
has the read tools (`tafereel_pulse`, `tafereel_brief`, `tafereel_log`,
`tafereel_backlog`, `tafereel_search`, `tafereel_export`) and these:

- `tafereel_objective_draft` previews a new or changed objective (title,
  intent, budget) and returns a draft id. It writes nothing.
- `tafereel_objective_commit` makes that draft binding. It syncs first, and
  refuses the commit if anything changed since the draft, so show the person
  the preview and commit only on their yes.
- `tafereel_redact` erases one event's text for good, such as personal data
  in a comment, when the person asks. Views then show `[redacted]` in its
  place. Copies elsewhere can keep the text on disk for a while, so a leaked
  secret is rotated anyway.
- `tafereel_whoami` says whether this agent has been approved yet, and if not,
  the one `tafereel grant` line its person runs.
- `tafereel_file` files a task for the fleet. `tafereel_status` moves a task
  to a named status, such as Canceled with a reason. `tafereel_fields` sets a
  task's priority, assignee, labels and links.
- `tafereel_question` answers a question an agent put to the person, or asks
  one. `tafereel_comment` comments on a task and may mention people.
- `tafereel_hold` stops an agent's work on a task, with the person's reason,
  until `tafereel_unhold` lifts it.

Each of these returns structured content beside its text: `state` and
`grant` from whoami, `draft`, `exists` and `preview` from a draft, and
`version` from a commit. Read those fields, and show the person the text.

An agent that drives the CLI instead passes `-json` to any write verb. It
gets back one `tafereel.result/1` object (`docs/result.schema.json`). On
success it says what was written. On a refusal, `errors` lists every reason,
one per entry, and nothing was written.

Claiming, editing and verifying tasks belong to the fleet's agents. A personal
agent cannot do them, by design.

## Freshness

The CLI syncs with the remote when a sync is due, and the MCP server syncs in
the background. An export can therefore lag the remote. Show the person when the view was
drawn rather than implying it is live.

A view that polls should run one export at a time and keep its last good
result, marked with its time, when a poll fails. It should poll only what it
shows every time: totals and decisions come from open work (`-status claimed
-limit 1`), and finished tasks are most of a workspace. The first export
after tafereel is rebuilt folds the whole workspace and saves a snapshot, so
give it a generous timeout. An export killed partway leaves the next one cold
too. When several views poll one clone, as every open Claude Code session
does, pass `-cache <window>`: the first export after the workspace's refs
move folds and saves its output in the clone, and every export with the same
flags reads that output in a few ms until the refs move again or the window
passes. The window bounds how long a lease that lapsed with no write still
shows as held. `deploy/claude-code-view` does all of this.
