package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/linear"
)

// DirectoryRefresh is how old the directory may grow before a sync writes
// it again with nothing changed, so its age, which a refused mention names,
// says when it was last checked to within a day.
const DirectoryRefresh = 24 * 3600

// ghUser is a GitHub org member as the directory sync reads them.
type ghUser struct {
	Login, Name, Email string
}

// githubOrgMembers lists every member of org the token may see, each with
// their profile's name and public email, through GitHub's GraphQL API: one
// call per 100 members, so a sync never fans out a call per person. It
// needs $TAFEREEL_GITHUB_TOKEN (read:org). GitHub refuses the whole query
// for the email field unless the token also has user:email or read:user,
// so on that refusal it asks again without emails, and members are then
// matched to Linear by display name and name alone. Any other failure is an
// error, so a sync never writes a directory from half a list.
func githubOrgMembers(ctx context.Context, org string) ([]ghUser, error) {
	token := os.Getenv("TAFEREEL_GITHUB_TOKEN")
	if token == "" {
		return nil, fmt.Errorf("directory sync needs $TAFEREEL_GITHUB_TOKEN, a GitHub token with read:org")
	}
	url := endpoint("TAFEREEL_GITHUB_GRAPHQL", "https://api.github.com/graphql")
	query := func(email bool) string {
		fields := "login name"
		if email {
			fields += " email"
		}
		return `query($org: String!, $after: String) {
  organization(login: $org) {
    membersWithRole(first: 100, after: $after) {
      nodes { ` + fields + ` }
      pageInfo { hasNextPage endCursor }
    }
  }
}`
	}
	withEmail := true
	var out []ghUser
	after := ""
	for page := 0; ; page++ {
		if page == 100 {
			return nil, fmt.Errorf("GitHub org %s: more than 100 pages of members", org)
		}
		vars := map[string]any{"org": org}
		if after != "" {
			vars["after"] = after
		}
		body, _ := json.Marshal(map[string]any{"query": query(withEmail), "variables": vars})
		req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader(string(body)))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		var env struct {
			Data struct {
				Organization *struct {
					MembersWithRole struct {
						Nodes []struct {
							Login string  `json:"login"`
							Name  *string `json:"name"`
							Email string  `json:"email"`
						} `json:"nodes"`
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
					} `json:"membersWithRole"`
				} `json:"organization"`
			} `json:"data"`
			Errors []struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"errors"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&env)
		resp.Body.Close()
		switch {
		case resp.StatusCode != 200:
			return nil, fmt.Errorf("GitHub GraphQL: HTTP %d", resp.StatusCode)
		case err != nil:
			return nil, fmt.Errorf("GitHub GraphQL: %w", err)
		case len(env.Errors) > 0 && withEmail && env.Errors[0].Type == "INSUFFICIENT_SCOPES" && strings.Contains(env.Errors[0].Message, "'email'"):
			withEmail, page = false, page-1
			continue
		case len(env.Errors) > 0:
			return nil, fmt.Errorf("GitHub GraphQL: %s", env.Errors[0].Message)
		case env.Data.Organization == nil:
			return nil, fmt.Errorf("GitHub org %s not found, or not visible to this token", org)
		}
		m := env.Data.Organization.MembersWithRole
		for _, n := range m.Nodes {
			u := ghUser{Login: n.Login, Email: strings.TrimSpace(n.Email)}
			if n.Name != nil {
				u.Name = strings.TrimSpace(*n.Name)
			}
			out = append(out, u)
		}
		if !m.PageInfo.HasNextPage {
			return out, nil
		}
		if m.PageInfo.EndCursor == "" || m.PageInfo.EndCursor == after {
			return nil, fmt.Errorf("GitHub org %s: the member pages do not advance", org)
		}
		after = m.PageInfo.EndCursor
	}
}

