package linear

import "context"

// User is a Linear workspace member, as the directory sync reads them.
type User struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"` // what a mention in comment text names
	Email       string `json:"email"`
	Active      bool   `json:"active"`
}

// UserPage is how many users one call asks for.
const UserPage = 100

const usersQuery = `query($first: Int!, $after: String) {
  users(first: $first, after: $after, includeDisabled: true) {
    nodes { id name displayName email active }
    pageInfo { hasNextPage endCursor }
  }
}`

// Users is every user in the workspace the key reads, disabled ones
// included with Active false.
func (c *Client) Users(ctx context.Context) ([]User, error) {
	var out []User
	after := ""
	for n := 0; ; n++ {
		if n == maxPages {
			return nil, ErrPageLoop
		}
		vars := map[string]any{"first": UserPage}
		if after != "" {
			vars["after"] = after
		}
		var resp struct {
			Users page[User] `json:"users"`
		}
		if err := c.do(ctx, usersQuery, vars, &resp); err != nil {
			return nil, err
		}
		out = append(out, resp.Users.Nodes...)
		pi := resp.Users.PageInfo
		if !pi.HasNextPage {
			return out, nil
		}
		if pi.EndCursor == "" || pi.EndCursor == after {
			return nil, ErrPageLoop
		}
		after = pi.EndCursor
	}
}
