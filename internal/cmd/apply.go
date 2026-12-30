package cmd

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
	"github.com/timmyjinks/tysoncloud-cli/internal/config"
	"github.com/timmyjinks/tysoncloud-cli/internal/output"
)

// How long a new database gets to publish its connection details. Variables so
// tests don't have to wait.
var (
	credentialsPoll    = 2 * time.Second
	credentialsTimeout = 2 * time.Minute
)

// errPending means a reference points at something this apply hasn't created yet.
var errPending = errors.New("not created yet")

// planner compares a config file with a project. Nothing it does before its
// steps run changes anything.
type planner struct {
	a       *app
	client  *api.Client
	project api.Project
	file    config.Project
	dir     string // of the config file, for ${file:...}

	services  []api.Service
	github    []api.GithubService
	databases []api.Database
	creds     map[string]map[string]string // by database ID
	// production is which service has each custom domain in production, when
	// that isn't the environment being changed.
	production map[string]string

	plan        []planned
	steps       []step
	problems    []string
	needPrivate bool
}

// planned is one entry of the plan shown to the user.
type planned struct {
	verb, what string
	details    []string
}

// step is one change to the project.
type step struct {
	label string
	run   func(context.Context) error
}

func (p *planner) add(verb, what string, details ...string) {
	p.plan = append(p.plan, planned{verb, what, details})
}

func (p *planner) do(label string, run func(context.Context) error) {
	p.steps = append(p.steps, step{label, run})
}

