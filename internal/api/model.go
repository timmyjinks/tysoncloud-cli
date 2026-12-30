package api

import "time"

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// PreviewBaseID is the environment that pull request previews copy. It's
	// empty for production, and on an API that predates environments.
	PreviewBaseID string `json:"preview_base_environment_id,omitempty"`
}

// ProjectUpdate leaves out what stays the same.
type ProjectUpdate struct {
	Name          *string `json:"name,omitempty"`
	PreviewBaseID *string `json:"preview_base_environment_id,omitempty"`
}

// Service is a container deployed from an image. Env is only filled in by
// GetService, never by the list endpoint. Public is nil on an API that predates
// private services, where everything is public. A private service keeps its
// PublicDomain reserved, but nothing answers on it.
type Service struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"project_id"`
	EnvironmentID string            `json:"environment_id,omitempty"`
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Port          int               `json:"port"`
	Status        string            `json:"status"`
	PublicDomain  string            `json:"public_domain"`
	Public        *bool             `json:"public,omitempty"`
	PrivateDomain string            `json:"private_domain"`
	Env           map[string]string `json:"env,omitempty"`
	CreatedAt     time.Time         `json:"created_at,omitzero"`
}

type ServiceCreate struct {
	Name          string  `json:"name"`
	Image         string  `json:"image"`
	Port          int     `json:"port"`
	Domain        *string `json:"domain"`
	Env           string  `json:"env"`
	Public        *bool   `json:"public,omitempty"`
	EnvironmentID string  `json:"environment_id,omitempty"`
}

// ServiceUpdate replaces the whole service: an empty Env deletes every
// variable and a null Domain resets it to the generated one. Only Public may
// be omitted, which keeps it as it is.
type ServiceUpdate struct {
	Name   string  `json:"name"`
	Image  string  `json:"image"`
	Port   int     `json:"port"`
	Domain *string `json:"domain"`
	Env    string  `json:"env"`
	Public *bool   `json:"public,omitempty"`
}

type GithubService struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"project_id"`
	EnvironmentID string            `json:"environment_id,omitempty"`
	Name          string            `json:"name"`
	Repo          string            `json:"repo_name"`
	RepoID        int64             `json:"repo_id"`
	RootDir       string            `json:"root_dir"`
	Branch        string            `json:"branch"`
	CommitSHA     string            `json:"commit_sha,omitempty"`
	Port          int               `json:"port"`
	Status        string            `json:"status"`
	PublicDomain  string            `json:"public_domain"`
	Public        *bool             `json:"public,omitempty"`
	PrivateDomain string            `json:"private_domain"`
	Env           map[string]string `json:"env,omitempty"`
	CreatedAt     time.Time         `json:"created_at,omitzero"`
}

type GithubServiceCreate struct {
	Name    string  `json:"name"`
	Repo    string  `json:"repo"`
	RepoID  int64   `json:"repo_id"`
	Port    int     `json:"port"`
	Domain  *string `json:"domain"`
	RootDir string  `json:"root_dir"`
	Branch  string  `json:"branch"`
	Env     string  `json:"env"`
	Public  *bool   `json:"public,omitempty"`

	EnvironmentID string `json:"environment_id,omitempty"`
}

// GithubServiceUpdate replaces env like ServiceUpdate, but a null Domain keeps
// the current one. Branch is only sent when it changes, since that rebuilds.
type GithubServiceUpdate struct {
	Name   string  `json:"name"`
	Port   int     `json:"port"`
	Domain *string `json:"domain"`
	Env    string  `json:"env"`
	Branch *string `json:"branch,omitempty"`
	Public *bool   `json:"public,omitempty"`
}

type GithubConnection struct {
	ID             string    `json:"id"`
	InstallationID int64     `json:"installation_id"`
	CreatedAt      time.Time `json:"created_at,omitzero"`
}

type GithubApp struct {
	Slug       string `json:"slug"`
	InstallURL string `json:"install_url"`
}

type GithubRepo struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	HTMLURL       string `json:"html_url"`
}

type GithubRepos struct {
	TotalCount   int          `json:"total_count"`
	Repositories []GithubRepo `json:"repositories"`
}

type Database struct {
	ID             string            `json:"id"`
	ProjectID      string            `json:"project_id"`
	EnvironmentID  string            `json:"environment_id,omitempty"`
	Name           string            `json:"name"`
	Engine         string            `json:"engine"`
	Port           int               `json:"port"`
	StorageGB      int               `json:"storage"`
	InternalDomain string            `json:"internal_domain"`
	Env            map[string]string `json:"env,omitempty"`
	// Status and StatusReason are missing from older APIs.
	Status       string    `json:"status,omitempty"`
	StatusReason string    `json:"status_reason,omitempty"`
	CreatedAt    time.Time `json:"created_at,omitzero"`
	// Usage is fetched separately, and only by `databases get`.
	Usage *DatabaseUsage `json:"usage,omitempty"`
}

// DatabaseUsage has no sizes when Available is false.
type DatabaseUsage struct {
	Available bool   `json:"available"`
	DataBytes *int64 `json:"data_bytes,omitempty"`
	WALBytes  *int64 `json:"wal_bytes,omitempty"`
}

// DatabaseSpec is the body for both create and update; the API needs all three
// fields each time. EnvironmentID is only for create.
type DatabaseSpec struct {
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	StorageGB     int    `json:"storage_gb"`
	EnvironmentID string `json:"environment_id,omitempty"`
}

type Volume struct {
	ID        string    `json:"id"`
	ServiceID string    `json:"service_id"`
	MountPath string    `json:"mount_path"`
	StorageGB int       `json:"storage_gb"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

type VolumeCreate struct {
	MountPath string `json:"mount_path"`
	StorageGB int    `json:"storage_gb"`
}

// Features lists what the API supports beyond the first version.
type Features struct {
	PrivateServices bool `json:"private_services"`
	PreviousLogs    bool `json:"previous_logs"`
}
