package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/deploy"
	"github.com/RohitLad/goku/internal/server"
	"github.com/RohitLad/goku/internal/system"
)

func main() {
	ensureSystemPath()
	configPath := os.Getenv("GOKU_CONFIG")
	if configPath == "" {
		configPath = config.DefaultConfig
	}
	args := os.Args[1:]
	if len(args) >= 2 && (args[0] == "-c" || args[0] == "--config") {
		configPath = args[1]
		args = args[2:]
	}
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	if err := elevateIfNeeded(configPath, args); err != nil {
		fmt.Fprintln(os.Stderr, "goku:", err)
		os.Exit(1)
	}

	var err error
	switch args[0] {
	case "install":
		err = cmdInstall(configPath)
	case "serve":
		err = cmdServe(configPath)
	case "add":
		err = cmdAdd(configPath, args[1:])
	case "list":
		err = cmdList(configPath)
	case "deploy":
		err = cmdDeploy(configPath, args[1:])
	case "restart":
		err = cmdRestart(configPath, args[1:])
	case "logs":
		err = cmdLogs(configPath, args[1:])
	case "remove":
		err = cmdRemove(configPath, args[1:])
	case "env":
		err = cmdEnv(configPath, args[1:])
	case "exec":
		err = cmdExec(configPath, args[1:])
	case "schedule":
		err = cmdSchedule(configPath)
	case "run":
		if len(args) != 2 {
			err = errors.New("usage: goku run <app>-<web|queue|schedule|ssr>")
		} else {
			err = system.RunInstance(args[1])
		}
	case "password":
		err = cmdPassword(configPath, args[1:])
	case "domain":
		err = cmdDomain(configPath, args[1:])
	case "ssh-key":
		err = cmdSSHKey(configPath, args[1:])
	case "version":
		fmt.Println(versionString())
	case "update":
		err = cmdUpdate(configPath, args[1:])
	case "help", "-h", "--help":
		usage()
	default:
		appErr := runAppCommand(configPath, args[0], args[1:])
		if errors.Is(appErr, errAppNotFound) {
			usage()
			os.Exit(2)
		}
		err = appErr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "goku:", err)
		os.Exit(1)
	}
}

func commandRequiresRoot(command string) bool {
	switch command {
	case "run", "schedule", "version", "help", "-h", "--help":
		return false
	default:
		return true
	}
}

func elevateIfNeeded(configPath string, args []string) error {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 || len(args) == 0 {
		return nil
	}
	if !commandRequiresRoot(args[0]) {
		return nil
	}
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	elevated := append([]string{"-c", configPath}, args...)
	execArgs := append([]string{"sudo", "--", exe}, elevated...)
	if err := syscall.Exec(sudo, execArgs, os.Environ()); err != nil {
		return fmt.Errorf("elevating with sudo: %w", err)
	}

	return nil
}

func ensureSystemPath() {
	parts := strings.Split(os.Getenv("PATH"), ":")
	changed := false
	for _, dir := range []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		found := false
		for _, part := range parts {
			if part == dir {
				found = true
				break
			}
		}
		if !found {
			parts = append(parts, dir)
			changed = true
		}
	}
	if changed {
		_ = os.Setenv("PATH", strings.Join(parts, ":"))
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `goku - lightweight deployer for Laravel for Go apps

Usage:
  goku install                          prepare this VPS (Caddy, Go, Node, systemd, cron)
  goku serve                            run the web UI and API
  goku add <name> --repo <url> [flags]  add an app (flags: --branch, --domain, --port, --ssr-port, --services, --env-file, --env, --webhook-secret)
  goku list                             list apps
  goku deploy <name>                    pull, build, migrate, and activate an app
  goku restart <name>                   restart web, queue, and SSR services
  goku logs <name> [role] [lines]       show web, queue, scheduler, or ssr logs
  goku env import <app> <file|->        merge KEY=VALUE pairs from a .env file
  goku env set <app> KEY=VALUE...       set environment values for an app
  goku env show <app>                   print an app's environment values
  goku <app> <command> [args...]        run an app console command as goku-app
  goku exec <app> -- <command...>       explicit form of the above
  goku remove <name>                    remove an app (shared storage is kept)
  goku password [new-password]          set or generate the admin password
  goku domain [domain|--clear]          show, set, or clear the admin UI domain
  goku ssh-key                          show or generate Goku's SSH deploy key for private repos
  goku schedule                         run schedule:run for scheduler apps (cron)
  goku version                          print the Goku version
  goku update [ref]                     rebuild and update Goku from GitHub (default main)

Global flag: -c, --config <path> (default /srv/goku/goku.toml or GOKU_CONFIG)
`)
}

