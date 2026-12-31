package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// Overview is everything the user has, or what a project and environment
// narrow it to. Its lists are flat: each item has the ID of where it is.
type Overview struct {
	Projects       []Project       `json:"projects"`
	Environments   []Environment   `json:"environments"`
	Services       []Service       `json:"services"`
	GithubServices []GithubService `json:"github_services"`
	Databases      []Database      `json:"databases"`
}

// Overview reads everything in one request, however much there is. project and
// environment are names or IDs, and don't narrow it if they're empty.
func (c *Client) Overview(ctx context.Context, project, environment string) (Overview, error) {
	query := url.Values{}
	if project != "" {
		query.Set("project", project)
	}
	if environment != "" {
		query.Set("environment", environment)
	}
	overview, err := one[Overview](ctx, c, "GET", "/overview?"+query.Encode(), nil)
	var apiErr *Error
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusMethodNotAllowed) {
		apiErr.Message = "This TYSONCLOUD API doesn't support `get all`, -A or -E yet."
	}
	return overview, err
}
