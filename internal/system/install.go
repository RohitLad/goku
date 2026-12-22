package system

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/RohitLad/goku/internal/config"
)

const binPath = "/usr/local/bin/goku"

// Install prepares a bare Linux VPS for Goku: packages, Go, Node, Caddy,
// systemd units, cron, and the admin Caddy route.
func Install(ctx context.Context, cfg *config.Config, configPath string, log func(string)) error {
	if runtime.GOOS != "linux" {
		return errors.New("goku install only supports Linux servers")
	}
	if os.Geteuid() != 0 {
		return errors.New("run goku install as root (sudo)")
	}
	if log == nil {
		log = func(string) {}
	}

	if err := installPackages(ctx, log); err != nil {
		return err
	}
	if err := installGo(ctx, cfg, log); err != nil {
		return err
	}
	if err := installNode(ctx, cfg, log); err != nil {
		return err
	}
	installBun(ctx, log)
	enableCorepack(ctx, log)
	if err := ensureAppUser(cfg, log); err != nil {
		return err
	}
	if err := prepareRootDirs(cfg); err != nil {
		return err
	}
	log("Preparing Goku SSH identity")
	if _, _, created, err := EnsureSSHKey(cfg); err != nil {
		log("Warning: could not prepare SSH key: " + err.Error())
	} else if created {
		log("Generated SSH key at " + cfg.SSHKeyPath() + " (run 'goku ssh-key' to show it)")
	}
	if err := EnsureGitHubKnownHosts(ctx, cfg); err != nil {
		log("Warning: could not add GitHub SSH host keys: " + err.Error())
	}
	if err := copySelf(); err != nil {
		return err
	}
	if err := writeUnits(cfg, configPath); err != nil {
		return err
	}
	if err := writeCron(cfg, configPath); err != nil {
		return err
	}
	if err := ensureCaddyImport(); err != nil {
		return err
	}
	if err := WriteAdminCaddy(cfg, log); err != nil {
		return err
	}
	if err := writeAllAppCaddy(cfg); err != nil {
		return fmt.Errorf("writing app Caddy routes: %w", err)
	}
	ensureFirewall(ctx, cfg, log)
	runIgnored(ctx, log, "systemctl", "daemon-reload")
	runIgnored(ctx, log, "systemctl", "enable", "--now", "cron")
	runIgnored(ctx, log, "systemctl", "enable", "--now", "caddy")
	if err := ReloadCaddy(ctx, log); err != nil {
		log("Warning: could not reload Caddy yet: " + err.Error())
	}
	if err := systemctl(ctx, log, "enable", "goku.service"); err != nil {
		return err
	}
	if err := systemctl(ctx, log, "restart", "goku.service"); err != nil {
		return err
	}
	log("Goku is installed and running.")

	return nil
}

