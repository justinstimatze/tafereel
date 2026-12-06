package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/mcpserver"
	"github.com/justinstimatze/tafereel/internal/view"
)

// render builds a synthetic n-task workspace and writes what each verb would
// put in front of an agent, one file per case, plus manifest.json. Counting
// tokens is a separate module (bench/tokencount) so this program needs no API
// key and tafereel's module takes no Anthropic dependency. The text is generated
// from a fixed seed, so a rerun writes the same bytes.
func render(out string, n int) {
	must(os.MkdirAll(out, 0o755))
	dir := filepath.Join(out, "workspace.git")
	must(os.RemoveAll(dir))
	run("", "git", "init", "-q", "--bare", dir)
	r := kernel.Repo{Dir: dir}
	rng := rand.New(rand.NewSource(1))

	sign := func(agent string) kernel.Signer {
		seed := sha256.Sum256([]byte("tafereel-bench-" + agent))
		return kernel.Signer{Agent: agent, Key: ed25519.NewKeyFromSeed(seed[:])}
	}
	planner := sign("planner")
	workers := []kernel.Signer{sign("w1"), sign("w2"), sign("w3"), sign("w4"), sign("w5")}
	keys := kernel.Keys{planner.Agent: planner.Key.Public().(ed25519.PublicKey)}
	for _, w := range workers {
		keys[w.Agent] = w.Key.Public().(ed25519.PublicKey)
	}
	var keyLines []string // so the CLI can read the fixture: tafereel <verb> -repo workspace.git -keys keys
	for agent, pub := range keys {
		keyLines = append(keyLines, agent+" "+sshsig.AuthorizedKey(pub))
	}
	sort.Strings(keyLines)
	must(os.WriteFile(filepath.Join(out, "keys"), []byte(strings.Join(keyLines, "\n")+"\n"), 0o644))
	clock := int64(1_700_000_000) // a fixed clock, so event ids repeat run to run
	appendAs := func(s kernel.Signer, e kernel.Event) string {
		e.V = 1
		clock++
		id, err := r.Append(s, 0, e, clock)
		must(err)
		return id
	}

	type sized struct {
		id   string
		size int
	}
	var tasks []sized
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("t%03d", i)
		obj := fmt.Sprintf("o%d", i%8)
		spec := prose(rng, 1+int(rng.ExpFloat64()*3), 3+rng.Intn(6))
		var dw []string
		for j := 0; j < 3+rng.Intn(6); j++ {
			dw = append(dw, "- [ ] "+sentence(rng))
		}
		file := appendAs(planner, kernel.Event{Kind: kernel.KindFile, Task: id, Objective: obj, Sections: map[string]string{
			"spec": spec, "done-when": strings.Join(dw, "\n"), "constraints": sentence(rng),
		}})
		size := len(spec)
		w := workers[i%len(workers)]
		for j := 0; j < rng.Intn(5); j++ {
			t := "ran `go test ./...`: " + sentence(rng)
			size += len(t)
			appendAs(w, kernel.Event{Kind: kernel.KindEvidence, Task: id, Text: t})
		}
		for j := 0; j < rng.Intn(3); j++ {
			t := prose(rng, 1, 2+rng.Intn(4))
			size += len(t)
			appendAs(w, kernel.Event{Kind: kernel.KindHandoff, Task: id, Text: t})
		}
		if rng.Intn(20) == 0 { // a stale patch, kept as a contest
			appendAs(w, kernel.Event{Kind: kernel.KindPatch, Task: id, Section: "spec", Base: file, Text: prose(rng, 1, 4)})
			appendAs(workers[(i+1)%len(workers)], kernel.Event{Kind: kernel.KindPatch, Task: id, Section: "spec", Base: file, Text: prose(rng, 1, 4)})
		}
		must(r.MakeReady(keys, planner, id, obj, rng.Intn(5), 100))
		tasks = append(tasks, sized{id, size})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].size < tasks[j].size })
	pick := func(q float64) string { return tasks[int(q*float64(len(tasks)-1))].id }

	files := map[string]string{}
	put := func(name, text string) { files[name] = text }

	// Pulse: a first pulse sees every task; then nothing moved; then one claim.
	tipsOf := func() map[string]string {
		t, _, err := r.Tips("refs/tafereel/")
		must(err)
		return t
	}
	first := tipsOf()
	put("pulse-first.txt", view.Pulse(nil, first, view.PulseMax, nil, "").Text)
	put("pulse-unchanged.txt", view.Pulse(first, tipsOf(), view.PulseMax, nil, "").Text)
	lease, err := r.Claim(workers[0], pick(0.5), 900, 200, keys)
	must(err)
	put("pulse-one-claim.txt", view.Pulse(first, tipsOf(), view.PulseMax, nil, "").Text)
	nextJSON, _ := json.Marshal(mcpserver.LeaseOut{Task: lease.Task, Epoch: lease.Epoch, Expires: lease.Expires})
	put("next.json", string(nextJSON))

	st, _, err := kernel.NewReader(r, keys).Read()
	must(err)
	var briefSizes []int
	cut := 0
	for _, t := range tasks {
		l, err := r.LeaseOf(t.id, keys)
		must(err)
		b := view.Brief(st.Tasks[t.id], l, view.BriefMax)
		briefSizes = append(briefSizes, len(b.Text))
		if len(b.Omitted) > 0 {
			cut++
		}
	}
	for _, q := range []struct {
		name string
		q    float64
	}{{"p50", 0.5}, {"p95", 0.95}, {"max", 1}} {
		id := pick(q.q)
		l, err := r.LeaseOf(id, keys)
		must(err)
		put("brief-"+q.name+".txt", view.Brief(st.Tasks[id], l, view.BriefMax).Text)
		if q.name == "p50" || q.name == "max" {
			put("log-"+q.name+".txt", view.Log(st.Tasks[id], l, view.LogNewest, 0, view.LogMax).Text)
		}
	}

	// The planner's backlog over every ready task, and the person's fleet
	// view over the whole fixture's history.
	ready := map[string]bool{}
	for _, t := range tasks {
		ready[t.id] = true
	}
	put("backlog.txt", view.Backlog(st, nil, ready, nil, "", nil, 0, view.BacklogMax).Text)
	// A search for two words the generator scatters over every task: the
	// most matches a search can have, so the cap is what it measures.
	put("search.txt", view.Search(st, "cache latency", view.SearchMax).Text)
	put("fleet.txt", view.Fleet(st, clock, clock, view.FleetMax).Text)

	// The export an agent builds a view from, at the MCP default cap and at
	// ten tasks, as JSON.
	for _, c := range []struct {
		detail string
		n      int
	}{{view.Summary, 50}, {view.Full, 10}, {view.Full, 50}} {
		b, err := json.Marshal(view.ExportOf(st, nil, nil, view.Filter{Limit: c.n, Detail: c.detail}))
		must(err)
		put(fmt.Sprintf("export-%s-%d.json", c.detail, c.n), string(b))
	}

	// Diff after one patch on a task already read.
	id := pick(0.5)
	l, err := r.LeaseOf(id, keys)
	must(err)
	cursor := view.CursorOf(st.Tasks[id], l)
	appendAs(workers[0], kernel.Event{Kind: kernel.KindPatch, Task: id, Section: "spec",
		Base: st.Tasks[id].Sections["spec"].Current.ID, Fence: lease.Epoch, Text: prose(rng, 2, 4)})
	st2, _, err := kernel.NewReader(r, keys).Read()
	must(err)
	put("diff-one-patch.txt", view.Diff(st2.Tasks[id], l, &cursor, view.DiffMax).Text)
	put("diff-unchanged.txt", view.Diff(st2.Tasks[id], l, ptr(view.CursorOf(st2.Tasks[id], l)), view.DiffMax).Text)

	// What an MCP client loads once per session: instructions and tool list,
	// for a free agent and for one holding a lease.
	for _, c := range []struct {
		name  string
		agent kernel.Signer
	}{{"full", workers[1]}, {"narrow", workers[0]}} {
		instr, tools := mcpSurface(r, c.agent, keys)
		put("mcp-tools-"+c.name+".json", tools)
		put("mcp-instructions.txt", instr)
	}

	type entry struct {
		File   string `json:"file"`
		Bytes  int    `json:"bytes"`
		SHA256 string `json:"sha256"`
	}
	var manifest []entry
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		must(os.WriteFile(filepath.Join(out, name), []byte(files[name]), 0o644))
		h := sha256.Sum256([]byte(files[name]))
		manifest = append(manifest, entry{name, len(files[name]), hex.EncodeToString(h[:])})
	}
	sort.Ints(briefSizes)
	b, _ := json.MarshalIndent(map[string]any{
		"tasks": n, "files": manifest, "briefs_cut": cut,
		"brief_bytes": map[string]int{"p50": briefSizes[len(briefSizes)/2], "p95": briefSizes[len(briefSizes)*95/100], "max": briefSizes[len(briefSizes)-1]},
	}, "", "  ")
	must(os.WriteFile(filepath.Join(out, "manifest.json"), append(b, '\n'), 0o644))
	fmt.Printf("render: %d tasks, %d files in %s\n", n, len(manifest), out)
	for _, e := range manifest {
		fmt.Printf("  %-24s %6d bytes\n", e.File, e.Bytes)
	}
}

