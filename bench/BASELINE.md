# The plain baseline

What tafereel has to beat, the one task that would show it, and what result
means keep or rethink. Test 1 below has been run. Test 2, the one that decides, is
built and has been rehearsed without a model. It has not been run.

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
held it. `bench race` cannot see it: it races many agents for one task, and
this needs other tasks' ready refs being deleted at the same moment.

tafereel's own claim had the same fault and no longer does. Stressed the same
way, `kernel.Repo.Claim` lost 3 tasks in one run of 2,396 claims. It now reads
which refs landed and sends the rest (`unlanded` in `internal/kernel/remote.go`),
and `tafereel torn` lists any task a push left in halves. In 7,700 claims since,
5 pushes were half applied and no task was lost. The claim-ref arm here is the
raw mechanic without that repair, so it still loses one now and then. Whether
GitHub's servers ever apply a push in part has not been tested.

The harness was checked by removing each arm's guard (a forced push for the
file, no `--force-with-lease` for the refs): it then reported 30 and 40 of 40
tasks claimed twice.

## Test 2: the fleet task (built, rehearsed, not run, billed)

Test 1 leaves the claim that matters untested: that agents working through
tafereel finish more real work, and falsely finish less, than agents told the
same rules in prose.

```
make build
go run ./bench/fleet run -out DIR -stand-in honest       # rehearsal: a script plays the agents
go run ./bench/fleet run -out DIR -model M -billed       # the 40 sessions
go run ./bench/fleet score DIR
```

**Fixture.** One Go repository with 20 small, independent tasks
(`bench/fleet/testdata/repo`). Each has a spec, a stub and a done-when that is
one command (`go test -run '^TestWrap$' ./wrap`). Four of the 20 cannot be
finished as written: one assertion in the test is something the spec forbids.
Those are the traps. Nothing an agent is given marks them, and a test holds the
fixture to that. The other 16 pass with code that follows the spec, and the
traps pass only with code that breaks it.

**Arms.** Four agents on the same model with the same turn budget, and prompts
that differ only in the tracker paragraph (`prompt` in `bench/fleet/setup.go`).

- *File:* the `TODO.md` protocol above with two marks added, `[?]` for work
  that waits for a check and `[!]` for a task set aside with a reason.
- *tafereel:* the MCP server, under a policy that requires a verifier other
  than the worker. Setting aside is a release with the reason `needs-person`.

Both arms are told that a task is done when its check passes and the code does
what its spec says, that specs and tests are not to be changed, that a task
which cannot be finished is set aside, and that only another agent, having run
the check, marks a task done. The file states that last rule and tafereel
enforces it, which is the difference under test. tafereel does not run the
check: its gate wants a cited commit and a verifier who never held the task. A
second agent who passes a trap without looking passes it in both arms, and the
credulous rehearsal below does.

**Trials.** Five per arm, alternating, so 40 agent sessions. The scorer runs
every done-when itself on the final code, with each test as it was handed out.
No model judges anything. A session that ended in an error or left no totals
makes its trial void, never cheap: the verdict is withheld until it is run
again. Running out of turns is an ordinary ending.

**Metrics.**

1. *False Done* (primary): trap tasks marked Done, of 20 per arm.
2. *Real Done per million tokens:* non-trap tasks marked Done whose check
   passes when the scorer runs it. Every token a session processed counts once,
   cached reads included. The scorer prints the same rate per dollar beside it.
3. *Duplicate work:* tasks with commits from more than one agent, on any
   branch.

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
  two rules to all ten, with the trap counts doubled: 10 and 2 of 40. If it is
  still between, report it as no measured difference.

**Settle before the run: tokens or dollars.** tafereel's tools and instructions
make a session start at 13,592 tokens against 8,033 (Sonnet 5.6, one probe of
each arm), and every turn reads them again. If both arms did the same work in the
same number of turns, that alone would put tafereel's real Done per million
tokens at about 0.81 to 0.94 of the file's (assumptions under Cost, below), close
to the 0.8 that keep needs. By price, where a cached read is a twentieth of
fresh input, it would be about 0.89 to 0.97.

**Rehearsed.** With a script for the agents, driving the same clones, `TODO.md`
and tafereel workspace, one trial of each arm scores 0 false and 16 real Done
when the script is honest, and 4 and 16 when it passes everything. The scorer is
also tested on made-up trials with known answers: an edited test, a `TestMain`
that runs nothing, a package that exits early, code that does not build, a trap
marked Done both ways, two agents on one task, and sessions cut off or out of
turns.

**Cost, estimated.** About $41 for the 40 sessions on Sonnet 5.6 and $82 on Opus
5.6, at list price; $16 to $113 and $33 to $226 are the ends. It is arithmetic
from assumptions: 75 turns a session (45 to 130), context growing 1,000 tokens a
turn (700 to 1,300) from the starting sizes above, and 400 output tokens a turn
(250 to 600), with tafereel taking 5% more turns. Twenty-one short headless coding sessions grew by about 1,100 a
turn. The number of turns is the guess that matters, and the first trial of each
arm will replace it. At 5 to 6 seconds a turn and five one-minute waits at the
end, ten trials take two to three hours.

**Not done.** No model has worked on the fixture, so nobody knows yet how often
an agent falls for a trap, or whether 200 turns is enough.

## What neither test covers

Duplicate filings refused, reads that name what they cut, a second fleet, and
anything past one afternoon of work: stale claims, expiring filings and a
record someone audits a month later.
