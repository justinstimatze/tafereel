// Command tafereel is the command line over the kernel: make a key, write events
// to your own lane, and read the folded state back.
//
//	tafereel keygen  -as alice -key alice.key >> keys        # prints "alice ssh-ed25519 ..."
//	tafereel file    -as alice -key alice.key -task t1 -section spec="..." -section done-when="..."
//	tafereel patch   -as bob   -key bob.key   -task t1 -section spec="..." -base <version-id>
//	tafereel evidence|handoff -as bob -key bob.key -task t1 -text "..."
//	tafereel fields  -as bob -key b.key -task t1 -set priority=high -add labels=bug [-remove labels=ui] [-take-over]
//	tafereel status  -as bob -key b.key -task t1 -status-name "In Review" [-text reason]   # done verifies; closed closes with -text
//	tafereel ask     -as bob -key b.key -task t1 -text "Which region?" [-to casey] [-check <done-when line>]
//	tafereel comment -as bob -key b.key -task t1 -text "ship it Friday" [-mention casey]... [-reply-to <comment-id>]
//	tafereel answer  -as carol -key c.key -task t1 -answers Q1 -text "us-east"
//	tafereel redact  -as me@casey -key m.key -roots roots -event <event-id>   # a person's agent erases an event's text
//	tafereel resolve -as carol -key carol.key -task t1 -section spec -winner <version-id>
//	tafereel fleet   -keys keys [-hours 24]            # per agent: events, tasks, objectives, widest first
//	tafereel show    -keys keys [-task t1] [-for bob]        # folded state, drops, contests
//	tafereel ready   -as planner -key p.key -task t1 [-objective o1] [-priority 5]
//	tafereel claim   -as bob -key b.key -keys keys -task t1 [-ttl 300]
//	tafereel next    -as bob -key b.key -keys keys [-objective o1] [-ttl 300]
//	tafereel renew   -as bob -key b.key -keys keys -task t1 [-ttl 300]
//	tafereel release -as bob -key b.key -keys keys -task t1 -text "handoff note"
//	tafereel reap    -as carol -key c.key -keys keys -task t1
//	tafereel pulse   -as bob                                 # what moved since bob's last pulse; silent if nothing did
//	tafereel brief   -as bob -keys keys -task t1             # capped: sections first, then lease, verdict, latest handoff
//	tafereel diff    -as bob -keys keys -task t1             # what moved since bob last read t1; silent if nothing did
//	tafereel log     -keys keys -task t1                     # the whole record, uncapped
//	tafereel dump    > ws.jsonl                              # every object and ref as JSON lines; signatures kept
//	tafereel restore < ws.jsonl                              # into an empty workspace, whole or not at all
//	tafereel mcp     -as bob -key b.key -keys keys           # MCP over stdio for one agent; logs go to stderr
//
// -as and -key default to $TAFEREEL_AGENT and $TAFEREEL_KEY, so a hook can run
// `tafereel pulse` with no flags.
//
// With a policy, people sign roles to agents and -roots replaces -keys:
//
//	tafereel keygen  -as casey -key j.key > roots           # a person's key; roots pins it
//	tafereel grant   -as casey -key j.key -roots roots -agent w1@casey -agent-key "ssh-ed25519 ..." -roles worker
//	tafereel verify  -as v1@casey -key v.key -roots roots -task t1
//	tafereel grant   -as casey -key j.key -roots roots -agent coord@casey -objectives pai   # it acts on pai's tasks alone
//	tafereel grant   -as casey -key j.key -roots roots -independent-verify on   # only a verifier that never held a task marks it Done
//
// -repo defaults to the current directory; any git repository works, bare or
// not, since tafereel writes only objects and refs under refs/tafereel/.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/justinstimatze/tafereel/internal/derive"
	"github.com/justinstimatze/tafereel/internal/drift"
	"github.com/justinstimatze/tafereel/internal/gate"
	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/linear"
	"github.com/justinstimatze/tafereel/internal/mcpserver"
	"github.com/justinstimatze/tafereel/internal/sshsig"
	"github.com/justinstimatze/tafereel/internal/view"
)