// buildDirectory joins GitHub org members and Linear users into directory
// entries. A member's id is their login, lowercased; their Linear user is
// the active one with the same email, else the one display name equal to
// the login, else the one with the same name, each Linear user taken once.
// An active Linear user no member matched gets the id linear-<display name>.
// Emails go in only as aliases (kernel.AliasOf).
func buildDirectory(gh []ghUser, lin []linear.User) []kernel.DirectoryEntry {
	fold := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	taken := map[string]bool{}
	var active []linear.User
	for _, u := range lin {
		if u.Active {
			active = append(active, u)
		}
	}
	// one is the single untaken active user key picks out, if exactly one.
	one := func(key func(linear.User) string, want string) (linear.User, bool) {
		var hit []linear.User
		for _, u := range active {
			if want != "" && !taken[u.ID] && fold(key(u)) == want {
				hit = append(hit, u)
			}
		}
		if len(hit) != 1 {
			return linear.User{}, false
		}
		return hit[0], true
	}
	var out []kernel.DirectoryEntry
	ids := map[string]bool{}
	link := func(e *kernel.DirectoryEntry, u linear.User) {
		taken[u.ID] = true
		e.LinearID, e.LinearName = clip(u.ID), clip(u.DisplayName)
		if e.Name == "" {
			e.Name = personName(u)
		}
	}
	var emails []string // each member's email, beside out
	for _, g := range gh {
		e := kernel.DirectoryEntry{ID: fold(g.Login), Name: clip(g.Name)}
		if e.ID == "" || ids[e.ID] {
			continue
		}
		u, ok := one(func(u linear.User) string { return u.Email }, fold(g.Email))
		if !ok {
			u, ok = one(func(u linear.User) string { return u.DisplayName }, e.ID)
		}
		if !ok {
			u, ok = one(func(u linear.User) string { return u.Name }, fold(g.Name))
		}
		if ok {
			link(&e, u)
		}
		ids[e.ID] = true
		out, emails = append(out, e), append(emails, g.Email)
	}
	// Then, for members still unmatched, a looser key: the login without
	// trailing digits, or the first word of the GitHub name, against the
	// display name or the first word of the Linear name. Only a pair that
	// picks each other alone is linked, so a common first name links no one.
	loose := map[int][]int{} // Linear user index -> unmatched members whose key hits only it
	for i := range out {
		if out[i].LinearID != "" {
			continue
		}
		keys := []string{strings.TrimRight(out[i].ID, "0123456789"), firstWord(out[i].Name)}
		keys = slices.DeleteFunc(keys, func(k string) bool { return k == "" })
		var hits []int
		for k, u := range active {
			if !taken[u.ID] && (slices.Contains(keys, fold(u.DisplayName)) || slices.Contains(keys, firstWord(u.Name))) {
				hits = append(hits, k)
			}
		}
		if len(hits) == 1 {
			loose[hits[0]] = append(loose[hits[0]], i)
		}
	}
	for k, ms := range loose {
		if len(ms) == 1 {
			link(&out[ms[0]], active[k])
		}
	}
	for i := range out {
		var le string
		if u, ok := byID(active, out[i].LinearID); ok {
			le = u.Email
		}
		out[i].Aliases = aliases(emails[i], le)
	}
	for _, u := range active {
		if taken[u.ID] {
			continue
		}
		base := "linear-" + strings.Trim(notID.ReplaceAllString(fold(u.DisplayName), "-"), "-")
		if base == "linear-" {
			continue
		}
		id := base[:min(len(base), 32)]
		for n := 2; ids[id]; n++ {
			suffix := fmt.Sprintf("-%d", n)
			id = strings.TrimRight(base[:min(len(base), 32-len(suffix))], "-") + suffix
		}
		ids[id] = true
		out = append(out, kernel.DirectoryEntry{ID: id, Name: personName(u), LinearID: clip(u.ID), LinearName: clip(u.DisplayName), Aliases: aliases(u.Email)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// firstWord is the first word of a name, case folded; "" for a one-word
// name, which the exact tiers already tried.
func firstWord(name string) string {
	f := strings.Fields(strings.ToLower(name))
	if len(f) < 2 {
		return ""
	}
	return f[0]
}

// emailLike matches a name that is an email address, which Linear shows as
// the name of a user who never set one; it never goes in the clear.
var emailLike = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// personName is a Linear user's name for the directory: the display name
// when the name is an email address.
func personName(u linear.User) string {
	if emailLike.MatchString(strings.TrimSpace(u.Name)) {
		return clip(u.DisplayName)
	}
	return clip(u.Name)
}

func byID(us []linear.User, id string) (linear.User, bool) {
	for _, u := range us {
		if id != "" && u.ID == id {
			return u, true
		}
	}
	return linear.User{}, false
}

// aliases are the hashed, distinct, non-empty names given, sorted.
func aliases(names ...string) []string {
	var out []string
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			continue
		}
		if a := kernel.AliasOf(n); !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	sort.Strings(out)
	return out
}

// clip is s on one line, cut to the directory's 64 bytes on a rune
// boundary.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for len(s) > 64 {
		r := []rune(s)
		s = string(r[:len(r)-1])
	}
	return strings.TrimSpace(s)
}

// syncDirectory reads the org's members (and Linear's users when
// withLinear) and writes a directory version when the entries changed or
// the last version is older than DirectoryRefresh; it says what it did.
func syncDirectory(r kernel.Repo, s kernel.Signer, auth kernel.Auth, org string, withLinear bool, now int64) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	gh, err := githubOrgMembers(ctx, org)
	if err != nil {
		return "", "", err
	}
	if len(gh) == 0 {
		return "", "", fmt.Errorf("GitHub org %s lists no members this token may see; refusing to write an empty directory", org)
	}
	var lin []linear.User
	if withLinear {
		key := os.Getenv("LINEAR_API_KEY")
		if key == "" {
			return "", "", fmt.Errorf("directory sync -linear needs $LINEAR_API_KEY: a key that reads the workspace's users")
		}
		if lin, err = (&linear.Client{URL: endpoint("TAFEREEL_LINEAR_URL", ""), Key: key}).Users(ctx); err != nil {
			return "", "", err
		}
	}
	entries := buildDirectory(gh, lin)
	cur, err := r.ReadDirectory(auth)
	if err != nil {
		return "", "", err
	}
	matched := 0
	for _, e := range entries {
		if e.LinearID != "" && !strings.HasPrefix(e.ID, "linear-") {
			matched++
		}
	}
	summary := fmt.Sprintf("%d entries: %d from GitHub org %s, %d of them matched in Linear, %d only in Linear",
		len(entries), len(gh), org, matched, len(entries)-len(gh))
	if cur != nil && slices.EqualFunc(cur.Entries, entries, sameEntry) && now-cur.SyncedAt < DirectoryRefresh {
		return "directory unchanged, " + summary + "\n", "", nil
	}
	oid, err := r.WriteDirectory(s, kernel.Directory{SyncedAt: now, Entries: entries}, auth, now)
	if err != nil {
		return "", "", err
	}
	return "directory written, " + summary + "\n", oid, nil
}

func sameEntry(a, b kernel.DirectoryEntry) bool {
	return a.ID == b.ID && a.Name == b.Name && a.LinearID == b.LinearID && a.LinearName == b.LinearName && slices.Equal(a.Aliases, b.Aliases)
}