func installPackages(ctx context.Context, log func(string)) error {
	required := []struct {
		cmd string
		pkg string
	}{
		{"git", "git"},
		{"curl", "curl"},
		{"ssh", "openssh-client"},
		{"caddy", "caddy"},
		{"cron", "cron"},
		{"tar", "tar"},
		{"xz", "xz-utils"},
		{"unzip", "unzip"},
		{"sqlite3", "sqlite3"},
	}
	var missing []string
	for _, item := range required {
		if _, err := exec.LookPath(item.cmd); err != nil {
			missing = append(missing, item.pkg)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if _, err := exec.LookPath("apt-get"); err != nil {
		return fmt.Errorf("missing packages %s and apt-get is unavailable; install them manually", strings.Join(missing, ", "))
	}
	log("Installing packages: " + strings.Join(append([]string{"ca-certificates"}, missing...), " "))
	if err := runCmd(ctx, log, "", "apt-get", "update"); err != nil {
		return err
	}
	args := append([]string{"install", "-y"}, append([]string{"ca-certificates"}, missing...)...)
	cmd := exec.CommandContext(ctx, "apt-get", args...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	w := &lineWriter{fn: log}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return fmt.Errorf("apt-get install: %w", err)
	}
	if _, err := exec.LookPath("caddy"); err != nil {
		return errors.New("caddy was not installed by apt; add the Caddy repository and rerun goku install")
	}

	return nil
}

func installGo(ctx context.Context, cfg *config.Config, log func(string)) error {
	if out, err := exec.CommandContext(ctx, "go", "version").CombinedOutput(); err == nil {
		log("Go: " + strings.TrimSpace(string(out)))
		return nil
	}
	version := strings.TrimPrefix(cfg.GoVersion, "go")
	arch := runtime.GOARCH
	url := fmt.Sprintf("https://go.dev/dl/go%s.linux-%s.tar.gz", version, arch)
	log("Installing Go " + version)
	tmp, err := download(ctx, url)
	if err != nil {
		return fmt.Errorf("downloading Go: %w", err)
	}
	defer os.Remove(tmp)
	_ = os.RemoveAll("/usr/local/go")
	if err := runCmd(ctx, log, "", "tar", "-C", "/usr/local", "-xzf", tmp); err != nil {
		return err
	}
	for _, tool := range []string{"go", "gofmt"} {
		if err := symlinkForce(filepath.Join("/usr/local/go/bin", tool), filepath.Join("/usr/local/bin", tool)); err != nil {
			return err
		}
	}

	return nil
}

func installNode(ctx context.Context, cfg *config.Config, log func(string)) error {
	if out, err := exec.CommandContext(ctx, "node", "--version").CombinedOutput(); err == nil {
		log("Node: " + strings.TrimSpace(string(out)))
		return nil
	}
	major := "v" + strings.TrimPrefix(cfg.NodeMajor, "v") + "."
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://nodejs.org/dist/index.json", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching Node versions: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching Node versions: HTTP %d", resp.StatusCode)
	}
	var releases []struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return err
	}
	version := ""
	for _, release := range releases {
		if strings.HasPrefix(release.Version, major) {
			version = release.Version
			break
		}
	}
	if version == "" {
		return fmt.Errorf("no Node %s release found", cfg.NodeMajor)
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if arch == "" {
		return fmt.Errorf("unsupported architecture %s", runtime.GOARCH)
	}
	url := fmt.Sprintf("https://nodejs.org/dist/%s/node-%s-linux-%s.tar.xz", version, version, arch)
	log("Installing Node " + version)
	tmp, err := download(ctx, url)
	if err != nil {
		return fmt.Errorf("downloading Node: %w", err)
	}
	defer os.Remove(tmp)
	base := "/usr/local/lib/nodejs"
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	if err := runCmd(ctx, log, "", "tar", "-C", base, "-xJf", tmp); err != nil {
		return err
	}
	dir := filepath.Join(base, fmt.Sprintf("node-%s-linux-%s", version, arch))
	for _, tool := range []string{"node", "npm", "npx", "corepack"} {
		if err := symlinkForce(filepath.Join(dir, "bin", tool), filepath.Join("/usr/local/bin", tool)); err != nil {
			return err
		}
	}

	return nil
}

func installBun(ctx context.Context, log func(string)) {
	if _, err := exec.LookPath("bun"); err == nil {
		return
	}
	log("Installing bun (optional)")
	if err := runCmd(ctx, log, "", "sh", "-c", "curl -fsSL https://bun.sh/install | BUN_INSTALL=/usr/local bash"); err != nil {
		log("Warning: bun install failed; npm/pnpm apps still work: " + err.Error())
	}
}

func enableCorepack(ctx context.Context, log func(string)) {
	if _, err := exec.LookPath("corepack"); err == nil {
		if err := runCmd(ctx, log, "", "corepack", "enable"); err != nil {
			log("Warning: corepack enable failed: " + err.Error())
		}
	}
}

func ensureAppUser(cfg *config.Config, log func(string)) error {
	if _, err := user.Lookup(config.AppUser); err == nil {
		return nil
	}
	log("Creating user " + config.AppUser)
	return runCmd(context.Background(), log, "", "useradd", "--system", "--user-group", "--no-create-home", "--shell", "/usr/sbin/nologin", config.AppUser)
}

func prepareRootDirs(cfg *config.Config) error {
	for _, dir := range []string{
		cfg.Root,
		filepath.Join(cfg.Root, "apps"),
		filepath.Join(cfg.Root, "releases"),
		filepath.Join(cfg.Root, "shared"),
		filepath.Join(cfg.Root, "current"),
		cfg.CacheDir(),
		filepath.Join(cfg.CacheDir(), "home"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := os.Chmod(filepath.Join(cfg.Root, "apps"), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(cfg.SSHDir(), 0o700); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := ChownAppTree(cfg, cfg.CacheDir()); err != nil {
		return err
	}

	return nil
}

func copySelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	target, err := filepath.EvalSymlinks(binPath)
	if err == nil && target == exe {
		return nil
	}
	if exe == binPath {
		return nil
	}
	in, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := binPath + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}

	return os.Rename(tmp, binPath)
}

func writeUnits(cfg *config.Config, configPath string) error {
	units := map[string]string{
		"/etc/systemd/system/goku.service":      renderGokuUnit(cfg, configPath),
		"/etc/systemd/system/goku-app@.service": renderAppUnit(cfg),
	}
	for path, body := range units {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return err
		}
	}

	return nil
}

func renderGokuUnit(cfg *config.Config, configPath string) string {
	return fmt.Sprintf(`[Unit]
Description=Goku app manager
After=network-online.target caddy.service
Wants=network-online.target

[Service]
WorkingDirectory=%s
Environment=GOKU_CONFIG=%s
Environment=GOKU_ROOT=%s
ExecStart=%s serve
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
`, cfg.Root, configPath, cfg.Root, binPath)
}

func renderAppUnit(cfg *config.Config) string {
	return fmt.Sprintf(`[Unit]
Description=Goku app %%i
After=network-online.target
Wants=network-online.target

[Service]
User=%s
Group=%s
Environment=GOKU_ROOT=%s
ExecStart=%s run %%i
Restart=always
RestartSec=2
TimeoutStopSec=30
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictSUIDSGID=true

[Install]
WantedBy=multi-user.target
`, config.AppUser, config.AppUser, cfg.Root, binPath)
}

func writeCron(cfg *config.Config, configPath string) error {
	logFile := filepath.Join(cfg.Root, "schedule.log")
	body := fmt.Sprintf("SHELL=/bin/sh\nPATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin\n* * * * * root env GOKU_CONFIG='%s' %s schedule >> '%s' 2>&1\n",
		configPath, binPath, logFile)

	return os.WriteFile("/etc/cron.d/goku", []byte(body), 0o644)
}

func ensureCaddyImport() error {
	if err := os.MkdirAll("/etc/caddy", 0o755); err != nil {
		return err
	}
	const line = "import /etc/caddy/apps/*.caddy"
	data, err := os.ReadFile(Caddyfile)
	if errors.Is(err, os.ErrNotExist) {
		return os.WriteFile(Caddyfile, []byte(line+"\n"), 0o644)
	}
	if err != nil {
		return err
	}
	if strings.Contains(string(data), line) {
		return nil
	}
	next := strings.TrimRight(string(data), "\n") + "\n" + line + "\n"

	return os.WriteFile(Caddyfile, []byte(next), 0o644)
}

func download(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	tmp, err := os.CreateTemp("", "goku-download-*")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}

	return tmp.Name(), nil
}

