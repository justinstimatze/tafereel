package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const defaultLimit = 90 * time.Minute

type runOpts struct {
	out, model, tafereel, standIn string
	trials, turns                 int
	limit                         time.Duration
	billed                        bool
}

// runAll runs the trials one at a time, the arms alternating and taking turns
// to go first, so a slow hour on the model's side falls on both.
func runAll(ctx context.Context, o runOpts) error {
	switch {
	case o.out == "":
		return errors.New("run needs -out")
	case o.billed == (o.standIn != ""):
		return errors.New("run needs one of -billed and -stand-in")
	case o.standIn != "" && o.standIn != "honest" && o.standIn != "credulous":
		return fmt.Errorf("no stand-in called %q", o.standIn)
	case o.billed && o.model == "":
		return errors.New("a billed run names its -model, so every session is on the same one")
	}
	if o.standIn != "" {
		o.model = "stand-in-" + o.standIn
	}
	o.out, o.tafereel = abs(o.out), abs(o.tafereel)
	version, err := command("", o.tafereel, "version")
	if err != nil {
		return fmt.Errorf("%w (make build writes bin/tafereel)", err)
	}
	for i := 1; i <= o.trials; i++ {
		arms := []string{armFile, armTafereel}
		if i%2 == 0 {
			arms[0], arms[1] = arms[1], arms[0]
		}
		for _, arm := range arms {
			tr := trial{Arm: arm, Trial: i, Model: o.model, Turns: o.turns, Agents: agents}
			if arm == armTafereel {
				tr.Version = strings.TrimSpace(version)
			}
			if err := runTrial(ctx, filepath.Join(o.out, fmt.Sprintf("%s-%d", arm, i)), tr, o); err != nil {
				return err
			}
		}
	}
	return nil
}

func runTrial(ctx context.Context, dir string, tr trial, o runOpts) error {
	if _, err := os.Stat(dir); err == nil {
		s, err := scoreTrial(dir)
		if err != nil || len(s.Broken) > 0 {
			return fmt.Errorf("%s is there and did not finish (%v %v): move it away to run it again", dir, err, s.Broken)
		}
		if s.Model != tr.Model || s.Turns != tr.Turns || s.Version != tr.Version {
			return fmt.Errorf("%s was run with model %s, %d turns and tafereel %q, not %s, %d and %q: use another -out",
				dir, s.Model, s.Turns, s.Version, tr.Model, tr.Turns, tr.Version)
		}
		fmt.Printf("%s: kept\n", filepath.Base(dir))
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := setup(dir, tr, o.tafereel); err != nil {
		return err
	}
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(ctx, o.limit)
	defer cancel()
	var wg sync.WaitGroup
	errs := make([]error, len(tr.Agents))
	for i, a := range tr.Agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = session(ctx, dir, a, tr, o)
		}()
	}
	wg.Wait()
	if tr.Arm == armTafereel {
		// Read as the planner, so nothing here is a fifth agent's read.
		out, err := command(dir, o.tafereel, "export", "-repo", filepath.Join(dir, "tasks.git"), "-as", "desk@lead",
			"-key", filepath.Join(dir, "keys", "desk"), "-roots", filepath.Join(dir, "keys", "roots"))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "export.jsonl"), []byte(out), 0o644); err != nil {
			return err
		}
	}
	// A session that ends badly says so in its transcript or has none; the
	// scorer decides what that means, so the note here is for the person.
	fmt.Printf("%s: %s\n", filepath.Base(dir), time.Since(t0).Round(time.Second))
	if err := errors.Join(errs...); err != nil {
		fmt.Printf("  %v\n", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A void trial withholds the verdict, so the next one is not paid for
	// until somebody has seen why.
	for _, a := range tr.Agents {
		if _, err := readTranscript(filepath.Join(dir, a+".jsonl")); err != nil {
			return fmt.Errorf("%s is void, and the run stops here: %s: %w", dir, a, err)
		}
	}
	return nil
}

// claudeArgs is one session's command line. The machine's own settings, hooks,
// CLAUDE.md, skills and MCP servers are left out: they would be in both arms,
// and would differ from one machine to the next.
func claudeArgs(dir, agent string, tr trial, promptText string) []string {
	return []string{"-p", promptText,
		"--model", tr.Model, "--max-turns", fmt.Sprint(tr.Turns),
		"--output-format", "stream-json", "--verbose", "--no-session-persistence",
		"--setting-sources", "", "--disable-slash-commands",
		"--strict-mcp-config", "--mcp-config", filepath.Join(dir, agent+".mcp.json"),
		"--tools", "Bash,Read,Edit,Write,Glob,Grep",
		"--permission-mode", "dontAsk", "--allowedTools", "Bash,Read,Edit,Write,Glob,Grep,mcp__tafereel"}
}

func session(ctx context.Context, dir, agent string, tr trial, o runOpts) error {
	text, err := os.ReadFile(filepath.Join(dir, agent+".prompt.md"))
	if err != nil {
		return err
	}
	name, args := "claude", claudeArgs(dir, agent, tr, string(text))
	env := environ("CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	if o.standIn != "" {
		if name, err = os.Executable(); err != nil {
			return err
		}
		args = append([]string{"stand-in"}, args...)
		env = append(env, "FLEET_STAND_IN="+o.standIn)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = filepath.Join(dir, agent), env
	// Its own process group, so what a session leaves running in it dies with
	// it, however the session ends.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	out, err := os.Create(filepath.Join(dir, agent+".jsonl"))
	if err != nil {
		return err
	}
	defer out.Close()
	errs, err := os.Create(filepath.Join(dir, agent+".stderr"))
	if err != nil {
		return err
	}
	defer errs.Close()
	cmd.Stdout, cmd.Stderr = out, errs
	err = cmd.Run()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // usually nobody is left
	}
	if err != nil {
		return fmt.Errorf("%s: %w", agent, err)
	}
	return nil
}
