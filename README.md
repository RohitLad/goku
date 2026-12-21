# Goku

A tiny, single-binary deployer for Laravel for Go apps on one VPS.

Goku manages a folder of app repositories, builds them on the server, runs them with systemd, serves them with Caddy, and runs Laravel's scheduler via cron. It uses SQLite per app (where the app itself does), needs no Docker or Postgres, and keeps all configuration in one `goku.toml`.

## How it works

```
/srv/goku/
  goku.toml                    # the only config file: server + apps + env
  apps/<app>/                  # git checkout of each app
  releases/<app>/<version>/    # built release (app binary + public/ + SSR bundle when enabled)
  current/<app> -> releases/... # live release symlink
  shared/<app>/
    .env                       # generated from goku.toml
    storage/                   # SQLite database, uploads, logs
  cache/                       # shared Go, npm, bun caches across apps
  schedule.log                 # output from goku schedule
```

Each app can run any subset of these services:

- `web` — `./app` on `127.0.0.1:<port>`, reverse-proxied by Caddy to its domain
- `queue` — `./app queue:work` as a systemd service
- `scheduler` — `./app schedule:run` every minute from one shared cron entry
- `ssr` — optional `node bootstrap/ssr/app.js` Inertia SSR renderer on `127.0.0.1:<ssr_port>` (default port 13714; opt-in)

Systemd uses one template unit (`goku-app@.service`), so adding an app creates no new systemd or Caddy config files. Goku writes one small Caddy fragment per app into `/etc/caddy/apps/` and reloads Caddy.

## Install on a fresh VPS

Log into a fresh Debian/Ubuntu VPS and run:

```shell
curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh | sudo bash
```

If the server has neither curl nor anything else yet:

```shell
apt-get update && apt-get install -y curl ca-certificates
curl -fsSL https://raw.githubusercontent.com/RohitLad/goku/main/install.sh | sudo bash
```

`install.sh` downloads the Goku source, installs Go for the server architecture if needed, builds `goku` on the server, installs `/usr/local/bin/goku`, and runs `goku install`.

What `goku install` then does on the server:

- apt-installs git, curl, openssh-client, Caddy, cron, tar, xz, unzip, sqlite3, and CA certificates
- downloads and installs Go and Node if missing, and tries to install bun (optional)
- creates `/srv/goku` and a default `/srv/goku/goku.toml` with a random admin password (printed once)
- installs `/usr/local/bin/goku`, `goku.service` (the web UI/API), `goku-app@.service` (app processes), `/etc/cron.d/goku` (scheduler), and the Caddy import line
- starts cron, Caddy, and Goku

Nothing else needs to be installed on the VPS manually.

The web UI listens on `127.0.0.1:9090` by default. Set `domain` in `goku.toml` to expose it via Caddy (e.g. `admin.example.com`), then run `goku install` (or restart the `goku` service) to update Caddy.

On Linux, CLI commands that manage the server (`install`, `update`, `add`, `list`, `deploy`, `restart`, `logs`, `remove`, `env`, `password`, `serve`) automatically re-run themselves through `sudo` when invoked as a non-root user, so you do not need to prefix every command with `sudo` (you may still be prompted for your sudo password). Internal entrypoints `goku run` and `goku schedule` never elevate.

To update an existing install, run `sudo goku update` (defaults to `main`) or `sudo goku update <tag>`. It downloads the source on the server, rebuilds the binary, replaces `/usr/local/bin/goku`, and runs the idempotent `goku install` to sync systemd units and restart Goku. Re-running `install.sh` still works for a fresh install.

