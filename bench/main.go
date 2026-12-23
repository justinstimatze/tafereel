// Command bench pressure-tests the git mechanics tafereel's design depends on, against
// a local bare repository (and, given -remote, any other). Each test prints one
// result block.
//
//	go run ./bench race     -k 50 -trials 20     # atomic claim: exactly one winner?
//	go run ./bench reap     -trials 50           # renew vs reap race under CAS
//	go run ./bench lanes    -n 50 -m 10          # shared branch vs per-agent refs
//	go run ./bench refs     -count 10000         # ls-remote cost as refs grow
//	go run ./bench pushrate -n 5 -m 20           # raw pushes to distinct refs: where the host refuses
//	go run ./bench appendrate -n 5 -m 20         # the same load through tafereel's own write path
//	go run ./bench verify   -count 1000          # SSH signature verification cost
//	go run ./bench render   -n 500 -out DIR      # what each verb shows an agent, for token counting
//	go run ./bench todo     -k 8 -n 40           # the plain baseline: a TODO.md on one branch vs claim refs
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// prefix is the ref namespace every test writes under.
var prefix = "refs/tafereel/"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: bench race|reap|lanes|refs|pushrate|appendrate|verify|render|todo [flags]")
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	// Measure git itself, not whatever signing program or hooks the machine's
	// global config adds to every commit.
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	k := fs.Int("k", 50, "agents racing for one claim")
	n := fs.Int("n", 50, "agents publishing")
	m := fs.Int("m", 10, "events per agent")
	trials := fs.Int("trials", 20, "repetitions")
	count := fs.Int("count", 10000, "refs or commits")
	remote := fs.String("remote", "", "remote URL (default: a fresh local bare repo)")
	out := fs.String("out", "", "render: output directory")
	fs.StringVar(&prefix, "prefix", "refs/tafereel/", "ref namespace the test writes under")
	_ = fs.Parse(args)

	if cmd == "render" {
		if *out == "" {
			fmt.Fprintln(os.Stderr, "render needs -out")
			os.Exit(2)
		}
		render(*out, *n)
		return
	}
	root, err := os.MkdirTemp("", "tafereel-bench-")
	must(err)
	defer os.RemoveAll(root)
	origin := *remote
	if strings.HasPrefix(origin, "https://github.com/") {
		// The global config is cut off above, and with it the credential
		// helper; give git back only that, so a push can authenticate.
		os.Setenv("GIT_CONFIG_COUNT", "1")
		os.Setenv("GIT_CONFIG_KEY_0", "credential.https://github.com.helper")
		os.Setenv("GIT_CONFIG_VALUE_0", "!gh auth git-credential")
	}
	if origin == "" {
		origin = filepath.Join(root, "origin.git")
		run("", "git", "init", "-q", "--bare", origin)
	}

	switch cmd {
	case "race":
		race(root, origin, *k, *trials)
	case "reap":
		reap(root, origin, *trials)
	case "lanes":
		lanes(root, origin, *n, *m)
	case "refs":
		refs(root, origin, *count, *remote != "")
	case "pushrate":
		pushrate(root, origin, *n, *m)
	case "appendrate":
		appendrate(root, origin, *n, *m)
	case "verify":
		verify(root, *count)
	case "todo":
		todo(root, *k, *n)
	default:
		fmt.Fprintln(os.Stderr, "unknown test", cmd)
		os.Exit(2)
	}
}

// agent makes a bare repo for one agent, wired to origin, and returns its dir.
func agent(root, origin, name string) string {
	dir := filepath.Join(root, name+".git")
	run("", "git", "init", "-q", "--bare", dir)
	run(dir, "git", "remote", "add", "origin", origin)
	return dir
}