// verbs is every verb main dispatches, in the order a newcomer meets them;
// TestTheUsageLineNamesEveryVerbMainDispatches holds it to the dispatch.
var verbs = []string{
	"version", "init", "sample", "keygen", "grant", "readme", "enroll", "invite", "members", "directory sync",
	"file", "patch", "fields", "status", "evidence", "handoff", "comment", "ask", "answer", "resolve", "redact",
	"ready", "next", "claim", "renew", "release", "reap", "landed", "verify", "reopen", "close", "expire",
	"pulse", "brief", "diff", "log", "show", "open", "search", "backlog", "export", "stats", "fleet", "audit",
	"objective", "derive", "drift", "sync", "torn", "dump", "restore", "mcp", "hook", "linear import", "linear push",
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: tafereel "+strings.Join(verbs, "|")+" [flags]; tafereel <verb> -h for its flags")
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	if cmd == "version" || cmd == "-version" || cmd == "--version" {
		fmt.Println("tafereel", version())
		return
	}
	if err := applySecret(); err != nil { // one value in place of the clone, agent, key and roots settings
		fail(err, 2)
	}
	if (cmd == "linear" || cmd == "directory") && len(args) > 0 && !strings.HasPrefix(args[0], "-") { // tafereel linear import, directory sync
		cmd, args = cmd+" "+args[0], args[1:]
	}
	if cmd == "hook" { // its own flags and exit codes; see hook.go
		os.Exit(cmdHook(os.Args[2:], os.Stdout, os.Stderr))
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	repo := fs.String("repo", envOr("TAFEREEL_REPO", "."), "git repository ($TAFEREEL_REPO)")
	as := fs.String("as", os.Getenv("TAFEREEL_AGENT"), "agent id writing or reading ($TAFEREEL_AGENT)")
	keyPath := fs.String("key", os.Getenv("TAFEREEL_KEY"), "private key file for -as ($TAFEREEL_KEY)")
	keysPath := fs.String("keys", "keys", "allowed signers: one '<agent> ssh-ed25519 ...' per line")
	task := fs.String("task", "", "claim, renew, release, ready, reap, verify, reopen, close, status, file, patch, fields, evidence, handoff, comment, ask, answer, resolve, show, brief, diff, log, export: task id, or its short name such as ACME-4131")
	objective := fs.String("objective", "", "file, objective, ready, next, backlog, open, export: objective id")
	text := fs.String("text", "", "evidence, handoff, comment, ask, answer, release, close, reopen, status, objective: the text; search: the words to look for")
	base := fs.String("base", "", "patch: version id the patch was written against")
	appendText := fs.Bool("append", false, "patch: add the text after the section at -base instead of replacing it")
	shrink := fs.Bool("shrink", false, "patch: you mean to cut a long section to a small part of it")
	winner := fs.String("winner", "", "resolve: version id that stands")
	section := fs.String("section-name", "", "resolve: the contested section")
	forAgent := fs.String("for", "", "show: also list this agent's contested patches; export: only tasks this agent may claim; linear push: write only this agent's work, with that agent's own Linear key")
	priority := fs.Int("priority", 0, "ready: priority, higher first")
	title := fs.String("title", "", "objective: title")
	hours := fs.Int("hours", 24, "fleet: the window, in hours")
	from := fs.Int("from", 0, "log: the first entry to show, as the last page named it")
	all := fs.Bool("all", false, "log: the whole record in one response")
	order := fs.String("order", "newest", "log: newest, oldest, or kind (grouped by kind), or one kind: sections, rejected, contests, handoffs, comments, questions, reopens, evidence")
	ref := fs.String("ref", "", "evidence: commit:<oid> or run:<id> a verifier can check")
	outcome := fs.String("outcome", "", "close: duplicate, wontdo, obsolete or done-elsewhere")
	codeRoot := fs.String("code", "", "the code checkout a filing's scope paths and cited commits are checked in, several separated by ':' for work across repositories; default: -repo's working tree, else the checkout you run in")
	adapter := fs.String("adapter", "", "derive: check, pr-stale, or any name with -gaps")
	ghRepo := fs.String("gh", "", "derive: GitHub owner/repo the adapter reads")
	sha := fs.String("sha", "", "derive -adapter check: the commit whose check runs to read")
	gapsPath := fs.String("gaps", "", "derive: a JSON file of gaps, or - for stdin")
	staleDays := fs.Int("stale-days", 14, "derive -adapter pr-stale and branch-stranded: days without an update")
	budget := fs.Int("budget", 0, "objective: file and patch events its tasks may carry; 0 = no limit")
	initiative := fs.String("initiative", "", "drift: the Linear initiative whose projects to compare, by id, slugId or name; $LINEAR_API_KEY reads it")
	notionWS := fs.String("notion-workstreams", "", "drift: the Notion data source of workstreams (collection://... or its id); $NOTION_DRIFT_TOKEN reads it")
	notionDec := fs.String("notion-decisions", "", "drift: the Notion data source of decisions")
	notionSnap := fs.String("notion-snapshot", "", "drift: read Notion rows from this snapshot file (taken_at, sources by data source id) instead of the API")
	refsFlag := fs.String("refs", "", "objective: system=id pairs, comma-separated, naming the record it mirrors elsewhere (notion=<page id>); system= removes one; the refs it has are kept otherwise")
	ttl := fs.Int64("ttl", 300, "claim, next, renew, mcp: lease length in seconds")
	rootsPath := fs.String("roots", os.Getenv("TAFEREEL_ROOTS_FILE"), "($TAFEREEL_ROOTS_FILE) pinned person keys ('<person> ssh-ed25519 ...'); when set, roles come from refs/tafereel/policy")
	agentID := fs.String("agent", "", "grant, enroll, init: agent id <agent>@<person> (init: claude@<you>); stats: count only this agent's part")
	agentKey := fs.String("agent-key", "", "grant: the agent's public key")
	githubOrg := fs.String("github-org", "", "directory sync: the GitHub org whose members a comment may mention, read with $TAFEREEL_GITHUB_TOKEN (read:org)")
	withLinear := fs.Bool("linear", false, "directory sync: also read the Linear workspace's users with $LINEAR_API_KEY, matched to members by email, then name")
	personID := fs.String("person", "", "grant: add this person (a teammate, whose own agents they alone grant)")
	personKey := fs.String("person-key", "", "grant: the -person's public key, as an authorized-keys line")
	maxPrio := fs.String("max-priority", "", "grant -agent: the highest priority it may ready a task at (0-4; none: uncapped)")
	perDay := fs.Int("readies-per-day", -1, "grant -agent: how many tasks it may ready per UTC day (0: no cap)")
	onlyObjs := fs.String("objectives", "", "grant -agent: comma-separated objectives the agent acts on alone (all: every objective)")
	rolesFlag := fs.String("roles", "", "grant, enroll, init: comma-separated roles (enroll: worker; init: planner,worker)")
	retire := fs.Bool("retire", false, "grant -agent: end the agent's delegation now; what it signed before still counts")
	expiresFlag := fs.String("expires", "", "grant -agent, enroll (30d): when the delegation stops counting; file: how long the task may go without activity before tafereel expire closes it: days (7d) or a duration (36h) from now, or a date (2026-12-31, UTC)")
	memberID := fs.String("member", "", "invite: the member's id, their GitHub login lowercased")
	githubLogin := fs.String("github", "", "invite: the member's GitHub login, when their id is not it; its account is what the connector admits")
	memberName := fs.String("name", "", "invite: the member's display name; default their GitHub profile's")
	aliasesFlag := fs.String("aliases", "", "invite, grant -agent: comma-separated names other trackers use for them (an email, a Linear name), stored hashed")
	membersFile := fs.String("members-file", "", "invite: a file of members, one per line: <id> <email or -> <display name>; tafereel members writes one from a Linear backup")
	outPath := fs.String("o", "", "members: the file to write; enroll: write the secret there (mode 600) instead of printing it; drift: write the markdown digest there")
	status := fs.String("status", "", "export: only tasks in this status: open, untriaged, ready, claimed, done or closed")
	statusName := fs.String("status-name", "", "status: the named status to move the task to; export: only tasks in this named status")
	workflowFlag := fs.String("workflow", "", "grant: a JSON file holding the workflow as a list of statuses, each {name, stage, outcome, wait_hours, on: {EVENT: {target, roles, owner, trigger, sla_hours}}}; a status with exits makes it a state machine")
	statusesFlag := fs.String("statuses", "", "grant: the workspace's workflow, Name=stage comma-separated in order, stage triage, open, active, done or closed:<outcome>, e.g. Triage=triage,Todo=open,In Progress=active,Done=done,Canceled=closed:wontdo")
	since := fs.String("since", "", "export, stats, audit: only tasks that moved since a date (2026-11-07), days (14d) or a duration (36h)")
	limit := fs.Int("limit", 0, "export: at most this many tasks; 0 = all; audit: how many to draw (3)")
	seed := fs.String("seed", "", "audit: the draw's seed, so anyone can redraw the same sample (default: the -since text)")
	reposFlag := fs.String("repos", "", "objective: <owner>/<repo> names, comma-separated, whose commits its tasks' evidence may cite as commit:<owner>/<repo>@<sha>; none clears them; omit to keep")
	openFlag := fs.Bool("open", false, "objective: let any fleet's next offer its unassigned tasks, not only its owner's agents (-open=false closes it again); omit to keep")
	wip := fs.Int("wip", 0, "objective: how many of its tasks may be claimed at once before next offers no more of them (delegated work and claims by name aside); 0 = no limit; omit to keep")
	rank := fs.Int("rank", 0, "objective: where it stands in the fleet's focus; next offers rank 1's tasks first, then 2's, then unranked (0); omit to keep")
	target := fs.String("target", "", "objective: the day it aims to land by, YYYY-MM-DD, or none; omit to keep")
	health := fs.String("health", "", "objective: a status update's health, on-track, at-risk or off-track (with -update)")
	update := fs.String("update", "", "objective: a status update's text, for people (with -health)")
	milestones := fs.String("milestones", "", "objective: its milestones as name=YYYY-MM-DD; name=YYYY-MM-DD (date optional), or none; omit to keep")
	acceptRewrite := fs.Bool("accept-rewrite", false, "verify: accept the done-when lines a holder removed or changed, having judged them against the spec as it stood before (the brief shows both)")
	where := fs.String("where", "", "export: only tasks whose fields have these values, field=value comma-separated (priority=high,cycle=12); none for unset")
	labelsFlag := fs.String("labels", "", "next, export: only tasks carrying every one of these labels, comma-separated")
	doingFlag := fs.String("doing", "", "renew: one line on what you are doing now, shown with its time; omit to keep the last one")
	scopeFlag := fs.String("scope", "", "claim, renew: semantic scopes the work will touch (a route, a table, a public function), comma-separated; another fleet's live lease naming one raises a tangle in both fleets' pulse")
	assignee := fs.String("assignee", "", "export: only tasks assigned or delegated to this person or agent; none for neither")
	mine := fs.Bool("mine", false, "next: only tasks delegated to you or assigned to you or your person")
	detail := fs.String("detail", "full", "export: summary (titles, status, dates, counts) or full")
	cacheFor := fs.Duration("cache", 0, "export: reuse this clone's output of the same export for up to this long, whatever is written meanwhile (for a view that polls)")
	reason := fs.String("reason", "", "release: why unfinished work goes back, one of "+kernel.StallReasonList())
	limited := fs.Bool("limited", false, "grant -agent -personal: only file, ask, answer and comment, for a key held off the person's machine such as the connector's")
	personalMode := fs.Bool("personal", false, "mcp: serve a person's own agent (read, set objectives, nothing else); grant: delegate -agent as personal")
	after := fs.Duration("after", 0, "sync: wait this long first, so writes in the meantime share one push")
	clone := fs.String("clone", os.Getenv("TAFEREEL_CLONE"), "workspace URL: use tafereel's own clone of it instead of -repo, made on first use ($TAFEREEL_CLONE); a token for HTTPS comes from $TAFEREEL_GITHUB_TOKEN")
	fs.BoolVar(&jsonOut, "json", false, "write verbs: print what was done, or every reason it was refused, as one tafereel.result/1 object")
	out := fs.String("out", "", "sample, init: the directory to write the workspace into (init: tafereel in your config directory)")
	local := fs.Bool("local", false, "read verbs: read this clone as it stands and never fetch in line; for pollers such as a status line, which leave fetching to the background sync")
	team := fs.String("team", "", "linear import, linear push: the Linear team key (ENG); default every team the key can read")
	full := fs.Bool("full", false, "linear import: read every issue, not only those updated since the last import")
	dryRun := fs.Bool("dry-run", false, "linear import, linear push: report what would be written; write nothing")
	finished := fs.String("finished", "reference", "linear import: issues already finished in Linear with no task yet: reference (import all; file and close the finished ones, a completed one as done-elsewhere), skip (import only open issues) or open (file finished ones as open work, a completed one waiting on a verifier)")
	delegate := fs.Bool("delegate", false, "linear push: with -for, delegate each issue that agent holds a lease on to it in Linear; never over someone else's; a release clears it and moves the issue back to unstarted while Linear still shows it in progress")
	handsOff := fs.String("hands-off", kernel.HandsOffLabel, "linear import, linear push: comma-separated labels that mark an issue people-only; it is left alone and counted (\"\" for none)")
	queueLabel := fs.String("queue-label", "", "linear import: queue only issues carrying this label too; losing it withdraws nothing (\"\" for any)")
	var routes, queueRoutes pairs
	fs.Var(&routes, "route", "linear import: <Linear user id>=<objective id>: file the issues that user created into that objective, ahead of their project's; repeatable")
	fs.Var(&queueRoutes, "queue-route", "linear import: <Linear user id>=<route name>: queue that user's issues only by their \"Route: <name> · priority <n>\" line, when it names this route; repeatable")
	queueStates := fs.String("queue", "Todo,In Progress", "linear import: comma-separated Linear state names whose issues are live work; each such task with a done-when is made ready at its Linear priority (\"\" queues none)")
	fromBackup := fs.String("backup", "", "linear import, members: read issues from this JSON-lines backup of Linear instead of the API; nothing is fetched and the cursor does not move")
	objAs := fs.String("objectives-as", "", "linear import: the person, or their personal agent, who signs objectives made from Linear projects")
	objKey := fs.String("objectives-key", "", "linear import: the key for -objectives-as")
	org := fs.String("org", "", "linear push: the urlKey of the Linear workspace to write to; a key of any other workspace is refused")
	var sections, sets, adds, removes, mentions multi
	fs.Var(&sections, "section", "file: name=text, repeatable; patch: one name=text")
	fs.Var(&sets, "set", "fields: name=value, repeatable; name= clears it (priority, assignee, delegate, cycle, project, milestone, parent, due, estimate)")
	fs.Var(&mentions, "mention", "comment: a person, member or agent id, or a directory entry, to mention, repeatable")
	fs.Var(&adds, "add", "fields: name=value to add to a list, repeatable (labels, related, blocks, blocked-by, links)")
	fs.Var(&removes, "remove", "fields: name=value to remove from a list, repeatable")
	indep := fs.String("independent-verify", "", "grant: on lets only a verifier that never held a task mark it Done; off lets the worker mark its own work Done; empty keeps the current setting")
	askTo := fs.String("to", "", "ask: who should answer; open: the person whose questions to show")
	loose := fs.Int("loose", 3, "open: at most this many open tasks after the questions")
	askCheck := fs.Int("check", 0, "ask: the done-when line number it calls a defective check; verify waits until it is answered")
	replyTo := fs.String("reply-to", "", "comment: the id of the comment on this task it answers")
	eventID := fs.String("event", "", "redact: the id of the event whose text to erase")
	answers := fs.String("answers", "", "answer: the question it closes, Q3 or the ask's id")
	takeOver := fs.Bool("take-over", false, "fields: move an assignee or delegate off someone else")
	verb = cmd
	fs.Usage = func() { verbHelp(fs.Output(), fs, cmd) }
	_ = fs.Parse(args)
	if explicit(fs, "repo") && !explicit(fs, "clone") {
		*clone = "" // a -repo on the command line beats a $TAFEREEL_CLONE from the environment
	}
	if err := workspaceConflict(explicit(fs, "repo"), explicit(fs, "clone")); err != nil {
		fail(err, 2)
	}
	if fs.NArg() > 0 {
		// Parsing stops at the first word that is not a flag, so every flag
		// after it would be silently dropped: refuse rather than run on less.
		hint := ""
		if kernel.ValidKey(fs.Arg(0)) {
			hint = "; to name a task, use -task " + fs.Arg(0)
		}
		fail(fmt.Errorf("unexpected argument %q: every argument is a flag%s", fs.Arg(0), hint), 2)
	}
	if *rootsPath == "" && os.Getenv("TAFEREEL_ROOTS") != "" {
		*rootsPath = "env:TAFEREEL_ROOTS" // the root keys themselves, for an install form that holds text
	}
	if cmd == "init" {
		// A working local workspace in one step (README "Set up").
		need(!explicit(fs, "clone"), "init makes a local workspace; for one on a git host, see README \"Make a workspace\"")
		person := *as
		if !explicit(fs, "as") {
			person = strings.ToLower(os.Getenv("USER"))
		}
		need(kernel.ValidPerson(person), fmt.Sprintf("init needs -as <you>: a person id of lowercase letters, digits and hyphens (got %q)", person))
		agent := *agentID
		if agent == "" {
			agent = "claude@" + person
		}
		need(kernel.ValidAgent(agent) && strings.HasSuffix(agent, "@"+person), "-agent must be <agent>@"+person)
		roles := []string{kernel.RolePlanner, kernel.RoleWorker}
		if *rolesFlag != "" {
			roles = strings.Split(*rolesFlag, ",")
		}
		dir := *out
		if dir == "" {
			cfg, err := os.UserConfigDir()
			check(err)
			dir = filepath.Join(cfg, "tafereel")
		}
		dir, err := filepath.Abs(dir)
		check(err)
		agentKey, err := initWorkspace(dir, person, agent, roles, time.Now())
		check(err)
		ws, roots := filepath.Join(dir, "tasks.git"), filepath.Join(dir, "roots")
		bin := "tafereel"
		if p := selfPath(); p != "" {
			bin = p
		}
		mcp := []string{bin, "mcp", "-repo", ws, "-as", agent, "-key", agentKey, "-roots", roots}
		for i := range mcp {
			mcp[i] = shellWord(mcp[i])
		}
		fmt.Printf("workspace %s, with one task ready (first-task)\n", ws)
		fmt.Printf("%s may plan and work (%s) and mark its own work Done; its key is %s\n", agent, strings.Join(roles, ","), agentKey)
		fmt.Printf("your key is %s: it grants roles and sets policy, and any agent running as your user can read it;\nbefore agents act for anyone else, move it to another machine or user\n\n", filepath.Join(dir, person+".key"))
		fmt.Printf("connect Claude Code:\n  claude mcp add tafereel -- %s\n", strings.Join(mcp, " "))
		fmt.Println("then ask it: take the next tafereel task and do it")
		return
	}
	r := kernel.OpenRepo(*repo)
	if *clone != "" {
		cache, err := os.UserCacheDir()
		check(err)
		r, err = kernel.OpenManaged(*clone, filepath.Join(cache, "tafereel", "clones"), os.Getenv("TAFEREEL_GITHUB_TOKEN"))
		check(err)
		if r.LastSync().At == 0 { // a clone made just now holds nothing until it has fetched once
			_, err := r.Sync()
			check(err)
		}
	} else if t := os.Getenv("TAFEREEL_GITHUB_TOKEN"); t != "" {
		r.Token = t
	}
	if kernel.ValidKey(*task) {
		if id := r.KeyTask(*task); id != "" {
			*task = id // a short name such as ACME-4131 names the task it was reserved for
		}
	}
	for _, b := range r.Rates.Bad {
		fmt.Fprintln(os.Stderr, "tafereel: ignoring git config "+b+": not a duration; using the default")
	}
	for _, c := range r.Rates.Clamped {
		fmt.Fprintln(os.Stderr, "tafereel: git config "+c+", the bound that keeps a clone gentle on the host")
	}
	if cmd == "sample" {
		// A small workspace to build a view against (docs/building-views.md).
		need(*out != "", "sample needs -out <dir>")
		check(writeSample(*out, time.Now()))
		fmt.Printf("sample workspace in %s; try:\n  tafereel export -repo %s -roots %s -detail summary\n",
			*out, filepath.Join(*out, "workspace.git"), filepath.Join(*out, "roots"))
		return
	}
	if cmd == "dump" {
		// The whole workspace as JSON lines, on stdout: the exit to any
		// other store, and a backup that keeps every signature.
		_, _, err := r.Dump(os.Stdout)
		check(err)
		return
	}
	if cmd == "restore" {
		objects, refs, err := r.Restore(os.Stdin)
		check(err)
		fmt.Printf("restored %d objects and %d refs\n", objects, refs)
		return
	}
	if cmd == "sync" {
		// What the hook and the write verbs start in the background, where
		// stderr goes nowhere; its outcome is recorded for the next reader.
		// Run by hand it says why it failed.
		if *after > 0 {
			time.Sleep(*after)
			clearFlushMark(r)
		}
		if _, err := r.Sync(); err != nil {
			fmt.Fprintln(os.Stderr, "tafereel: sync:", err)
			os.Exit(1)
		}
		return
	}
	// open is read at the start of a session, where a person waits: it never
	// fetches in line and leaves that to the background sync.
	if cmd != "keygen" && cmd != "mcp" && cmd != "open" && !*local {
		syncFirst(r)
	}

	switch cmd {
	case "keygen":
		need(*as != "" && *keyPath != "", "keygen needs -as and -key")
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		check(writeKey(*keyPath, priv))
		fmt.Printf("%s %s\n", *as, sshsig.AuthorizedKey(pub))
	case "file", "patch", "evidence", "handoff", "resolve", "fields", "ask", "answer", "comment":
		need(*task != "", cmd+" needs -task <id>")
		s := signer(*as, *keyPath)
		e := kernel.Event{V: 1, Kind: cmd, Task: *task, Objective: *objective, Text: *text, Base: *base, Winner: *winner, Ref: *ref}
		switch cmd {
		case "file":
			// -expires gives the task a TTL: it expires after that long
			// with no activity, which tafereel expire then closes.
			if *expiresFlag != "" {
				now := time.Now()
				exp, err := expiryOf(*expiresFlag, now)
				check(err)
				e.TTL = exp - now.Unix()
			}
			e.Sections = map[string]string{}
			for _, kv := range sections {
				k, v, ok := strings.Cut(kv, "=")
				need(ok, "-section wants name=text")
				e.Sections[k] = v
			}
		case "patch":
			need(len(sections) == 1, "patch takes exactly one -section name=text")
			k, v, ok := strings.Cut(sections[0], "=")
			need(ok, "-section wants name=text")
			e.Section, e.Text = k, v
		case "resolve":
			e.Section = *section
		case "ask":
			e.To, e.Check = *askTo, *askCheck
		case "answer":
			e.Answers = *answers
		case "comment":
			e.Mentions, e.ReplyTo = mentions, *replyTo
		case "fields":
			e.TakeOver = *takeOver
			for _, kv := range sets {
				k, v, ok := strings.Cut(kv, "=")
				need(ok, "-set wants name=value")
				if e.Set == nil {
					e.Set = map[string]string{}
				}
				e.Set[k] = v
			}
			e.Add, e.Remove = listArgs(adds, "-add"), listArgs(removes, "-remove")
		}
		g := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo)
		g.Adding, g.Shrink = *appendText, *shrink
		w, err := g.Append(s, e)
		check(err)
		if !jsonOut {
			for _, n := range w.Notes {
				fmt.Fprintln(os.Stderr, "tafereel: "+n)
			}
		}
		text := w.ID + "\n"
		if w.Key != "" {
			text = w.Key + " " + text
		}
		if cmd == "file" {
			text = "filed " + e.Task + ", event " + text
		}
		if w.Missed != "" {
			text += "\nmoved since your last read of " + e.Task + ":\n" + w.Missed
		}
		emit(text, result{Task: e.Task, Key: w.Key, ID: w.ID, Fence: w.Fence, Notes: w.Notes, Missed: w.Missed})
		startFlush(r)
	case "redact":
		need(*eventID != "", "redact needs -event <event-id>")
		s := signer(*as, *keyPath)
		w, err := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).Redact(s, *eventID, time.Now().Unix())
		check(err)
		emit("erased "+w.Erased+" (record "+w.ID+")\n"+
			"Other copies drop the text when they sync, but one inside a working checkout keeps it on disk until git collects garbage, and a host keeps it until it does: rotate a leaked secret anyway.\n", result{ID: w.ID})
		startFlush(r)
	case "derive":
		// One adapter tick: file and ready each open gap, close each derived
		// task whose gap is gone.
		s := signer(*as, *keyPath)
		var gaps []kernel.Gap
		var err error
		switch {
		case *gapsPath != "":
			need(*adapter != "", "derive -gaps needs -adapter <name> to scope what it may close")
			var b []byte
			if *gapsPath == "-" {
				b, err = io.ReadAll(os.Stdin)
			} else {
				b, err = os.ReadFile(*gapsPath)
			}
			check(err)
			gaps, err = derive.File(b)
		case *adapter == "check":
			need(*ghRepo != "" && *sha != "", "derive -adapter check needs -gh owner/repo and -sha")
			gaps, err = derive.Checks(derive.Exec, *ghRepo, *sha)
		case *adapter == "pr-stale":
			need(*ghRepo != "", "derive -adapter pr-stale needs -gh owner/repo")
			gaps, err = derive.StalePRs(derive.Exec, *ghRepo, time.Now(), time.Duration(*staleDays)*24*time.Hour)
		case *adapter == "branch-stranded":
			need(*ghRepo != "" && *codeRoot != "", "derive -adapter branch-stranded needs -gh owner/repo and -code <a checkout with origin fetched>")
			gaps, err = derive.StrandedBranches(derive.Exec, *codeRoot, *ghRepo, time.Now(), time.Duration(*staleDays)*24*time.Hour)
		default:
			need(false, "derive needs -adapter check|pr-stale|branch-stranded, or -adapter <name> -gaps FILE")
		}
		check(err)
		rep, err := r.Derive(s, *adapter, gaps, authFor(r, *keysPath, *rootsPath), 0)
		check(err)
		emit(fmt.Sprintf("filed %d, readied %d, closed %d\n", len(rep.Filed), len(rep.Readied), len(rep.Closed)),
			result{Filed: rep.Filed, Readied: rep.Readied, Closed: rep.Closed})
	case "linear import":
		// Read a Linear team into tafereel (internal/linear): read-only on Linear.
		s := signer(*as, *keyPath)
		var objSigner *kernel.Signer
		if *objAs != "" {
			o := signer(*objAs, *objKey)
			objSigner = &o
		}
		var c *linear.Client
		if *fromBackup == "" {
			key := os.Getenv("LINEAR_API_KEY")
			need(key != "", "linear import needs $LINEAR_API_KEY: a personal API key (read is enough), or \"Bearer <OAuth token>\"; or -backup <issues.jsonl>")
			c = &linear.Client{URL: endpoint("TAFEREEL_LINEAR_URL", ""), Key: key}
		}
		rep, err := linear.Import(context.Background(), c, gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo), s,
			linear.Options{Team: *team, Full: *full, DryRun: *dryRun, Finished: *finished, HandsOff: splitList(*handsOff), Queue: splitList(*queueStates), QueueLabel: *queueLabel, Routes: routes.strings(), QueueRoutes: queueRoutes.strings(), Objectives: objSigner, From: *fromBackup}, time.Now().Unix())
		if !*dryRun {
			startFlush(r)
		}
		check(err)
		emit(linearSummary(rep), result{Filed: rep.Filed, Closed: rep.Closed, Import: &rep})
	case "linear push":
		// Write agents' work back to the Linear issues it was imported from
		// (internal/linear/push.go): only what was done since the team's
		// first push, and never over a change made in Linear since.
		key := os.Getenv("LINEAR_API_KEY")
		need(key != "", "linear push needs $LINEAR_API_KEY: a personal API key that may write")
		need(*as != "", "linear push needs -as: the agent the import wrote as")
		st, _, err := kernel.NewReader(r, authFor(r, *keysPath, *rootsPath)).Read()
		check(err)
		now := time.Now().Unix()
		since, first, err := linear.PushStart(r, *team, now)
		check(err)
		var held []string
		var released map[string]int64
		if *delegate {
			held, err = linear.Held(r, authFor(r, *keysPath, *rootsPath), *forAgent, now)
			check(err)
			released, err = linear.Released(r, authFor(r, *keysPath, *rootsPath), *forAgent, since)
			check(err)
		}
		pushed, err := linear.LoadPushed(r)
		check(err)
		dir, err := r.ReadDirectory(authFor(r, *keysPath, *rootsPath))
		check(err)
		var members map[string]kernel.Member
		if pol, ok := authFor(r, *keysPath, *rootsPath).(*kernel.Policy); ok {
			members = pol.Doc.Members
		}
		rep, err := linear.Push(context.Background(), &linear.Client{URL: endpoint("TAFEREEL_LINEAR_URL", ""), Key: key}, st,
			linear.PushOptions{Team: *team, Org: *org, Importer: *as, HandsOff: splitList(*handsOff), DryRun: *dryRun, Since: since, For: *forAgent, Delegate: *delegate, Held: held, Released: released, Pushed: pushed, Directory: dir, Members: members})
		check(linear.SavePushed(r, rep.Pushed))
		if first && !*dryRun && rep.Org != "" && strings.EqualFold(rep.Org, *org) {
			check(linear.SavePushStart(r, *team, since))
		}
		check(err)
		emit(pushSummary(rep, first), result{Push: &rep})
	case "close":
		// Refinement: cancel a task that will not be done, with the reason.
		s := signer(*as, *keyPath)
		need(*task != "" && *text != "" && *outcome != "", "close needs -task, -outcome duplicate|wontdo|obsolete|done-elsewhere and -text <why>")
		check(r.Close(s, *task, *outcome, *text, authFor(r, *keysPath, *rootsPath), time.Now().Unix()))
		emit("", result{Task: *task})
	case "backlog":
		st, _, err := kernel.NewReader(r, authFor(r, *keysPath, *rootsPath)).Read()
		check(err)
		ready, _, err := r.Tips(kernel.ReadyPrefix)
		check(err)
		claimed, _, err := r.Tips(kernel.ClaimPrefix)
		check(err)
		set := func(tips map[string]string, prefix string) map[string]bool {
			m := map[string]bool{}
			for ref := range tips {
				m[strings.TrimPrefix(ref, prefix)] = true
			}
			return m
		}
		objs, err := r.Objectives(authFor(r, *keysPath, *rootsPath))
		check(err)
		fmt.Print(view.Stamp(view.Backlog(st, objs, set(ready, kernel.ReadyPrefix), set(claimed, kernel.ClaimPrefix), *objective, kernel.StatusesOf(authFor(r, *keysPath, *rootsPath)), time.Now().Unix(), view.BacklogMax).Text, st.Tip))
	case "open":
		need(*objective != "" && *askTo != "", "open needs -objective <id> and -to <person>")
		auth := authFor(r, *keysPath, *rootsPath)
		st, _, err := kernel.NewReader(r, auth).Read()
		check(err)
		fmt.Print(view.Open(st, *objective, *askTo, *loose, view.PersonAnswers(auth, *askTo), time.Now().Unix(), view.OpenMax).Text)
	case "search":
		need(*text != "", "search needs -text <words to look for>")
		st, _, err := kernel.NewReader(r, authFor(r, *keysPath, *rootsPath)).Read()
		check(err)
		fmt.Print(view.Stamp(view.Search(st, *text, view.SearchMax).Text, st.Tip))
	case "audit":
		// A reproducible draw of Done tasks the caller never verified or
		// held, to check again; one that fails is reopened (reopen).
		auth := authFor(r, *keysPath, *rootsPath)
		st, _, err := kernel.NewReader(r, auth).Read()
		check(err)
		fences, err := r.Fences(auth)
		check(err)
		if *since == "" {
			*since = "7d"
		}
		from, err := view.ParseSince(*since, time.Now())
		check(err)
		n, s := *limit, *seed
		if n == 0 {
			n = 3
		}
		if s == "" {
			s = *since
		}
		sample := view.AuditSample(st, fences, from, time.Now().Unix(), n, s, *as)
		emit(view.AuditText(st, sample, s), result{Sample: sample})
	case "reopen":
		// A Done task whose re-check failed: revoke Done with the reason,
		// charged to its verifier in stats; verify then wants evidence of
		// the fix. A closed task: take the close back, restoring the
		// status it had, charging nobody.
		need(*text != "", "reopen needs -text: why the re-check failed, or why a closed task is open again")
		w, err := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).Reopen(signer(*as, *keyPath), *task, *text, time.Now().Unix())
		check(err)
		emit(*task+": reopened; a planner readies it again for a worker\n", result{ID: w.ID, Task: *task})
	case "stats":
		// What the store records of the fleet's work since -since: the
		// numbers a team compares with the tracker it left.
		auth := authFor(r, *keysPath, *rootsPath)
		st, _, err := kernel.NewReader(r, auth).Read()
		check(err)
		fences, err := r.Fences(auth)
		check(err)
		from, err := view.ParseSince(*since, time.Now())
		check(err)
		s := view.StatsOf(st, fences, from, *agentID)
		now := time.Now().Unix()
		ready, err := r.ReadySpans(auth, now)
		check(err)
		s.Idle = view.IdleHours(st, fences, ready, from, now)
		if h, ok := s.Idle[*agentID]; *agentID != "" {
			s.Idle = nil
			if ok {
				s.Idle = map[string]float64{*agentID: h}
			}
		}
		dir, err := r.GitDir()
		check(err)
		s.Calls, err = view.CallsSince(dir, from, *agentID)
		check(err)
		emit(s.Text(), result{Stats: &s})
	case "drift":
		// A read-only report of where objectives, a Notion planning layer
		// and a Linear initiative disagree (internal/drift). It writes to no
		// system: only the digest file and one line on stdout.
		auth := authFor(r, *keysPath, *rootsPath)
		st, _, err := kernel.NewReader(r, auth).Read()
		check(err)
		objs, err := r.Objectives(auth)
		check(err)
		in := driftInputs(context.Background(), st, objs, *initiative, *notionWS, *notionDec, *notionSnap)
		found := drift.Compare(in)
		if *outPath != "" {
			title := "Drift: objectives, Notion and Linear (" + time.Now().Format("2006-01-02 15:04 MST") + ")"
			if !in.NotionAsOf.IsZero() {
				title += ", Notion rows as of " + in.NotionAsOf.Local().Format("2006-01-02 15:04 MST")
			}
			check(os.WriteFile(*outPath, []byte(drift.Markdown(title, found, drift.Skipped(in))), 0o644))
		}
		fmt.Println(drift.Summary(found, drift.Skipped(in)))
	case "export":
		// The workspace as JSON (docs/export.schema.json), for an agent
		// building a view for a person.
		var cache exportCache
		caching := *cacheFor > 0
		if caching {
			var err error
			if cache, err = openExportCache(r, args); err != nil {
				caching = false
			} else {
				out, ok := cache.get(*cacheFor, time.Now())
				if !ok {
					defer cache.lock()()
					out, ok = cache.get(*cacheFor, time.Now())
				}
				if ok {
					_, err := os.Stdout.Write(out)
					check(err)
					break
				}
			}
		}
		began := time.Now()
		auth := authFor(r, *keysPath, *rootsPath)
		rd := kernel.NewReader(r, auth)
		// A filter on unfinished work never shows a finished task, so the
		// snapshot's finished file need not be read.
		rd.OpenOnly = (*status == "open" || *status == "untriaged" || *status == "ready" || *status == "claimed") && *task == ""
		// It shows open tasks whole and only counts the rest, which is what
		// a Slim reader holds. That one starts from the last snapshot, however
		// old, and folds what moved since; any other folds every event again
		// once a single ref has moved.
		rd.Slim = rd.OpenOnly
		st, _, err := rd.Read()
		check(err)
		objs, err := r.Objectives(auth)
		check(err)
		leases, err := exportLeases(r, auth)
		check(err)
		from, err := view.ParseSince(*since, time.Now())
		check(err)
		f := view.Filter{Objective: *objective, Status: *status, Named: *statusName, Statuses: kernel.StatusesOf(auth), Now: time.Now().Unix(), Since: from, Limit: *limit, Detail: *detail,
			Labels: splitList(*labelsFlag), Assignee: *assignee, For: *forAgent}
		f.Where, err = view.ParseWhere(*where)
		check(err)
		need(*detail == view.Summary || *detail == view.Full, "export -detail is summary or full")
		if *task != "" {
			f.Tasks = strings.Split(*task, ",")
		}
		ex := view.ExportOf(st, objs, leases, f)
		ex.WaitingOnMain = kernel.WaitingOnMain(st, codeRootFor(*codeRoot, *repo))
		var lines bytes.Buffer
		check(ex.WriteLines(&lines))
		if caching {
			cache.put(lines.Bytes(), began)
		}
		_, err = os.Stdout.Write(lines.Bytes())
		check(err)
	case "expire":
		s := signer(*as, *keyPath)
		gone, err := r.Expire(s, authFor(r, *keysPath, *rootsPath), time.Now().Unix())
		check(err)
		for _, id := range gone {
			fmt.Println(id)
		}
	case "objective":
		// A person sets what the fleet works toward and what it may spend.
		need(*objective != "", "objective needs -objective <id>")
		person := signer(*as, *keyPath)
		auth := authFor(r, *keysPath, *rootsPath)
		objs, err := r.Objectives(auth)
		check(err)
		refs, err := editRefs(objs[*objective].Refs, *refsFlag)
		check(err)
		// A flag left out keeps what the objective has, so a one-field
		// change (-rank 1) never clears the rest.
		next := objs[*objective]
		next.V, next.Refs = 1, refs
		if explicit(fs, "title") {
			next.Title = *title
		}
		if explicit(fs, "text") {
			next.Intent = *text
		}
		if explicit(fs, "budget") {
			next.Budget = *budget
		}
		if explicit(fs, "rank") {
			next.Rank = *rank
		}
		if explicit(fs, "wip") {
			next.WIP = *wip
		}
		if explicit(fs, "open") {
			next.Open = *openFlag
		}
		switch *reposFlag {
		case "":
		case "none":
			next.Repos = nil
		default:
			next.Repos = splitList(*reposFlag)
		}
		switch *target {
		case "":
		case "none":
			next.Target = ""
		default:
			next.Target = *target
		}
		if *milestones != "" {
			next.Milestones, err = view.ParseMilestones(*milestones)
			check(err)
		}
		if explicit(fs, "health") || explicit(fs, "update") {
			next.Update = &kernel.Update{Health: *health, Text: *update}
		}
		id, err := r.WriteObjective(person, *objective, next, auth, 0)
		check(err)
		emit(id+"\n", result{ID: id})
	case "grant":
		person := signer(*as, *keyPath)
		roots := rootKeys(*rootsPath)
		doc := policyDoc(r, roots, person)
		if *personID != "" {
			doc.People[*personID] = pastedKey(*personID, *personKey) // the policy's check refuses a bad key
		}
		if *agentID != "" && *retire {
			d, ok := doc.Agents[*agentID]
			need(ok, *agentID+" is not in the policy")
			// What it signed before still counts: up to now by date, and up to
			// its lane tips by place, so a later commit backdated past now
			// does not.
			upto, err := r.LaneTips(*agentID)
			check(err)
			d.RetiredAt, d.RetiredUpto = time.Now().Unix(), upto
			doc.Agents[*agentID] = d
		} else if *agentID != "" {
			// A grant to an agent already in the policy changes only what its
			// flags name: its hashed aliases cannot be given again, so a
			// role change must not drop them.
			d, had := doc.Agents[*agentID]
			d.RetiredAt, d.RetiredUpto = 0, nil
			if !had || *agentKey != "" {
				d.Key = pastedKey(*agentID, *agentKey)
			}
			d.Personal = d.Personal || *personalMode
			d.Limited = d.Limited || *limited
			if a := splitList(*aliasesFlag); len(a) > 0 {
				d.Aliases = nil
				for _, n := range a {
					d.Aliases = append(d.Aliases, kernel.AliasOf(n))
				}
			}
			if *rolesFlag != "" {
				d.Roles = strings.Split(*rolesFlag, ",")
			}
			switch *onlyObjs {
			case "":
			case "all":
				d.Objectives = nil
			default:
				d.Objectives = splitList(*onlyObjs)
			}
			switch *maxPrio {
			case "":
			case "none":
				d.MaxPriority = nil
			default:
				n, err := strconv.Atoi(*maxPrio)
				need(err == nil && n >= 0 && n <= 4, "-max-priority is 0 to 4, or none")
				d.MaxPriority = &n
			}
			if *perDay >= 0 {
				d.ReadiesPerDay = *perDay
			}
			if *expiresFlag != "" {
				exp, err := expiryOf(*expiresFlag, time.Now())
				check(err)
				d.Expires = exp
			}
			doc.Agents[*agentID] = d
		}
		if *statusesFlag != "" {
			doc.Statuses = parseStatuses(*statusesFlag)
		}
		if *workflowFlag != "" {
			raw, err := os.ReadFile(*workflowFlag)
			check(err)
			doc.Statuses = nil
			check(json.Unmarshal(raw, &doc.Statuses))
		}
		switch *indep {
		case "on", "off":
			doc.IndependentVerify = *indep == "on"
		case "":
		default:
			need(false, "-independent-verify is on or off")
		}
		first := !r.HasPolicy()
		oid, err := r.WritePolicy(person, doc, roots, 0)
		check(err)
		if first {
			// The first grant makes the repository a workspace: give anyone
			// sent its link a way in, unless the branch is already there.
			if _, err := r.WriteReadme(person, view.WorkspaceReadme(r.RemoteURL(), rootsText(*rootsPath), version()), true, 0); err != nil {
				fmt.Fprintf(os.Stderr, "tafereel: README.md not written on main (%v); tafereel readme writes it\n", err)
			}
		}
		emit(oid+"\n", result{ID: oid})
	case "readme":
		// The pointer a workspace's main branch shows whoever opens it.
		person := signer(*as, *keyPath)
		need(*as != "" && !strings.Contains(*as, "@"), "readme is written by a person, not an agent")
		oid, err := r.WriteReadme(person, view.WorkspaceReadme(r.RemoteURL(), rootsText(*rootsPath), version()), false, 0)
		check(err)
		emit("README.md on main at "+oid+"\n", result{ID: oid})
	case "enroll":
		// One command, one secret: an agent on any host reaches the workspace.
		need(*agentID != "", "enroll needs -agent <agent>@<person>")
		roles := []string{"worker"}
		if *rolesFlag != "" {
			roles = strings.Split(*rolesFlag, ",")
		}
		exp := *expiresFlag
		if exp == "" {
			exp = "30d"
		}
		secret, err := enroll(r, signer(*as, *keyPath), *rootsPath, *clone, *agentID, roles, exp, time.Now())
		check(err)
		line := "TAFEREEL_SECRET=" + secret + "\n"
		if *outPath != "" {
			check(writeSecretFile(*outPath, line))
		} else {
			fmt.Print(line)
		}
		until, _ := expiryOf(exp, time.Now())
		fmt.Fprintf(os.Stderr, "tafereel: enrolled %s as %s until %s UTC; its secret holds a private key, so keep it in a secret store, and if it leaks, end it with grant -agent %s -retire.\n",
			*agentID, strings.Join(roles, ","), time.Unix(until, 0).UTC().Format("2006-01-02 15:04"), *agentID)
	case "invite":
		// Add members: people a task can be assigned to who sign nothing.
		person := signer(*as, *keyPath)
		roots := rootKeys(*rootsPath)
		var ins []invitee
		switch {
		case *membersFile != "":
			var err error
			ins, err = readMembersFile(*membersFile)
			check(err)
		case *memberID != "":
			// The GitHub account's id joins the aliases: the connector
			// admits a sign-in by it, never by the login's name.
			name, aliases := *memberName, splitList(*aliasesFlag)
			login := *memberID
			if *githubLogin != "" {
				login = *githubLogin
			}
			gname, gid, found, err := githubUser(login)
			switch {
			case err != nil:
				fmt.Fprintf(os.Stderr, "tafereel: GitHub could not be asked about %s (%v); invited without their account, so the connector will not admit them until invite runs again\n", login, err)
			case !found:
				fmt.Fprintf(os.Stderr, "tafereel: GitHub has no login %s; invited as a member the connector will not admit\n", login)
			default:
				aliases = append(aliases, kernel.GitHubAccount(gid))
				if name == "" {
					name = gname
				}
			}
			ins = []invitee{{ID: *memberID, Name: name, Aliases: aliases}}
		default:
			need(false, "invite needs -member <github login> (with -name, -aliases) or -members-file <file>")
		}
		doc := policyDoc(r, roots, person)
		addMembers(&doc, ins)
		oid, err := r.WritePolicy(person, doc, roots, 0)
		check(err)
		ids := make([]string, len(ins))
		for i, in := range ins {
			ids[i] = in.ID
		}
		emit(fmt.Sprintf("invited %d: %s\n", len(ids), strings.Join(ids, ", ")), result{ID: oid})
	case "directory sync":
		// Who a comment may mention, from where people already are.
		need(*githubOrg != "", "directory sync needs -github-org <org>")
		txt, oid, err := syncDirectory(r, signer(*as, *keyPath), authFor(r, *keysPath, *rootsPath), *githubOrg, *withLinear, time.Now().Unix())
		check(err)
		emit(txt, result{ID: oid})
	case "members":
		// Propose a members file from a Linear backup, for a person to review.
		need(*fromBackup != "" && *outPath != "", "members needs -backup <issues.jsonl> and -o <members file>")
		fh, err := os.OpenFile(*outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		check(err)
		n, err := proposeMembers(*fromBackup, fh)
		check(err)
		check(fh.Close())
		emit(fmt.Sprintf("proposed %d members in %s: review the ids, then tafereel invite -members-file %s\n", n, *outPath, *outPath), result{})
	case "status":
		need(*statusName != "", "status needs -status-name")
		w, err := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).SetStatus(signer(*as, *keyPath), *task, *statusName, *text, time.Now().Unix())
		check(err)
		emit(*task+": "+*statusName+"\n", result{ID: w.ID, Task: *task})
	case "verify":
		note, err := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).Verify(signer(*as, *keyPath), *task, time.Now().Unix(), *acceptRewrite)
		check(err)
		res, txt := result{Task: *task}, "done: "+*task+"\n"
		if note != "" {
			res.Notes, txt = append(res.Notes, note), txt+"note: "+note+"\n"
		}
		emit(txt, res)
	case "ready":
		check(gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).Ready(signer(*as, *keyPath), *task, *objective, *priority, time.Now().Unix()))
		emit(fmt.Sprintf("%s is ready at priority %d\n", *task, *priority), result{Task: *task})
	case "claim", "next", "renew":
		s, now := signer(*as, *keyPath), time.Now().Unix()
		var l kernel.Lease
		var err error
		switch cmd {
		case "claim":
			l, err = gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).Claim(s, *task, *ttl, now, splitList(*scopeFlag)...)
		case "next":
			l, err = gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).Next(s, kernel.Pick{Objective: *objective, Labels: splitList(*labelsFlag), Mine: *mine}, *ttl, now)
		case "renew":
			l, err = gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).RenewWith(s, *task, *ttl, now, *doingFlag, splitList(*scopeFlag))
		}
		check(err)
		if n := gate.VerifyNote(l, func(v string) string { return "tafereel " + v }); n != "" {
			if !jsonOut {
				fmt.Fprintln(os.Stderr, "tafereel: "+n)
			}
			emit(l.Task+" to verify\n", result{Task: l.Task, Notes: []string{n}})
			break
		}
		if n := gate.CutNote(*ttl); n != "" {
			fmt.Fprintln(os.Stderr, "tafereel: "+n)
		}
		if cmd != "renew" {
			if to, err := gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).Claimed(s, l, now); err != nil {
				fmt.Fprintln(os.Stderr, "tafereel: claimed, but its status did not move: "+err.Error())
			} else if to != "" && !jsonOut {
				fmt.Fprintln(os.Stderr, "tafereel: "+l.Task+" is now "+to)
			}
			if n := gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).ScopeNote(l, "tafereel renew -scope <a,b>"); n != "" {
				fmt.Fprintln(os.Stderr, "tafereel: "+n)
			}
			if n := gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).CheckNote(l, func(v string) string { return "tafereel " + v }); n != "" {
				fmt.Fprintln(os.Stderr, "tafereel: "+n)
			}
		}
		emit(fmt.Sprintf("%s epoch %d until %d\n", l.Task, l.Epoch, l.Expires), result{Task: l.Task, Epoch: l.Epoch, Expires: l.Expires})
	case "release":
		check(gateWith(r, *as, *keysPath, *rootsPath, *codeRoot, *repo, true).ReleaseWhy(signer(*as, *keyPath), *task, *text, *reason, time.Now().Unix()))
		emit("released "+*task+": back to ready\n", result{Task: *task})
	case "landed":
		// Move every task whose cited commits are all on main to Merged,
		// for work that merged after its evidence was recorded.
		moved, skipped, err := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).Landed(signer(*as, *keyPath))
		check(err)
		res := result{Moved: moved, Notes: skipped}
		txt := fmt.Sprintf("moved %d to Merged\n", len(moved))
		if len(skipped) > 0 {
			txt += "skipped: " + strings.Join(skipped, "; ") + "\n"
		}
		emit(txt, res)
	case "reap":
		check(r.Reap(signer(*as, *keyPath), *task, time.Now().Unix(), authFor(r, *keysPath, *rootsPath)))
	case "torn":
		// Tasks a half-applied push left on no queue, or with a head behind
		// their marker, each with the command that repairs it. Writes nothing.
		torn, err := r.Torn(authFor(r, *keysPath, *rootsPath))
		check(err)
		for _, t := range torn {
			fmt.Println(t)
		}
		if len(torn) == 0 {
			fmt.Println("no torn tasks: every task's head and marker agree")
		}
	case "pulse":
		// Two for-each-refs and two local file reads; leases are read only
		// when a claim moved since the last tangle check.
		need(*as != "", "pulse needs -as (or $TAFEREEL_AGENT)")
		now, tip, err := r.Tips("refs/tafereel/")
		check(err)
		st := store(r, *as)
		old, err := st.Tips()
		check(err)
		auth := authFor(r, *keysPath, *rootsPath)
		policy := ""
		if was := old[kernel.PolicyRef]; was != "" && was != now[kernel.PolicyRef] {
			policy = r.PolicyChange(auth, was)
		}
		out := view.Pulse(old, now, view.PulseMax, nil, policy)
		ts, err := st.TanglesSince(r, auth, *as, time.Now().Unix())
		check(err)
		if len(ts) > 0 {
			gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).ProbeTangles(ts)
		}
		tangles := view.Tangles(ts, kernel.Principal(*as))
		if len(ts) > 0 && *keyPath != "" {
			if err := gateFor(r, *as, *keysPath, *rootsPath, *codeRoot, *repo).NoteTangles(signer(*as, *keyPath), ts); err != nil {
				tangles += "tangle note not written: " + err.Error() + "\n"
			}
		}
		if out.Text != "" {
			// Only a lane that moved can address something new to the reader.
			auth := authFor(r, *keysPath, *rootsPath)
			state, _, err := kernel.NewReader(r, auth).Read()
			check(err)
			now := time.Now().Unix()
			ids, err := r.VerifyOffers(*as, state, auth, now)
			check(err)
			inbox, err := st.InboxFor(state, *as, view.PersonOf(auth, *as, now), now, view.VerifyItems(state, ids)...)
			check(err)
			tangles += inbox
		}
		if out.Text == "" && tangles == "" {
			return
		}
		fmt.Print(view.Stamp(out.Text+tangles, tip))
		if out.Text != "" {
			check(st.SaveTips(now))
		}
	case "brief", "diff", "log":
		need(*task != "", cmd+" needs -task")
		auth := authFor(r, *keysPath, *rootsPath)
		state, _, err := kernel.NewReader(r, auth).Read()
		check(err)
		t := state.Tasks[*task]
		need(t != nil, "no task "+*task)
		l, err := r.LeaseOf(*task, auth)
		check(err)
		if cmd == "log" {
			max := view.LogMax
			if *all {
				max = 0
			}
			need(view.ValidLogOrder(*order), fmt.Sprintf("-order %q: want one of %v", *order, view.LogOrders))
			fmt.Print(view.Stamp(view.Log(t, l, *order, *from, max).Text, state.Tip))
			return
		}
		need(*as != "", cmd+" needs -as (or $TAFEREEL_AGENT), to record what it showed")
		st := store(r, *as)
		var out view.Rendered
		if cmd == "brief" {
			out = view.Brief(t, l, view.BriefMax, kernel.StatusesOf(authFor(r, *keysPath, *rootsPath))...)
			out.Text += view.TangleThreads(t, func(id string) *kernel.Task { return state.Tasks[id] })
		} else {
			since, err := st.Cursor(*task)
			check(err)
			out = view.Diff(t, l, since, view.DiffMax)
		}
		fmt.Print(view.Stamp(out.Text, state.Tip))
		check(st.SaveCursor(*task, view.CursorOf(t, l)))
	case "mcp":
		if *personalMode {
			ensureKey(*as, *keyPath)
		}
		srv, err := mcpserver.New(mcpserver.Config{
			Repo: r, Signer: signer(*as, *keyPath), TTL: given(fs, "ttl", *ttl), Version: version(), CodeRoot: codeRootFor(*codeRoot, *repo), Personal: *personalMode,
			Binary: selfPath(),
			Auth:   func() (kernel.Auth, error) { return authOrErr(r, *keysPath, *rootsPath) },
			Log:    slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
		})
		check(err)
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			check(err)
		}
	case "fleet":
		// Who is coordinating what, for a person: widest agents first.
		st, _, err := kernel.NewReader(r, authFor(r, *keysPath, *rootsPath)).Read()
		check(err)
		fmt.Print(view.Stamp(view.Fleet(st, time.Now().Unix(), int64(*hours)*3600, view.FleetMax).Text, st.Tip))
	case "show":
		st, dropped, err := kernel.NewReader(r, authFor(r, *keysPath, *rootsPath)).Read()
		check(err)
		out := map[string]any{"hash": st.Hash(), "dropped": dropped, "orphans": st.Orphans}
		if *task != "" {
			out["task"] = st.Tasks[*task]
		} else {
			out["tasks"] = st.Tasks
		}
		if *forAgent != "" {
			out["your_contested"] = st.ContestsBy(*forAgent)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		check(enc.Encode(out))
	default:
		fmt.Fprintln(os.Stderr, "unknown command", cmd)
		os.Exit(2)
	}
}