func (p *planner) problem(format string, args ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

func byName[T any](kind, name string, items []T, k key[T]) (found T, ok bool, err error) {
	var ids []string
	for _, item := range items {
		if id, n := k(item); n == name {
			found, ids = item, append(ids, id)
		}
	}
	if len(ids) > 1 {
		return found, false, fmt.Errorf("more than one %s is named %q: %s", kind, name, strings.Join(ids, ", "))
	}
	return found, len(ids) == 1, nil
}

func (p *planner) build(ctx context.Context) error {
	var err error
	if p.services, err = p.client.Services(ctx, p.project.ID, p.a.env.ID); err != nil {
		return err
	}
	if p.databases, err = p.client.Databases(ctx, p.project.ID, p.a.env.ID); err != nil {
		return err
	}
	// Only needed for their domains and private domains.
	if p.github, err = p.client.GithubServices(ctx, p.project.ID, p.a.env.ID); err != nil {
		return err
	}

	if p.a.env.ID != "" && !p.a.env.IsProduction() {
		if err := p.loadProductionDomains(ctx); err != nil {
			return err
		}
	}

	for _, want := range p.file.Databases {
		p.planDatabase(want)
	}
	ordered, err := p.serviceOrder()
	if err != nil {
		p.problem("%v", err)
	}
	for _, want := range ordered {
		if err := p.planService(ctx, want); err != nil {
			return err
		}
	}
	p.planKept()
	return ctx.Err()
}

func (p *planner) planDatabase(want config.Database) {
	what := fmt.Sprintf("database %q", want.Name)
	current, found, err := byName("database", want.Name, p.databases, databaseKey)
	if err != nil {
		p.problem("%v", err)
		return
	}
	if !found {
		spec := api.DatabaseSpec{Name: want.Name, Engine: want.Engine, StorageGB: want.StorageGB, EnvironmentID: p.a.env.ID}
		if spec.StorageGB == 0 {
			spec.StorageGB = unsetStorageGB
		}
		p.add("create", fmt.Sprintf("%s (%s, %s)", what, spec.Engine, gigabytes(spec.StorageGB)))
		p.do("create "+what, func(ctx context.Context) error {
			if err := p.client.CreateDatabase(ctx, p.project.ID, spec); err != nil {
				return err
			}
			// Services may refer to it.
			databases, err := p.client.Databases(ctx, p.project.ID, p.a.env.ID)
			p.databases = databases
			return err
		})
		return
	}

	size := current.StorageGB
	if size <= 0 {
		size = unsetStorageGB
	}
	switch {
	case current.Engine != want.Engine:
		p.problem("%s is %s, and its engine can't be changed to %s", what, current.Engine, want.Engine)
	case want.StorageGB == 0 || want.StorageGB == size:
		p.add("unchanged", what)
	case want.StorageGB < size:
		p.problem("%s has %s of storage, which can't shrink to %s", what, gigabytes(size), gigabytes(want.StorageGB))
	default:
		p.add("change", what, fmt.Sprintf("storage: %s -> %s", gigabytes(size), gigabytes(want.StorageGB)))
		p.do("grow "+what, func(ctx context.Context) error {
			return p.client.UpdateDatabase(ctx, p.project.ID, current.ID,
				api.DatabaseSpec{Name: current.Name, Engine: current.Engine, StorageGB: want.StorageGB})
		})
	}
}

// serviceOrder puts a new service before the ones that refer to it, since its
// private domain only exists once it does.
func (p *planner) serviceOrder() ([]config.Service, error) {
	wanted := map[string]config.Service{}
	for _, s := range p.file.Services {
		wanted[s.Name] = s
	}
	var ordered []config.Service
	var cycles []error
	done := map[string]bool{}
	var visit func(s config.Service, chain []string)
	visit = func(s config.Service, chain []string) {
		if i := slices.Index(chain, s.Name); i >= 0 {
			cycles = append(cycles, fmt.Errorf("new services refer to each other's private_domain (%s); remove one of the references, apply, then add it back",
				strings.Join(append(chain[i:], s.Name), " -> ")))
			return
		}
		if done[s.Name] {
			return
		}
		for _, name := range slices.Sorted(maps.Keys(s.Env)) {
			refs, _ := config.Refs(s.Env[name]) // validated when the file was read
			for _, ref := range refs {
				target, inFile := wanted[ref.Name]
				exists := slices.ContainsFunc(p.services, func(e api.Service) bool { return e.Name == ref.Name })
				if ref.Kind == config.RefService && inFile && !exists {
					visit(target, append(chain, s.Name))
				}
			}
		}
		if !done[s.Name] {
			done[s.Name] = true
			ordered = append(ordered, s)
		}
	}
	for _, s := range p.file.Services {
		visit(s, nil)
	}
	return ordered, errors.Join(cycles...)
}

func (p *planner) lookup(ctx context.Context, ref config.Ref) (string, error) {
	switch ref.Kind {
	case config.RefShell:
		if value, ok := os.LookupEnv(ref.Name); ok {
			return value, nil
		}
		return "", fmt.Errorf("%s isn't set in your shell", ref.Name)

	case config.RefFile:
		file := ref.Name
		if !filepath.IsAbs(file) {
			file = filepath.Join(p.dir, file)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("%s: %w", ref, err)
		}
		return string(data), nil

	case config.RefDatabase:
		d, found, err := byName("database", ref.Name, p.databases, databaseKey)
		switch {
		case err != nil:
			return "", err
		case !found && slices.ContainsFunc(p.file.Databases, func(w config.Database) bool { return w.Name == ref.Name }):
			return "", errPending
		case !found:
			return "", fmt.Errorf("%s: there's no database %q in the file or the project", ref, ref.Name)
		case ref.Field == "private_domain":
			return d.InternalDomain, nil
		case ref.Field == "port":
			return strconv.Itoa(d.Port), nil
		}
		return p.credential(ctx, d, ref)

	default:
		s, found, err := byName("service", ref.Name, p.services, serviceKey)
		switch {
		case err != nil:
			return "", err
		case found:
			return s.PrivateDomain, nil
		case slices.ContainsFunc(p.file.Services, func(w config.Service) bool { return w.Name == ref.Name }):
			return "", errPending
		}
		g, found, err := byName("GitHub service", ref.Name, p.github, githubKey)
		if err == nil && !found {
			err = fmt.Errorf("%s: there's no service %q in the file or the project", ref, ref.Name)
		}
		return g.PrivateDomain, err
	}
}

// credential waits for the details, which appear shortly after a database is
// created.
func (p *planner) credential(ctx context.Context, d api.Database, ref config.Ref) (string, error) {
	creds := p.creds[d.ID]
	deadline := time.Now().Add(credentialsTimeout)
	for waiting := false; len(creds) == 0; {
		full, err := p.client.Database(ctx, d.ID)
		if err != nil {
			return "", err
		}
		if creds = full.Env; len(creds) > 0 {
			p.creds[d.ID] = creds
			break
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("%s: database %q still has no connection details; try again in a minute", ref, d.Name)
		}
		if !waiting {
			p.a.message("Waiting for the connection details of database %q...", d.Name)
			waiting = true
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(credentialsPoll):
		}
	}
	value, ok := creds[ref.Field]
	if !ok {
		return "", fmt.Errorf("%s: database %q has no %s", ref, d.Name, ref.Field)
	}
	return value, nil
}

// fileEnv resolves a service's variables into what the API would store.
// pending marks those that can't be known until something has been created.
func (p *planner) fileEnv(ctx context.Context, s config.Service) (env map[string]string, pending map[string]bool, err error) {
	env, pending = map[string]string{}, map[string]bool{}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(s.Env)) {
		value, err := config.Expand(s.Env[name], func(ref config.Ref) (string, error) {
			value, err := p.lookup(ctx, ref)
			if errors.Is(err, errPending) {
				pending[name] = true
				return "", nil
			}
			return value, err
		})
		// The API drops line breaks around a value and spaces after it, so
		// compare and send it that way.
		trimmed := strings.TrimRightFunc(strings.TrimLeft(value, "\r\n"), unicode.IsSpace)
		if err == nil && strings.Contains(trimmed, "\n") {
			err = errors.New("has a line break in it, which the API can't store")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("service %q, %s: %w", s.Name, name, err))
			continue
		}
		env[name] = trimmed
	}
	return env, pending, errors.Join(errs...)
}

