package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// The kinds of services.
const (
	KindDocker   = "docker"
	KindGithub   = "github"
	KindDatabase = "database"
)

// ServiceItem is a service of any kind and where it is. The fields that only one
// kind has are empty for the others.
type ServiceItem struct {
	Kind            string            `json:"kind"`
	ProjectName     string            `json:"project_name"`
	EnvironmentName string            `json:"environment_name"`
	ID              string            `json:"id"`
	ProjectID       string            `json:"project_id"`
	EnvironmentID   string            `json:"environment_id"`
	Name            string            `json:"name"`
	Port            int               `json:"port"`
	Status          string            `json:"status"`
	PublicDomain    string            `json:"public_domain"`
	Public          *bool             `json:"public"`
	PrivateDomain   string            `json:"private_domain"`
	Env             map[string]string `json:"env"`
	CreatedAt       time.Time         `json:"created_at"`

	Image string `json:"image"`

	Repo      string `json:"repo_name"`
	RepoID    int64  `json:"repo_id"`
	RootDir   string `json:"root_dir"`
	Branch    string `json:"branch"`
	CommitSHA string `json:"commit_sha"`

	Engine         string `json:"engine"`
	StorageGB      int    `json:"storage"`
	InternalDomain string `json:"internal_domain"`
	StatusReason   string `json:"status_reason"`
}

func (i ServiceItem) Service() Service {
	return Service{
		ID: i.ID, ProjectID: i.ProjectID, EnvironmentID: i.EnvironmentID, Name: i.Name, Image: i.Image, Port: i.Port,
		Status: i.Status, PublicDomain: i.PublicDomain, Public: i.Public, PrivateDomain: i.PrivateDomain, Env: i.Env,
		CreatedAt: i.CreatedAt,
	}
}

func (i ServiceItem) GithubService() GithubService {
	return GithubService{
		ID: i.ID, ProjectID: i.ProjectID, EnvironmentID: i.EnvironmentID, Name: i.Name, Repo: i.Repo, RepoID: i.RepoID,
		RootDir: i.RootDir, Branch: i.Branch, CommitSHA: i.CommitSHA, Port: i.Port, Status: i.Status,
		PublicDomain: i.PublicDomain, Public: i.Public, PrivateDomain: i.PrivateDomain, Env: i.Env, CreatedAt: i.CreatedAt,
	}
}

func (i ServiceItem) Database() Database {
	return Database{
		ID: i.ID, ProjectID: i.ProjectID, EnvironmentID: i.EnvironmentID, Name: i.Name, Engine: i.Engine, Port: i.Port,
		StorageGB: i.StorageGB, InternalDomain: i.InternalDomain, Env: i.Env, Status: i.Status, StatusReason: i.StatusReason,
		CreatedAt: i.CreatedAt,
	}
}

type projectWithServices struct {
	Services []ServiceItem `json:"services"`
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
	found, err := one[projectWithServices](ctx, c, "GET", path("projects", project)+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if found.Services == nil { // it ignored include
		return nil, errNoLists
	}
	return found.Services, nil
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
