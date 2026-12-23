package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// todo: the plain baseline (bench/BASELINE.md). k agents take every one of n
// tasks, once through a TODO.md on one shared branch and once through
// tafereel's claim mechanic, a ready ref swapped for a claim ref in one atomic
// push. Each agent picks an open task at random and retries until none is
// left. Both arms get compare-and-swap from the same git host, so the test is
// what each costs under contention and whether either ever lets two agents
// believe they hold one task. It measures the mechanic only: no model runs,
// and nothing here shows whether a real agent keeps to either protocol.
func todo(root string, k, n int) {
	fmt.Printf("todo k=%d tasks=%d\n", k, n)
	for _, design := range []string{"todo-md", "claim-refs"} {
		o := filepath.Join(root, design+".git")
		run("", "git", "init", "-q", "--bare", o)
		seed := filepath.Join(root, "seed-"+design)
		if design == "todo-md" {
			run("", "git", "clone", "-q", o, seed)
			var b strings.Builder
			for t := 0; t < n; t++ {
				fmt.Fprintf(&b, "- [ ] t%04d\n", t)
			}
			must(os.WriteFile(filepath.Join(seed, "TODO.md"), []byte(b.String()), 0o644))
			run(seed, "git", "add", "TODO.md")
			run(seed, "git", "-c", "user.name=s", "-c", "user.email=s@tafereel", "commit", "-q", "-m", "seed")
			run(seed, "git", "push", "-q", "origin", "HEAD:main")
		} else {
			seed = agent(root, o, "seed-"+design)
			args := []string{"push", "-q", "origin"}
			for t := 0; t < n; t++ {
				task := fmt.Sprintf("t%04d", t)
				args = append(args, commit(seed, "seed", "ready "+task, "")+":"+prefix+"ready/"+task)
			}
			run(seed, "git", args...)
		}

		var mu sync.Mutex
		owners := map[string][]string{}  // task -> every agent whose claim push was accepted
		refused := map[string][]string{} // task -> what each refused push was told
		attempts, gaveUp := 0, 0
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < k; i++ {
			name := fmt.Sprintf("a%03d", i)
			var dir string
			if design == "todo-md" {
				dir = filepath.Join(root, design+"-"+name)
				run("", "git", "clone", "-q", "-b", "main", o, dir)
			} else {
				dir = agent(root, o, design+"-"+name)
			}
			wg.Add(1)
			go func(i int, name, dir string) {
				defer wg.Done()
				rng := rand.New(rand.NewSource(int64(i) + 1))
				<-start
				// A bound, so a broken mechanic ends the test instead of hanging it.
				for tries := 0; tries < 50*n; tries++ {
					var task string
					var err error
					if design == "todo-md" {
						task, err = todoClaim(dir, name, rng)
					} else {
						task, err = refClaim(dir, name, rng)
					}
					if task == "" {
						return
					}
					mu.Lock()
					attempts++
					if err == nil {
						owners[task] = append(owners[task], name)
					} else {
						refused[task] = append(refused[task], name+": "+err.Error())
					}
					mu.Unlock()
				}
				mu.Lock()
				gaveUp++
				mu.Unlock()
			}(i, name, dir)
		}
		t0 := time.Now()
		close(start)
		wg.Wait()
		wall := time.Since(t0)

		// The server's view is the truth: every task must show exactly one
		// owner there, and it must be the one agent that believes it won.
		server := map[string]string{}
		if design == "todo-md" {
			for _, line := range strings.Split(runOut(seed, "git", "ls-remote", "origin", "main"), "\n") {
				if oid, _, ok := strings.Cut(line, "\t"); ok {
					run(seed, "git", "fetch", "-q", "origin", "main")
					for _, l := range strings.Split(runOut(seed, "git", "show", oid+":TODO.md"), "\n") {
						if rest, ok := strings.CutPrefix(l, "- [~] "); ok {
							task, who, _ := strings.Cut(rest, " @")
							server[task] = who
						}
					}
				}
			}
		} else {
			for _, line := range strings.Split(runOut(seed, "git", "ls-remote", "origin", prefix+"claims/*"), "\n") {
				if oid, ref, ok := strings.Cut(line, "\t"); ok {
					run(seed, "git", "fetch", "-q", "origin", oid)
					who := strings.TrimSpace(runOut(seed, "git", "log", "-1", "--format=%an", oid))
					server[strings.TrimPrefix(ref, prefix+"claims/")] = who
				}
			}
		}
		one, double, wrong := 0, 0, 0
		for t := 0; t < n; t++ {
			task := fmt.Sprintf("t%04d", t)
			switch got := owners[task]; {
			case len(got) > 1:
				double++
			case len(got) == 1 && server[task] == got[0]:
				one++
			default:
				wrong++
				fmt.Printf("  %s %s: agents that believe they hold it %v, server says %q\n", design, task, got, server[task])
				for _, e := range refused[task] {
					fmt.Printf("    refused %.700s\n", strings.Join(strings.Fields(strings.ReplaceAll(e, "\n", " | ")), " "))
				}
			}
		}
		fmt.Printf("  %-10s wall %s, %.1f claims/s, push attempts %d (%.2f per task)\n"+
			"             one owner %d of %d, claimed twice %d, server disagrees or unclaimed %d, agents that gave up %d\n",
			design, wall.Round(time.Millisecond), float64(one)/wall.Seconds(), attempts, float64(attempts)/float64(n),
			one, n, double, wrong, gaveUp)
	}
}

