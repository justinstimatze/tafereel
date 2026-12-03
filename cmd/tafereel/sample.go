package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// writeSample builds a small workspace in dir for an agent to build a view
// against before it touches a real one: dir/workspace.git, the person key
// dir/pat.key, the root keys dir/roots, and a personal agent's key
// dir/desk.key, granted as desk@pat. It holds two objectives, one over its
// budget (so there is a decision waiting), and tasks in every status:
// shipped with evidence, claimed, ready, open, closed, and one with a
// contested section. Times count back from now, so "the last two weeks"
// always has something in it. Keys come from fixed seeds: the same sample
// signs with the same keys on every machine. Never use them for real work.
func writeSample(dir string, now time.Time) error {
	ws := filepath.Join(dir, "workspace.git")
	if _, err := os.Stat(ws); err == nil {
		return fmt.Errorf("%s already exists", ws)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", ws).CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %v %s", err, out)
	}
	r := kernel.OpenRepo(ws)
	key := func(id string) kernel.Signer {
		seed := sha256.Sum256([]byte("tafereel-sample-" + id))
		return kernel.Signer{Agent: id, Key: ed25519.NewKeyFromSeed(seed[:])}
	}
	pub := func(s kernel.Signer) string { return sshsig.AuthorizedKey(s.Key.Public().(ed25519.PublicKey)) }
	pat := key("pat")
	A := map[string]kernel.Signer{}
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{"pat": pub(pat)}, Agents: map[string]kernel.Delegation{}}
	for id, roles := range map[string][]string{
		"plan@pat": {kernel.RolePlanner}, "w1@pat": {kernel.RoleWorker}, "w2@pat": {kernel.RoleWorker},
		"v1@pat": {kernel.RoleVerifier}, "judge@pat": {kernel.RoleJudge},
	} {
		A[id] = key(id)
		doc.Agents[id] = kernel.Delegation{Key: pub(A[id]), Roles: roles}
	}
	A["desk@pat"] = key("desk@pat")
	doc.Agents["desk@pat"] = kernel.Delegation{Key: pub(A["desk@pat"]), Personal: true}

	day := int64(86400)
	t0 := now.Unix() - 20*day // the workspace's first event
	at := func(d float64) int64 { return t0 + int64(d*float64(day)) }
	roots := []ed25519.PublicKey{pat.Key.Public().(ed25519.PublicKey)}
	if _, err := r.WritePolicy(pat, doc, roots, at(0)); err != nil {
		return err
	}
	pol, err := r.LoadPolicy(roots)
	if err != nil {
		return err
	}
	for id, o := range map[string]kernel.Objective{
		"checkout":   {V: 1, Title: "Faster checkout", Intent: "Cut checkout p95 under one second without new feature flags.", Budget: 40},
		"onboarding": {V: 1, Title: "Smoother onboarding", Intent: "New teams reach their first verified task in a day.", Budget: 4},
	} {
		if _, err := r.WriteObjective(pat, id, o, pol, at(0.1)); err != nil {
			return err
		}
	}

	var errs []error
	try := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	file := func(task, objective, spec, doneWhen string, d float64) string {
		id, err := r.Append(A["plan@pat"], 0, kernel.Event{V: 1, Kind: kernel.KindFile, Task: task, Objective: objective,
			Sections: map[string]string{"spec": spec, "done-when": doneWhen}}, at(d))
		try(err)
		return id
	}
	add := func(who string, e kernel.Event, d float64) string {
		e.V = 1
		id, err := r.Append(A[who], 0, e, at(d))
		try(err)
		return id
	}
	// ship files, claims, ticks, releases and verifies one task: the path a
	// release note is written from.
	ship := func(task, objective, spec, doneWhen, ticked, evidence, ref string, worker string, d float64) {
		fid := file(task, objective, spec, doneWhen, d)
		try(r.MakeReady(pol, A["plan@pat"], task, objective, 5, at(d+0.1)))
		l, err := r.Claim(A[worker], task, 6*3600, at(d+0.2), pol)
		try(err)
		add(worker, kernel.Event{Kind: kernel.KindEvidence, Task: task, Text: evidence, Ref: ref, Fence: l.Epoch}, d+0.6)
		add(worker, kernel.Event{Kind: kernel.KindPatch, Task: task, Section: "done-when", Base: fid, Text: ticked, Fence: l.Epoch}, d+0.7)
		try(r.Release(A[worker], task, "done; ready for a verifier", at(d+0.8), pol))
		st, _, err := kernel.NewReader(r, pol).Read()
		try(err)
		if err == nil {
			try(r.Verify(A["v1@pat"], task, st, at(d+1), pol))
		}
	}

	ship("c1", "checkout", "Cache the shipping-rate lookup per cart.\n\nThe rate service is called on every page of checkout; cache it for the cart's life.",
		"- [ ] rate lookups per checkout drop to one\n- [ ] p95 of the shipping step under 300 ms",
		"- [x] rate lookups per checkout drop to one · run:rates-trace-41\n- [x] p95 of the shipping step under 300 ms · run:bench-ship-12",
		"Shipping step p95 went from 840 ms to 210 ms; one rate call per cart (acme/shop#412).", "commit:4b1e9c2", "w1@pat", 8)
	ship("c2", "checkout", "Defer the recommendations widget below the fold.",
		"- [ ] checkout first paint no longer waits on recommendations",
		"- [x] checkout first paint no longer waits on recommendations · run:lighthouse-77",
		"First paint 1.9 s to 1.1 s on the mid-tier phone profile (acme/shop#418).", "commit:7d03af1", "w2@pat", 11)
	ship("o1", "onboarding", "Write the first-run checklist new teams see.",
		"- [ ] checklist shows on a new workspace\n- [ ] each step links to its doc",
		"- [x] checklist shows on a new workspace · run:e2e-onboard-3\n- [x] each step links to its doc · check:links@9f1c2e",
		"Checklist live behind no flag; six steps, all linked (acme/shop#420).", "commit:c2a9e55", "w1@pat", 13)

	// c3: claimed by w1 right now.
	file("c3", "checkout", "Batch the tax and fraud calls into one request.", "- [ ] one round trip for tax and fraud", 16)
	try(r.MakeReady(pol, A["plan@pat"], "c3", "checkout", 8, at(16.1)))
	if l, err := r.Claim(A["w1@pat"], "c3", 30*day, at(19.5), pol); err == nil {
		add("w1@pat", kernel.Event{Kind: kernel.KindHandoff, Task: "c3", Text: "Fraud vendor's batch API needs an account flag; asked support.", Fence: l.Epoch}, 19.8)
	} else {
		try(err)
	}
	// c4: ready, waiting for a worker.
	file("c4", "checkout", "Drop the second address validation on the review step.", "- [ ] review step makes no address call", 17)
	try(r.MakeReady(pol, A["plan@pat"], "c4", "checkout", 6, at(17.1)))
	// c5: filed, not yet queued.
	file("c5", "checkout", "Measure checkout p95 on the low-end Android profile.", "- [ ] a baseline number is recorded as evidence", 18)
	// c6: closed as a duplicate of c1.
	file("c6", "checkout", "Memoize shipping rates.", "- [ ] fewer rate calls", 9)
	try(r.Close(A["plan@pat"], "c6", "duplicate", "Same as c1.", pol, at(9.2)))
	// c7: two workers edited the same spec version: contested, waiting for a judge.
	c7 := file("c7", "checkout", "Show the order total before the payment step.", "- [ ] total visible on the address step", 18.5)
	add("w1@pat", kernel.Event{Kind: kernel.KindPatch, Task: "c7", Section: "spec", Base: c7,
		Text: "Show the order total, tax included, from the address step on."}, 19)
	add("w2@pat", kernel.Event{Kind: kernel.KindPatch, Task: "c7", Section: "spec", Base: c7,
		Text: "Show the order total before payment; tax may be an estimate until the address is known."}, 19.1)
	// onboarding: filed past its budget of 4, so a decision waits on pat.
	file("o2", "onboarding", "Invite teammates from the checklist.", "- [ ] invite step sends an email", 14)
	file("o3", "onboarding", "Sample data for a new workspace.", "- [ ] a new workspace has three example tasks", 15)

	if len(errs) > 0 {
		return fmt.Errorf("sample: %v", errs[0])
	}
	if err := os.WriteFile(filepath.Join(dir, "roots"), []byte("pat "+pub(pat)+"\n"), 0o644); err != nil {
		return err
	}
	for name, s := range map[string]kernel.Signer{"pat.key": pat, "desk.key": A["desk@pat"]} {
		seed := base64.StdEncoding.EncodeToString(s.Key.Seed()) + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(seed), 0o600); err != nil {
			return err
		}
	}
	return nil
}