func loadConfig(path string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("config %s not found; run 'goku install' first", path)
	}
	return cfg, err
}

func logLine(line string) {
	fmt.Printf("%s %s\n", time.Now().Format("15:04:05"), line)
}

func cmdInstall(configPath string) error {
	cfg, err := config.Load(configPath)
	created := false
	providedPassword := false
	if errors.Is(err, os.ErrNotExist) {
		domain, password := "", ""
		if tty, ttyErr := os.OpenFile("/dev/tty", os.O_RDWR, 0); ttyErr == nil {
			defer tty.Close()
			fmt.Fprintln(tty, "First-time Goku setup (press Enter to accept the default):")
			domain, password = promptAdminUI(bufio.NewReader(tty), tty, newHiddenReader(tty, tty))
		} else if isTerminal(os.Stdin) {
			fmt.Println("First-time Goku setup (press Enter to accept the default):")
			domain, password = promptAdminUI(bufio.NewReader(os.Stdin), os.Stdout, readVisibleLine)
		}
		providedPassword = strings.TrimSpace(password) != ""
		cfg, err = config.Create(configPath, domain, password)
		if err != nil {
			return err
		}
		created = true
	} else if err != nil {
		return err
	}
	if created {
		fmt.Printf("Created %s\n", configPath)
		if cfg.AdminPassword != "" && !providedPassword {
			fmt.Printf("Admin password: %s\n", cfg.AdminPassword)
		}
	}
	if err := system.Install(context.Background(), cfg, configPath, logLine); err != nil {
		return err
	}
	if cfg.Domain != "" {
		fmt.Printf("Dashboard: https://%s (local: http://%s)\n", cfg.Domain, cfg.Listen)
	} else {
		fmt.Printf("Dashboard: http://%s (loopback only; use an SSH tunnel)\n", cfg.Listen)
	}
	fmt.Printf("Config: %s\n", configPath)

	return nil
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// promptAdminUI asks for the first-install admin settings. Blank answers are
// returned empty so the caller can fall back to loopback-only and a generated
// password.
func promptAdminUI(r *bufio.Reader, out io.Writer, readPassword func(*bufio.Reader) string) (domain, password string) {
	fmt.Fprint(out, "Admin UI domain (optional; leave blank to keep loopback-only): ")
	domain = strings.TrimSpace(readPromptLine(r))
	fmt.Fprint(out, "Admin password (leave blank to generate one): ")
	password = strings.TrimSpace(readPassword(r))

	return domain, password
}

func readPromptLine(r *bufio.Reader) string {
	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimRight(line, "\r\n")
}

func readVisibleLine(r *bufio.Reader) string {
	return readPromptLine(r)
}

func newHiddenReader(tty *os.File, out io.Writer) func(*bufio.Reader) string {
	return func(r *bufio.Reader) string {
		cmd := exec.Command("stty", "-echo")
		cmd.Stdin = tty
		hidden := cmd.Run() == nil
		if hidden {
			defer func() {
				restore := exec.Command("stty", "echo")
				restore.Stdin = tty
				_ = restore.Run()
				fmt.Fprintln(out)
			}()
		}
		return readPromptLine(r)
	}
}

func cmdServe(configPath string) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if err := system.WriteAdminCaddy(cfg, logLine); err != nil {
			log.Printf("warning: admin Caddy route: %v", err)
		} else if err := system.ReloadCaddy(context.Background(), logLine); err != nil {
			log.Printf("warning: reload Caddy: %v", err)
		}
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.New(configPath).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("goku listening on http://%s", cfg.Listen)

	return srv.ListenAndServe()
}