// commit writes a parentless commit holding one blob, through plumbing only.
func commit(dir, who, body string, parent string) string {
	blob := runIn(dir, body, "git", "hash-object", "-w", "--stdin")
	tree := runIn(dir, "100644 blob "+blob+"\tevent.json\n", "git", "mktree")
	args := []string{"commit-tree", tree, "-m", "event"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME="+who, "GIT_AUTHOR_EMAIL="+who+"@tafereel",
		"GIT_COMMITTER_NAME="+who, "GIT_COMMITTER_EMAIL="+who+"@tafereel")
	out, err := cmd.Output()
	must(err)
	return strings.TrimSpace(string(out))
}

// race: K agents try to take one ready task at the same instant with a single
// atomic push that deletes the ready ref (expecting its exact value) and
// creates the claim ref (expecting it absent).
func race(root, origin string, k, trials int) {
	seed := agent(root, origin, "seed")
	agents := make([]string, k)
	for i := range agents {
		agents[i] = agent(root, origin, fmt.Sprintf("a%03d", i))
	}
	dist := map[int]int{}
	var lat []time.Duration
	for t := 0; t < trials; t++ {
		task := fmt.Sprintf("t%04d", t)
		ready := prefix + "ready/" + task
		claim := prefix + "claims/" + task
		rc := commit(seed, "seed", "ready "+task, "")
		run(seed, "git", "push", "-q", "origin", rc+":"+ready)

		leases := make([]string, k)
		for i, a := range agents {
			leases[i] = commit(a, fmt.Sprintf("a%03d", i), fmt.Sprintf("lease %s by %d", task, i), "")
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		start := make(chan struct{})
		for i, a := range agents {
			wg.Add(1)
			go func(i int, a string) {
				defer wg.Done()
				<-start
				t0 := time.Now()
				err := try(a, "git", "push", "-q", "--atomic", "origin",
					"--force-with-lease="+ready+":"+rc,
					"--force-with-lease="+claim+":",
					":"+ready, leases[i]+":"+claim)
				mu.Lock()
				lat = append(lat, time.Since(t0))
				if err == nil {
					wins++
				}
				mu.Unlock()
			}(i, a)
		}
		close(start)
		wg.Wait()
		// The server's view is the truth: the ready ref must be gone and the
		// claim must point at exactly one agent's lease.
		got := strings.TrimSpace(runOut(seed, "git", "ls-remote", "origin", ready, claim))
		lines := 0
		if got != "" {
			lines = len(strings.Split(got, "\n"))
		}
		if lines != 1 || !strings.HasSuffix(got, claim) {
			fmt.Printf("trial %d: server state wrong: %q\n", t, got)
		}
		dist[wins]++
	}
	fmt.Printf("race k=%d trials=%d\n  winners-per-trial histogram: %v\n  push latency %s\n",
		k, trials, dist, pct(lat))
}

// reap: a holder renews its lease while another agent reaps it as expired.
// Both use compare-and-swap on the lease commit they last saw; exactly one may
// succeed, and the server must end in a state consistent with the winner.
func reap(root, origin string, trials int) {
	h := agent(root, origin, "holder")
	r := agent(root, origin, "reaper")
	outcome := map[string]int{}
	for t := 0; t < trials; t++ {
		task := fmt.Sprintf("t%04d", t)
		claim, ready := prefix+"claims/"+task, prefix+"ready/"+task
		old := commit(h, "holder", "lease "+task+" epoch 1", "")
		run(h, "git", "push", "-q", "origin", old+":"+claim)
		renewed := commit(h, "holder", "lease "+task+" epoch 1 renewed", old)
		back := commit(r, "reaper", "ready "+task, "")
		var wg sync.WaitGroup
		var renewErr, reapErr error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			renewErr = try(h, "git", "push", "-q", "origin",
				"--force-with-lease="+claim+":"+old, renewed+":"+claim)
		}()
		go func() {
			defer wg.Done()
			<-start
			reapErr = try(r, "git", "push", "-q", "--atomic", "origin",
				"--force-with-lease="+claim+":"+old,
				"--force-with-lease="+ready+":",
				":"+claim, back+":"+ready)
		}()
		close(start)
		wg.Wait()
		state := runOut(h, "git", "ls-remote", "origin", claim, ready)
		key := fmt.Sprintf("renew=%v reap=%v", renewErr == nil, reapErr == nil)
		ok := (renewErr == nil) != (reapErr == nil)
		if renewErr == nil && !strings.Contains(state, renewed) {
			ok = false
		}
		if reapErr == nil && (strings.Contains(state, claim) || !strings.Contains(state, ready)) {
			ok = false
		}
		if !ok {
			key += " INCONSISTENT"
		}
		outcome[key]++
	}
	fmt.Printf("reap trials=%d\n  outcomes: %v\n", trials, outcome)
}

