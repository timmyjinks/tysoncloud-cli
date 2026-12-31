package cmd

import "github.com/spf13/cobra"

// verbCmds are the commands typed as an action and then an object.
func (a *app) verbCmds() []*cobra.Command {
	ssh := group("ssh", "Open a shell in a service's container",
		a.servicesSSH(), githubObjects(a.githubSSH()))
	ssh.Aliases = []string{"shell"}

	return []*cobra.Command{
		group("get", "List what you have, or show one thing",
			a.getAll(), a.getProjects(), a.getEnvironments(), a.getServices(), a.getDatabases(), a.volumesGet(),
			githubObjects(a.getGithubServices(), a.githubRepos(), a.githubStatus())),
		group("create", "Create a project, environment, service or database",
			a.projectsCreate(), a.environmentsCreate(), a.servicesCreate(), a.databasesCreate(), githubObjects(a.githubCreate())),
		group("edit", "Change a project, environment, service or database",
			a.projectsEdit(), a.environmentsEdit(), a.servicesEdit(), a.databasesEdit(), githubObjects(a.githubEdit())),
		group("delete", "Delete a project, environment, service or database",
			a.projectsDelete(), a.environmentsDelete(), a.servicesDelete(), a.databasesDelete(), githubObjects(a.githubDelete())),
		group("logs", "Follow the logs of a service or database",
			a.servicesLogs(), a.databasesLogs(), githubObjects(a.githubLogs())),
		group("proxy", "Reach a service or database from this computer",
			a.servicesProxy(), a.databasesProxy(), githubObjects(a.githubProxy())),
		ssh,
		group("redeploy", "Rebuild a service from its repository", githubObjects(a.githubRedeploy())),
		group("promote", "Deploy what's in an environment to production", a.environmentsPromote()),
		group("attach", "Attach a volume to a service", a.volumesAttach()),
		group("detach", "Detach a service's volume", a.volumesDetach()),
		group("use", "Choose the default project", a.projectsUse()),
		group("auth", "Log in and out, and see who you are", a.loginCmd(), a.logoutCmd(), a.whoamiCmd()),
	}
}

// githubObjects is "github" in the two words "github service".
func githubObjects(objects ...*cobra.Command) *cobra.Command {
	return group("github", "The same for services built from GitHub repositories", objects...)
}
