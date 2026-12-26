package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// EnvKey is what the API accepts as a variable name.
var EnvKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type RefKind int

const (
	RefShell    RefKind = iota // ${NAME}
	RefFile                    // ${file:path}
	RefDatabase                // ${database.<name>.<field>}
	RefService                 // ${service.<name>.private_domain}
)

// Ref is a value that an env entry takes from somewhere else, so that it
// doesn't have to be written in the file.
type Ref struct {
	Kind  RefKind
	Name  string // variable, path, database or service
	Field string // for databases and services
}

func (r Ref) String() string {
	switch r.Kind {
	case RefFile:
		return "${file:" + r.Name + "}"
	case RefDatabase:
		return "${database." + r.Name + "." + r.Field + "}"
	case RefService:
		return "${service." + r.Name + "." + r.Field + "}"
	}
	return "${" + r.Name + "}"
}

// DatabaseFields are the connection details a reference can ask a database for.
var DatabaseFields = []string{"private_domain", "port", "host", "dbname", "username", "password", "uri", "jdbc-uri"}

// errNotRef doesn't repeat the value, which may be a secret.
var errNotRef = errors.New(`has a "${" that isn't a reference; write "$${" for a literal "${"`)

// Expand replaces each ${...} in value with what lookup returns, and each $${
// with a literal ${. Any other $ is left as it is.
func Expand(value string, lookup func(Ref) (string, error)) (string, error) {
	var out strings.Builder
	for {
		i := strings.Index(value, "${")
		if i < 0 {
			out.WriteString(value)
			return out.String(), nil
		}
		if i > 0 && value[i-1] == '$' {
			out.WriteString(value[:i-1] + "${")
			value = value[i+2:]
			continue
		}
		body, rest, closed := strings.Cut(value[i+2:], "}")
		if !closed {
			return "", errNotRef
		}
		ref, err := parseRef(body)
		if err != nil {
			return "", err
		}
		replacement, err := lookup(ref)
		if err != nil {
			return "", err
		}
		out.WriteString(value[:i] + replacement)
		value = rest
	}
}

// Refs lists the references in value.
func Refs(value string) ([]Ref, error) {
	var refs []Ref
	_, err := Expand(value, func(r Ref) (string, error) {
		refs = append(refs, r)
		return "", nil
	})
	return refs, err
}

func parseRef(body string) (Ref, error) {
	if EnvKey.MatchString(body) {
		return Ref{Kind: RefShell, Name: body}, nil
	}
	if file, ok := strings.CutPrefix(body, "file:"); ok && file != "" {
		return Ref{Kind: RefFile, Name: file}, nil
	}
	for prefix, kind := range map[string]RefKind{"database.": RefDatabase, "service.": RefService} {
		rest, ok := strings.CutPrefix(body, prefix)
		// Names may contain dots, fields don't.
		dot := strings.LastIndex(rest, ".")
		if !ok || dot < 1 {
			continue
		}
		ref := Ref{Kind: kind, Name: rest[:dot], Field: rest[dot+1:]}
		if kind == RefService && ref.Field != "private_domain" {
			return Ref{}, fmt.Errorf("refers to %s, but a service only has private_domain", ref)
		}
		if kind == RefDatabase && !slices.Contains(DatabaseFields, ref.Field) {
			return Ref{}, fmt.Errorf("refers to %s, but a database has %s", ref, strings.Join(DatabaseFields, ", "))
		}
		return ref, nil
	}
	return Ref{}, errNotRef
}
