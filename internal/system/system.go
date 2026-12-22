package system

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/RohitLad/goku/internal/config"
)

const (
	CaddyAppsDir = "/etc/caddy/apps"
	Caddyfile    = "/etc/caddy/Caddyfile"
	KeepReleases = 5
)

// Ops implements deploy.Ops using systemd, Caddy, and the local filesystem.
type Ops struct{}

func (Ops) WriteEnv(cfg *config.Config, app *config.App) error {
	return WriteEnvFile(cfg, app)
}

func (Ops) PrepareRelease(cfg *config.Config, app *config.App, release string) error {
	return PrepareRelease(cfg, app, release)
}

func (Ops) Migrate(ctx context.Context, cfg *config.Config, app *config.App, release string, log func(string)) error {
	return RunAsApp(ctx, cfg, release, log, filepath.Join(release, "app"), "migrate", "--force")
}

func (Ops) Activate(ctx context.Context, cfg *config.Config, app *config.App, release string, log func(string)) error {
	return Activate(ctx, cfg, app, release, log)
}

func (Ops) Prune(cfg *config.Config, app *config.App) error {
	return PruneReleases(cfg, app)
}

// UnitName returns the systemd unit instance for an app role.
func UnitName(app, role string) string {
	return "goku-app@" + app + "-" + role
}

// WriteEnvFile writes shared/<app>/.env from the configured app env.
func WriteEnvFile(cfg *config.Config, app *config.App) error {
	shared := cfg.SharedDir(app.Name)
	if err := os.MkdirAll(shared, 0o755); err != nil {
		return err
	}
	env := app.EffectiveEnv()
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=%s\n", key, dotenvValue(env[key]))
	}
	path := cfg.EnvFile(app.Name)
	tmp, err := os.CreateTemp(shared, ".env-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}

	return ChownApp(cfg, path)
}

func dotenvValue(value string) string {
	if value == "" {
		return ""
	}
	if strings.ContainsAny(value, " \t\n\r#\"'\\") {
		return strconv.Quote(value)
	}

	return value
}

