package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/system"
)

// Ops are the server-side actions a deploy performs after building.
type Ops interface {
	WriteEnv(cfg *config.Config, app *config.App) error
	PrepareRelease(cfg *config.Config, app *config.App, release string) error
	Migrate(ctx context.Context, cfg *config.Config, app *config.App, release string, log func(string)) error
	Activate(ctx context.Context, cfg *config.Config, app *config.App, release string, log func(string)) error
	Prune(cfg *config.Config, app *config.App) error
}

// Deployer pulls, builds, and activates an app release.
type Deployer struct {
	Cfg *config.Config
	Ops Ops
	Log func(string)
}

var buildMu sync.Mutex

func (d *Deployer) logf(format string, args ...any) {
	if d.Log == nil {
		return
	}
	d.Log(fmt.Sprintf(format, args...))
}

// Deploy builds the app's configured branch and activates the new release.
func (d *Deployer) Deploy(ctx context.Context, name string) (release string, err error) {
	app, ok := d.Cfg.Apps[name]
	if !ok {
		return "", fmt.Errorf("app %s not found", name)
	}
	if d.Ops == nil {
		d.Ops = system.Ops{}
	}
	if d.Log == nil {
		d.Log = func(string) {}
	}

	buildMu.Lock()
	defer buildMu.Unlock()

	if err := d.ensureDirs(app); err != nil {
		return "", err
	}
	if strings.HasPrefix(app.Repo, "git@") || strings.HasPrefix(app.Repo, "ssh://") {
		if _, _, created, err := system.EnsureSSHKey(d.Cfg); err != nil {
			d.logf("Warning: could not prepare SSH key: %v", err)
		} else if created {
			d.logf("Generated SSH key at %s; run 'goku ssh-key' and add it to GitHub", d.Cfg.SSHKeyPath())
		}
		if err := system.EnsureGitHubKnownHosts(ctx, d.Cfg); err != nil {
			d.logf("Warning: could not add GitHub SSH host keys: %v", err)
		}
	}
	d.logf("Deploying %s (%s @ %s)", name, app.Repo, app.Branch)
	commit, err := d.syncRepo(ctx, app)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	version := now.Format("20060102-150405") + fmt.Sprintf("-%03d", now.Nanosecond()/1e6) + "-" + commit
	releaseDir := filepath.Join(d.Cfg.ReleasesDir(name), version)
	release = releaseDir
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		return "", err
	}
	activated := false
	defer func() {
		if activated {
			return
		}
		if link, linkErr := os.Readlink(d.Cfg.CurrentLink(name)); linkErr == nil && filepath.Clean(link) == filepath.Clean(releaseDir) {
			return
		}
		_ = os.RemoveAll(releaseDir)
	}()

	buildDir := filepath.Join(d.Cfg.CacheDir(), "build", app.Name+"-"+version)
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(buildDir)
	if err := copyDir(d.Cfg.AppDir(app.Name), buildDir); err != nil {
		return "", fmt.Errorf("copying checkout to build dir: %w", err)
	}
	if err := system.ChownAppTree(d.Cfg, buildDir); err != nil {
		return "", fmt.Errorf("chowning build dir: %w", err)
	}
	if err := d.buildFrontend(ctx, app, buildDir); err != nil {
		return "", err
	}
	if err := d.buildGo(ctx, app, buildDir); err != nil {
		return "", err
	}
	if err := copyFile(filepath.Join(buildDir, "app"), filepath.Join(release, "app"), 0o755); err != nil {
		return "", fmt.Errorf("copying app binary: %w", err)
	}
	if err := copyPublic(buildDir, release); err != nil {
		return "", err
	}
	if app.HasService(config.ServiceSSR) {
		if err := copySSR(buildDir, release); err != nil {
			return "", err
		}
	}
	if err := d.Ops.WriteEnv(d.Cfg, app); err != nil {
		return "", fmt.Errorf("writing env: %w", err)
	}
	if err := d.Ops.PrepareRelease(d.Cfg, app, release); err != nil {
		return "", fmt.Errorf("preparing release: %w", err)
	}
	d.logf("Running migrations")
	if err := d.Ops.Migrate(ctx, d.Cfg, app, release, d.Log); err != nil {
		return "", fmt.Errorf("migrations: %w", err)
	}
	d.logf("Activating release %s", version)
	if err := d.Ops.Activate(ctx, d.Cfg, app, release, d.Log); err != nil {
		return "", fmt.Errorf("activating release: %w", err)
	}
	activated = true
	if err := d.Ops.Prune(d.Cfg, app); err != nil {
		d.logf("Warning: pruning old releases: %v", err)
	}
	d.logf("Deployed %s %s", name, version)

	return release, nil
}

