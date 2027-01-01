package gate

import (
	"errors"
	"strings"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// next is the call that gets an agent past each kind of refusal, with {verb}
// standing for how the caller reaches a verb: tafereel_claim over MCP,
// tafereel claim on the CLI. An agent told only why it was refused guesses
// what to do; told the next call, it makes it.
var next = map[error]string{
	kernel.ErrNotReady:      "{next} for a task you may take, or {backlog} to see the queue",
	kernel.ErrMoved:         "{brief} to read it again, then retry with the new base",
	kernel.ErrLost:          "the lease moved since it was read; {brief} shows who holds it now: retry if it is still yours, or {next} for another task",
	kernel.ErrNotHolder:     "{brief} shows who holds it; leave it, or ask them with {comment}",
	kernel.ErrNotExpired:    "{brief} shows when the lease ends; reap it only after that",
	kernel.ErrNoHandoff:     "{release} again with a handoff: what is done, what is left, what will bite",
	kernel.ErrNotClaimed:    "{claim} it first",
	kernel.ErrLeaseRanOut:   "{renew} it to keep working before anyone reaps it, or {release} it with a handoff",
	kernel.ErrHeld:          "a person stopped this work: {release} it with a handoff and take other work; it is claimable again once they lift the hold",
	kernel.ErrRole:          "this agent's role does not allow it; ask a person with {question}",
	kernel.ErrOtherKey:      "do not retry: tell your person outside tafereel, who grants the key you sign with or puts the key on record back in place",
	kernel.ErrNotVerifiable: "fix every reason above that a write can fix ({patch} to tick and cite each Done-when line, {evidence} for proof), then {verify} again; a reason naming you as having held or written to the task is not fixable by you: leave the check to another verifier and take other work with {next}",
	kernel.ErrBadFiling:     "fix every reason above, then {file} again",
	kernel.ErrNoDoneWhen:    "add a Done when section of '- [ ] <claim>' lines with {patch}, then retry",
	kernel.ErrUntriaged:     "it waits to be sorted: take other work with {next}; a planner or person sorts it by moving it out of its triage status with {status}",
	kernel.ErrPushFailed:    "the host refused the push and nothing moved there; retry in a minute",
	kernel.ErrTorn:          "do not retry: part of the push landed; tell your person outside tafereel to run `tafereel torn`, which names the task and the command that repairs it, and take other work with {next}",
	kernel.ErrForked:        "stop writing as this agent from here: another clone writes as it, and this clone's events cannot publish, so nothing written here reaches anyone; tell your person outside tafereel which clone should keep the identity",
	kernel.ErrRolledBack:    "keep working: this clone kept the values the remote lost and reads from them; tell your person outside tafereel which refs the remote deleted or moved back, so someone with push access restores them from this clone",
	kernel.ErrNotReadmeOnly: "leave it: the repository's main branch holds more than tafereel's README, so a person keeps that branch by hand",
	kernel.ErrBadRef:        "push the commit and retry (tafereel already fetched origin into the checkout named above, and it was not there); a commit only another repository holds is cited as commit:<owner>/<repo>@<sha>, once a person lists that repository in the objective's repos",
}

// Next is the next call for err's kind of refusal, its verbs written by
// verb ("claim" -> "tafereel_claim"); "" when err is no known refusal.
func Next(err error, verb func(string) string) string {
	for kind, hint := range next {
		if errors.Is(err, kind) {
			for {
				i := strings.Index(hint, "{")
				j := strings.Index(hint, "}")
				if i < 0 || j < i {
					return hint
				}
				hint = hint[:i] + verb(hint[i+1:j]) + hint[j+1:]
			}
		}
	}
	return ""
}