func runCmd(ctx context.Context, log func(string), dir, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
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

func runIgnored(ctx context.Context, log func(string), name string, args ...string) {
	if err := runCmd(ctx, log, "", name, args...); err != nil {
		log("Warning: " + err.Error())
	}
}

func symlinkForce(target, link string) error {
	_ = os.Remove(link)
	return os.Symlink(target, link)
}

type firewallRunner interface {
	lookPath(name string) (string, error)
	combinedOutput(ctx context.Context, name string, args ...string) ([]byte, error)
	run(ctx context.Context, log func(string), name string, args ...string) error
}

type execFirewallRunner struct{}

func (execFirewallRunner) lookPath(name string) (string, error) { return exec.LookPath(name) }

func (execFirewallRunner) combinedOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func (execFirewallRunner) run(ctx context.Context, log func(string), name string, args ...string) error {
	return runCmd(ctx, log, "", name, args...)
}

func ensureFirewall(ctx context.Context, cfg *config.Config, log func(string)) {
	configureFirewall(ctx, cfg, log, execFirewallRunner{})
}

func configureFirewall(ctx context.Context, cfg *config.Config, log func(string), r firewallRunner) {
	if !cfg.FirewallEnabled() {
		log("Skipping firewall setup (manage_firewall = false)")
		return
	}
	if out, err := r.combinedOutput(ctx, "ufw", "status"); err == nil && strings.Contains(string(out), "Status: active") {
		log("UFW is active; ensuring HTTP and HTTPS are allowed")
		for _, args := range [][]string{{"allow", "80/tcp"}, {"allow", "443/tcp"}} {
			_ = r.run(ctx, log, "ufw", args...)
		}
		return
	}
	if out, err := r.combinedOutput(ctx, "firewall-cmd", "--state"); err == nil && strings.Contains(string(out), "running") {
		log("firewalld is active; ensuring HTTP and HTTPS are allowed")
		_ = r.run(ctx, log, "firewall-cmd", "--permanent", "--add-service=http")
		_ = r.run(ctx, log, "firewall-cmd", "--permanent", "--add-service=https")
		_ = r.run(ctx, log, "firewall-cmd", "--reload")
		return
	}
	if _, err := r.lookPath("ufw"); err != nil {
		if _, err := r.lookPath("apt-get"); err != nil {
			log("Warning: no ufw/firewalld found and apt-get is unavailable; configure a firewall manually")
			return
		}
		log("Installing ufw")
		if err := r.run(ctx, log, "apt-get", "install", "-y", "ufw"); err != nil {
			_ = r.run(ctx, log, "apt-get", "update")
			if err := r.run(ctx, log, "apt-get", "install", "-y", "ufw"); err != nil {
				log("Warning: could not install ufw: " + err.Error())
				return
			}
		}
	}
	log("Configuring UFW (SSH, HTTP, HTTPS)")
	_ = r.run(ctx, log, "ufw", "default", "deny", "incoming")
	_ = r.run(ctx, log, "ufw", "default", "allow", "outgoing")
	seen := map[int]bool{}
	for _, port := range sshPorts() {
		if seen[port] {
			continue
		}
		seen[port] = true
		_ = r.run(ctx, log, "ufw", "allow", fmt.Sprintf("%d/tcp", port))
	}
	for _, port := range []int{80, 443} {
		if seen[port] {
			continue
		}
		_ = r.run(ctx, log, "ufw", "allow", fmt.Sprintf("%d/tcp", port))
	}
	_ = r.run(ctx, log, "ufw", "--force", "enable")
}

func sshPorts() []int {
	files := []string{"/etc/ssh/sshd_config"}
	if matches, err := filepath.Glob("/etc/ssh/sshd_config.d/*.conf"); err == nil {
		files = append(files, matches...)
	}

	return sshPortsFrom(files)
}

func sshPortsFrom(files []string) []int {
	ports := []int{22}
	seen := map[int]bool{22: true}
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 2 || strings.ToLower(fields[0]) != "port" {
				continue
			}
			port, err := strconv.Atoi(fields[1])
			if err != nil || port < 1 || port > 65535 || seen[port] {
				continue
			}
			seen[port] = true
			ports = append(ports, port)
		}
		f.Close()
	}

	return ports
}