// EnsureStorage creates the persistent storage skeleton for an app.
func EnsureStorage(cfg *config.Config, app *config.App) error {
	storage := cfg.StorageDir(app.Name)
	for _, dir := range []string{
		filepath.Join(storage, "app", "public"),
		filepath.Join(storage, "app", "private"),
		filepath.Join(storage, "framework", "sessions"),
		filepath.Join(storage, "framework", "cache"),
		filepath.Join(storage, "framework", "views"),
		filepath.Join(storage, "logs"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := WriteEnvFile(cfg, app); err != nil {
		return err
	}

	return ChownAppTree(cfg, cfg.SharedDir(app.Name))
}

// PrepareRelease links env and storage into a release and gives it to the app user.
func PrepareRelease(cfg *config.Config, app *config.App, release string) error {
	if err := EnsureStorage(cfg, app); err != nil {
		return err
	}
	for _, link := range []struct {
		path   string
		target string
	}{
		{filepath.Join(release, ".env"), cfg.EnvFile(app.Name)},
		{filepath.Join(release, "storage"), cfg.StorageDir(app.Name)},
	} {
		_ = os.Remove(link.path)
		if err := os.Symlink(link.target, link.path); err != nil {
			return err
		}
	}

	return SealRelease(cfg, release)
}

// Activate switches current to release, syncs systemd units, and updates Caddy.
func Activate(ctx context.Context, cfg *config.Config, app *config.App, release string, log func(string)) error {
	link := cfg.CurrentLink(app.Name)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	tmp := link + ".tmp"
	_ = os.Remove(tmp)
	if err := os.Symlink(release, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		return err
	}
	if err := SyncAppUnits(ctx, cfg, app, log); err != nil {
		return err
	}

	return ReconcileCaddy(ctx, cfg, app, log)
}

// SyncAppUnits enables and restarts selected roles, and disables removed ones.
func SyncAppUnits(ctx context.Context, cfg *config.Config, app *config.App, log func(string)) error {
	for _, role := range []string{config.ServiceWeb, config.ServiceQueue, config.ServiceSSR} {
		unit := UnitName(app.Name, role)
		if app.HasService(role) {
			if err := systemctl(ctx, log, "enable", unit); err != nil {
				return err
			}
			if err := systemctl(ctx, log, "restart", unit); err != nil {
				return err
			}
		} else {
			_ = systemctl(ctx, log, "disable", "--now", unit)
		}
	}

	return nil
}

// RestartApp restarts the enabled web, queue, and SSR units for an app.
func RestartApp(ctx context.Context, cfg *config.Config, app *config.App, log func(string)) error {
	for _, role := range []string{config.ServiceWeb, config.ServiceQueue, config.ServiceSSR} {
		if !app.HasService(role) {
			continue
		}
		if err := systemctl(ctx, log, "restart", UnitName(app.Name, role)); err != nil {
			return err
		}
	}

	return nil
}

// RemoveApp stops units, removes Caddy config and build artifacts, and keeps shared storage.
func RemoveApp(ctx context.Context, cfg *config.Config, name string, log func(string)) error {
	for _, role := range config.AllServices {
		_ = systemctl(ctx, log, "disable", "--now", UnitName(name, role))
	}
	_ = os.Remove(filepath.Join(CaddyAppsDir, name+".caddy"))
	if err := ReloadCaddy(ctx, log); err != nil {
		return err
	}
	_ = os.Remove(cfg.CurrentLink(name))
	for _, dir := range []string{cfg.AppDir(name), cfg.ReleasesDir(name)} {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}

	return nil
}

// ReconcileCaddy writes or removes the app's Caddy fragment and reloads Caddy.
func ReconcileCaddy(ctx context.Context, cfg *config.Config, app *config.App, log func(string)) error {
	if err := writeAppCaddy(CaddyAppsDir, cfg, app); err != nil {
		return err
	}

	return ReloadCaddy(ctx, log)
}

func writeAppCaddy(dir string, cfg *config.Config, app *config.App) error {
	path := filepath.Join(dir, app.Name+".caddy")
	if app.HasService(config.ServiceWeb) && app.Domain != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		body, err := renderAppCaddy(cfg, app)
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(body), 0o644)
	}

	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

func writeAllAppCaddy(cfg *config.Config) error {
	names := make([]string, 0, len(cfg.Apps))
	for name, app := range cfg.Apps {
		if app != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeAppCaddy(CaddyAppsDir, cfg, cfg.Apps[name]); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	return nil
}

func renderAppCaddy(cfg *config.Config, app *config.App) (string, error) {
	_, adminPort, err := splitListen(cfg.Listen)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf(`%s {
    handle /hooks/github/* {
        reverse_proxy 127.0.0.1:%s
    }
    handle {
        reverse_proxy 127.0.0.1:%d
    }
}
`, app.Domain, adminPort, app.Port), nil
}

// WriteAdminCaddy updates Goku's own admin domain fragment.
func WriteAdminCaddy(cfg *config.Config, log func(string)) error {
	path := filepath.Join(CaddyAppsDir, "goku-admin.caddy")
	if cfg.Domain == "" || strings.TrimSpace(cfg.AdminPassword) == "" {
		_ = os.Remove(path)
		return nil
	}
	if err := os.MkdirAll(CaddyAppsDir, 0o755); err != nil {
		return err
	}
	_, port, err := splitListen(cfg.Listen)
	if err != nil {
		return err
	}
	body := fmt.Sprintf("%s {\n    reverse_proxy 127.0.0.1:%s\n}\n", cfg.Domain, port)

	return os.WriteFile(path, []byte(body), 0o644)
}

func ReloadCaddy(ctx context.Context, log func(string)) error {
	return systemctl(ctx, log, "reload-or-restart", "caddy")
}

func systemctl(ctx context.Context, log func(string), args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	w := &lineWriter{fn: log}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}

	return nil
}

// PruneReleases keeps the newest KeepReleases releases and the current one.
func PruneReleases(cfg *config.Config, app *config.App) error {
	dir := cfg.ReleasesDir(app.Name)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	current, _ := filepath.EvalSymlinks(cfg.CurrentLink(app.Name))
	for i, name := range names {
		if i < KeepReleases {
			continue
		}
		path := filepath.Join(dir, name)
		if target, _ := filepath.EvalSymlinks(path); target != "" && target == current {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}

	return nil
}

// CurrentRelease returns the resolved current release directory for an app.
func CurrentRelease(cfg *config.Config, name string) (string, error) {
	target, err := filepath.EvalSymlinks(cfg.CurrentLink(name))
	if err != nil {
		return "", err
	}

	return target, nil
}

// RunSchedules runs schedule:run for every app with the scheduler service.
func RunSchedules(ctx context.Context, cfg *config.Config, log func(string)) error {
	var errs []error
	for name, app := range cfg.Apps {
		if app == nil || !app.HasService(config.ServiceScheduler) {
			continue
		}
		dir, err := CurrentRelease(cfg, name)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "app")); err != nil {
			continue
		}
		prefix := func(line string) {
			log(fmt.Sprintf("[%s] %s", name, line))
		}
		if err := RunAsApp(ctx, cfg, dir, prefix, filepath.Join(dir, "app"), "schedule:run"); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}

	return errors.Join(errs...)
}

