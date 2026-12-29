package cmd

import (
	"context"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/api"
)

// completionTimeout keeps a slow API from freezing the prompt on Tab.
const completionTimeout = 2 * time.Second

func (a *app) completeProjects(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return a.completeProjectFlag(cmd, args, toComplete)
}

// completeProjectFlag ignores args, which belong to the command using --project.
func (a *app) completeProjectFlag(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return suggest(cmd, toComplete, projectKey, func(ctx context.Context) ([]api.Project, error) {
		client, err := a.client()
		if err != nil {
			return nil, err
		}
		return client.Projects(ctx)
	})
}

func (a *app) completeEnvironments(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return a.completeEnvironmentFlag(cmd, args, toComplete)
}

// completeEnvironmentFlag ignores args, like completeProjectFlag.
func (a *app) completeEnvironmentFlag(cmd *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return suggest(cmd, toComplete, environmentKey, func(ctx context.Context) ([]api.Environment, error) {
		client, project, err := a.inProject(ctx)
		if err != nil {
			return nil, err
		}
		return client.Environments(ctx, project.ID)
	})
}

func (a *app) completeServices(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return completeInProject(a, cmd, args, toComplete, serviceKey, (*api.Client).Services)
}

func (a *app) completeGithubServices(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return completeInProject(a, cmd, args, toComplete, githubKey, (*api.Client).GithubServices)
}

func (a *app) completeDatabases(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return completeInProject(a, cmd, args, toComplete, databaseKey, (*api.Client).Databases)
}

// completeInProject completes a command's only argument from the selected project
// and environment.
func completeInProject[T any](a *app, cmd *cobra.Command, args []string, toComplete string, k key[T],
	list func(c *api.Client, ctx context.Context, project, environment string) ([]T, error),
) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return suggest(cmd, toComplete, k, func(ctx context.Context) ([]T, error) {
		client, project, err := a.inEnvironment(ctx)
		if err != nil {
			return nil, err
		}
		return list(client, ctx, project.ID, a.env.ID)
	})
}

// suggest offers each item's name, or its ID when resolve would find the name
// ambiguous. Errors only mean no suggestions: there's nowhere to show them.
func suggest[T any](cmd *cobra.Command, toComplete string, k key[T], list func(context.Context) ([]T, error)) ([]cobra.Completion, cobra.ShellCompDirective) {
	ctx, cancel := context.WithTimeout(cmd.Context(), completionTimeout)
	defer cancel()
	items, err := list(ctx)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	count := map[string]int{}
	for _, item := range items {
		_, name := k(item)
		count[name]++
	}
	var out []cobra.Completion
	for _, item := range items {
		id, name := k(item)
		value, description := name, id
		if count[name] > 1 {
			value, description = id, name
		}
		if strings.HasPrefix(value, toComplete) {
			out = append(out, cobra.CompletionWithDesc(value, description))
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// completeFiles restores the shell's file completion for a flag that takes a
// path; the root command turns it off everywhere else.
func completeFiles(cmd *cobra.Command, flag string) {
	_ = cmd.RegisterFlagCompletionFunc(flag, cobra.FixedCompletions(nil, cobra.ShellCompDirectiveDefault))
}