func (d *Deployer) ensureDirs(app *config.App) error {
	for _, dir := range []string{
		d.Cfg.Root,
		filepath.Join(d.Cfg.Root, "apps"),
		d.Cfg.ReleasesDir(app.Name),
		d.Cfg.SharedDir(app.Name),
		filepath.Join(d.Cfg.Root, "current"),
		d.Cfg.CacheDir(),
		filepath.Join(d.Cfg.CacheDir(), "home"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	for _, dir := range []string{d.Cfg.CacheDir(), filepath.Join(d.Cfg.CacheDir(), "home")} {
		if err := system.ChownApp(d.Cfg, dir); err != nil {
			return err
		}
	}

	return nil
}

func (d *Deployer) syncRepo(ctx context.Context, app *config.App) (string, error) {
	repoDir := d.Cfg.AppDir(app.Name)
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); errors.Is(err, os.ErrNotExist) {
		d.logf("Cloning %s", app.Repo)
		if err := os.MkdirAll(filepath.Dir(repoDir), 0o755); err != nil {
			return "", err
		}
		if err := d.run(ctx, d.Cfg.Root, d.gitEnv(), "git", "clone", "--branch", app.Branch, app.Repo, repoDir); err != nil {
			return "", fmt.Errorf("clone: %w%s", err, sshRepoHint(app))
		}
	} else if err != nil {
		return "", err
	} else {
		d.logf("Fetching %s (%s)", app.Repo, app.Branch)
		if err := d.run(ctx, repoDir, nil, "git", "remote", "set-url", "origin", app.Repo); err != nil {
			_ = d.run(ctx, repoDir, nil, "git", "remote", "add", "origin", app.Repo)
		}
		if err := d.run(ctx, repoDir, d.gitEnv(), "git", "fetch", "--prune", "origin", app.Branch); err != nil {
			return "", fmt.Errorf("fetch: %w%s", err, sshRepoHint(app))
		}
		if err := d.run(ctx, repoDir, nil, "git", "checkout", "-q", "-B", app.Branch, "FETCH_HEAD"); err != nil {
			return "", fmt.Errorf("checkout: %w", err)
		}
		if err := d.run(ctx, repoDir, nil, "git", "reset", "-q", "--hard", "FETCH_HEAD"); err != nil {
			return "", fmt.Errorf("reset: %w", err)
		}
		if err := d.run(ctx, repoDir, nil, "git", "clean", "-fdq"); err != nil {
			return "", fmt.Errorf("clean: %w", err)
		}
	}
	commit, err := d.capture(ctx, repoDir, "git", "rev-parse", "--short=12", "HEAD")
	if err != nil {
		return "", fmt.Errorf("resolve commit: %w", err)
	}

	return strings.TrimSpace(commit), nil
}

func (d *Deployer) buildFrontend(ctx context.Context, app *config.App, repoDir string) error {
	pkgPath := filepath.Join(repoDir, "package.json")
	data, err := os.ReadFile(pkgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return fmt.Errorf("reading package.json: %w", err)
	}
	pm, err := detectPackageManager(repoDir)
	if err != nil {
		return err
	}
	d.logf("Installing frontend dependencies with %s", pm.name)
	if err := d.runTool(ctx, repoDir, pm, pm.install...); err != nil {
		return fmt.Errorf("installing dependencies: %w", err)
	}
	script := ""
	buildArgs := pm.build
	if app.HasService(config.ServiceSSR) && pkg.Scripts["build:ssr"] != "" {
		script = "build:ssr"
		buildArgs = []string{"run", script}
	} else if pkg.Scripts["build"] != "" {
		script = "build"
	}
	if script != "" {
		d.logf("Building frontend (%s)", script)
		if err := d.runTool(ctx, repoDir, pm, buildArgs...); err != nil {
			return fmt.Errorf("building frontend: %w", err)
		}
	}
	if app.HasService(config.ServiceSSR) {
		if _, err := os.Stat(filepath.Join(repoDir, "bootstrap", "ssr", "app.js")); err != nil {
			return fmt.Errorf("ssr service requires bootstrap/ssr/app.js after build: %w", err)
		}
	}

	return nil
}

type packageManager struct {
	name    string
	binary  string
	prefix  []string
	install []string
	build   []string
}

func detectPackageManager(repoDir string) (packageManager, error) {
	return detectPackageManagerWith(repoDir, exec.LookPath)
}

func detectPackageManagerWith(repoDir string, lookPath func(string) (string, error)) (packageManager, error) {
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(repoDir, name))
		return err == nil
	}
	require := func(binary string) error {
		if _, err := lookPath(binary); err != nil {
			return fmt.Errorf("%s is required to build this app; run 'goku install'", binary)
		}
		return nil
	}
	switch {
	case exists("bun.lock") || exists("bun.lockb"):
		if err := require("bun"); err != nil {
			return packageManager{}, err
		}
		return packageManager{name: "bun", binary: "bun", install: []string{"install", "--frozen-lockfile"}, build: []string{"run", "build"}}, nil
	case exists("pnpm-lock.yaml"):
		if _, err := lookPath("pnpm"); err == nil {
			return packageManager{name: "pnpm", binary: "pnpm", install: []string{"install", "--frozen-lockfile"}, build: []string{"run", "build"}}, nil
		}
		if err := require("corepack"); err != nil {
			return packageManager{}, err
		}
		return packageManager{name: "pnpm", binary: "corepack", prefix: []string{"pnpm"}, install: []string{"install", "--frozen-lockfile"}, build: []string{"run", "build"}}, nil
	case exists("yarn.lock"):
		if err := require("yarn"); err != nil {
			return packageManager{}, err
		}
		return packageManager{name: "yarn", binary: "yarn", install: []string{"install", "--frozen-lockfile"}, build: []string{"run", "build"}}, nil
	case exists("package-lock.json"):
		if err := require("npm"); err != nil {
			return packageManager{}, err
		}
		return packageManager{name: "npm", binary: "npm", install: []string{"ci"}, build: []string{"run", "build"}}, nil
	default:
		if err := require("npm"); err != nil {
			return packageManager{}, err
		}
		return packageManager{name: "npm", binary: "npm", install: []string{"install"}, build: []string{"run", "build"}}, nil
	}
}