// todoClaim reads the branch tip, marks one open line with the agent's name
// and pushes. It returns the task it tried for ("" when none is open) and
// the push's error, nil when it was accepted.
func todoClaim(dir, name string, rng *rand.Rand) (string, error) {
	run(dir, "git", "fetch", "-q", "origin", "main")
	run(dir, "git", "reset", "-q", "--hard", "FETCH_HEAD")
	f := filepath.Join(dir, "TODO.md")
	body, err := os.ReadFile(f)
	must(err)
	lines := strings.Split(string(body), "\n")
	var open []int
	for i, l := range lines {
		if strings.HasPrefix(l, "- [ ] ") {
			open = append(open, i)
		}
	}
	if len(open) == 0 {
		return "", nil
	}
	at := open[rng.Intn(len(open))]
	task := strings.TrimPrefix(lines[at], "- [ ] ")
	lines[at] = "- [~] " + task + " @" + name
	must(os.WriteFile(f, []byte(strings.Join(lines, "\n")), 0o644))
	run(dir, "git", "-c", "user.name="+name, "-c", "user.email="+name+"@tafereel", "commit", "-q", "-am", "claim "+task)
	return task, try(dir, "git", "push", "-q", "origin", "HEAD:main")
}

// refClaim lists the ready refs, picks one and takes it the way race does:
// one atomic push that deletes the ready ref at the value it read and creates
// the claim ref only if it is absent.
func refClaim(dir, name string, rng *rand.Rand) (string, error) {
	var ready [][2]string
	for _, line := range strings.Split(runOut(dir, "git", "ls-remote", "origin", prefix+"ready/*"), "\n") {
		if oid, ref, ok := strings.Cut(line, "\t"); ok {
			ready = append(ready, [2]string{oid, strings.TrimPrefix(ref, prefix+"ready/")})
		}
	}
	if len(ready) == 0 {
		return "", nil
	}
	pick := ready[rng.Intn(len(ready))]
	task := pick[1]
	lease := commit(dir, name, "lease "+task+" by "+name, "")
	err := try(dir, "git", "push", "-q", "--atomic", "origin",
		"--force-with-lease="+prefix+"ready/"+task+":"+pick[0],
		"--force-with-lease="+prefix+"claims/"+task+":",
		":"+prefix+"ready/"+task, lease+":"+prefix+"claims/"+task)
	return task, err
}