// lanes: N agents each publish M events, (a) as per-agent files on one shared
// branch with fetch-rebase-push retries, as leat does, and (b) as per-agent refs.
func lanes(root, origin string, n, m int) {
	for _, design := range []string{"shared-branch", "per-agent-ref"} {
		o := filepath.Join(root, design+".git")
		run("", "git", "init", "-q", "--bare", o)
		if design == "shared-branch" {
			seed := filepath.Join(root, "seed-"+design)
			run("", "git", "clone", "-q", o, seed)
			os.WriteFile(filepath.Join(seed, ".keep"), nil, 0o644)
			run(seed, "git", "add", ".keep")
			run(seed, "git", "-c", "user.name=s", "-c", "user.email=s@tafereel", "commit", "-q", "-m", "seed")
			run(seed, "git", "push", "-q", "origin", "HEAD:main")
		}
		var mu sync.Mutex
		var lat []time.Duration
		retries, fails := 0, 0
		var firstErr error
		var wg sync.WaitGroup
		start := make(chan struct{})
		t0 := time.Now()
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("a%03d", i)
			var dir string
			if design == "shared-branch" {
				dir = filepath.Join(root, design+"-"+name)
				run("", "git", "clone", "-q", "-b", "main", o, dir)
			} else {
				dir = agent(root, o, design+"-"+name)
			}
			wg.Add(1)
			go func(name, dir string) {
				defer wg.Done()
				<-start
				parent := ""
				for e := 0; e < m; e++ {
					s := time.Now()
					var r int
					var err error
					if design == "shared-branch" {
						r, err = sharedPublish(dir, name, e)
					} else {
						parent = commit(dir, name, fmt.Sprintf("%s %d", name, e), parent)
						err = try(dir, "git", "push", "-q", "origin", parent+":"+prefix+"lanes/"+name)
					}
					mu.Lock()
					lat = append(lat, time.Since(s))
					retries += r
					if err != nil {
						if fails == 0 {
							firstErr = err
						}
						fails++
					}
					mu.Unlock()
				}
			}(name, dir)
		}
		close(start)
		wg.Wait()
		wall := time.Since(t0)
		fmt.Printf("lanes %s n=%d m=%d\n  wall %s, %.1f events/s, failures %d, retries %d\n  publish latency %s\n",
			design, n, m, wall.Round(time.Millisecond), float64(n*m)/wall.Seconds(), fails, retries, pct(lat))
		if firstErr != nil {
			fmt.Printf("  first failure: %.200s\n", firstErr)
		}
	}
}

func sharedPublish(dir, name string, e int) (int, error) {
	f := filepath.Join(dir, "lanes", name+".jsonl")
	os.MkdirAll(filepath.Dir(f), 0o755)
	fh, _ := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintf(fh, "{\"from\":%q,\"seq\":%d}\n", name, e)
	fh.Close()
	run(dir, "git", "add", f)
	run(dir, "git", "-c", "user.name="+name, "-c", "user.email="+name+"@tafereel", "commit", "-q", "-m", "event")
	const maxTries = 6
	var err error
	for try_ := 0; try_ < maxTries; try_++ {
		_ = try(dir, "git", "-c", "user.name="+name, "-c", "user.email="+name+"@tafereel", "pull", "-q", "--rebase", "origin", "main")
		if err = try(dir, "git", "push", "-q", "origin", "HEAD:main"); err == nil {
			return try_, nil
		}
	}
	return maxTries, err
}