func (d *Deployer) runTool(ctx context.Context, dir string, pm packageManager, args ...string) error {
	all := append(append([]string(nil), pm.prefix...), args...)

	return d.runApp(ctx, dir, d.buildEnv(), pm.binary, all...)
}

func (d *Deployer) runApp(ctx context.Context, dir string, env []string, name string, args ...string) error {
	d.logf("$ %s %s", name, strings.Join(args, " "))
	log := func(line string) { d.logf("%s", line) }

	return system.RunAsAppEnv(ctx, d.Cfg, dir, env, log, name, args...)
}

func (d *Deployer) buildGo(ctx context.Context, app *config.App, repoDir string) error {
	if _, err := os.Stat(filepath.Join(repoDir, "go.mod")); err != nil {
		return errors.New("no go.mod found in repository root")
	}
	d.logf("Building Go binary (%s/%s)", runtime.GOOS, runtime.GOARCH)
	bin := filepath.Join(repoDir, "app")
	if err := d.runApp(ctx, repoDir, d.buildEnv(), "go", "build", "-trimpath", "-ldflags=-s -w", "-o", bin, "."); err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	return nil
}

func (d *Deployer) gitEnv() []string {
	cmd := "ssh -i " + shellQuote(d.Cfg.SSHKeyPath()) +
		" -o IdentitiesOnly=yes" +
		" -o UserKnownHostsFile=" + shellQuote(d.Cfg.SSHKnownHostsPath()) +
		" -o StrictHostKeyChecking=accept-new" +
		" -o BatchMode=yes"
	return append(os.Environ(), "GIT_SSH_COMMAND="+cmd)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func sshRepoHint(app *config.App) string {
	if strings.HasPrefix(app.Repo, "git@") || strings.HasPrefix(app.Repo, "ssh://") {
		return " (SSH auth failed: run 'goku ssh-key' and add the printed key to GitHub)"
	}

	return ""
}

func (d *Deployer) buildEnv() []string {
	cache := d.Cfg.CacheDir()
	return append(os.Environ(),
		"HOME="+filepath.Join(cache, "home"),
		"GOCACHE="+filepath.Join(cache, "go-build"),
		"GOMODCACHE="+filepath.Join(cache, "go-mod"),
		"npm_config_cache="+filepath.Join(cache, "npm"),
		"BUN_INSTALL_CACHE_DIR="+filepath.Join(cache, "bun"),
		"CGO_ENABLED=0",
	)
}

func copyPublic(repoDir, release string) error {
	src := filepath.Join(repoDir, "public")
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return copyDir(src, filepath.Join(release, "public"))
}

func copySSR(repoDir, release string) error {
	for _, name := range []string{"bootstrap/ssr", "node_modules"} {
		src := filepath.Join(repoDir, filepath.FromSlash(name))
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("copying %s into release: %w", name, err)
		}
		if err := copyDir(src, filepath.Join(release, filepath.FromSlash(name))); err != nil {
			return fmt.Errorf("copying %s into release: %w", name, err)
		}
	}

	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}

	return out.Close()
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			in.Close()
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		in.Close()
		if copyErr != nil {
			out.Close()
			return copyErr
		}

		return out.Close()
	})
}

func (d *Deployer) run(ctx context.Context, dir string, env []string, name string, args ...string) error {
	if env == nil {
		env = os.Environ()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(env, "GIT_TERMINAL_PROMPT=0")
	w := &lineWriter{fn: func(line string) { d.logf("%s", line) }}
	cmd.Stdout = w
	cmd.Stderr = w
	d.logf("$ %s %s", name, strings.Join(args, " "))
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}

	return nil
}

func (d *Deployer) capture(ctx context.Context, dir string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", errors.New(strings.TrimSpace(out.String()))
	}

	return out.String(), nil
}

type lineWriter struct {
	mu  sync.Mutex
	buf []byte
	fn  func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:i]), "\r")
		w.buf = w.buf[i+1:]
		if line != "" && w.fn != nil {
			w.fn(line)
		}
	}

	return len(p), nil
}

func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		if line := strings.TrimRight(string(w.buf), "\r\n"); line != "" && w.fn != nil {
			w.fn(line)
		}
		w.buf = nil
	}
}
