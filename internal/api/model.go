package api

import "time"

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Service is a container deployed from an image. Env is only filled in by
// GetService, never by the list endpoint.
type Service struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"project_id"`
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	Port          int               `json:"port"`
	Status        string            `json:"status"`
	PublicDomain  string            `json:"public_domain"`
	PrivateDomain string            `json:"private_domain"`
	Env           map[string]string `json:"env,omitempty"`
	CreatedAt     time.Time         `json:"created_at,omitzero"`
}

type ServiceCreate struct {
	Name   string  `json:"name"`
	Image  string  `json:"image"`
	Port   int     `json:"port"`
	Domain *string `json:"domain"`
	Env    string  `json:"env"`
}

// ServiceUpdate replaces the whole service: an empty Env deletes every
// variable and a null Domain resets it to the generated one. No field may be
// omitted.
type ServiceUpdate struct {
	Name   string  `json:"name"`
	Image  string  `json:"image"`
	Port   int     `json:"port"`
	Domain *string `json:"domain"`
	Env    string  `json:"env"`
}

type GithubService struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"project_id"`
	Name          string            `json:"name"`
	Repo          string            `json:"repo_name"`
	RepoID        int64             `json:"repo_id"`
	RootDir       string            `json:"root_dir"`
	Branch        string            `json:"branch"`
	Port          int               `json:"port"`
	Status        string            `json:"status"`
	PublicDomain  string            `json:"public_domain"`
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
}

// GithubServiceUpdate replaces env like ServiceUpdate, but a null Domain keeps
// the current one. Branch is only sent when it changes, since that rebuilds.
type GithubServiceUpdate struct {
	Name   string  `json:"name"`
	Port   int     `json:"port"`
	Domain *string `json:"domain"`
	Env    string  `json:"env"`
	Branch *string `json:"branch,omitempty"`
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
	Name           string            `json:"name"`
	Engine         string            `json:"engine"`
	Port           int               `json:"port"`
	StorageGB      int               `json:"storage"`
	InternalDomain string            `json:"internal_domain"`
	Env            map[string]string `json:"env,omitempty"`
	CreatedAt      time.Time         `json:"created_at,omitzero"`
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
// fields each time.
type DatabaseSpec struct {
	Name      string `json:"name"`
	Engine    string `json:"engine"`
	StorageGB int    `json:"storage_gb"`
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