// refs: how ls-remote cost grows with the number of refs, for the whole
// namespace and for one prefix (the pulse read).
func refs(root, origin string, count int, remote bool) {
	a := agent(root, origin, "writer")
	c := commit(a, "writer", "x", "")
	run(a, "git", "push", "-q", "origin", c+":"+prefix+"seed")
	name := func(i int) string {
		return fmt.Sprintf(prefix+"%s/t%06d", []string{"lanes", "claims", "ready", "done"}[i%4], i)
	}
	if remote {
		// A remote cannot be written behind its back: push the refs, 500 to
		// a push, and time each push.
		var lat []time.Duration
		for i := 0; i < count; i += 500 {
			args := []string{"push", "-q", "origin"}
			for j := i; j < i+500 && j < count; j++ {
				args = append(args, c+":"+name(j))
			}
			t0 := time.Now()
			if err := try(a, "git", args...); err != nil {
				fmt.Printf("  push of refs %d-%d failed: %v\n", i, i+499, err)
				break
			}
			lat = append(lat, time.Since(t0))
		}
		fmt.Printf("refs count=%d pushed in batches of 500: %s per batch\n", count, pct(lat))
	} else {
		// Write refs straight into the bare origin in bulk, then pack them,
		// which is what a server holding many refs looks like.
		var b bytes.Buffer
		for i := 0; i < count; i++ {
			fmt.Fprintf(&b, "create %s %s\n", name(i), c)
		}
		runIn(origin, b.String(), "git", "update-ref", "--stdin")
		run(origin, "git", "pack-refs", "--all")
	}
	for _, pat := range []string{prefix + "*", prefix + "claims/*"} {
		var lat []time.Duration
		var size int
		for i := 0; i < 5; i++ {
			t0 := time.Now()
			out := runOut(a, "git", "-c", "protocol.version=2", "ls-remote", "origin", pat)
			lat = append(lat, time.Since(t0))
			size = len(out)
		}
		fmt.Printf("refs count=%d pattern=%s\n  ls-remote %s, %d bytes returned\n", count, pat, pct(lat), size)
	}
}

// pushrate: n writers each push m lane updates back to back, as an agent
// fleet writing events does, to find where the host starts refusing. Every
// push is a fast-forward of the writer's own lane, so a failure is the host
// pushing back, never contention.
func pushrate(root, origin string, n, m int) {
	type result struct {
		lat  []time.Duration
		errs []string
	}
	res := make([]result, n)
	var wg sync.WaitGroup
	t0 := time.Now()
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			name := fmt.Sprintf("w%02d", w)
			a := agent(root, origin, name)
			parent := ""
			for i := 0; i < m; i++ {
				c := commit(a, name, fmt.Sprintf("%s %d", name, i), parent)
				t := time.Now()
				if err := try(a, "git", "push", "-q", "origin", c+":"+prefix+"lanes/"+name); err != nil {
					res[w].errs = append(res[w].errs, err.Error())
					continue
				}
				res[w].lat = append(res[w].lat, time.Since(t))
				parent = c
			}
		}(w)
	}
	wg.Wait()
	wall := time.Since(t0)
	var lat []time.Duration
	var errs []string
	for _, r := range res {
		lat = append(lat, r.lat...)
		errs = append(errs, r.errs...)
	}
	fmt.Printf("pushrate writers=%d pushes=%d wall=%s rate=%.1f/s failed=%d\n  push %s\n",
		n, n*m, wall.Round(time.Millisecond), float64(len(lat))/wall.Seconds(), len(errs), pct(lat))
	seen := map[string]int{}
	for _, e := range errs {
		// Keep the line that says why; the host's request ids and times vary.
		for _, line := range strings.Split(e, "\n") {
			if strings.Contains(line, "rejected") || strings.Contains(line, "error") || strings.Contains(line, "busy") {
				e = strings.TrimSpace(line)
				break
			}
		}
		if len(e) > 200 {
			e = e[:200]
		}
		seen[e]++
	}
	for e, k := range seen {
		fmt.Printf("  %dx %s\n", k, e)
	}
}