type envFlags []string

func (e *envFlags) String() string { return strings.Join(*e, ",") }
func (e *envFlags) Set(value string) error {
	*e = append(*e, value)
	return nil
}

func cmdAdd(configPath string, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goku add <name> --repo <url> [flags]")
	}
	name := ""
	if !strings.HasPrefix(args[0], "-") {
		name = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	repo := fs.String("repo", "", "git repository URL")
	branch := fs.String("branch", "main", "git branch")
	domain := fs.String("domain", "", "public domain (required for web service)")
	port := fs.Int("port", 0, "localhost port (0 picks the next free port)")
	ssrPort := fs.Int("ssr-port", 0, "SSR renderer port (0 picks the next free port)")
	services := fs.String("services", "web,queue,scheduler", "comma-separated services: web,queue,scheduler,ssr")
	webhookSecret := fs.String("webhook-secret", "", "GitHub webhook secret")
	var env envFlags
	fs.Var(&env, "env", "KEY=VALUE (repeatable)")
	var envFiles envFlags
	fs.Var(&envFiles, "env-file", "dotenv file to import (repeatable; - reads stdin)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if name == "" && fs.NArg() > 0 {
		name = fs.Arg(0)
	}
	if name == "" {
		return errors.New("app name is required")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	envMap, err := loadEnvInputs(envFiles)
	if err != nil {
		return err
	}
	for _, item := range env {
		key, value, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return fmt.Errorf("invalid --env %q: expected KEY=VALUE", item)
		}
		envMap[strings.TrimSpace(key)] = value
	}
	app := &config.App{
		Name:          name,
		Repo:          *repo,
		Branch:        *branch,
		Domain:        *domain,
		Port:          *port,
		SSRPort:       *ssrPort,
		Services:      splitServices(*services),
		Env:           envMap,
		WebhookSecret: *webhookSecret,
	}
	if err := cfg.Add(configPath, app); err != nil {
		return err
	}
	fmt.Printf("Added %s (port %d, services: %s)\n", app.Name, app.Port, strings.Join(app.Services, ", "))
	fmt.Printf("Deploy it with: goku deploy %s\n", app.Name)

	return nil
}

func cmdSSHKey(configPath string, args []string) error {
	if len(args) != 0 {
		return errors.New("usage: goku ssh-key")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	keyPath, pub, created, err := system.EnsureSSHKey(cfg)
	if err != nil {
		return err
	}
	if err := system.EnsureGitHubKnownHosts(context.Background(), cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not add GitHub SSH host keys: %v\n", err)
	}
	if created {
		fmt.Printf("Generated SSH key: %s\n", keyPath)
	} else {
		fmt.Printf("Using SSH key: %s\n", keyPath)
	}
	fmt.Println("Add this public key to GitHub (account SSH keys or repository deploy keys):")
	fmt.Println(pub)

	return nil
}

func splitServices(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out
}

func loadEnvInputs(paths []string) (map[string]string, error) {
	out := map[string]string{}
	for _, path := range paths {
		var (
			data []byte
			err  error
		)
		if path == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(path)
		}
		if err != nil {
			return nil, fmt.Errorf("reading env file %s: %w", path, err)
		}
		parsed, err := config.ParseEnv(data)
		if err != nil {
			return nil, fmt.Errorf("parsing env file %s: %w", path, err)
		}
		for key, value := range parsed {
			out[key] = value
		}
	}

	return out, nil
}

var errAppNotFound = errors.New("app not found")

func cmdExec(configPath string, args []string) error {
	if len(args) < 2 {
		return errors.New("usage: goku exec <app> -- <command> [args...]")
	}
	name := args[0]
	commandArgs := args[1:]
	if len(commandArgs) > 0 && commandArgs[0] == "--" {
		commandArgs = commandArgs[1:]
	}

	return runAppCommand(configPath, name, commandArgs)
}

