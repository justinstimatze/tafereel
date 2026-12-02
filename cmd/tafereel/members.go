package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/linear"
	"github.com/justinstimatze/tafereel/internal/sshsig"
)

// policyDoc is the workspace's current policy, or a new one with person in
// it, for a person about to sign a change.
func policyDoc(r kernel.Repo, roots []ed25519.PublicKey, person kernel.Signer) kernel.PolicyDoc {
	doc := kernel.PolicyDoc{V: 1, People: map[string]string{}, Agents: map[string]kernel.Delegation{}}
	if pol, err := r.LoadPolicy(roots); err == nil {
		doc = pol.Doc
	}
	if _, ok := doc.People[person.Agent]; !ok {
		doc.People[person.Agent] = sshsig.AuthorizedKey(person.Key.Public().(ed25519.PublicKey))
	}
	return doc
}

// invitee is one member to add: an id, a display name, and the names other
// trackers know them by, in the clear until hashed into the policy.
type invitee struct {
	ID, Name string
	Aliases  []string
}

// readMembersFile reads lines of `<id> <email or -> <display name...>`;
// # starts a comment.
func readMembersFile(path string) ([]invitee, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []invitee
	for n, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 2 {
			return nil, fmt.Errorf("%s:%d: want <id> <email or -> <display name>", path, n+1)
		}
		in := invitee{ID: f[0], Name: strings.Join(f[2:], " ")}
		if f[1] != "-" {
			in.Aliases = []string{f[1]}
		}
		out = append(out, in)
	}
	return out, nil
}

// addMembers puts each invitee in doc's members, keeping what a member
// already has: a given name replaces the old one, aliases are added.
func addMembers(doc *kernel.PolicyDoc, ins []invitee) {
	if doc.Members == nil {
		doc.Members = map[string]kernel.Member{}
	}
	for _, in := range ins {
		m := doc.Members[in.ID]
		if in.Name != "" {
			m.Name = in.Name
		}
		for _, a := range in.Aliases {
			if h := kernel.AliasOf(a); !slices.Contains(m.Aliases, h) {
				m.Aliases = append(m.Aliases, h)
			}
		}
		sort.Strings(m.Aliases)
		doc.Members[in.ID] = m
	}
}

// githubUser is a GitHub login's account: its numeric id, which the
// connector admits a sign-in by, and its public display name ("" when it
// has none). found is false when GitHub has no such login; err is set when
// GitHub cannot be reached. It is the one network call inviting makes, and
// nothing on a hot path calls it.
func githubUser(login string) (name string, id int64, found bool, err error) {
	api := endpoint("TAFEREEL_GITHUB_API", "https://api.github.com")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", api+"/users/"+url.PathEscape(login), nil)
	if err != nil {
		return "", 0, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if t := os.Getenv("TAFEREEL_GITHUB_TOKEN"); t != "" && strings.HasPrefix(api, "https://api.github.com") {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", 0, false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
	case 404:
		return "", 0, false, nil
	default:
		return "", 0, false, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var u struct {
		Name string `json:"name"`
		ID   int64  `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return "", 0, false, err
	}
	if u.ID <= 0 {
		return "", 0, false, errors.New("GitHub gave no account id")
	}
	return strings.TrimSpace(u.Name), u.ID, true, nil
}

var notID = regexp.MustCompile(`[^a-z0-9-]+`)

// proposeID is a member id guessed from an email: its local part,
// lowercased, other characters as -. A reviewer replaces it with the
// person's GitHub login where it differs.
func proposeID(email string) string {
	local, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	id := strings.Trim(notID.ReplaceAllString(local, "-"), "-")
	if len(id) > 32 {
		id = strings.Trim(id[:32], "-")
	}
	return id
}

// proposeMembers writes a members file for every assignee in a Linear
// backup, most-assigned first: id guessed from the email, then the email,
// then the name Linear shows. Ids that clash get a number.
func proposeMembers(backup string, w io.Writer) (int, error) {
	issues, err := linear.ReadBackup(backup)
	if err != nil {
		return 0, err
	}
	type who struct {
		email, name string
		n           int
	}
	by := map[string]*who{}
	for _, is := range issues {
		a := is.Assignee
		if a == nil || strings.TrimSpace(a.Email) == "" {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(a.Email))
		if by[k] == nil {
			by[k] = &who{email: k, name: strings.TrimSpace(a.Name)}
		}
		by[k].n++
	}
	list := make([]*who, 0, len(by))
	for _, v := range by {
		list = append(list, v)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].email < list[j].email
	})
	bw := bufio.NewWriter(w)
	fmt.Fprintln(bw, "# <id> <email> <display name>: one member per line. Change each id to the")
	fmt.Fprintln(bw, "# person's GitHub login (lowercase) and delete anyone not to be added, then")
	fmt.Fprintln(bw, "# run tafereel invite -members-file <this file>. Emails are hashed into the")
	fmt.Fprintln(bw, "# policy; this file is not, so keep it out of any repo.")
	used := map[string]bool{}
	for _, v := range list {
		id := proposeID(v.email)
		if id == "" {
			id = "member"
		}
		base := id
		for i := 2; used[id]; i++ {
			id = fmt.Sprintf("%s-%d", base, i)
		}
		used[id] = true
		fmt.Fprintf(bw, "%s %s %s  # %d issues\n", id, v.email, v.name, v.n)
	}
	return len(list), bw.Flush()
}
