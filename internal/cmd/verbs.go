package cmd

import "github.com/spf13/cobra"

// aliases are the other spellings of each object.
var aliases = map[string][]string{
	"project":      {"projects"},
	"projects":     {"project"},
	"environment":  {"environments"},
	"environments": {"environment"},
	"service":      {"services"},
	"services":     {"service"},
	"database":     {"databases", "db"},
	"databases":    {"database", "db"},
	"volume":       {"volumes"},
}

// verbCmds are the commands typed as an action and then an object.
func (a *app) verbCmds() []*cobra.Command {
	env := a.withEnvironment
	ssh := action("ssh", "Open a shell in a service's container",
		env(a.servicesSSH()), githubObjects(env(a.githubSSH())))
	ssh.Aliases = []string{"shell"}

	return []*cobra.Command{
		action("get", "List what you have, or show one thing",
			env(a.getAll()), a.getProjects(), a.getEnvironments(), env(a.getServices()), env(a.getDatabases()), env(a.volumesGet()),
			githubObjects(env(a.getGithubServices()), a.githubRepos(), a.githubStatus())),
		action("create", "Create a project, environment, service or database",
			a.projectsCreate(), a.environmentsCreate(), env(a.servicesCreate()), env(a.databasesCreate()), githubObjects(env(a.githubCreate()))),
		action("edit", "Change a project, environment, service or database",
			a.projectsEdit(), a.environmentsEdit(), env(a.servicesEdit()), env(a.databasesEdit()), githubObjects(env(a.githubEdit()))),
		action("delete", "Delete a project, environment, service or database",
			a.projectsDelete(), a.environmentsDelete(), env(a.servicesDelete()), env(a.databasesDelete()), githubObjects(env(a.githubDelete()))),
		action("logs", "Follow the logs of a service or database",
			env(a.servicesLogs()), env(a.databasesLogs()), githubObjects(env(a.githubLogs()))),
		action("proxy", "Reach a service or database from this computer",
			env(a.servicesProxy()), env(a.databasesProxy()), githubObjects(env(a.githubProxy()))),
		ssh,
		action("redeploy", "Rebuild a service from its repository", githubObjects(env(a.githubRedeploy()))),
		action("promote", "Deploy what's in an environment to production", a.environmentsPromote()),
		action("attach", "Attach a volume to a service", env(a.volumesAttach())),
		action("detach", "Detach a service's volume", env(a.volumesDetach())),
		action("use", "Choose the default project", a.projectsUse()),
		group("auth", "Log in and out, and see who you are", a.loginCmd(), a.logoutCmd(), a.whoamiCmd()),
	}
}

// action is a group of objects, each of which can be spelled either way.
func action(use, short string, objects ...*cobra.Command) *cobra.Command {
	for _, c := range objects {
		c.Aliases = aliases[c.Name()]
	}
	return group(use, short, objects...)
}

// githubObjects is "github" in the two words "github service".
func githubObjects(objects ...*cobra.Command) *cobra.Command {
	return action("github", "The same for services built from GitHub repositories", objects...)
}

func (a *app) withEnvironment(c *cobra.Command) *cobra.Command {
	a.environmentFlag(c)
	return c
}
