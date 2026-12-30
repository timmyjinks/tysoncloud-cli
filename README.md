# tysoncloud

The command line for [TYSONCLOUD](https://tysoncloud.tysonjenkins.dev). It does
what the dashboard does, as you, through the public API.

(The operator tool that used to live here is now `tysoncloud-migrate` in the
`tysoncloud-services` repo.)

## Install

On Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/timmyjinks/tysoncloud-cli/main/install.sh | sh
```

[The script](install.sh) downloads the latest release, checks it against the
release's `checksums.txt` and puts it in `/usr/local/bin`, with `sudo` if that needs
it. Run it again to update. To install somewhere else, or a specific version:

```sh
curl -fsSL https://raw.githubusercontent.com/timmyjinks/tysoncloud-cli/main/install.sh |
  TYSONCLOUD_INSTALL_DIR="$HOME/.local/bin" TYSONCLOUD_VERSION=v0.8.0 sh
```

On Windows, or to do it by hand, download a binary from the
[latest release](https://github.com/timmyjinks/tysoncloud-cli/releases/latest).
There are `linux`, `darwin` and `windows` builds, each for `amd64` and `arm64`. Each
push to `main` that changes code makes a new release.

To build it yourself, you need Go 1.26 or newer:

```sh
go build -o bin/tysoncloud ./cmd/tysoncloud
```

Users only run `tysoncloud auth login`; there is nothing to configure. The Clerk URL
and OAuth client ID are public and built in, in `internal/config/config.go`.

The Clerk OAuth application must be public, require PKCE, issue JWT access
tokens, have the redirect URI `http://127.0.0.1/callback`, and allow the scopes
`openid profile email offline_access`. `auth login --device` also needs the device
authorization grant turned on.

## Updating

```sh
tysoncloud update            # install the latest release
tysoncloud update --check    # only show whether there is one
```

This replaces the binary you run it with, after checking the download against the
release's `checksums.txt`. If that is in a directory you can't write to, such as
`/usr/local/bin`, use `sudo tysoncloud update`. Builds that aren't a release, such as
your own, are only replaced with `--force`.

On Windows, the previous version stays next to it as `tysoncloud.exe.old` until the
next update.

## Quick start

```sh
tysoncloud auth login
tysoncloud create project demo
tysoncloud use project demo
tysoncloud create service web --image nginx:latest --port 80 --env LOG_LEVEL=info
tysoncloud edit service web --image nginx:1.29    # everything else stays the same
tysoncloud logs service web
tysoncloud logs service web --previous   # what it printed before it last stopped
tysoncloud get all
```

## Commands

Commands are an action, then what to do it to: `tysoncloud <action> <object> [name]`.

| Action | Objects |
|---|---|
| `get` | `all`, `projects`, `environments`, `services`, `github services`, `github repos`, `github status`, `databases`, `volume <service>` |
| `create`, `edit`, `delete` | `project`, `environment`, `service`, `github service`, `database` |
| `logs`, `proxy` | `service`, `github service`, `database` |
| `ssh` | `service`, `github service` |
| `redeploy` | `github service` |
| `promote` | `environment` |
| `attach`, `detach` | `volume <service>` |
| `use` | `project` |
| `auth` | `login [--device] [--no-browser]`, `logout`, `whoami` |
| `config` | `init`, `validate`, `apply` |
| `update` | `[--check] [--force]` |

- Objects can be singular or plural, and `db` means `database`.
- `get` lists, and with a name shows that one: `get services`, `get service web`.
- The project comes from `--project`, then `TYSONCLOUD_PROJECT`, then
  `use project`.
- Services, GitHub services, databases, volumes and `config apply` work on
  production unless you pass `--environment` or set `TYSONCLOUD_ENVIRONMENT`.
- Projects, environments, services and databases can be given by name or ID.
- `logs` shows why a crashed container stopped and its last lines. `--previous`
  gets those after it has recovered, until the next deploy.
- `--json` prints JSON. Data goes to stdout and messages to stderr, and `create`
  prints the new ID, so `id=$(tysoncloud create service ...)` works.
- Deleting, detaching a volume and `config apply` ask first. Scripts need
  `--yes`.
- `get` hides environment values and database credentials unless you pass
  `--show-secrets`.
- `--env-file` takes `KEY=value` lines. Blank lines and `#` comments are skipped,
  and one pair of quotes around a value is removed. Values can't contain line
  breaks.

## Every project and environment

`-A` (`--all-projects`) shows every project, and `-E` (`--all-environments`) every
environment, previews included:

| Command | Shows |
|---|---|
| `get services` | The selected project, production |
| `get services --environment staging` | The selected project, staging |
| `get services -A` | Every project, production |
| `get services -E` | The selected project, every environment |
| `get services -A -E` | Everything |
| `get all` | Services, GitHub services and databases together |

Both work on `get all`, `services`, `github services` and `databases`, and
`get environments` takes `-A`. They add `PROJECT` and `ENVIRONMENT` columns, and
with `--json` each item gets `project` and `environment` names.

`-A` ignores `TYSONCLOUD_PROJECT` and `use project`. With `--environment staging` it
lists staging in the projects that have it. Neither flag works with a name.

## Coming from the old commands

The object used to come first. The old wording no longer works:

| Before | Now |
|---|---|
| `login`, `logout`, `whoami` | `auth login`, `auth logout`, `auth whoami` |
| `projects list`, `projects get` | `get projects`, `get project <name>` |
| `services list`, `services get web` | `get services`, `get service web` |
| `services edit web` | `edit service web` |
| `github services logs web` | `logs github service web` |
| `github status`, `github repos` | `get github status`, `get github repos` |
| `databases proxy primary` | `proxy database primary` |
| `volumes attach web` | `attach volume web` |
| `environments promote staging` | `promote environment staging` |
| `projects use demo` | `use project demo` |

Every other command changes the same way, and `config` and `update` stay as they are.

## Environments and previews

An environment is a separate copy of a project's services and databases. Every
project has `production`. Each open pull request on a GitHub service's repository
gets a preview, such as `pr-12`, and you can make others:

```sh
tysoncloud get environments
tysoncloud get environment pr-12                        # what's in a preview, and its domains
tysoncloud get services --environment pr-12             # other commands work there too
tysoncloud logs github service web --environment pr-12

tysoncloud create environment staging --copy-from production --branch web=develop
tysoncloud edit project demo --previews-from staging    # what previews start as
```

Copies, previews included, get their own domains. Their variables are copied too,
changed to point to their own services and databases, so **previews have the
secrets of the environment they copy**. Databases and volumes start empty.

In a preview, only variables and the port can be changed, and nothing can be
added. It follows its pull request: each push deploys it, and closing the pull
request deletes it.

`promote environment` deploys an environment's images, commits and ports to production:

```sh
tysoncloud promote environment staging --dry-run      # see what differs
tysoncloud promote environment staging                # see it, confirm, and do it
tysoncloud promote environment staging --only web     # just one service
```

Nothing in production is deleted, and what's already there keeps its own
variables, domains and data. The plan names variables that production doesn't
have, since they aren't copied to services that exist. New services get a new
domain and a copy of the variables; new databases start empty. Previews can't be
promoted; merge the pull request instead.

If the API is too old for environments, these commands and `--environment` fail
without changing anything.

## Private services

Services get a public domain unless you say otherwise. Turn it off for things like
Redis or a worker:

```sh
tysoncloud create service cache --image redis:8 --port 6379 --private
tysoncloud edit service web --private           # turn the domain off
tysoncloud edit service web --public            # and back on
```

A private service still works inside the project through its private domain, and
from your computer with `proxy`, `ssh` and `logs`. Its domain, custom or generated,
stays reserved and comes back with `--public`. `--private` can't be combined with
`--domain`, and `--no-domain` is something else: it goes back to the generated domain.

`get services` shows `(private)` instead of the domain, and `--json` has `"public": false`
(`public_domain` is then the reserved one). If the API is too old for private
services, `--private` and `public = false` fail without changing anything, and
`--json` has no `public`.

The same flags work for GitHub services. Open pull request previews of a service
become private with it; after `--public`, they follow on the pull request's next deploy.

## Database status

`get databases` shows whether a database is `running`, `pending`,
`failed` or `unknown`. New ones take a little while to accept connections. If one
doesn't get there, `logs database` says why:

```sh
tysoncloud logs database primary
```

## Database sizes

`get database` shows how much data a database holds and the size of its
write-ahead log, which also takes up disk. Both can be half a minute old. They
read `unavailable` while the database is starting or can't be reached, and they
aren't a share of the storage you asked for, which may not be a hard limit. With
`--json` they're under `usage`, in bytes. Service volumes don't report usage yet.

## Connecting to a database

Databases aren't on the internet. `proxy database` opens a port on your computer
that leads to one, for `psql`, a GUI, migrations or an app you're running locally:

```sh
tysoncloud proxy database primary                   # leave this running
tysoncloud get database primary --show-secrets      # username and password
psql postgres://app@127.0.0.1:5432/app
```

It uses the database's own port unless you pass `--port`; `--port 0` picks a free
one. Connections travel over the API's HTTPS address, so nothing else needs to be
open. They end after 12 hours, or when the API restarts; most clients reconnect
by themselves.

## Getting into a service

```sh
tysoncloud ssh service web                      # a shell in the running container
tysoncloud ssh service web -- cat /etc/hosts    # one command, with its exit code
tysoncloud proxy service web                    # the service's port, on this computer
```

`ssh` opens a shell but isn't the SSH protocol, so `scp`, `rsync` and editors can't
use it. The container has to include a shell; minimal images often don't. Changes
you make are lost when the container restarts, except on a volume.

`proxy` skips the public domain and works for services that don't speak HTTP. It
listens on the service's own port, plus 8000 if that's below 1024, so 80 becomes
8080. `--port` picks another.

Both also work for GitHub services.

## Config file

`tysoncloud config init` writes an example `tysoncloud.toml`:

```toml
[[services]]
name = "web"
image = "myorg/web:latest"
port = 3000
# public = false     # no public domain, only reachable inside the project
# domain = "shop"    # tc-shop.tysonjenkins.dev

  # Keep secrets out of this file with references. Write $${ for a literal ${.
  [services.env]
  LOG_LEVEL = "info"
  DATABASE_URL = "${database.primary.uri}"
  # API_KEY = "${API_KEY}"                 # a variable from your shell
  # TOKEN = "${file:secrets/token}"        # a file, relative to this one
  # CACHE_HOST = "${service.cache.private_domain}"

  [services.volume]
  mount_path = "/data"
  storage_gb = 10

[[databases]]
name = "primary"
engine = "postgres"
storage_gb = 20
```

```sh
tysoncloud config validate          # check the file without contacting the API
tysoncloud config apply --dry-run   # see what would happen
tysoncloud config apply             # see it, confirm, and do it
```

### What apply does

It matches services and databases by name, creates what's missing and changes
only what differs. It shows the plan first, naming changed variables without their
values, and asks before doing anything; scripts need `--yes`.

- **Nothing is deleted.** Services, databases, volumes and variables that aren't
  in the file are kept and listed in the plan. Renaming something in the file
  creates a second one.
- **A setting you leave out is left alone.** Removing `domain`, `public` or
  `storage_gb` doesn't reset it, and removing a variable doesn't unset it. Use
  `edit service` for that.
- **Changing a service restarts it.** Unchanged services aren't touched.
- **Some changes are refused**, before anything happens: shrinking a database,
  changing its engine, or changing a volume's size or mount path (that would mean
  detaching it, which deletes its data). Growing a database is fine.
