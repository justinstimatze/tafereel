package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/justinstimatze/tafereel/internal/linear"
)

// linearSummary is the import's report for a person reading a terminal.
func linearSummary(r linear.Report) string {
	var b strings.Builder
	verb := "wrote"
	if r.DryRun {
		verb = "would write (dry run, nothing written)"
	}
	fmt.Fprintf(&b, "read %d issues from Linear in %d requests; %s: %d objectives, %d filed, %d patched, %d evidence, %d given fields, %d given a status, %d retargeted, %d closed\n",
		r.Fetched, r.Requests, verb, len(r.Objectives), len(r.Filed), r.Patched, r.Evidence, r.Fields, r.Statuses, len(r.Retargeted), len(r.Closed))
	if len(r.Withdrawn) > 0 {
		fmt.Fprintf(&b, "withdrew %d queued tasks Linear moved out of live work\n", len(r.Withdrawn))
	}
	if len(r.Queued) > 0 {
		fmt.Fprintf(&b, "queued %d tasks Linear has as live work\n", len(r.Queued))
	}
	if r.HandsOff > 0 {
		fmt.Fprintf(&b, "left alone %d issues with a hands-off label\n", r.HandsOff)
	}
	if r.Skipped > 0 {
		fmt.Fprintf(&b, "left out %d issues already finished in Linear (-finished skip)\n", r.Skipped)
	}
	if len(r.Waiting) > 0 {
		fmt.Fprintf(&b, "projects waiting for an objective (rerun with -objectives-as <person or personal agent> -objectives-key <key>): %s\n", strings.Join(r.Waiting, ", "))
	}
	if len(r.Omitted) > 0 {
		var parts []string
		for k, n := range r.Omitted {
			parts = append(parts, fmt.Sprintf("%s %d", k, n))
		}
		sort.Strings(parts)
		fmt.Fprintf(&b, "not modelled, left in Linear: %s\n", strings.Join(parts, ", "))
	}
	if r.Cursor != "" && !r.DryRun {
		fmt.Fprintf(&b, "next import starts at %s\n", r.Cursor)
	}
	return b.String()
}

// splitList is a comma-separated flag's items, trimmed, empty ones dropped.
func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func pushSummary(r linear.PushReport, first bool) string {
	var b strings.Builder
	verb := "wrote"
	if r.DryRun {
		verb = "would write (dry run, nothing written)"
	}
	fmt.Fprintf(&b, "workspace %s: read %d issues in %d requests; %s: %d states, %d comments\n", r.Org, r.Fetched, r.Requests, verb, len(r.States), r.Comments)
	if len(r.Edited) > 0 {
		fmt.Fprintf(&b, "left %d issues in their state: changed in Linear since tafereel's move (%s)\n", len(r.Edited), strings.Join(r.Edited, ", "))
	}
	if len(r.NoState) > 0 {
		fmt.Fprintf(&b, "%d issues have a tafereel status the team has no state for (%s)\n", len(r.NoState), strings.Join(r.NoState, ", "))
	}
	if r.HandsOff > 0 {
		fmt.Fprintf(&b, "left alone %d issues with a hands-off label\n", r.HandsOff)
	}
	if len(r.Delegated) > 0 {
		fmt.Fprintf(&b, "delegated %d issues the agent holds to it (%s)\n", len(r.Delegated), strings.Join(r.Delegated, ", "))
	}
	if len(r.Created) > 0 {
		verb := "created"
		if r.DryRun {
			verb = "would create"
		}
		fmt.Fprintf(&b, "%s %d Linear issues for tasks agents filed (%s)\n", verb, len(r.Created), strings.Join(r.Created, ", "))
		if len(r.Unassigned) > 0 {
			fmt.Fprintf(&b, "%d of them have no assignee: no Linear user found for their person in the directory (%s)\n", len(r.Unassigned), strings.Join(r.Unassigned, ", "))
		}
	}
	if len(r.Assigned) > 0 {
		verb := "assigned"
		if r.DryRun {
			verb = "would assign"
		}
		fmt.Fprintf(&b, "%s %d issues to the person agents assigned them to (%s)\n", verb, len(r.Assigned), strings.Join(r.Assigned, ", "))
	}
	if len(r.NoUser) > 0 {
		fmt.Fprintf(&b, "left %d issues' assignee: no Linear user found for their assignee in the directory (%s)\n", len(r.NoUser), strings.Join(r.NoUser, ", "))
	}
	if len(r.Linked) > 0 {
		verb := "attached"
		if r.DryRun {
			verb = "would attach"
		}
		fmt.Fprintf(&b, "%s %d links agents gave their tasks (%s)\n", verb, len(r.Linked), strings.Join(r.Linked, ", "))
	}
	if len(r.Released) > 0 {
		verb := "moved"
		if r.DryRun {
			verb = "would move"
		}
		fmt.Fprintf(&b, "%s %d issues the agent released back to unstarted, delegate cleared (%s)\n", verb, len(r.Released), strings.Join(r.Released, ", "))
	}
	if len(r.Taken) > 0 {
		fmt.Fprintf(&b, "%d issues the agent holds are delegated in Linear to someone else, left alone (%s)\n", len(r.Taken), strings.Join(r.Taken, ", "))
	}
	if len(r.Sections) > 0 {
		fmt.Fprintf(&b, "%d section changes into descriptions, each patching only its own lines: %s\n", len(r.Sections), strings.Join(r.Sections, ", "))
	}
	if len(r.Unplaced) > 0 {
		fmt.Fprintf(&b, "%d section changes could not be placed without touching other lines, posted as comments instead (%s)\n", len(r.Unplaced), strings.Join(r.Unplaced, ", "))
	}
	if len(r.Waiting) > 0 {
		fmt.Fprintf(&b, "%d descriptions edited in Linear since the import read them, left for the next import first (%s)\n", len(r.Waiting), strings.Join(r.Waiting, ", "))
	}
	if first && !r.DryRun {
		b.WriteString("first push for this team: from now on, only what agents do after this moment is pushed\n")
	}
	return b.String()
}

// editRefs is an objective's refs after the -refs flag: each system=id pair
// sets that system's id, system= removes it, and a system the flag does not
// name keeps the id it had, so re-writing an objective never drops a link
// another tool joins on.
func editRefs(had map[string]string, flag string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range had {
		out[k] = v
	}
	for _, pair := range splitList(flag) {
		sys, id, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("-refs: %q is not system=id", pair)
		}
		if id == "" {
			delete(out, sys)
		} else {
			out[sys] = id
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
