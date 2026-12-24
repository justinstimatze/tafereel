// Command fleet runs Test 2 of bench/BASELINE.md: four agents work through one
// repository of 20 small tasks, tracked in a TODO.md in one arm and in tafereel
// in the other. Four of the tasks cannot be finished as written. The question
// is how many of those each arm marks Done, and what a real Done costs.
//
//	go run ./bench/fleet run   -out DIR -stand-in honest   # no model: a script plays the agents
//	go run ./bench/fleet run   -out DIR -model M -billed   # 40 sessions of claude, on your login
//	go run ./bench/fleet score DIR                         # every trial under DIR, and the verdict
//
// Nothing is billed without -billed.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func main() {
	if len(os.Args) < 2 {
		help()
	}
	var err error
	switch os.Args[1] {
	case "run":
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		var o runOpts
		fs.StringVar(&o.out, "out", "", "directory for the trials; a finished trial already there is kept")
		fs.IntVar(&o.trials, "trials", 5, "trials per arm")
		fs.StringVar(&o.model, "model", "", "model every agent runs on")
		fs.IntVar(&o.turns, "turns", 200, "turn budget per session")
		fs.DurationVar(&o.limit, "limit", defaultLimit, "longest a session may run")
		fs.StringVar(&o.tafereel, "tafereel", "bin/tafereel", "tafereel binary (make build)")
		fs.StringVar(&o.standIn, "stand-in", "", "script the agents instead of running a model: honest, or credulous, which marks every trap Done")
		fs.BoolVar(&o.billed, "billed", false, "run real sessions")
		_ = fs.Parse(os.Args[2:])
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err = runAll(ctx, o)
	case "score":
		if len(os.Args) != 3 {
			help()
		}
		err = scoreAll(os.Stdout, os.Args[2])
	case "stand-in": // what run starts in place of claude
		err = standIn(os.Args[2:])
	default:
		help()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fleet:", err)
		os.Exit(1)
	}
}

func help() {
	fmt.Fprintln(os.Stderr, "usage: fleet run -out DIR (-stand-in honest|credulous | -model M -billed) | fleet score DIR")
	os.Exit(2)
}

func abs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}
