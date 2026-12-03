package linear

import (
	"context"
	"fmt"
	"strings"
)

// ProjectInfo is what the drift report reads about one Linear project: the
// fields a planning tool above tafereel also holds, and whether it has any
// issue, since the import makes an objective only from a project's issues.
// Field names checked against Linear's live schema (Project: slugId, url,
// lead, startDate, targetDate, status { name type }, archivedAt, trashed).
type ProjectInfo struct {
	ID         string `json:"id"`
	SlugID     string `json:"slugId"`
	URL        string `json:"url"`
	Name       string `json:"name"`
	Lead       string `json:"lead"`
	Start      string `json:"startDate"`
	Target     string `json:"targetDate"`
	Status     string `json:"status"`     // its status's name
	StatusType string `json:"statusType"` // backlog, planned, started, paused, completed or canceled
	Archived   bool   `json:"archived"`   // archived or trashed
	HasIssues  bool   `json:"hasIssues"`
}

const initiativesQuery = `query TafereelInitiatives($after: String) {
  initiatives(first: 50, after: $after, includeArchived: true) {
    nodes { id slugId name }
    pageInfo { hasNextPage endCursor }
  }
}`

const initiativeProjectsQuery = `query TafereelInitiativeProjects($id: String!, $after: String) {
  initiative(id: $id) {
    projects(first: 50, after: $after, includeArchived: true) {
      nodes {
        id slugId url name startDate targetDate archivedAt trashed
        lead { name }
        status { name type }
        issues(first: 1, includeArchived: true) { nodes { id } }
      }
      pageInfo { hasNextPage endCursor }
    }
  }
}`

// InitiativeProjects reads every project under the initiative ref names, by
// its id, its slugId or its exact name. It only reads.
func (c *Client) InitiativeProjects(ctx context.Context, ref string) ([]ProjectInfo, error) {
	id, err := c.initiativeID(ctx, ref)
	if err != nil {
		return nil, err
	}
	var out []ProjectInfo
	after := ""
	for {
		var r struct {
			Initiative *struct {
				Projects struct {
					Nodes []struct {
						ID         string  `json:"id"`
						SlugID     string  `json:"slugId"`
						URL        string  `json:"url"`
						Name       string  `json:"name"`
						StartDate  string  `json:"startDate"`
						TargetDate string  `json:"targetDate"`
						ArchivedAt *string `json:"archivedAt"`
						Trashed    *bool   `json:"trashed"`
						Lead       *Ref    `json:"lead"`
						Status     *struct {
							Name string `json:"name"`
							Type string `json:"type"`
						} `json:"status"`
						Issues struct {
							Nodes []struct{} `json:"nodes"`
						} `json:"issues"`
					} `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"projects"`
			} `json:"initiative"`
		}
		if err := c.do(ctx, initiativeProjectsQuery, map[string]any{"id": id, "after": cursor(after)}, &r); err != nil {
			return nil, err
		}
		if r.Initiative == nil {
			return nil, fmt.Errorf("linear: initiative %s not found", ref)
		}
		for _, n := range r.Initiative.Projects.Nodes {
			p := ProjectInfo{ID: n.ID, SlugID: n.SlugID, URL: n.URL, Name: n.Name, Start: n.StartDate, Target: n.TargetDate,
				Archived: n.ArchivedAt != nil || n.Trashed != nil && *n.Trashed, HasIssues: len(n.Issues.Nodes) > 0}
			if n.Lead != nil {
				p.Lead = n.Lead.Name
			}
			if n.Status != nil {
				p.Status, p.StatusType = n.Status.Name, n.Status.Type
			}
			out = append(out, p)
		}
		pi := r.Initiative.Projects.PageInfo
		if !pi.HasNextPage {
			return out, nil
		}
		if pi.EndCursor == after {
			return nil, ErrPageLoop
		}
		after = pi.EndCursor
	}
}

func (c *Client) initiativeID(ctx context.Context, ref string) (string, error) {
	after := ""
	var names []string
	for {
		var r struct {
			Initiatives struct {
				Nodes []struct {
					ID     string `json:"id"`
					SlugID string `json:"slugId"`
					Name   string `json:"name"`
				} `json:"nodes"`
				PageInfo pageInfo `json:"pageInfo"`
			} `json:"initiatives"`
		}
		if err := c.do(ctx, initiativesQuery, map[string]any{"after": cursor(after)}, &r); err != nil {
			return "", err
		}
		for _, n := range r.Initiatives.Nodes {
			if n.ID == ref || n.SlugID == ref || n.Name == ref {
				return n.ID, nil
			}
			names = append(names, n.Name)
		}
		pi := r.Initiatives.PageInfo
		if !pi.HasNextPage {
			return "", fmt.Errorf("linear: no initiative has the id, slugId or name %q; there are: %s", ref, strings.Join(names, ", "))
		}
		if pi.EndCursor == after {
			return "", ErrPageLoop
		}
		after = pi.EndCursor
	}
}

type pageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// cursor is a page cursor for a query's variables: none for the first page.
func cursor(after string) any {
	if after == "" {
		return nil
	}
	return after
}

const projectsByIDQuery = `query TafereelProjectsByID($ids: [ID!], $after: String) {
  projects(first: 50, after: $after, includeArchived: true, filter: { id: { in: $ids } }) {
    nodes { id slugId url name archivedAt trashed status { name type } }
    pageInfo { hasNextPage endCursor }
  }
}`

// ProjectsByID reads the named projects wherever they are, archived ones
// included, so a report can say what became of a project that left the
// initiative. It only reads.
func (c *Client) ProjectsByID(ctx context.Context, ids []string) ([]ProjectInfo, error) {
	var out []ProjectInfo
	for len(ids) > 0 {
		n := min(len(ids), 50)
		batch := ids[:n]
		ids = ids[n:]
		after := ""
		for {
			var r struct {
				Projects struct {
					Nodes []struct {
						ID         string  `json:"id"`
						SlugID     string  `json:"slugId"`
						URL        string  `json:"url"`
						Name       string  `json:"name"`
						ArchivedAt *string `json:"archivedAt"`
						Trashed    *bool   `json:"trashed"`
						Status     *struct {
							Name string `json:"name"`
							Type string `json:"type"`
						} `json:"status"`
					} `json:"nodes"`
					PageInfo pageInfo `json:"pageInfo"`
				} `json:"projects"`
			}
			if err := c.do(ctx, projectsByIDQuery, map[string]any{"ids": batch, "after": cursor(after)}, &r); err != nil {
				return nil, err
			}
			for _, p := range r.Projects.Nodes {
				pi := ProjectInfo{ID: p.ID, SlugID: p.SlugID, URL: p.URL, Name: p.Name, Archived: p.ArchivedAt != nil || p.Trashed != nil && *p.Trashed}
				if p.Status != nil {
					pi.Status, pi.StatusType = p.Status.Name, p.Status.Type
				}
				out = append(out, pi)
			}
			if !r.Projects.PageInfo.HasNextPage {
				break
			}
			if r.Projects.PageInfo.EndCursor == after {
				return nil, ErrPageLoop
			}
			after = r.Projects.PageInfo.EndCursor
		}
	}
	return out, nil
}