func runAppCommand(configPath, name string, commandArgs []string) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if _, ok := cfg.Apps[name]; !ok {
		return fmt.Errorf("%w: %s", errAppNotFound, name)
	}
	if len(commandArgs) == 0 {
		return fmt.Errorf("usage: goku %s <command> [args...]", name)
	}
	release, err := system.CurrentRelease(cfg, name)
	if err != nil {
		return fmt.Errorf("app %s has no current release: %w", name, err)
	}
	exe := filepath.Join(release, "app")
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf("app binary missing in current release: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	printLine := func(line string) { fmt.Println(line) }
	if err := system.RunAsApp(ctx, cfg, release, printLine, exe, commandArgs...); err != nil {
		return fmt.Errorf("%s %s: %w", name, strings.Join(commandArgs, " "), err)
	}

	return nil
}

func cmdEnv(configPath string, args []string) error {
	if len(args) < 2 {
		return errors.New("usage: goku env <import|set|show> <app> [args]")
	}
	action, name := args[0], args[1]
	rest := args[2:]
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	app, ok := cfg.Apps[name]
	if !ok {
		return fmt.Errorf("app %s not found", name)
	}
	if app.Env == nil {
		app.Env = map[string]string{}
	}
	switch action {
	case "import":
		if len(rest) != 1 {
			return errors.New("usage: goku env import <app> <file|->")
		}
		values, err := loadEnvInputs(rest)
		if err != nil {
			return err
		}
		for key, value := range values {
			app.Env[key] = value
		}
		if err := cfg.Update(configPath, app); err != nil {
			return err
		}
		fmt.Printf("Imported %d env values into %s\n", len(values), name)
	case "set":
		if len(rest) == 0 {
			return errors.New("usage: goku env set <app> KEY=VALUE...")
		}
		for _, item := range rest {
			key, value, ok := strings.Cut(item, "=")
			key = strings.TrimSpace(key)
			if !ok || key == "" {
				return fmt.Errorf("invalid assignment %q: expected KEY=VALUE", item)
			}
			app.Env[key] = value
		}
		if err := cfg.Update(configPath, app); err != nil {
			return err
		}
		fmt.Printf("Updated %s (%d values set)\n", name, len(rest))
	case "show":
		if len(rest) != 0 {
			return errors.New("usage: goku env show <app>")
		}
		keys := make([]string, 0, len(app.Env))
		for key := range app.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Printf("%s=%s\n", key, app.Env[key])
		}
	default:
		return fmt.Errorf("unknown env action %q (use import, set, or show)", action)
	}

	return nil
}

var Version = "dev"

func versionString() string {
	if Version != "dev" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		var revision string
		var modified bool
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.modified":
				modified = setting.Value == "true"
			}
		}
		if revision != "" {
			if len(revision) > 12 {
				revision = revision[:12]
			}
			if modified {
				revision += "-dirty"
			}

			return revision
		}
	}

	return Version
}

func cmdUpdate(configPath string, args []string) error {
	if len(args) > 1 {
		return errors.New("usage: goku update [ref]")
	}
	ref := ""
	if len(args) == 1 {
		ref = args[0]
	}

	return system.Update(context.Background(), ref, configPath, logLine)
}

func cmdList(configPath string) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if len(cfg.Apps) == 0 {
		fmt.Println("No apps configured.")

		return nil
	}
	fmt.Printf("%-16s %-28s %-6s %-22s %s\n", "APP", "DOMAIN", "PORT", "SERVICES", "RELEASE")
	for name, app := range cfg.Apps {
		release := "-"
		if target, err := system.CurrentRelease(cfg, name); err == nil {
			release = filepathBase(target)
		}
		fmt.Printf("%-16s %-28s %-6d %-22s %s\n", name, orDash(app.Domain), app.Port, strings.Join(app.Services, ","), release)
	}

	return nil
}

func cmdDeploy(configPath string, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: goku deploy <name>")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	deployer := deploy.Deployer{Cfg: cfg, Ops: system.Ops{}, Log: logLine}
	_, err = deployer.Deploy(ctx, args[0])

	return err
}

