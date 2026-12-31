package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

func list[T any](ctx context.Context, c *Client, path string) ([]T, error) {
	items := []T{}
	if err := c.do(ctx, "GET", path, nil, &items); err != nil {
		return nil, err
	}
	if items == nil { // the API answered with null
		items = []T{}
	}
	return items, nil
}

func one[T any](ctx context.Context, c *Client, method, path string, in any) (T, error) {
	var item T
	err := c.do(ctx, method, path, in, &item)
	return item, err
}

// Features asks what the API supports. One that predates the endpoint answers
// 404 or 405, which means none of it.
func (c *Client) Features(ctx context.Context) (Features, error) {
	features, err := one[Features](ctx, c, "GET", "/features", nil)
	var apiErr *Error
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusMethodNotAllowed) {
		return Features{}, nil
	}
	return features, err
}

func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	return list[Project](ctx, c, "/projects")
}

func (c *Client) CreateProject(ctx context.Context, name string) error {
	return c.do(ctx, "POST", "/projects", map[string]string{"name": name}, nil)
}

func (c *Client) UpdateProject(ctx context.Context, id string, in ProjectUpdate) error {
	return c.do(ctx, "PUT", path("projects", id), in, nil)
}

func (c *Client) DeleteProject(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", path("projects", id), nil, nil)
}

// Services lists an environment's services; an empty environment is production.
// So do GithubServices and Databases.
func (c *Client) Services(ctx context.Context, project, environment string) ([]Service, error) {
	return list[Service](ctx, c, inEnvironment(path("projects", project, "docker_services"), environment))
}

func (c *Client) Service(ctx context.Context, id string) (Service, error) {
	return one[Service](ctx, c, "GET", path("docker_services", id), nil)
}

func (c *Client) CreateService(ctx context.Context, project string, in ServiceCreate) error {
	return c.do(ctx, "POST", path("projects", project, "docker_services"), in, nil)
}

func (c *Client) UpdateService(ctx context.Context, project, id string, in ServiceUpdate) error {
	return c.do(ctx, "PUT", path("projects", project, "docker_services", id), in, nil)
}

func (c *Client) DeleteService(ctx context.Context, project, id string) error {
	return c.do(ctx, "DELETE", path("projects", project, "docker_services", id), nil, nil)
}

// ServiceLogs follows the logs, or with previous gets the output from before the
// container last stopped. Check Features first: an older API ignores previous
// and sends live logs.
func (c *Client) ServiceLogs(ctx context.Context, project, id string, previous bool, line func(string) error) error {
	return c.streamLogs(ctx, logsPath(path("projects", project, "docker_services", id, "logs"), previous), line)
}

func (c *Client) GithubServices(ctx context.Context, project, environment string) ([]GithubService, error) {
	return list[GithubService](ctx, c, inEnvironment(path("projects", project, "github_services"), environment))
}

func (c *Client) GithubService(ctx context.Context, id string) (GithubService, error) {
	return one[GithubService](ctx, c, "GET", path("github_services", id), nil)
}

func (c *Client) CreateGithubService(ctx context.Context, project string, in GithubServiceCreate) (GithubService, error) {
	return one[GithubService](ctx, c, "POST", path("projects", project, "github_services"), in)
}

func (c *Client) UpdateGithubService(ctx context.Context, project, id string, in GithubServiceUpdate) (GithubService, error) {
	return one[GithubService](ctx, c, "PUT", path("projects", project, "github_services", id), in)
}

func (c *Client) RedeployGithubService(ctx context.Context, project, id string) (GithubService, error) {
	return one[GithubService](ctx, c, "POST", path("projects", project, "github_services", id, "redeploy"), struct{}{})
}

func (c *Client) DeleteGithubService(ctx context.Context, project, id string) error {
	return c.do(ctx, "DELETE", path("projects", project, "github_services", id), nil, nil)
}

// GithubServiceLogs follows the logs, or with previous gets the output from before the
// container last stopped. Check Features first: an older API ignores previous
// and sends live logs.
func (c *Client) GithubServiceLogs(ctx context.Context, project, id string, previous bool, line func(string) error) error {
	return c.streamLogs(ctx, logsPath(path("projects", project, "github_services", id, "logs"), previous), line)
}

func (c *Client) GithubConnections(ctx context.Context) ([]GithubConnection, error) {
	return list[GithubConnection](ctx, c, "/github/connections")
}

func (c *Client) GithubApp(ctx context.Context) (GithubApp, error) {
	return one[GithubApp](ctx, c, "GET", "/github/app", nil)
}

func (c *Client) GithubRepos(ctx context.Context, installation int64) (GithubRepos, error) {
	return one[GithubRepos](ctx, c, "GET", path("github", "installations", strconv.FormatInt(installation, 10), "repositories"), nil)
}

func (c *Client) Databases(ctx context.Context, project, environment string) ([]Database, error) {
	return list[Database](ctx, c, inEnvironment(path("projects", project, "databases"), environment))
}

func (c *Client) Database(ctx context.Context, id string) (Database, error) {
	return one[Database](ctx, c, "GET", path("databases", id), nil)
}

func (c *Client) DatabaseUsage(ctx context.Context, id string) (DatabaseUsage, error) {
	return one[DatabaseUsage](ctx, c, "GET", path("databases", id, "usage"), nil)
}

func (c *Client) CreateDatabase(ctx context.Context, project string, in DatabaseSpec) error {
	return c.do(ctx, "POST", path("projects", project, "databases"), in, nil)
}

func (c *Client) UpdateDatabase(ctx context.Context, project, id string, in DatabaseSpec) error {
	return c.do(ctx, "PUT", path("projects", project, "databases", id), in, nil)
}

func (c *Client) DeleteDatabase(ctx context.Context, project, id string) error {
	return c.do(ctx, "DELETE", path("projects", project, "databases", id), nil, nil)
}

func (c *Client) DatabaseLogs(ctx context.Context, project, id string, line func(string) error) error {
	err := c.streamLogs(ctx, path("projects", project, "databases", id, "logs"), line)
	// Older APIs don't have the route, and answer it with 405.
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusMethodNotAllowed {
		apiErr.Message = "This server doesn't support database logs yet."
	}
	return err
}

func (c *Client) Volume(ctx context.Context, service string) (Volume, error) {
	return one[Volume](ctx, c, "GET", path("docker_services", service, "volumes"), nil)
}

func (c *Client) AttachVolume(ctx context.Context, project, service string, in VolumeCreate) error {
	return c.do(ctx, "POST", path("projects", project, "docker_services", service, "volumes"), in, nil)
}

func (c *Client) DetachVolume(ctx context.Context, project, service string) error {
	return c.do(ctx, "DELETE", path("projects", project, "docker_services", service, "volumes"), nil, nil)
}

func inEnvironment(p, environment string) string {
	if environment == "" {
		return p
	}
	return p + "?environment=" + url.QueryEscape(environment)
}

func logsPath(p string, previous bool) string {
	if previous {
		return p + "?previous=true"
	}
	return p
}