// readyEnv is fileEnv for a step, when everything referred to exists.
func (p *planner) readyEnv(ctx context.Context, s config.Service) (map[string]string, error) {
	env, pending, err := p.fileEnv(ctx, s)
	if err == nil && len(pending) > 0 {
		err = fmt.Errorf("couldn't resolve %s", strings.Join(slices.Sorted(maps.Keys(pending)), ", "))
	}
	return env, err
}

// loadProductionDomains is for files written for production: applying one to
// another environment would otherwise only fail halfway, on a taken domain.
func (p *planner) loadProductionDomains(ctx context.Context) error {
	services, err := p.client.Services(ctx, p.project.ID, "")
	if err != nil {
		return err
	}
	github, err := p.client.GithubServices(ctx, p.project.ID, "")
	if err != nil {
		return err
	}
	p.production = map[string]string{}
	for _, s := range services {
		p.production[customLabel(s.PublicDomain, s.ID)] = fmt.Sprintf("service %q in production", s.Name)
	}
	for _, s := range github {
		p.production[customLabel(s.PublicDomain, s.ID)] = fmt.Sprintf("GitHub service %q in production", s.Name)
	}
	return nil
}

// domainHolder names another service in the project that has the domain.
func (p *planner) domainHolder(label, except string) string {
	for _, s := range p.services {
		if s.ID != except && customLabel(s.PublicDomain, s.ID) == label {
			return fmt.Sprintf("service %q", s.Name)
		}
	}
	for _, s := range p.github {
		if customLabel(s.PublicDomain, s.ID) == label {
			return fmt.Sprintf("GitHub service %q", s.Name)
		}
	}
	return p.production[label]
}

func (p *planner) checkHolder(what, label, except string) {
	if holder := p.domainHolder(label, except); holder != "" {
		p.problem("%s wants domain %q, which %s has; free it first", what, label, holder)
	}
}

func volumeText(v config.Volume) string {
	return fmt.Sprintf("%s at %s", gigabytes(v.StorageGB), v.MountPath)
}

func names(set []string) string { return output.Clean(strings.Join(set, ", ")) }