func ptr[T any](v T) *T { return &v }

// mcpSurface returns the server instructions, and the tools/list result as
// the model receives it.
func mcpSurface(r kernel.Repo, s kernel.Signer, keys kernel.Keys) (string, string) {
	srv, err := mcpserver.New(mcpserver.Config{Repo: r, Signer: s, Now: func() int64 { return 300 },
		Auth: func() (kernel.Auth, error) { return keys, nil }})
	must(err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	_, err = srv.MCP().Connect(ctx, st, nil)
	must(err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "bench"}, nil).Connect(ctx, ct, nil)
	must(err)
	defer cs.Close()
	// The menu follows the fold in the background; a call waits for both,
	// so the list after it is the one a holder of a lease is offered.
	_, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "tafereel_pulse"})
	must(err)
	tl, err := cs.ListTools(ctx, nil)
	must(err)
	b, err := mcpserver.ModelTools(tl.Tools)
	must(err)
	return cs.InitializeResult().Instructions, string(b)
}

var words = strings.Fields(`the a fleet agent lease claim ref fold event lane policy verifier task
objective section patch evidence handoff budget check test build deploy flag route schema cache
read write merge conflict contest resolve render brief diff pulse token prompt latency p99 index
query worker planner gardener judge auditor commit push fetch signature key epoch fence expire
reap release done ticket backlog sprint migration rollback endpoint handler parser config`)

func sentence(rng *rand.Rand) string {
	n := 6 + rng.Intn(12)
	w := make([]string, n)
	for i := range w {
		w[i] = words[rng.Intn(len(words))]
	}
	w[0] = strings.ToUpper(w[0][:1]) + w[0][1:]
	return strings.Join(w, " ") + "."
}

func prose(rng *rand.Rand, paras, sentences int) string {
	var ps []string
	for p := 0; p < paras; p++ {
		var ss []string
		for s := 0; s < sentences; s++ {
			ss = append(ss, sentence(rng))
		}
		ps = append(ps, strings.Join(ss, " "))
	}
	return strings.Join(ps, "\n\n")
}

// gitAvailable keeps render's error readable when git is missing.
func init() {
	if _, err := exec.LookPath("git"); err != nil {
		fmt.Fprintln(os.Stderr, "bench needs git on PATH")
		os.Exit(2)
	}
}