- **If a step fails**, it says what was applied and what wasn't. Run it again to
  continue.
- GitHub services can't be described in the file.
- **It changes production** unless you pass `--environment`. A custom `domain` can
  only be used once, so leave it out of a file that you apply to several
  environments. Files can't be applied to previews.

### References

Env values can take secrets and addresses from elsewhere, so the file is safe to
commit:

| Reference | Value |
|---|---|
| `${NAME}` | The variable `NAME` from your shell; an error if it isn't set |
| `${file:path}` | A file's contents, without its final line break. Paths are relative to the config file |
| `${database.<name>.<field>}` | A database's `private_domain`, `port`, `host`, `dbname`, `username`, `password`, `uri` or `jdbc-uri` |
| `${service.<name>.private_domain}` | Where a service answers inside the project |

A reference can be part of a longer value, such as
`"http://${service.api.private_domain}:8080"`. Write `$${` for a literal `${`; any
other `$` is left as it is. Databases and services are created before whatever
refers to them, so two new services can't refer to each other.

References are filled in when you apply. If a secret or a database password
changes, the next apply updates the services that use it. Values can't contain line
breaks.

The dashboard takes the same format but only creates, and can't fill in
references.

## Logging in

`tysoncloud auth login` opens your browser. Over SSH it shows a link, a short code
and a QR code instead, so you can approve it from any device. Use `--device` to
get that anywhere.