// syncFirst brings this clone up to the shared store before a command reads
// or writes. Offline, the command still runs on this clone's view and says
// so; a write then fails at the push, since the remote is the store.
func syncFirst(r kernel.Repo) {
	// A sync within syncGap is fresh enough: commands run back to back share
	// one fetch, and transitions stay safe because they are conditioned on
	// the remote's own values.
	if !r.LocalOnly() && !r.SyncDue() && r.LastSync().Error == "" {
		return
	}
	only, err := r.Sync()
	if errors.Is(err, kernel.ErrRolledBack) || errors.Is(err, kernel.ErrForked) {
		fmt.Fprintf(os.Stderr, "tafereel: %v\n", err) // reached the remote; this clone kept its own values
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "tafereel: %v\ntafereel: showing this clone only; writes will fail until %s is reachable\n", err, r.Remote)
		return
	}
	if len(only) > 0 {
		fmt.Fprintf(os.Stderr, "tafereel: %d ref(s) exist only in this clone, written before it had a remote, and are not in the shared store (first: %s)\n", len(only), only[0])
	}
}

// gateFor is the agent's checked access: the same checks the MCP server
// runs, so how tafereel is reached never changes what is refused.
func gateFor(r kernel.Repo, as, keysPath, rootsPath, codeRoot, repo string) gate.Gate {
	return gateWith(r, as, keysPath, rootsPath, codeRoot, repo, false)
}