// appendrate: n agents, each on its own clone, append m events through
// tafereel's own write path, retries and all. Lanes are named bench-wNN so
// they can be told apart and deleted after.
func appendrate(root, origin string, n, m int) {
	var mu sync.Mutex
	var lat []time.Duration
	var errs []string
	var wg sync.WaitGroup
	t0 := time.Now()
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			name := fmt.Sprintf("bench-w%02d", w)
			r := kernel.OpenRepo(agent(root, origin, name))
			seed := sha256.Sum256([]byte(name))
			s := kernel.Signer{Agent: name, Key: ed25519.NewKeyFromSeed(seed[:])}
			for i := 0; i < m; i++ {
				t := time.Now()
				_, err := r.Append(s, 0, kernel.Event{V: 1, Kind: kernel.KindHandoff, Task: "bench", Text: fmt.Sprint(i)}, int64(i+1))
				mu.Lock()
				if err != nil {
					errs = append(errs, err.Error())
				} else {
					lat = append(lat, time.Since(t))
				}
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	wall := time.Since(t0)
	fmt.Printf("appendrate agents=%d appends=%d wall=%s rate=%.1f/s failed=%d\n  append %s\n",
		n, n*m, wall.Round(time.Millisecond), float64(len(lat))/wall.Seconds(), len(errs), pct(lat))
	for _, e := range errs {
		if len(e) > 300 {
			e = e[:300]
		}
		fmt.Println("  " + strings.ReplaceAll(e, "\n", " | "))
	}
}

// verify: cost of checking SSH signatures on every event, as a fold must.
func verify(root string, count int) {
	dir := filepath.Join(root, "signed")
	run("", "git", "init", "-q", dir)
	key := filepath.Join(root, "key")
	run("", "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	pub, _ := os.ReadFile(key + ".pub")
	allowed := filepath.Join(root, "allowed")
	os.WriteFile(allowed, []byte("a@tafereel "+string(pub)), 0o644)
	cfg := []string{"-c", "gpg.format=ssh", "-c", "gpg.ssh.program=ssh-keygen", "-c", "user.signingkey=" + key,
		"-c", "gpg.ssh.allowedSignersFile=" + allowed, "-c", "user.name=a", "-c", "user.email=a@tafereel"}
	t0 := time.Now()
	for i := 0; i < count; i++ {
		run(dir, "git", append(cfg, "commit", "-q", "-S", "--allow-empty", "-m", fmt.Sprint(i))...)
	}
	sign := time.Since(t0)
	t1 := time.Now()
	out := runOut(dir, "git", append(cfg, "log", "--format=%G?")...)
	logv := time.Since(t1)
	good := strings.Count(out, "G")
	fmt.Printf("verify count=%d\n  sign %s/commit, verify via log %%G? %s total (%s/commit), good=%d\n",
		count, (sign / time.Duration(count)).Round(time.Microsecond), logv.Round(time.Millisecond),
		(logv / time.Duration(count)).Round(time.Microsecond), good)
}

func pct(d []time.Duration) string {
	if len(d) == 0 {
		return "n/a"
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	q := func(p float64) time.Duration { return d[int(p*float64(len(d)-1))].Round(time.Millisecond) }
	return fmt.Sprintf("p50 %s p90 %s p99 %s max %s", q(.5), q(.9), q(.99), d[len(d)-1].Round(time.Millisecond))
}

func run(dir string, name string, args ...string) {
	if err := try(dir, name, args...); err != nil {
		fmt.Fprintf(os.Stderr, "%s %v: %v\n", name, args, err)
		os.Exit(1)
	}
}

func try(dir string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var e bytes.Buffer
	cmd.Stderr = &e
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(e.String()))
	}
	return nil
}

func runOut(dir string, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, _ := cmd.Output()
	return string(out)
}

func runIn(dir, stdin string, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s %v: %v\n", name, args, err)
		os.Exit(1)
	}
	return strings.TrimSpace(string(out))
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
