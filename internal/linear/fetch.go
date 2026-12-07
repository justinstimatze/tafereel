package linear

import (
	"context"
	"errors"
	"sort"
	"time"
)

// Issue is what an import reads of one Linear issue.
type Issue struct {
	ID          string `json:"id"`
	Identifier  string `json:"identifier"`
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	UpdatedAt   string `json:"updatedAt"`
	CreatedAt   string `json:"createdAt"`
	CompletedAt string `json:"completedAt"`
	State       State  `json:"state"`
	// StateHistory's one node is the span of the current state: when the
	// issue entered it (push compares with this, not updatedAt, which any
	// comment moves).
	StateHistory struct {
		Nodes []struct {
			StartedAt string `json:"startedAt"`
		} `json:"nodes"`
	} `json:"stateHistory"`
	Team    Team     `json:"team"`
	Project *Project `json:"project"`
	// Creator is the Linear user who filed the issue, which Linear sets and
	// no one edits afterwards; nil when Linear does not say.
	Creator *Ref `json:"creator"`
	// Attachments are the links on the issue; push leaves one alone that
	// is already there.
	Attachments struct {
		Nodes []struct {
			URL string `json:"url"`
		} `json:"nodes"`
	} `json:"attachments"`

	// Become task fields (fill.go); parent, delegate, cycle and priority
	// are also written into the source section as text.
	Assignee  *Ref     `json:"assignee"`
	Delegate  *Ref     `json:"delegate"`
	Cycle     *Ref     `json:"cycle"`
	Parent    *Ref     `json:"parent"`
	Estimate  *float64 `json:"estimate"`
	Priority  float64  `json:"priority"`
	DueDate   string   `json:"dueDate"`
	Milestone *Ref     `json:"projectMilestone"`
	Relations struct {
		Nodes []Relation `json:"nodes"`
	} `json:"relations"`
	Labels struct {
		Nodes []Ref `json:"nodes"`
	} `json:"labels"`

	CommentPage page[Comment] `json:"comments"`
	Comments    []Comment     `json:"-"` // every comment, oldest first
}

// State is an issue's workflow state; Type is triage, backlog, unstarted,
// started, completed, canceled or duplicate.
type State struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type Team struct {
	Key string `json:"key"`
}

type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	TargetDate  string `json:"targetDate"`
	Milestones  struct {
		Nodes []struct {
			Name       string `json:"name"`
			TargetDate string `json:"targetDate"`
		} `json:"nodes"`
	} `json:"projectMilestones"`
}

type Comment struct {
	ID        string `json:"id"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	URL       string `json:"url"`
	User      *struct {
		Name string `json:"name"`
	} `json:"user"`
}

// Relation is one of an issue's relations to another: Type is related,
// blocks or duplicate, read from this issue's side.
type Relation struct {
	Type         string `json:"type"`
	RelatedIssue *Ref   `json:"relatedIssue"`
}

type Ref struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`       // a label's, an assignee's or a delegate's
	Email      string `json:"email,omitempty"`      // an assignee's
	Identifier string `json:"identifier,omitempty"` // a parent issue's, such as ENG-12
	Number     int    `json:"number,omitempty"`     // a cycle's
}

type page[T any] struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []T `json:"nodes"`
}

// IssuePage is how many issues one call asks for. With 50 comments and 10
// labels each, a page of 25 costs about 3,700 complexity points, well under
// the 10,000 one query may spend.
var IssuePage = 25

const commentFields = `pageInfo { hasNextPage endCursor } nodes { id body createdAt url user { name } }`

const issuesQuery = `query TafereelIssues($first: Int!, $after: String, $filter: IssueFilter) {
  issues(first: $first, after: $after, filter: $filter, orderBy: updatedAt) {
    pageInfo { hasNextPage endCursor }
    nodes {
      id identifier title description url updatedAt createdAt completedAt
      state { type name } stateHistory(last: 1) { nodes { startedAt } } team { key } project { id name description targetDate projectMilestones(first: 25) { nodes { name targetDate } } } projectMilestone { name }
      creator { id name } assignee { id name email } delegate { id name } cycle { id number } parent { id identifier } estimate priority dueDate
      relations(first: 50) { nodes { type relatedIssue { identifier } } }
      labels(first: 10) { nodes { id name } }
      attachments(first: 25) { nodes { url } }
      comments(first: 50) { ` + commentFields + ` }
    }
  }
}`

const commentsQuery = `query TafereelComments($id: String!, $after: String) {
  issue(id: $id) { comments(first: 50, after: $after) { ` + commentFields + ` } }
}`

// maxPages stops a server that keeps saying there is another page.
const maxPages = 10000

// ErrPageLoop is a server that answered the same cursor twice.
var ErrPageLoop = errors.New("linear: the page cursor did not advance")

// catchUpPasses bounds the re-reads after a scan; skew is how far each
// re-read reaches back past the moment the scan before it started, for the
// gap between this clock and Linear's.
const (
	catchUpPasses = 5
	skew          = time.Minute
)