func cmdRestart(configPath string, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: goku restart <name>")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	app, ok := cfg.Apps[args[0]]
	if !ok {
		return fmt.Errorf("app %s not found", args[0])
	}
	if err := system.RestartApp(context.Background(), cfg, app, logLine); err != nil {
		return err
	}
	fmt.Printf("Restarted %s\n", app.Name)

	return nil
}

func cmdLogs(configPath string, args []string) error {
	if len(args) < 1 || len(args) > 3 {
		return errors.New("usage: goku logs <name> [role] [lines]")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	name := args[0]
	if _, ok := cfg.Apps[name]; !ok {
		return fmt.Errorf("app %s not found", name)
	}
	role := config.ServiceWeb
	if len(args) >= 2 {
		role = args[1]
	}
	lines := 200
	if len(args) == 3 {
		if _, err := fmt.Sscanf(args[2], "%d", &lines); err != nil {
			return fmt.Errorf("invalid lines %q", args[2])
		}
	}
	out, err := system.AppLogs(context.Background(), cfg, name, role, lines)
	if err != nil {
		return err
	}
	fmt.Print(out)
	if out != "" && !strings.HasSuffix(out, "\n") {
		fmt.Println()
	}

	return nil
}

func cmdRemove(configPath string, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: goku remove <name>")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	name := args[0]
	if _, ok := cfg.Apps[name]; !ok {
		return fmt.Errorf("app %s not found", name)
	}
	if err := cfg.Remove(configPath, name); err != nil {
		return err
	}
	if err := system.RemoveApp(context.Background(), cfg, name, logLine); err != nil {
		return err
	}
	fmt.Printf("Removed %s (shared storage kept at %s)\n", name, cfg.SharedDir(name))

	return nil
}

func cmdSchedule(configPath string) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	log := func(line string) {
		fmt.Printf("%s %s\n", time.Now().Format("2006-01-02 15:04:05"), line)
	}

	return system.RunSchedules(context.Background(), cfg, log)
}

func cmdPassword(configPath string, args []string) error {
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if len(args) > 1 {
		return errors.New("usage: goku password [new-password]")
	}
	password := ""
	if len(args) == 1 {
		password = args[0]
	} else {
		password, err = config.RandomToken(16)
		if err != nil {
			return err
		}
	}
	cfg.AdminPassword = password
	if err := config.Save(configPath, cfg); err != nil {
		return err
	}
	fmt.Println(password)

	return nil
}

func cmdDomain(configPath string, args []string) error {
	fs := flag.NewFlagSet("domain", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	clear := fs.Bool("clear", false, "remove the admin UI domain")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 || (*clear && fs.NArg() > 0) {
		return errors.New("usage: goku domain [domain|--clear]")
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if !*clear && fs.NArg() == 0 {
		if cfg.Domain == "" {
			fmt.Printf("Admin UI domain: none (loopback only at http://%s)\n", cfg.Listen)
		} else {
			fmt.Printf("Admin UI domain: %s (https://%s)\n", cfg.Domain, cfg.Domain)
		}
		return nil
	}
	domain := ""
	if !*clear && fs.NArg() == 1 {
		value := strings.TrimSpace(fs.Arg(0))
		switch value {
		case "", "none", "off", "-":
			domain = ""
		default:
			domain = config.NormalizeDomain(value)
		}
	}
	if domain != "" && strings.TrimSpace(cfg.AdminPassword) == "" {
		return errors.New("admin_password is required when domain is set; run 'goku password' first")
	}
	cfg.Domain = domain
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := config.Save(configPath, cfg); err != nil {
		return err
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if err := system.WriteAdminCaddy(cfg, logLine); err != nil {
			return err
		}
		if err := system.ReloadCaddy(context.Background(), logLine); err != nil {
			return err
		}
	}
	if cfg.Domain == "" {
		fmt.Printf("Admin UI domain cleared (loopback only at http://%s)\n", cfg.Listen)
	} else {
		fmt.Printf("Admin UI domain set to %s (https://%s)\n", cfg.Domain, cfg.Domain)
	}

	return nil
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func filepathBase(path string) string {
	idx := strings.LastIndexAny(path, `/\`)
	if idx < 0 {
		return path
	}
	return path[idx+1:]
}
