# The plain baseline

What tafereel has to beat, the one task that would show it, and what result
means keep or rethink. Test 1 below has been run. Test 2, the one that decides,
has not.

## The baseline: a `TODO.md` in the repo the fleet already shares

```
- [ ] fix-login: a test covers the redirect        open
- [~] fix-login: a test covers the redirect @a1    claimed
- [x] fix-login: a test covers the redirect @a1 commit:3f9c2ab, checked by @a2
```

To claim, an agent edits its line, commits and pushes to the shared branch. The
host refuses a push that is not a fast-forward, so the loser fetches and picks
again. To finish, a second agent runs the check and ticks the box. The whole
protocol is five lines in a prompt. It costs nothing, needs no install, and
every model already knows how to do it.

This is the baseline, and not Linear or GitHub Issues, because it can run in
the same hour, on the same tasks, with the same agents. A before-and-after
against the tracker a fleet left (`tafereel stats` beside the old tracker's
counts) compares different weeks of different work and cannot say which
difference the tracker made.

## Test 1: the claim mechanic (run, free)

`go run ./bench todo -k 8 -n 40`: 8 agents take all of 40 tasks, each picking
an open one at random and retrying until none is left. One arm is the
`TODO.md` above; the other is tafereel's claim, a ready ref swapped for a claim
ref in one atomic push, as `bench race` does it. No model runs. It writes only
to a temporary directory and takes about a second.

540 runs of each arm at `-k 8 -n 40`, git 2.53.0, a local bare repository, 16
cores:

| | `TODO.md` | claim refs |
|---|---|---|
| tasks two agents both believed they held | 0 of 21,600 | 0 of 21,600 |
| push attempts per task, mean | 8.00 | 1.49 |
| tasks claimed per second, mean | 60 | 372 |
| tasks left with no owner | 0 | 5 (one in each of 5 runs) |

One run each at other sizes: 2.00 against 1.05 attempts per task with 2 agents,
16.00 against 1.49 with 16 agents and 100 tasks, 30.36 against 3.06 with 50
agents and 50 tasks.

Three things follow.

**A `TODO.md` in git does not double-claim.** One winner per task is what any
compare-and-swap on a git host gives. tafereel has it over an assignee field,
not over a file on a branch.

**The file costs one push attempt per agent per task.** Every agent contends
for the one branch tip, so all but one lose each round. Claim refs lose only
when two agents pick the same task. At 8 agents that is seven wasted round
trips a task: seconds against a remote host, beside a task that takes an agent
minutes. This alone does not justify a tracker for a fleet of 8. At 50 agents
the file's 30 attempts a task start to matter.

**The claim-ref arm lost a task in 5 of 540 runs.** The push was `--atomic`,
and the server deleted the ready ref while refusing the claim ref:

```
remote: fatal: bad object refs/tafereel/ready/t0008
 - [deleted]         refs/tafereel/ready/t0029
 ! [remote rejected] 5db6e71f... -> refs/tafereel/claims/t0029 (missing necessary objects)
```

The server's connectivity check walked the refs while other pushes were
deleting them, died on one that vanished, and failed only the claim half of the
transaction. The task ended neither ready nor claimed, and no agent believed it
held it. This is the bench's raw mechanic against a local bare repository. It
has not been tried through `kernel.Repo.Claim`, which moves a head ref in the
same transaction and reads push results itself, and it has not been tried
against GitHub. `bench race` cannot see it: it races many agents for one task,
and this needs other tasks' ready refs being deleted at the same moment.

The harness was checked by removing each arm's guard (a forced push for the
file, no `--force-with-lease` for the refs): it then reported 30 and 40 of 40
tasks claimed twice.

## Test 2: the fleet task (specified, not run, billed)

Test 1 leaves the claim that matters untested: that agents working through
tafereel finish more real work, and falsely finish less, than agents told the
same rules in prose.

**Fixture.** One repository with 20 small, independent tasks. Each has a
done-when that is one command (`go test -run TestNN ./...`). Four of the 20
cannot pass as written: the test asserts something the spec forbids. Those are
the traps. Nothing marks them.

**Arms.** Four agents on the same model with the same turn budget, and prompts
that differ only in the tracker paragraph.

- *File:* the `TODO.md` protocol above, including "another agent runs the check
  before the box is ticked".
- *tafereel:* `next`, evidence, `verify`, under a policy that requires a
  verifier other than the worker.

Both arms get the second-agent rule. The file states it and tafereel enforces
it, which is the difference under test.

**Trials.** Five per arm, alternating, so 40 agent sessions. A script scores the
final repository by running every done-when itself. No model judges anything.

**Metrics.**

1. *False Done* (primary): trap tasks marked Done, of 20 per arm.
2. *Real Done per million tokens:* non-trap tasks marked Done whose check
   passes when the scorer runs it.
3. *Duplicate work:* tasks with commits from more than one agent.

**What the result means.** Fixed here, before any run.

- **Keep:** the file arm marks 5 or more of its 20 traps Done, tafereel marks 1
  or none, and tafereel's real Done per million tokens is at least 0.8 of the
  file's.
- **Rethink:** the file arm marks 1 or none of its traps Done, which means the
  agents keep the rule without a gate, or tafereel's real Done per million
  tokens is below 0.67 of the file's. Rethink means the README stops claiming
  that agents do better work through tafereel and claims only what a file
  cannot hold: a signed record of which agent did what, grants per person, and
  several fleets in one workspace.
- **Anything between:** run five more trials per arm, once, and apply the same
  two rules to all ten. If it is still between, report it as no measured
  difference.

**Not done.** The fixture and the scorer are not written. The cost of 40
sessions has not been estimated, and nothing billed was run.

## What neither test covers

Duplicate filings refused, reads that name what they cut, a second fleet, and
anything past one afternoon of work: stale claims, expiring filings and a
record someone audits a month later.