// RunInstance is the systemd entrypoint: goku run <app>-<web|queue|schedule|ssr>.
func RunInstance(instance string) error {
	idx := strings.LastIndex(instance, "-")
	if idx <= 0 || idx == len(instance)-1 {
		return fmt.Errorf("invalid instance %q", instance)
	}
	app := instance[:idx]
	role := instance[idx+1:]
	root := os.Getenv("GOKU_ROOT")
	if root == "" {
		root = config.DefaultRoot
	}
	dir := filepath.Join(root, "current", app)
	if err := os.Chdir(dir); err != nil {
		return err
	}
	if role == config.ServiceSSR {
		return runSSRInstance(root, app, dir)
	}
	exe := filepath.Join(dir, "app")
	var args []string
	switch role {
	case config.ServiceWeb:
	case config.ServiceQueue:
		args = []string{"queue:work"}
	case config.ServiceScheduler:
		args = []string{"schedule:run"}
	default:
		return fmt.Errorf("unknown role %q", role)
	}

	return syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
}

// AppLogs returns recent logs for an app role.
func AppLogs(ctx context.Context, cfg *config.Config, name, role string, lines int) (string, error) {
	if lines <= 0 || lines > 2000 {
		lines = 200
	}
	switch role {
	case config.ServiceWeb, config.ServiceQueue, config.ServiceSSR:
		args := []string{"-u", UnitName(name, role), "-n", strconv.Itoa(lines), "--no-pager", "-q", "-o", "cat"}
		if since := logClearSince(cfg, name, role); since != "" {
			args = append(args, "--since", since)
		}
		cmd := exec.CommandContext(ctx, "journalctl", args...)
		out, err := cmd.CombinedOutput()
		if err != nil && len(out) == 0 {
			return "", fmt.Errorf("journalctl: %w", err)
		}
		return string(out), nil
	case config.ServiceScheduler:
		return scheduleLogs(cfg, name, lines), nil
	default:
		return "", fmt.Errorf("unknown log role %q", role)
	}
}

