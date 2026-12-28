package cmd

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/timmyjinks/tysoncloud-cli/internal/config"
)

// envFlags are the ways to set environment variables on the command line.
type envFlags struct {
	set   []string
	files []string
	unset []string
}

func (f *envFlags) register(cmd *cobra.Command, edit bool) {
	cmd.Flags().StringArrayVarP(&f.set, "env", "e", nil, "set a variable, as KEY=value (repeatable)")
	cmd.Flags().StringArrayVar(&f.files, "env-file", nil, "set variables from a file of KEY=value lines (repeatable; --env wins)")
	completeFiles(cmd, "env-file")
	if edit {
		cmd.Flags().StringArrayVar(&f.unset, "unset-env", nil, "remove a variable (repeatable)")
	}
}

func (f *envFlags) used() bool { return len(f.set)+len(f.files)+len(f.unset) > 0 }

// apply returns current with the flags applied.
func (f *envFlags) apply(current map[string]string) (map[string]string, error) {
	env := maps.Clone(current)
	if env == nil {
		env = map[string]string{}
	}
	for _, key := range f.unset {
		if _, ok := env[key]; !ok {
			return nil, fmt.Errorf("--unset-env: %s isn't set", key)
		}
		delete(env, key)
	}

	set := map[string]string{}
	for _, path := range f.files {
		if err := readEnvFile(path, set); err != nil {
			return nil, err
		}
	}
	for _, pair := range f.set {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || !config.EnvKey.MatchString(key) {
			// The pair might be a bare secret, so don't repeat it.
			return nil, errors.New("--env needs KEY=value, where KEY uses letters, digits and underscores")
		}
		set[key] = value
	}
	for key, value := range set {
		if slices.Contains(f.unset, key) {
			return nil, fmt.Errorf("%s is both set and unset", key)
		}
		env[key] = value
	}
	return env, nil
}

// readEnvFile reads KEY=value lines. It skips blanks and # comments, allows a
// leading "export", and strips one pair of matching quotes around a value.
func readEnvFile(path string, into map[string]string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("--env-file: %w", err)
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || !config.EnvKey.MatchString(key) {
			return fmt.Errorf("--env-file: %s line %d isn't KEY=value", path, i+1)
		}
		if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
			value = value[1 : n-1]
		}
		into[key] = value
	}
	return nil
}

// formatEnv encodes variables the way the API takes them, one KEY=value per
// line. The API can't hold a newline inside a value, so those are an error
// rather than being cut short.
func (a *app) formatEnv(env map[string]string) (string, error) {
	lines := make([]string, 0, len(env))
	for _, key := range slices.Sorted(maps.Keys(env)) {
		if !config.EnvKey.MatchString(key) {
			return "", fmt.Errorf("the API can't save a variable named %q; rename or --unset-env it first", key)
		}
		value := strings.Trim(env[key], "\r\n")
		if strings.Contains(value, "\n") {
			return "", fmt.Errorf("%s has a value with a line break in it, which the API can't store; nothing was changed. Replace it with --env, or remove it with --unset-env", key)
		}
		if strings.TrimRightFunc(value, unicode.IsSpace) != value {
			a.message("Warning: the API drops the spaces at the end of %s.", key)
		}
		lines = append(lines, key+"="+value)
	}
	return strings.Join(lines, "\n"), nil
}

const hidden = "********"

// maskEnv hides every value unless show is set.
func maskEnv(env map[string]string, show bool) map[string]string {
	if show {
		return env
	}
	masked := make(map[string]string, len(env))
	for key := range env {
		masked[key] = hidden
	}
	return masked
}

func (a *app) printEnv(title string, env map[string]string) {
	if len(env) == 0 {
		return
	}
	fmt.Fprintf(a.out, "\n%s:\n", title)
	for _, key := range slices.Sorted(maps.Keys(env)) {
		fmt.Fprintf(a.out, "  %s=%s\n", key, env[key])
	}
}

func showSecretsFlag(cmd *cobra.Command, show *bool) {
	cmd.Flags().BoolVar(show, "show-secrets", false, "show hidden values")
}