// Issues fetches every issue of team (every team when ""), updated at or
// after since (RFC 3339; everything when ""), with every comment, sorted by
// id. It returns all of them or an error: a page it could not fetch fails
// the whole call.
//
// Linear pages newest first, so an issue edited while a scan runs jumps to
// a page already read and is missed. Each scan is followed by a re-read of
// what changed since it started, until one brings nothing new or
// catchUpPasses run out; c.Through is then the start of the last re-read,
// and nothing updated after it is sure to be in.
func (c *Client) Issues(ctx context.Context, team, since string) ([]Issue, error) {
	byID := map[string]Issue{}
	from := since
	for pass := 0; pass <= catchUpPasses; pass++ {
		started := time.Now().Add(-skew).UTC().Format(time.RFC3339Nano)
		got, err := c.scan(ctx, team, from)
		if err != nil {
			return nil, err
		}
		fresh := false
		for _, is := range got {
			if old, ok := byID[is.ID]; !ok || parse(is.UpdatedAt).After(parse(old.UpdatedAt)) {
				byID[is.ID], fresh = is, true
			}
		}
		c.Through = started
		if pass > 0 && !fresh {
			break
		}
		from = started
	}
	out := make([]Issue, 0, len(byID))
	for _, is := range byID {
		out = append(out, is)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// IssuesByID fetches the issues of team (every team when "") among ids,
// with every comment, IssuePage ids to a request.
func (c *Client) IssuesByID(ctx context.Context, team string, ids []string) ([]Issue, error) {
	var out []Issue
	for len(ids) > 0 {
		n := min(IssuePage, len(ids))
		f := teamFilter(team)
		f["id"] = map[string]any{"in": ids[:n]}
		got, err := c.scanFilter(ctx, f)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
		ids = ids[n:]
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func teamFilter(team string) map[string]any {
	f := map[string]any{}
	if team != "" {
		f["team"] = map[string]any{"key": map[string]any{"eq": team}}
	}
	return f
}

// scan reads every page of one query.
func (c *Client) scan(ctx context.Context, team, since string) ([]Issue, error) {
	filter := teamFilter(team)
	if since != "" {
		filter["updatedAt"] = map[string]any{"gte": since}
	}
	return c.scanFilter(ctx, filter)
}

// scanFilter reads every page of the issues matching filter.
func (c *Client) scanFilter(ctx context.Context, filter map[string]any) ([]Issue, error) {
	var out []Issue
	after := ""
	for n := 0; ; n++ {
		if n == maxPages {
			return nil, ErrPageLoop
		}
		vars := map[string]any{"first": IssuePage, "filter": filter}
		if after != "" {
			vars["after"] = after
		}
		var resp struct {
			Issues page[Issue] `json:"issues"`
		}
		if err := c.do(ctx, issuesQuery, vars, &resp); err != nil {
			return nil, err
		}
		for _, is := range resp.Issues.Nodes {
			if err := c.comments(ctx, &is); err != nil {
				return nil, err
			}
			out = append(out, is)
		}
		pi := resp.Issues.PageInfo
		if !pi.HasNextPage {
			break
		}
		if pi.EndCursor == "" || pi.EndCursor == after {
			return nil, ErrPageLoop
		}
		after = pi.EndCursor
	}
	return out, nil
}

// comments gathers every page of an issue's comments.
func (c *Client) comments(ctx context.Context, is *Issue) error {
	p := is.CommentPage
	is.Comments = append(is.Comments, p.Nodes...)
	for n := 0; p.PageInfo.HasNextPage; n++ {
		if n == maxPages || p.PageInfo.EndCursor == "" {
			return ErrPageLoop
		}
		var resp struct {
			Issue struct {
				Comments page[Comment] `json:"comments"`
			} `json:"issue"`
		}
		if err := c.do(ctx, commentsQuery, map[string]any{"id": is.ID, "after": p.PageInfo.EndCursor}, &resp); err != nil {
			return err
		}
		if resp.Issue.Comments.PageInfo.HasNextPage && resp.Issue.Comments.PageInfo.EndCursor == p.PageInfo.EndCursor {
			return ErrPageLoop
		}
		p = resp.Issue.Comments
		is.Comments = append(is.Comments, p.Nodes...)
	}
	is.CommentPage = page[Comment]{}
	return nil
}

// newest is the latest updatedAt among issues, or since if that is later,
// held back to through when through is earlier: an issue updated after
// through may have been missed, so the next import must read from there.
func newest(issues []Issue, since, through string) string {
	best, bt := since, parse(since)
	for _, is := range issues {
		if t := parse(is.UpdatedAt); t.After(bt) {
			best, bt = is.UpdatedAt, t
		}
	}
	if through != "" && parse(through).Before(bt) && !parse(through).Before(parse(since)) {
		return through
	}
	return best
}

func parse(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}