For private repositories, Goku clones and builds as `root`. Run `goku ssh-key` to show an existing root key or generate `/root/.ssh/id_ed25519`, then add the printed public key to GitHub (account SSH keys or the repository's deploy key). You can also set a per-app `ssh_key = "/root/.ssh/some-key"` path. `goku install` and deploys automatically add GitHub's published host keys to `/root/.ssh/known_hosts`, and git falls back to `StrictHostKeyChecking=accept-new`.

## Security and existing servers

`goku install` is safe to re-run and does not reset an existing server:

- packages, Go, Node, bun, and the app user are only installed/created when missing
- an existing `goku.toml` is never overwritten (the admin password is only generated on first install)
- the Caddy import line is only appended once; existing Caddy sites are untouched
- firewall changes are additive: if UFW or firewalld is already active, Goku only ensures ports 80/443 are allowed; if no local firewall is active, it installs UFW, allows the detected SSH port(s) plus 80/443, and enables it
- set `manage_firewall = false` in `goku.toml` to leave firewall management to the provider

Goku deliberately does **not** create SSH users, edit `sshd_config`, or disable root/password login — those can lock you out and are likely already handled by your VPS provider or existing setup.

App processes run as `app_user` (default `www-data`) with their own release, storage, SQLite database, port, environment file, and systemd instances. The `goku` service itself runs as root because it manages systemd, Caddy, and `/srv/goku`; its API binds to `127.0.0.1` by default and requires the admin password when exposed through Caddy.

## Adding apps

Use the web UI at `http://your-server:9090` (or via SSH tunnel `ssh -L 9090:127.0.0.1:9090 root@your-server`) and click **Add app**, or use the CLI:

```shell
goku add my-app \
  --repo git@github.com:you/my-app.git \
  --branch main \
  --domain app.example.com \
  --services web,queue,scheduler,ssr \
  --env-file .env
```

Useful flags: `--port 8101` (otherwise the next free port from 8100 is assigned), `--ssr-port 13715` (otherwise the next free SSR port from 13714 is assigned), `--webhook-secret ...` (enables GitHub push auto-deploy at `https://<domain>/hooks/github/<app>`). `--env-file` can be repeated (or `-` to read stdin) and `--env KEY=VALUE` overrides values from the file. Use `goku env import <app> <file|->`, `goku env set <app> KEY=VALUE...`, and `goku env show <app>` to update env later; the web UI's add/edit form also has a `.env` file picker.

`goku add` fills production defaults into `goku.toml` (`APP_ENV=production`, `APP_DEBUG=false`, `INERTIA_SSR=false` unless `ssr` is selected, SQLite `DATABASE_URL`, database queue/cache/session, `SERVER_HOST=127.0.0.1`, `SERVER_PORT`, `APP_URL`, and a generated `APP_KEY` if missing). When `ssr` is selected, deploy forces `INERTIA_SSR=true` and `INERTIA_SSR_URL=http://127.0.0.1:<ssr_port>`. Edit everything in `goku.toml` or the UI; it is the single source of truth.

## Deploying

```shell
goku deploy my-app
```

A deploy:

1. Clones or fetches the configured branch into `apps/<app>`
2. Builds the frontend if `package.json` exists, detecting `bun.lock`, `pnpm-lock.yaml`, `yarn.lock`, or `package-lock.json` and running the `build` script (`build:ssr` when the `ssr` service is enabled, and fails if `bootstrap/ssr/app.js` is missing)
3. Builds the static Go binary (`CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`) using a shared Go cache
4. Copies `public/` into a new release directory, plus `bootstrap/ssr/` and `node_modules/` when `ssr` is enabled
5. Generates `shared/<app>/.env` from `goku.toml` and links `.env` + `storage/`
6. Runs `./app migrate --force` as the app user
7. Switches `current/<app>`, enables/restarts the selected systemd services (including `ssr`), updates Caddy, and keeps the 5 newest releases

For `ssr`, Goku runs `node bootstrap/ssr/app.js` in `current/<app>` as `app_user`. A small preload shim binds the renderer to `127.0.0.1` and the app's `ssr_port` (Laravel Go's default Vite setup otherwise hardcodes `0.0.0.0:13714`), so multiple apps can run SSR on one VPS.

Builds are serialized so two deploys do not compete for RAM on a small VPS. The old release keeps serving until the new one builds and migrates successfully.

## Running app commands

Run any command from your app binary as `app_user` in the current release (with `shared/<app>/.env` and `storage/` linked).

Short form:

```shell
goku my-app some:command --option=value
goku my-app migrate --force
goku my-app command arg1 arg2
```

Explicit form (useful when the app name matches a Goku command such as `list` or `logs`, or in scripts):

```shell
goku exec my-app -- some:command --option=value
goku exec my-app -- migrate --force
goku exec list -- queue:work --once
```

Arguments after the app name (or after `--`) are passed directly to `./app`. Stdin is not forwarded, so interactive prompts won't work; pass flags and arguments instead.

## Other commands

```shell
goku list
goku restart <app>
goku logs <app> [web|queue|scheduler|ssr] [lines]
goku env import <app> <file|->
goku env set <app> KEY=VALUE...
goku env show <app>
goku <app> <command> [args...] # run a console command as app_user
goku exec <app> -- <command...>
goku remove <app>              # keeps shared/<app>/storage and SQLite data
goku password [new-password]
goku ssh-key [path]            # show or generate the root SSH deploy key
goku schedule                  # used by cron; runs schedule:run for scheduler apps
goku version
goku update [ref]              # rebuild and update Goku from GitHub (default main)
```

## GitHub auto-deploy

In the app's edit form, set a webhook secret. Add a GitHub webhook to the repository:

- Payload URL: `https://<app-domain>/hooks/github/<app>`
- Content type: `application/json`
- Secret: the same webhook secret
- Event: push

Pushes to the configured branch trigger `goku deploy <app>` in the background. The signature is verified with HMAC-SHA256.

## Configuration reference

```toml
root = "/srv/goku"
listen = "127.0.0.1:9090"
domain = "admin.example.com"       # optional: expose the UI via Caddy
admin_password = "..."             # 0600 file; empty disables login
app_user = "www-data"
go_version = "1.27.4"              # used by goku install if Go is missing
node_major = "24"                  # used by goku install if Node is missing
manage_firewall = true             # false leaves firewall setup to the provider

[apps.my-app]
repo = "git@github.com:you/my-app.git"
branch = "main"
domain = "app.example.com"
port = 8100
ssr_port = 13714                   # only when "ssr" is in services
services = ["web", "queue", "scheduler"] # add "ssr" for Inertia SSR
webhook_secret = ""
ssh_key = ""                       # optional: private key path for SSH clones

[apps.my-app.env]
APP_ENV = "production"
APP_DEBUG = "false"
APP_KEY = "base64:..."
DATABASE_URL = "sqlite:storage/database.sqlite"
SOME_TOKEN = "..."
```

## Local development

```shell
go test ./...
go run . -c /tmp/goku.toml add demo --repo /path/to/repo --domain demo.example.com
GOKU_CONFIG=/tmp/goku.toml go run . serve
```

`goku install`, systemd, and Caddy operations require Linux and root. Building and the web UI work on macOS for development, though deploys there will differ in paths and service activation.
