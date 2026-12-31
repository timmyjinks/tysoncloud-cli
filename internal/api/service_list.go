package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

// The kinds of services.
const (
	KindDocker   = "docker"
	KindGithub   = "github"
	KindDatabase = "database"
)

// ServiceItem is a service of any kind and where it is. Only the field for its
// Kind is set.
type ServiceItem struct {
	Kind            string
	ProjectName     string
	EnvironmentID   string
	EnvironmentName string

	Docker   Service
	Github   GithubService
	Database Database
}

func (i *ServiceItem) UnmarshalJSON(data []byte) error {
	var place struct {
		Kind            string `json:"kind"`
		ProjectName     string `json:"project_name"`
		EnvironmentID   string `json:"environment_id"`
		EnvironmentName string `json:"environment_name"`
	}
	if err := json.Unmarshal(data, &place); err != nil {
		return err
	}
	*i = ServiceItem{Kind: place.Kind, ProjectName: place.ProjectName, EnvironmentID: place.EnvironmentID, EnvironmentName: place.EnvironmentName}
	switch i.Kind {
	case KindDocker:
		return json.Unmarshal(data, &i.Docker)
	case KindGithub:
		return json.Unmarshal(data, &i.Github)
	case KindDatabase:
		return json.Unmarshal(data, &i.Database)
	}
	return nil // a kind that is newer than this version
}

// ProjectServices lists the services of every kind in a project, in one
// environment, by name or ID, or in all of them if it's empty.
func (c *Client) ProjectServices(ctx context.Context, project, environment string) ([]ServiceItem, error) {
	query := url.Values{"include": {"services"}}
	if environment == "" {
		query.Set("include", "environments,services")
	} else {
		query.Set("environment", environment)
	}
	found, err := one[struct {
		Services []ServiceItem `json:"services"`
	}](ctx, c, "GET", path("projects", project)+"?"+query.Encode(), nil)
	if err == nil && found.Services == nil { // it ignored include
		return nil, errNoLists
	}
	return found.Services, err
}

// AllServices lists the services in every project. An empty kind or environment
// means all of them.
func (c *Client) AllServices(ctx context.Context, kind, environment string) ([]ServiceItem, error) {
	query := url.Values{}
	if kind != "" {
		query.Set("kind", kind)
	}
	if environment != "" {
		query.Set("environment", environment)
	}
	services, err := list[ServiceItem](ctx, c, "/services?"+query.Encode())
	return services, listsError(err)
}

// ProjectEnvironment is an environment with the name of its project.
type ProjectEnvironment struct {
	Environment
	ProjectName string `json:"project_name"`
}

// AllEnvironments lists the environments of every project.
func (c *Client) AllEnvironments(ctx context.Context) ([]ProjectEnvironment, error) {
	environments, err := list[ProjectEnvironment](ctx, c, "/environments")
	return environments, listsError(err)
}

var errNoLists = &Error{Message: "This TYSONCLOUD API doesn't support `get all`, -A or -E yet."}

// listsError explains the answer of an API without these routes.
func listsError(err error) error {
	var apiErr *Error
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusMethodNotAllowed) {
		return errNoLists
	}
	return err
}