// gateWith is gateFor; openOnly lets its reads skip finished tasks, for
// verbs that only ever act on unfinished work (claim, next, release).
func gateWith(r kernel.Repo, as, keysPath, rootsPath, codeRoot, repo string, openOnly bool) gate.Gate {
	need(as != "", "this verb needs -as (or $TAFEREEL_AGENT): its checks need what the agent last read")
	au := authFor(r, keysPath, rootsPath)
	rd := kernel.NewReader(r, au)
	rd.OpenOnly = openOnly
	return gate.Gate{Repo: r, Auth: au, Store: store(r, as), CodeRoot: codeRootFor(codeRoot, repo),
		Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
}

func store(r kernel.Repo, agent string) view.Store {
	dir, err := r.GitDir()
	check(err)
	st, err := view.OpenStore(dir, agent)
	check(err)
	return st
}

// ensureKey makes a personal agent's key on first run, so a person never
// runs keygen: the agent's tafereel_whoami then says the one grant line its
// person needs to run.
func ensureKey(agent, path string) {
	need(agent != "" && path != "", "mcp -personal needs -as <agent>@<person> and -key <path>")
	if _, err := os.Lstat(path); err == nil {
		return
	}
	check(os.MkdirAll(filepath.Dir(path), 0o700))
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := writeKey(path, priv); err != nil && !errors.Is(err, fs.ErrExist) {
		check(err)
	}
}

// writeKey writes a new key file readable by its owner alone. It refuses a
// path that already exists, a symlink included, so it never replaces a key
// nor writes through a link someone else placed.
func writeKey(path string, priv ed25519.PrivateKey) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// writeSecretFile writes a secret readable by its owner alone, replacing
// the file at path but never following a symlink there.
func writeSecretFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.WriteString(text)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func signer(agent, path string) kernel.Signer {
	need(agent != "" && path != "", "writes need -as and -key")
	seed, err := keySeed(path)
	check(err)
	return kernel.Signer{Agent: agent, Key: ed25519.NewKeyFromSeed(seed)}
}

// authOrErr is authFor for a long-running server: a bad policy is an error
// for that call, not an exit.
func authOrErr(r kernel.Repo, keysPath, rootsPath string) (kernel.Auth, error) {
	if rootsPath == "" {
		return loadKeysErr(keysPath)
	}
	roots, err := loadKeysErr(rootsPath)
	if err != nil {
		return nil, err
	}
	var pubs []ed25519.PublicKey
	for _, k := range roots {
		pubs = append(pubs, k)
	}
	return r.LoadPolicy(pubs)
}

// buildVersion is set at release with
// -ldflags "-X main.buildVersion=$(git describe --tags --always --dirty)";
// the git tag is the only place a version number is written.
var buildVersion = ""

// version is the release tag baked in at build, else the module version
// go install recorded, else the commit a local build came from, else dev.
func version() string {
	if buildVersion != "" {
		return buildVersion
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	rev, dirty := "", ""
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if rev == "" {
		return "dev"
	}
	return rev + dirty
}

// authFor reads roles from the verified policy when roots are pinned, and
// otherwise trusts every key in the keys file with every role.
func authFor(r kernel.Repo, keysPath, rootsPath string) kernel.Auth {
	if rootsPath == "" {
		return loadKeys(keysPath)
	}
	pol, err := r.LoadPolicy(rootKeys(rootsPath))
	check(err)
	return pol
}

func rootKeys(path string) []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, k := range loadKeys(path) {
		out = append(out, k)
	}
	return out
}

func loadKeys(path string) kernel.Keys {
	k, err := loadKeysErr(path)
	check(err)
	return k
}

func loadKeysErr(path string) (kernel.Keys, error) {
	var raw []byte
	if name, ok := strings.CutPrefix(path, "env:"); ok {
		raw = []byte(os.Getenv(name))
	} else {
		var err error
		if raw, err = os.ReadFile(path); err != nil {
			return nil, err
		}
	}
	k := kernel.Keys{}
	for _, line := range strings.Split(string(raw), "\n") {
		agent, rest, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || strings.HasPrefix(agent, "#") {
			continue
		}
		pub, err := sshsig.ParseAuthorizedKey(rest)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, agent, err)
		}
		k[agent] = pub
	}
	return k, nil
}