// planService only returns errors from the API; what's wrong with the file
// becomes a problem, so that all of them are reported at once.
func (p *planner) planService(ctx context.Context, want config.Service) error {
	what := fmt.Sprintf("service %q", want.Name)
	current, found, err := byName("service", want.Name, p.services, serviceKey)
	if err != nil {
		p.problem("%v", err)
		return nil
	}
	env, pending, err := p.fileEnv(ctx, want)
	if err != nil {
		p.problem("%v", err)
	}
	label := ""
	if want.Domain != nil {
		label, _ = config.ParseDomain(*want.Domain)
	}
	if !found {
		p.planCreate(what, want, label)
		return nil
	}

	service, err := p.client.Service(ctx, current.ID)
	if err != nil {
		return err
	}
	var details []string
	edit := false
	change := func(format string, args ...any) {
		details = append(details, fmt.Sprintf(format, args...))
		edit = true
	}

	if want.Image != service.Image {
		change("image: %s -> %s", output.Clean(service.Image), output.Clean(want.Image))
	}
	if want.Port != service.Port {
		change("port: %d -> %d", service.Port, want.Port)
	}
	var public *bool // nil keeps it
	private := isPrivate(service.Public)
	if want.Public != nil && *want.Public == private {
		public, private = want.Public, !*want.Public
		p.needPrivate = p.needPrivate || private
		change("visibility: %s -> %s", visibility(service.Public), visibility(public))
	}
	domain := customLabel(service.PublicDomain, service.ID)
	if want.Domain != nil && label != domain {
		if private {
			p.problem("%s is private; add `public = true` to give it a domain", what)
		}
		p.checkHolder(what, label, service.ID)
		old := domain
		if old == "" {
			old = "(generated)"
		}
		change("domain: %s -> %s", output.Clean(old), label)
		domain = label
	}

	var added, changed, kept []string
	merged := maps.Clone(service.Env)
	if merged == nil {
		merged = map[string]string{}
	}
	for _, name := range slices.Sorted(maps.Keys(want.Env)) {
		old, set := service.Env[name]
		switch {
		case !set:
			added = append(added, name)
		case pending[name] || old != env[name]:
			changed = append(changed, name)
		}
		merged[name] = env[name]
	}
	for _, name := range slices.Sorted(maps.Keys(service.Env)) {
		if _, inFile := want.Env[name]; !inFile {
			kept = append(kept, name)
		}
	}
	if len(added) > 0 {
		change("env added: %s", names(added))
	}
	if len(changed) > 0 {
		change("env changed: %s", names(changed))
	}

	attach := false
	volume, err := p.client.Volume(ctx, service.ID)
	switch {
	case api.IsNotFound(err):
		if want.Volume != nil {
			attach = true
			details = append(details, "volume: attach "+volumeText(*want.Volume))
		}
	case err != nil:
		return err
	case want.Volume == nil:
		details = append(details, fmt.Sprintf("kept: the volume at %s, which isn't in the file", output.Clean(volume.MountPath)))
	case path.Clean(want.Volume.MountPath) != path.Clean(volume.MountPath) || want.Volume.StorageGB != volume.StorageGB:
		p.problem("%s has a volume of %s; changing it to %s would mean detaching it, which deletes its data",
			what, volumeText(config.Volume{MountPath: output.Clean(volume.MountPath), StorageGB: volume.StorageGB}), volumeText(*want.Volume))
	}

	failed := strings.EqualFold(service.Status, "failed")
	// Attaching needs a deployment, which a failed one may not have.
	if attach && failed && !edit {
		change("redeploy first, since its last deploy failed")
	}
	if len(kept) > 0 {
		details = append(details, "kept: variables not in the file: "+names(kept))
	}
	if failed && !edit && !attach {
		details = append(details, "its last deploy failed; `services edit` with the same --image retries it")
	}

	switch {
	case edit || attach:
		p.add("change", what, details...)
	default:
		p.add("unchanged", what, details...)
	}

	if edit {
		// Catches current variables the API won't take back.
		if _, err := p.a.formatEnv(merged); err != nil {
			p.problem("%s: %v", what, err)
		}
		p.do("update "+what, func(ctx context.Context) error {
			return p.update(ctx, current.ID, want, public, domain)
		})
	}
	if attach {
		p.attach(what, want)
	}
	return nil
}

// update reads the service again, so that changes made while the plan was on
// screen aren't undone.
func (p *planner) update(ctx context.Context, id string, want config.Service, public *bool, domain string) error {
	service, err := p.client.Service(ctx, id)
	if err != nil {
		return err
	}
	fromFile, err := p.readyEnv(ctx, want)
	if err != nil {
		return err
	}
	env := maps.Clone(service.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, fromFile)
	text, err := p.a.formatEnv(env)
	if err != nil {
		return err
	}
	if want.Domain == nil {
		domain = customLabel(service.PublicDomain, service.ID)
	}
	err = p.client.UpdateService(ctx, p.project.ID, id, api.ServiceUpdate{
		Name: service.Name, Image: want.Image, Port: want.Port, Domain: domainPayload(domain), Env: text, Public: public,
	})
	if err != nil || !isPrivate(public) {
		return err
	}
	saved, err := p.client.Service(ctx, id)
	if err != nil {
		return fmt.Errorf("saved, but couldn't check that the service is private: %w", err)
	}
	return confirmPrivate(saved.Name, saved.Public)
}

