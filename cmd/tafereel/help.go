package main

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

// commonFlags are the flags every verb takes: where the workspace is, who
// acts and how to check them, the code checkout, and the -json and -local
// switches. Help names them once, on its last lines, instead of under every
// verb.
var commonFlags = []string{"repo", "clone", "as", "key", "keys", "roots", "code", "json", "local"}

// serves reports whether a flag's usage names verb. Each "; " part of a
// usage may open with the comma-separated verbs it serves before ": ", and
// an entry may run on past the verb, as "grant -agent" or "enroll (30d)" do.
func serves(usage, verb string) bool {
	for _, part := range strings.Split(usage, "; ") {
		head, _, ok := strings.Cut(part, ": ")
		if !ok {
			continue
		}
		for _, term := range strings.Split(head, ", ") {
			if term = strings.TrimSpace(term); term == verb || strings.HasPrefix(term, verb+" ") {
				return true
			}
		}
	}
	return false
}

// usageFor is the part of a flag's usage written for verb: the "; " parts
// whose verb list names it, each with the parts after it that open with no
// verb list of their own. The list is dropped where it names the verb bare
// and kept where it qualifies it ("grant -agent: ...").
func usageFor(usage, verb string) string {
	var kept []string
	keep := true
	for _, part := range strings.Split(usage, "; ") {
		if head, rest, ok := strings.Cut(part, ": "); ok && slices.ContainsFunc(verbs, func(v string) bool { return serves(head+": ", v) }) {
			keep = serves(head+": ", verb)
			if slices.Contains(strings.Split(head, ", "), verb) { // a qualified entry such as "grant -agent" keeps its head
				part = rest
			}
		}
		if keep {
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, "; ")
}

// verbHelp is what tafereel <verb> -h prints: the flags that verb reads, in
// PrintDefaults' form, then one line for the flags every verb takes.
func verbHelp(w io.Writer, fs *flag.FlagSet, verb string) {
	fmt.Fprintf(w, "usage: tafereel %s [flags]\n", verb)
	own := flag.NewFlagSet(verb, flag.ContinueOnError)
	own.SetOutput(w)
	fs.VisitAll(func(f *flag.Flag) {
		if !slices.Contains(commonFlags, f.Name) && serves(f.Usage, verb) {
			own.Var(f.Value, f.Name, usageFor(f.Usage, verb))
			own.Lookup(f.Name).DefValue = f.DefValue
		}
	})
	own.PrintDefaults()
	fmt.Fprintln(w, "every verb also takes -repo <path> or -clone <url>, -as <id>, -key <file>, -roots <file> (or -keys <file>),")
	fmt.Fprintln(w, "-code <checkout> where cited commits are checked, -json for a write's result as JSON, and -local to read without fetching")
}
