package api

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Environment is a separate copy of a project's services and databases. Every
// project has production, and each pull request preview is one too.
type Environment struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Name      string    `json:"name"`
	Namespace string    `json:"namespace"`
	PR        *int      `json:"pr,omitempty"` // only previews have one
	Resources int       `json:"resources"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

func (e Environment) IsProduction() bool { return e.Name == "production" }
func (e Environment) IsPreview() bool    { return e.PR != nil }

// EnvironmentCreate starts empty without CopyFrom, which is an environment's ID.
// Branches overrides what copied GitHub services deploy, by the ID of the
// original service.
type EnvironmentCreate struct {
	Name     string            `json:"name"`
	CopyFrom string            `json:"copy_from,omitempty"`
	Branches map[string]string `json:"branches,omitempty"`
}

// What a promotion would do with an item.
const (
	PromoteCreate           = "create"
	PromoteUpdate           = "update"
	PromoteUnchanged        = "unchanged"
	PromoteBlocked          = "blocked"
	PromoteOnlyInProduction = "only_in_production"
)

type PromotionChange struct {
	Field string `json:"field"`
	From  string `json:"from"`
	To    string `json:"to"`
}

type PromotionItem struct {
	Key     string            `json:"key"`
	Type    string            `json:"type"` // service, github_service or database
	Name    string            `json:"name"`
	Action  string            `json:"action"`
	Reason  string            `json:"reason,omitempty"` // why it's blocked
	Changes []PromotionChange `json:"changes"`
	// MissingEnv are variables that production's service doesn't have. A
	// promotion doesn't copy them.
	MissingEnv []string `json:"missing_env"`
	// Requires are the keys of new items that have to be promoted with this one.
	Requires []string `json:"requires"`
	Status   string   `json:"status,omitempty"`
}

func (i PromotionItem) Promotable() bool {
	return i.Action == PromoteCreate || i.Action == PromoteUpdate
}

// Promotion is the difference between an environment and production. The API
// refuses to promote with a Fingerprint that is out of date.
type Promotion struct {
	EnvironmentID string          `json:"environment_id"`
	Fingerprint   string          `json:"fingerprint"`
	Items         []PromotionItem `json:"items"`
}

// PromotionStarted has the keys of the items that are being deployed.
type PromotionStarted struct {
	Items []string `json:"items"`
}

// environmentsError explains the 405 that an API without these routes gives.
func environmentsError(err error) error {
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusMethodNotAllowed {
		apiErr.Message = "This TYSONCLOUD API doesn't support environments yet."
	}
	return err
}

func (c *Client) Environments(ctx context.Context, project string) ([]Environment, error) {
	environments, err := list[Environment](ctx, c, path("projects", project, "environments"))
	return environments, environmentsError(err)
}

func (c *Client) CreateEnvironment(ctx context.Context, project string, in EnvironmentCreate) (Environment, error) {
	environment, err := one[Environment](ctx, c, "POST", path("projects", project, "environments"), in)
	return environment, environmentsError(err)
}

func (c *Client) RenameEnvironment(ctx context.Context, project, id, name string) error {
	return c.do(ctx, "PUT", path("projects", project, "environments", id), map[string]string{"name": name}, nil)
}

func (c *Client) DeleteEnvironment(ctx context.Context, project, id string) error {
	return c.do(ctx, "DELETE", path("projects", project, "environments", id), nil, nil)
}

func (c *Client) Promotion(ctx context.Context, project, id string) (Promotion, error) {
	return one[Promotion](ctx, c, "GET", path("projects", project, "environments", id, "promotion"), nil)
}

func (c *Client) Promote(ctx context.Context, project, id, fingerprint string, items []string) (PromotionStarted, error) {
	return one[PromotionStarted](ctx, c, "POST", path("projects", project, "environments", id, "promotion"),
		map[string]any{"fingerprint": fingerprint, "items": items})
}