// pastedKey takes a public key as grant receives it: the "ssh-ed25519
// AAAA..." part alone, or the whole line keygen printed for id, name first.
// A line naming anyone else is refused, so a key pasted into the wrong grant
// is caught before it is signed into the policy.
func pastedKey(id, line string) string {
	f := strings.Fields(line)
	if len(f) >= 3 && f[0] != "ssh-ed25519" && f[1] == "ssh-ed25519" {
		need(f[0] == id, fmt.Sprintf("the key line names %s, not %s: paste the key keygen printed for %s", f[0], id, id))
		return strings.Join(f[1:], " ")
	}
	return line
}

// rootsText is the pinned root keys file as written, for a README to show;
// a path of env:NAME reads that variable, as loadKeys does.
func rootsText(path string) string {
	if name, ok := strings.CutPrefix(path, "env:"); ok {
		return os.Getenv(name)
	}
	raw, err := os.ReadFile(path)
	check(err)
	return string(raw)
}

func need(ok bool, msg string) {
	if !ok {
		fail(errors.New(msg), 2)
	}
}

func check(err error) {
	if err != nil {
		fail(err, 1)
	}
}

// codeRootFor is the checkout a filing's scope paths are checked against: the
// -code flag, else the working tree of the repository tafereel writes to. A bare
// store has none, and the check reports that it did not run.
func codeRootFor(flag, repo string) string {
	if flag != "" {
		return flag
	}
	// A workspace with a working tree is its own checkout; a bare one (the
	// usual case) has none, so the checkout is the one the agent runs in.
	for _, dir := range []string{repo, "."} {
		if out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

// exportLeases is every ready and claimed marker, for the export to join.
func exportLeases(r kernel.Repo, auth kernel.Auth) ([]kernel.Lease, error) {
	var all []kernel.Lease
	for _, p := range []string{kernel.ReadyPrefix, kernel.ClaimPrefix} {
		ls, err := r.List(p, auth)
		if err != nil {
			return nil, err
		}
		all = append(all, ls...)
	}
	return all, nil
}

// listArgs groups repeated name=value flags by name.
func listArgs(kvs []string, flag string) map[string][]string {
	if len(kvs) == 0 {
		return nil
	}
	out := map[string][]string{}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		need(ok, flag+" wants name=value")
		out[k] = append(out[k], v)
	}
	return out
}

// parseStatuses reads -statuses: Name=stage pairs, a closed stage carrying
// its outcome as closed:<outcome>.
func parseStatuses(v string) []kernel.StatusDef {
	var out []kernel.StatusDef
	for _, kv := range strings.Split(v, ",") {
		name, stage, ok := strings.Cut(kv, "=")
		need(ok, "-statuses wants Name=stage pairs")
		stage, outcome, _ := strings.Cut(strings.TrimSpace(stage), ":")
		out = append(out, kernel.StatusDef{Name: strings.TrimSpace(name), Stage: stage, Outcome: outcome})
	}
	return out
}

// selfPath is this binary's path, or "" when the system cannot say.
func selfPath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

// expiryOf is when a delegation granted at now for s stops counting: s days
// (7d) or a duration (36h) after now, or the start of a date (UTC). One
// already past is refused, as it would grant nothing.
func expiryOf(s string, now time.Time) (int64, error) {
	exp, err := int64(0), error(nil)
	if d, perr := time.Parse("2006-01-02", s); perr == nil {
		exp = d.Unix()
	} else {
		var ago int64
		ago, err = view.ParseSince(s, now)
		exp = 2*now.Unix() - ago // as far after now as -since would go before it
	}
	if err != nil || exp <= now.Unix() {
		return 0, fmt.Errorf("expires %q: want days like 7d, a duration like 36h or a date like 2026-12-31, after now", s)
	}
	return exp, nil
}

// explicit reports that flag name was set on the command line.
func explicit(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// given is v when flag name was set on the command line and 0 when it was
// left at its default, so a default the CLI keeps for its own commands
// (300 s leases) never overrides the MCP server's own (15 minutes).
func given(fs *flag.FlagSet, name string, v int64) int64 {
	if !explicit(fs, name) {
		return 0
	}
	return v
}

// pairs is a repeatable key=value flag.
type pairs [][2]string

func (p *pairs) String() string { return fmt.Sprint(*p) }

func (p *pairs) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(val) == "" {
		return fmt.Errorf("want key=value, got %q", v)
	}
	*p = append(*p, [2]string{strings.TrimSpace(k), strings.TrimSpace(val)})
	return nil
}

func (p pairs) strings() map[string]string {
	m := map[string]string{}
	for _, kv := range p {
		m[kv[0]] = kv[1]
	}
	return m
}