func (p *planner) planCreate(what string, want config.Service, label string) {
	details := []string{fmt.Sprintf("image %s, port %d", output.Clean(want.Image), want.Port)}
	if isPrivate(want.Public) {
		p.needPrivate = true
		details = append(details, "private")
	}
	if label != "" {
		p.checkHolder(what, label, "")
		details = append(details, "domain: "+label)
	}
	if len(want.Env) > 0 {
		details = append(details, "env: "+names(slices.Sorted(maps.Keys(want.Env))))
	}
	if want.Volume != nil {
		details = append(details, "volume: "+volumeText(*want.Volume))
	}
	if slices.ContainsFunc(p.github, func(g api.GithubService) bool { return g.Name == want.Name }) {
		details = append(details, "note: there's also a GitHub service with this name, which stays as it is")
	}
	p.add("create", what, details...)

	p.do("create "+what, func(ctx context.Context) error {
		env, err := p.readyEnv(ctx, want)
		if err != nil {
			return err
		}
		text, err := p.a.formatEnv(env)
		if err != nil {
			return err
		}
		if err := p.client.CreateService(ctx, p.project.ID, api.ServiceCreate{
			Name: want.Name, Image: want.Image, Port: want.Port, Domain: domainPayload(label), Env: text, Public: want.Public,
			EnvironmentID: p.a.env.ID,
		}); err != nil {
			return err
		}
		if p.services, err = p.client.Services(ctx, p.project.ID, p.a.env.ID); err != nil {
			return err
		}
		if !isPrivate(want.Public) {
			return nil
		}
		created, _, err := byName("service", want.Name, p.services, serviceKey)
		if err != nil {
			return err
		}
		return confirmPrivate(want.Name, created.Public)
	})
	if want.Volume != nil {
		p.attach(what, want)
	}
}

func (p *planner) attach(what string, want config.Service) {
	p.do("attach a volume to "+what, func(ctx context.Context) error {
		service, found, err := byName("service", want.Name, p.services, serviceKey)
		if err == nil && !found {
			err = &notFoundError{"service", want.Name}
		}
		if err != nil {
			return err
		}
		return p.client.AttachVolume(ctx, p.project.ID, service.ID,
			api.VolumeCreate{MountPath: want.Volume.MountPath, StorageGB: want.Volume.StorageGB})
	})
}

// planKept lists what the file doesn't mention. Applying never deletes.
func (p *planner) planKept() {
	for _, s := range p.services {
		if !slices.ContainsFunc(p.file.Services, func(w config.Service) bool { return w.Name == s.Name }) {
			p.add("kept", fmt.Sprintf("service %q (not in the file)", s.Name))
		}
	}
	for _, s := range p.github {
		p.add("kept", fmt.Sprintf("GitHub service %q (config files don't manage these)", s.Name))
	}
	for _, d := range p.databases {
		if !slices.ContainsFunc(p.file.Databases, func(w config.Database) bool { return w.Name == d.Name }) {
			p.add("kept", fmt.Sprintf("database %q (not in the file)", d.Name))
		}
	}
}

func (p *planner) print() {
	p.a.message("Plan for project %q%s:", p.project.Name, p.a.where())
	for _, item := range p.plan {
		p.a.message("  %-9s  %s", item.verb, item.what)
		for _, detail := range item.details {
			p.a.message("               %s", detail)
		}
	}
}

// run carries out the steps, and on failure says how far it got.
func (p *planner) run(ctx context.Context) error {
	for i, s := range p.steps {
		err := s.run(ctx)
		if err == nil {
			continue
		}
		list := func(title string, steps []step) {
			p.a.message("%s:", title)
			for _, s := range steps {
				p.a.message("  %s", s.label)
			}
			if len(steps) == 0 {
				p.a.message("  nothing")
			}
		}
		list("Applied", p.steps[:i])
		list("Failed, and possibly partly applied", p.steps[i:i+1])
		list("Not applied", p.steps[i+1:])
		p.a.message("Run `tysoncloud config apply` again to continue.")
		if errors.Is(err, context.Canceled) {
			return context.Canceled
		}
		return fmt.Errorf("%s: %w", s.label, err)
	}
	return nil
}
