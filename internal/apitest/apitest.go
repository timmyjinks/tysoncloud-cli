// Package apitest is a fake TYSONCLOUD API for tests. It copies the behaviours
// that matter to the CLI: empty create responses, updates that replace
// everything, and env that only the single-resource endpoints return.
package apitest

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

const domainSuffix = ".tysonjenkins.dev"

// Object is a JSON object as the API stores it.
type Object = map[string]any

type Request struct {
	Method, Path string
	Body         Object
	Query        string // decoded
}

type Server struct {
	URL string
	// Fail, when it returns a message, fails that write with a 500 before it
	// changes anything.
	Fail func(Request) string
	// OnRead runs before a GET is answered, without the lock, so it can block.
	// When it returns a message, the read fails with a 500.
	OnRead func(path string) string
	// CredentialsAfter is how many times a database is fetched before its
	// credentials exist.
	CredentialsAfter int
	// NoVisibility makes it an older API that ignores "public" and never returns it.
	NoVisibility bool
	// NoPreviousLogs makes it an older API that ignores "previous".
	NoPreviousLogs bool
	// NoEnvironments makes it an older API that ignores environments.
	NoEnvironments bool
	// NoLists makes it an older API that can't list services of every kind, or
	// everything that isn't in one project.
	NoLists bool
	// Promotion is the plan for promoting any environment.
	Promotion Object

	mu       sync.Mutex
	accept   func(token string) bool
	nextID   int
	requests []Request
	projects []Object
	children map[string][]Object // "services", "github_services", "databases", "environments"
	volumes  map[string]Object   // by service ID
	// Usage is what each database reports, by ID. A database without an entry
	// answers 404, as an API older than the endpoint does.
	Usage  map[string]Object
	Github bool // connected
}

func New(t testing.TB) *Server {
	s := &Server{
		accept:   func(token string) bool { return token == "good" },
		children: map[string][]Object{},
		volumes:  map[string]Object{},
		Usage:    map[string]Object{},
		Github:   true,
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Accept replaces the check for whether a token is valid.
func (s *Server) Accept(check func(token string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accept = check
}

func (s *Server) accepts(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accept(token)
}

// Add stores an object directly and returns its ID. kind is "projects" or a
// child collection. A project comes with a production environment, which is
// where children without an environment_id are.
func (s *Server) Add(kind string, o Object) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.add(kind, o)
}

func (s *Server) add(kind string, o Object) string {
	s.nextID++
	id := fmt.Sprintf("%08d-0000-4000-8000-000000000000", s.nextID)
	o["id"] = id
	if kind == "projects" {
		s.projects = append(s.projects, o)
		s.add("environments", Object{"project_id": id, "name": "production"})
		return id
	}
	if kind == "environments" {
		s.children[kind] = append(s.children[kind], o)
		return id
	}
	if environment, _ := o["environment_id"].(string); environment == "" {
		for _, e := range s.children["environments"] {
			if e["project_id"] == o["project_id"] && e["name"] == "production" {
				o["environment_id"] = e["id"]
			}
		}
	}
	switch {
	case kind == "databases" && o["internal_domain"] == nil:
		o["internal_domain"] = "db-" + id + "-rw.internal"
	case kind != "databases" && o["private_domain"] == nil:
		o["private_domain"] = "svc-" + id + ".internal"
	}
	if kind != "databases" && o["public_domain"] == nil {
		o["public_domain"] = "tc-" + id + domainSuffix
	}
	if kind != "databases" && o["public"] == nil && !s.NoVisibility {
		o["public"] = true
	}
	if o["env"] == nil {
		o["env"] = map[string]string{}
	}
	s.children[kind] = append(s.children[kind], o)
	return id
}

// Get returns a stored object by ID, or nil.
func (s *Server) Get(kind, id string) Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.find(kind, id)
}

func (s *Server) find(kind, id string) Object {
	list := s.children[kind]
	if kind == "projects" {
		list = s.projects
	}
	for _, o := range list {
		if o["id"] == id {
			return o
		}
	}
	return nil
}

// Requests returns every request so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Writes returns every non-GET request so far.
func (s *Server) Writes() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Request
	for _, r := range s.requests {
		if r.Method != "GET" {
			out = append(out, r)
		}
	}
	return out
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, Object{"error": message})
}