// ClearAppLogs hides/removes existing logs for an app role.
func ClearAppLogs(cfg *config.Config, name, role string) error {
	switch role {
	case config.ServiceWeb, config.ServiceQueue, config.ServiceSSR:
		dir := filepath.Join(cfg.Root, ".logs-cleared")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		path := logClearMarkerPath(cfg, name, role)
		tmp, err := os.CreateTemp(dir, ".marker-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		defer os.Remove(tmpName)
		if err := tmp.Chmod(0o600); err != nil {
			tmp.Close()
			return err
		}
		if _, err := tmp.WriteString(time.Now().UTC().Format(time.RFC3339Nano) + "\n"); err != nil {
			tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		return os.Rename(tmpName, path)
	case config.ServiceScheduler:
		path := filepath.Join(cfg.Root, "schedule.log")
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		prefix := "[" + name + "] "
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		var kept []string
		for _, line := range lines {
			if line == "" || strings.Contains(line, prefix) {
				continue
			}
			kept = append(kept, line)
		}
		content := ""
		if len(kept) > 0 {
			content = strings.Join(kept, "\n") + "\n"
		}
		if content == string(data) {
			return nil
		}
		mode := os.FileMode(0o644)
		if info, statErr := os.Stat(path); statErr == nil {
			mode = info.Mode().Perm()
		}
		tmp, err := os.CreateTemp(cfg.Root, ".schedule-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		defer os.Remove(tmpName)
		if _, err := tmp.WriteString(content); err != nil {
			tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		if err := os.Chmod(tmpName, mode); err != nil {
			return err
		}
		return os.Rename(tmpName, path)
	default:
		return fmt.Errorf("unknown log role %q", role)
	}
}

func logClearMarkerPath(cfg *config.Config, name, role string) string {
	return filepath.Join(cfg.Root, ".logs-cleared", name+"-"+role)
}

func logClearSince(cfg *config.Config, name, role string) string {
	data, err := os.ReadFile(logClearMarkerPath(cfg, name, role))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func scheduleLogs(cfg *config.Config, name string, lines int) string {
	data, err := os.ReadFile(filepath.Join(cfg.Root, "schedule.log"))
	if err != nil {
		return ""
	}
	prefix := "[" + name + "] "
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	filtered := make([]string, 0, lines)
	for _, line := range all {
		if strings.Contains(line, prefix) {
			filtered = append(filtered, line)
		}
	}
	if len(filtered) > lines {
		filtered = filtered[len(filtered)-lines:]
	}

	return strings.Join(filtered, "\n")
}

// SystemStatus returns systemd status for each configured role.
func SystemStatus(ctx context.Context, cfg *config.Config, app *config.App) map[string]string {
	status := map[string]string{}
	for _, role := range []string{config.ServiceWeb, config.ServiceQueue, config.ServiceSSR} {
		if !app.HasService(role) {
			status[role] = "disabled"
			continue
		}
		cmd := exec.CommandContext(ctx, "systemctl", "is-active", UnitName(app.Name, role))
		out, _ := cmd.CombinedOutput()
		value := strings.TrimSpace(string(out))
		if value == "" {
			value = "unknown"
		}
		status[role] = value
	}
	if app.HasService(config.ServiceScheduler) {
		status[config.ServiceScheduler] = "cron"
	} else {
		status[config.ServiceScheduler] = "disabled"
	}

	return status
}

// RunAsApp runs a command as the app runtime user in dir.
func RunAsApp(ctx context.Context, cfg *config.Config, dir string, log func(string), name string, args ...string) error {
	return RunAsAppEnv(ctx, cfg, dir, os.Environ(), log, name, args...)
}

// RunAsAppEnv runs a command as the app runtime user with a specific environment.
func RunAsAppEnv(ctx context.Context, cfg *config.Config, dir string, env []string, log func(string), name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = env
	if uid, gid, ok, err := appOwner(); err != nil {
		return err
	} else if ok {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
	}
	w := &lineWriter{fn: log}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}

	return nil
}

func appOwner() (uid, gid int, ok bool, err error) {
	if os.Geteuid() != 0 {
		return 0, 0, false, nil
	}
	u, err := user.Lookup(config.AppUser)
	if err != nil {
		return 0, 0, false, fmt.Errorf("looking up app user %q: %w", config.AppUser, err)
	}
	uid, err = strconv.Atoi(u.Uid)
	if err != nil {
		return 0, 0, false, err
	}
	gid, err = strconv.Atoi(u.Gid)
	if err != nil {
		return 0, 0, false, err
	}

	return uid, gid, true, nil
}

// ChownApp changes ownership of path to the app runtime user.
func ChownApp(cfg *config.Config, path string) error {
	uid, gid, ok, err := appOwner()
	if err != nil || !ok {
		return err
	}

	return os.Lchown(path, uid, gid)
}

// ChownAppTree recursively changes ownership of path to the app runtime user.
func ChownAppTree(cfg *config.Config, path string) error {
	uid, gid, ok, err := appOwner()
	if err != nil || !ok {
		return err
	}
	return filepath.WalkDir(path, func(p string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := os.Lchown(p, uid, gid); err != nil {
			return err
		}
		return nil
	})
}

// SealRelease makes release files root-owned and read-only for the app runtime user.
func SealRelease(cfg *config.Config, release string) error {
	_, gid, ok, err := appOwner()
	if err != nil {
		return err
	}
	return filepath.WalkDir(release, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if ok {
				return os.Lchown(path, 0, gid)
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if ok {
			if err := os.Lchown(path, 0, gid); err != nil {
				return err
			}
		}
		mode := os.FileMode(0o644)
		if entry.IsDir() || info.Mode().Perm()&0o111 != 0 {
			mode = 0o755
		}
		return os.Chmod(path, mode)
	})
}

func splitListen(listen string) (host, port string, err error) {
	idx := strings.LastIndex(listen, ":")
	if idx < 0 {
		return "", "", fmt.Errorf("invalid listen address %q", listen)
	}

	return listen[:idx], listen[idx+1:], nil
}

// Services returns the canonical service list for validation messages.
func Services() []string {
	return slices.Clone(config.AllServices)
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
		i := strings.IndexByte(string(w.buf), '\n')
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