## Where your login is kept

In the OS keychain: Keychain on macOS, Credential Manager on Windows, Secret
Service on Linux. If there isn't one, it goes in
`~/.config/tysoncloud/credentials.json`, readable only by you, with a warning.
`auth logout` revokes the login at Clerk and removes it from this machine.

## Environment variables

| Variable | Purpose |
|---|---|
| `TYSONCLOUD_TOKEN` | Use this access token instead of the stored login |
| `TYSONCLOUD_PROJECT` | Project name or ID |
| `TYSONCLOUD_ENVIRONMENT` | Environment name or ID, instead of production |
| `TYSONCLOUD_API_URL` | API URL, default `https://tysoncloud-api.tysonjenkins.dev` |
| `TYSONCLOUD_CLERK_CLIENT_ID`, `TYSONCLOUD_CLERK_URL` | Development only: use a different Clerk application |

## Shell completion

```sh
source <(tysoncloud completion zsh)   # or bash, fish, powershell
```

`tysoncloud completion zsh --help` shows how to make it permanent.

Once you're logged in, Tab also completes the names of your projects, environments,
services and databases, including after `--project` and `--environment`.

## Development

```sh
go vet ./...
go test -race ./...
```

Tests run against fakes in `internal/apitest` and `internal/clerktest`, and never
touch the real API, Clerk or your keychain.