func domain(raw any, id string) string {
	label, _ := raw.(string)
	label, _, _ = strings.Cut(strings.TrimPrefix(label, "tc-"), ".")
	if label == "" {
		label = id
	}
	return "tc-" + label + domainSuffix
}

func parseEnv(raw any) map[string]string {
	env := map[string]string{}
	text, _ := raw.(string)
	for _, line := range strings.Split(text, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			env[key] = value
		}
	}
	return env
}

// withoutEnv lists what is in an environment, or in production if it's empty.
func (s *Server) withoutEnv(kind, project, environment string) []Object {
	out := []Object{}
	for _, o := range s.children[kind] {
		if o["project_id"] != project {
			continue
		}
		if e := s.find("environments", fmt.Sprint(o["environment_id"])); environment == "" && e["name"] != "production" || environment != "" && e["id"] != environment {
			continue
		}
		c := Object{}
		for k, v := range o {
			c[k] = v
		}
		c["env"] = nil
		out = append(out, c)
	}
	return out
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if parts[len(parts)-1] == "logs" {
		s.logs(w, r, parts)
		return
	}
	if parts[len(parts)-1] == "proxy" {
		s.proxy(w, r, parts)
		return
	}
	if parts[len(parts)-1] == "shell" {
		s.shell(w, r, parts)
		return
	}
	if !s.accepts(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
		w.WriteHeader(http.StatusForbidden) // empty, like Clerk's middleware
		return
	}

	if s.OnRead != nil && r.Method == "GET" {
		if message := s.OnRead(r.URL.Path); message != "" {
			fail(w, 500, message)
			return
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	var body Object
	data, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(data, &body)
	query, _ := url.QueryUnescape(r.URL.RawQuery)
	request := Request{r.Method, r.URL.Path, body, query}
	s.requests = append(s.requests, request)
	if s.Fail != nil && r.Method != "GET" {
		if message := s.Fail(request); message != "" {
			fail(w, 500, message)
			return
		}
	}

	switch {
	case parts[0] == "features":
		if s.NoVisibility {
			w.WriteHeader(http.StatusMethodNotAllowed) // what its router answers
			return
		}
		reply(w, 200, Object{"private_services": true, "previous_logs": !s.NoPreviousLogs})
	case len(parts) == 1 && (parts[0] == "services" || parts[0] == "environments"):
		if s.NoLists {
			w.WriteHeader(http.StatusMethodNotAllowed) // what its router answers
			return
		}
		if parts[0] == "environments" {
			reply(w, 200, s.allEnvironments())
			return
		}
		kind, environment := r.URL.Query().Get("kind"), r.URL.Query().Get("environment")
		reply(w, 200, s.everyKind("", kind, environment))
	case parts[0] == "github":
		s.github(w, parts)
	case parts[0] == "projects" && len(parts) <= 2:
		if query := r.URL.Query(); r.Method == "GET" && len(parts) == 2 && query.Get("include") != "" && !s.NoLists {
			s.projectWith(w, parts[1], query.Get("include"), query.Get("environment"))
			return
		}
		s.project(w, r.Method, parts, body)
	case parts[0] == "projects":
		s.inProject(w, r, parts, body)
	case parts[0] == "docker_services" && len(parts) == 3:
		if v := s.volumes[parts[1]]; v != nil {
			reply(w, 200, v)
			return
		}
		fail(w, 404, "This service doesn't have a volume attached.")
	case parts[0] == "databases" && len(parts) == 3 && parts[2] == "usage":
		if u := s.Usage[parts[1]]; u != nil {
			reply(w, 200, u)
			return
		}
		w.WriteHeader(404)
	case len(parts) == 2:
		if o := s.find(collection(parts[0]), parts[1]); o != nil {
			if parts[0] == "databases" && s.CredentialsAfter > 0 {
				s.CredentialsAfter--
				pending := Object{}
				for k, v := range o {
					pending[k] = v
				}
				pending["env"] = map[string]string{}
				o = pending
			}
			reply(w, 200, o)
			return
		}
		fail(w, 404, "We couldn't find that.")
	default:
		w.WriteHeader(404)
	}
}

// collection is where children under a path segment are stored.
func collection(segment string) string {
	switch segment {
	case "docker_services":
		return "services"
	case "services":
		return "" // the old path, which the CLI shouldn't use
	}
	return segment
}

func (s *Server) allEnvironments() []Object {
	out := []Object{}
	for _, p := range s.projects {
		for _, e := range s.children["environments"] {
			if e["project_id"] == p["id"] {
				named := maps.Clone(e)
				named["project_name"] = p["name"]
				out = append(out, named)
			}
		}
	}
	return out
}

// everyKind lists services of every kind, by project and environment. An empty
// project, kind or environment matches all.
func (s *Server) everyKind(project, kind, environment string) []Object {
	out := []Object{}
	for _, e := range s.allEnvironments() {
		if project != "" && e["project_id"] != project || environment != "" && e["id"] != environment && e["name"] != environment {
			continue
		}
		for _, k := range [][2]string{{"docker", "services"}, {"github", "github_services"}, {"database", "databases"}} {
			if kind != "" && kind != k[0] {
				continue
			}
			for _, o := range s.withoutEnv(k[1], e["project_id"].(string), e["id"].(string)) {
				o["kind"], o["project_name"], o["environment_name"] = k[0], e["project_name"], e["name"]
				out = append(out, o)
			}
		}
	}
	return out
}

func (s *Server) projectWith(w http.ResponseWriter, id, include, environment string) {
	p := s.find("projects", id)
	if p == nil {
		fail(w, 404, "We couldn't find that project.")
		return
	}
	environments := slices.DeleteFunc(s.allEnvironments(), func(e Object) bool { return e["project_id"] != id })
	if environment != "" && !slices.ContainsFunc(environments, func(e Object) bool { return e["id"] == environment || e["name"] == environment }) {
		fail(w, 404, "We couldn't find that environment.")
		return
	}
	out := maps.Clone(p)
	for _, part := range strings.Split(include, ",") {
		switch part {
		case "environments":
			out[part] = environments
		case "services":
			out[part] = s.everyKind(id, "", environment)
		default:
			fail(w, 400, "A project can only include environments and services.")
			return
		}
	}
	reply(w, 200, out)
}

func (s *Server) github(w http.ResponseWriter, parts []string) {
	switch parts[1] {
	case "connections":
		if !s.Github {
			reply(w, 200, []Object{})
			return
		}
		reply(w, 200, []Object{{"id": "c1", "installation_id": 42}})
	case "app":
		reply(w, 200, Object{"slug": "tc", "install_url": "https://github.com/apps/tc/installations/new"})
	default:
		reply(w, 200, Object{"total_count": 31, "repositories": []Object{
			{"id": 7, "full_name": "me/site", "default_branch": "trunk", "private": true},
		}})
	}
}

func (s *Server) project(w http.ResponseWriter, method string, parts []string, body Object) {
	if len(parts) == 1 {
		if method == "POST" {
			s.add("projects", Object{"name": body["name"]})
			w.WriteHeader(201)
			return
		}
		list := s.projects
		if list == nil {
			list = []Object{}
		}
		reply(w, 200, list)
		return
	}
	p := s.find("projects", parts[1])
	switch {
	case p == nil:
		fail(w, 404, "We couldn't find that project.")
	case method == "PUT":
		for _, field := range []string{"name", "preview_base_environment_id"} {
			if body[field] != nil {
				p[field] = body[field]
			}
		}
	case method == "DELETE":
		s.projects = remove(s.projects, parts[1])
		w.WriteHeader(204)
	}
}

func remove(list []Object, id string) []Object {
	var out []Object
	for _, o := range list {
		if o["id"] != id {
			out = append(out, o)
		}
	}
	return out
}

func (s *Server) inProject(w http.ResponseWriter, r *http.Request, parts []string, body Object) {
	method, project, kind := r.Method, parts[1], collection(parts[2])
	if s.find("projects", project) == nil {
		fail(w, 404, "We couldn't find that project.")
		return
	}

	if kind == "environments" {
		s.environments(w, method, parts, body)
		return
	}

	if len(parts) == 3 {
		if method == "GET" {
			environment := r.URL.Query().Get("environment")
			if s.NoEnvironments {
				environment = ""
			}
			reply(w, 200, s.withoutEnv(kind, project, environment))
			return
		}
		if image, _ := body["image"].(string); strings.HasPrefix(image, "registry.internal/") {
			fail(w, 400, "Images from the TYSONCLOUD build registry can't be used directly.")
			return
		}
		o := Object{"project_id": project, "name": body["name"], "port": body["port"], "status": "running", "env": parseEnv(body["env"]), "environment_id": body["environment_id"]}
		switch kind {
		case "services":
			o["image"] = body["image"]
		case "github_services":
			o["repo_name"], o["repo_id"], o["branch"], o["root_dir"] = body["repo"], body["repo_id"], body["branch"], body["root_dir"]
			o["status"] = "pending"
		case "databases":
			o["engine"], o["storage"], o["port"] = body["engine"], body["storage_gb"], 5432
			o["env"] = map[string]string{"username": "app", "dbname": "app", "password": "db-secret"}
		}
		if kind != "databases" && !s.NoVisibility {
			o["public"] = body["public"]
		}
		id := s.add(kind, o)
		if kind != "databases" {
			o["public_domain"] = domain(body["domain"], id)
		}
		if kind == "github_services" {
			reply(w, 202, o)
			return
		}
		w.WriteHeader(201)
		return
	}

	id := parts[3]
	o := s.find(kind, id)
	if o == nil {
		fail(w, 404, "We couldn't find that service.")
		return
	}
	if len(parts) == 5 && parts[4] == "volumes" {
		if method == "DELETE" {
			delete(s.volumes, id)
			w.WriteHeader(204)
			return
		}
		s.volumes[id] = Object{"id": "v1", "service_id": id, "mount_path": body["mount_path"], "storage_gb": body["storage_gb"]}
		w.WriteHeader(201)
		return
	}
	if len(parts) == 5 && parts[4] == "redeploy" {
		o["status"] = "building"
		reply(w, 202, o)
		return
	}

	switch method {
	case "DELETE":
		s.children[kind] = remove(s.children[kind], id)
		w.WriteHeader(204)
	case "PUT":
		o["name"] = body["name"]
		if kind == "databases" {
			o["storage"] = body["storage_gb"]
			return
		}
		o["port"], o["env"] = body["port"], parseEnv(body["env"])
		if body["public"] != nil && !s.NoVisibility {
			o["public"] = body["public"]
		}
		if kind == "services" {
			o["image"], o["public_domain"] = body["image"], domain(body["domain"], id)
			return
		}
		if body["domain"] != nil {
			o["public_domain"] = domain(body["domain"], id)
		}
		if body["branch"] != nil {
			o["branch"] = body["branch"]
		}
		reply(w, 200, o)
	}
}

func (s *Server) environments(w http.ResponseWriter, method string, parts []string, body Object) {
	if s.NoEnvironments {
		w.WriteHeader(http.StatusMethodNotAllowed) // what its router answers
		return
	}
	if len(parts) == 3 {
		if method == "POST" {
			o := Object{"project_id": parts[1], "name": body["name"], "resources": 0}
			if body["copy_from"] != nil {
				o["resources"] = 2
			}
			s.add("environments", o)
			reply(w, 201, o)
			return
		}
		out := []Object{}
		for _, e := range s.children["environments"] {
			if e["project_id"] == parts[1] {
				out = append(out, e)
			}
		}
		reply(w, 200, out)
		return
	}
	e := s.find("environments", parts[3])
	switch {
	case e == nil:
		fail(w, 404, "We couldn't find that environment.")
	case len(parts) == 5 && method == "GET":
		reply(w, 200, s.Promotion)
	case len(parts) == 5 && body["fingerprint"] != s.Promotion["fingerprint"]:
		fail(w, 409, "Something changed since you reviewed this. Please review the changes again.")
	case len(parts) == 5:
		reply(w, 202, Object{"items": body["items"]})
	case method == "PUT":
		e["name"] = body["name"]
		reply(w, 200, e)
	case method == "DELETE":
		s.children["environments"] = remove(s.children["environments"], parts[3])
		w.WriteHeader(204)
	}
}

func (s *Server) logs(w http.ResponseWriter, r *http.Request, parts []string) {
	protocols := websocket.Subprotocols(r)
	if len(protocols) != 2 || protocols[0] != "bearer" || !s.accepts(protocols[1]) {
		fail(w, 401, "Your session has expired. Please sign in again.")
		return
	}
	if len(parts) != 5 || s.Get(collection(parts[2]), parts[3]) == nil {
		fail(w, 404, "We couldn't find that service.")
		return
	}
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	lines := []string{"starting", "ready"}
	if r.URL.Query().Get("previous") == "true" && !s.NoPreviousLogs {
		lines = []string{"panic: boom"}
	}
	for _, line := range lines {
		_ = ws.WriteJSON(map[string]string{"message": line})
	}
}

// proxy stands in for a database or service that echoes what it's sent, and hangs up on
// "quit".
func (s *Server) proxy(w http.ResponseWriter, r *http.Request, parts []string) {
	protocols := websocket.Subprotocols(r)
	if len(protocols) != 2 || protocols[0] != "bearer" || !s.accepts(protocols[1]) {
		fail(w, 401, "Your session has expired. Please sign in again.")
		return
	}
	if len(parts) != 5 || s.Get(collection(parts[2]), parts[3]) == nil {
		fail(w, 404, "We couldn't find that.")
		return
	}
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if string(data) == "quit" {
			_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			return
		}
		_ = ws.WriteMessage(kind, data)
	}
}

// shell prints the command and then its stdin. "fail" exits with code 7.
func (s *Server) shell(w http.ResponseWriter, r *http.Request, parts []string) {
	protocols := websocket.Subprotocols(r)
	if len(protocols) != 2 || protocols[0] != "bearer" || !s.accepts(protocols[1]) {
		fail(w, 401, "Your session has expired. Please sign in again.")
		return
	}
	service := s.Get(collection(parts[2]), parts[3])
	if service == nil {
		fail(w, 404, "We couldn't find that service.")
		return
	}
	if service["status"] != "running" {
		fail(w, 409, "That service isn't running, so there's nothing to connect to. Check its logs.")
		return
	}
	up := websocket.Upgrader{Subprotocols: []string{"bearer"}}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	var start struct{ Command []string }
	if ws.ReadJSON(&start) != nil {
		return
	}
	command, exit := strings.Join(start.Command, " "), 0
	switch command {
	case "":
		command = "a shell"
	case "fail":
		exit = 7
	}
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("\x01ran "+command+"\n"))
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.TextMessage { // end of stdin
			break
		}
		_ = ws.WriteMessage(kind, append([]byte{1}, data...))
	}
	_ = ws.WriteJSON(map[string]int{"exit": exit})
}
