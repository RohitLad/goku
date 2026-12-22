package config

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	DefaultRoot      = "/srv/goku"
	DefaultConfig    = "/srv/goku/goku.toml"
	DefaultListen    = "127.0.0.1:9090"
	AppUser          = "goku-app"
	DefaultGoVersion = "1.27.4"
	DefaultNodeMajor = "24"
	FirstAppPort     = 8100
	FirstSSRPort     = 13714
)

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
)

// Services an app can run.
const (
	ServiceWeb       = "web"
	ServiceQueue     = "queue"
	ServiceScheduler = "scheduler"
	ServiceSSR       = "ssr"
)

var (
	AllServices     = []string{ServiceWeb, ServiceQueue, ServiceScheduler, ServiceSSR}
	DefaultServices = []string{ServiceWeb, ServiceQueue, ServiceScheduler}
)

// Config is the single file that configures Goku and every app it manages.
type Config struct {
	Root           string          `toml:"root"`
	Listen         string          `toml:"listen"`
	Domain         string          `toml:"domain"`
	AdminPassword  string          `toml:"admin_password"`
	GoVersion      string          `toml:"go_version"`
	NodeMajor      string          `toml:"node_major"`
	ManageFirewall *bool           `toml:"manage_firewall"`
	Apps           map[string]*App `toml:"apps"`
}

// FirewallEnabled reports whether goku install should configure the OS firewall.
func (c *Config) FirewallEnabled() bool {
	return c.ManageFirewall == nil || *c.ManageFirewall
}

// App describes one repository managed by Goku.
type App struct {
	Name          string            `toml:"-"`
	Repo          string            `toml:"repo"`
	Branch        string            `toml:"branch"`
	Domain        string            `toml:"domain"`
	Port          int               `toml:"port"`
	SSRPort       int               `toml:"ssr_port"`
	Services      []string          `toml:"services"`
	Env           map[string]string `toml:"env"`
	WebhookSecret string            `toml:"webhook_secret"`
}

func Default() *Config {
	return &Config{
		Root:      DefaultRoot,
		Listen:    DefaultListen,
		GoVersion: DefaultGoVersion,
		NodeMajor: DefaultNodeMajor,
		Apps:      map[string]*App{},
	}
}

// Load reads a config file, filling in defaults and normalizing apps.
func Load(path string) (*Config, error) {
	cfg := Default()
	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, err
	}
	cfg.fillDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// LoadOrCreate loads path, creating a default config with a random admin password when missing.
func LoadOrCreate(path string) (cfg *Config, created bool, err error) {
	cfg, err = Load(path)
	if err == nil {
		return cfg, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	cfg, err = Create(path, "", "")
	if err != nil {
		return nil, false, err
	}

	return cfg, true, nil
}

// Create writes a new default config at path. A blank domain leaves the admin
// UI loopback-only; a blank password generates a random one.
func Create(path, domain, password string) (*Config, error) {
	cfg := Default()
	cfg.Domain = NormalizeDomain(domain)
	cfg.AdminPassword = strings.TrimSpace(password)
	if cfg.AdminPassword == "" {
		generated, err := RandomToken(16)
		if err != nil {
			return nil, err
		}
		cfg.AdminPassword = generated
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := Save(path, cfg); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (c *Config) fillDefaults() {
	if c.Root == "" {
		c.Root = DefaultRoot
	}
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.GoVersion == "" {
		c.GoVersion = DefaultGoVersion
	}
	if c.NodeMajor == "" {
		c.NodeMajor = DefaultNodeMajor
	}
	if c.Apps == nil {
		c.Apps = map[string]*App{}
	}
	c.Domain = NormalizeDomain(c.Domain)
	for name, app := range c.Apps {
		if app == nil {
			delete(c.Apps, name)
			continue
		}
		app.Name = name
		if app.Branch == "" {
			app.Branch = "main"
		}
		app.Domain = NormalizeDomain(app.Domain)
		if app.Services == nil {
			app.Services = append([]string(nil), DefaultServices...)
		}
		if app.Env == nil {
			app.Env = map[string]string{}
		}
	}
	names := make([]string, 0, len(c.Apps))
	for name, app := range c.Apps {
		if app != nil && app.HasService(ServiceSSR) && app.SSRPort == 0 {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		c.Apps[name].SSRPort = c.NextSSRPortFor(name)
	}
}

// Save writes the config atomically with owner-only permissions.
func Save(path string, cfg *Config) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".goku-*.toml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmpName, path)
}

// Validate checks the server settings and every app.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *Config) Validate() error {
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", c.Listen, err)
	}
	if !isLoopbackHost(host) && strings.TrimSpace(c.AdminPassword) == "" {
		return errors.New("admin_password is required when listen is not loopback")
	}
	if c.Domain != "" && !domainPattern.MatchString(c.Domain) {
		return fmt.Errorf("invalid admin domain %q", c.Domain)
	}
	if c.Domain != "" && strings.TrimSpace(c.AdminPassword) == "" {
		return errors.New("admin_password is required when domain is set")
	}
	domains := map[string]string{}
	if c.Domain != "" {
		domains[c.Domain] = "goku admin"
	}
	ports := map[int]string{}
	if _, port, _ := net.SplitHostPort(c.Listen); port != "" {
		if p, err := strconv.Atoi(port); err == nil {
			ports[p] = "goku admin"
		}
	}
	for name, app := range c.Apps {
		if err := app.Validate(name); err != nil {
			return err
		}
		if app.Domain != "" {
			if other, ok := domains[app.Domain]; ok {
				return fmt.Errorf("domain %q is used by both %s and %s", app.Domain, other, name)
			}
			domains[app.Domain] = name
		}
		if app.Port != 0 {
			if other, ok := ports[app.Port]; ok {
				return fmt.Errorf("port %d is used by both %s and %s", app.Port, other, name)
			}
			ports[app.Port] = name
		}
		if app.SSRPort != 0 {
			if other, ok := ports[app.SSRPort]; ok {
				return fmt.Errorf("port %d is used by both %s and %s ssr", app.SSRPort, other, name)
			}
			ports[app.SSRPort] = name + " ssr"
		}
	}

	return nil
}

// Validate checks one app's fields.
func (a *App) Validate(name string) error {
	if !namePattern.MatchString(name) || len(name) > 50 {
		return fmt.Errorf("invalid app name %q: use lowercase letters, digits, and hyphens", name)
	}
	if strings.TrimSpace(a.Repo) == "" {
		return fmt.Errorf("app %s: repository is required", name)
	}
	if strings.TrimSpace(a.Branch) == "" {
		return fmt.Errorf("app %s: branch is required", name)
	}
	if len(a.Services) == 0 {
		return fmt.Errorf("app %s: choose at least one service", name)
	}
	seen := map[string]bool{}
	for _, svc := range a.Services {
		if !slices.Contains(AllServices, svc) {
			return fmt.Errorf("app %s: unknown service %q", name, svc)
		}
		if seen[svc] {
			return fmt.Errorf("app %s: duplicate service %q", name, svc)
		}
		seen[svc] = true
	}
	if a.HasService(ServiceWeb) && a.Domain == "" {
		return fmt.Errorf("app %s: a domain is required when the web service is enabled", name)
	}
	if a.HasService(ServiceSSR) && !a.HasService(ServiceWeb) {
		return fmt.Errorf("app %s: the ssr service requires the web service", name)
	}
	if a.Domain != "" && !domainPattern.MatchString(a.Domain) {
		return fmt.Errorf("app %s: invalid domain %q", name, a.Domain)
	}
	if a.Port < 0 || a.Port > 65535 {
		return fmt.Errorf("app %s: invalid port %d", name, a.Port)
	}
	if a.Port > 0 && a.Port < 1024 {
		return fmt.Errorf("app %s: port %d is reserved; use a port >= 1024", name, a.Port)
	}
	if a.SSRPort < 0 || a.SSRPort > 65535 {
		return fmt.Errorf("app %s: invalid ssr port %d", name, a.SSRPort)
	}
	if a.SSRPort > 0 && a.SSRPort < 1024 {
		return fmt.Errorf("app %s: ssr port %d is reserved; use a port >= 1024", name, a.SSRPort)
	}
	if a.HasService(ServiceSSR) && a.SSRPort == 0 {
		return fmt.Errorf("app %s: ssr_port is required when the ssr service is enabled", name)
	}

	return nil
}

// Add appends a new app, assigning a port and defaults, and saves the config.
func (c *Config) Add(path string, app *App) error {
	if app.Name == "" {
		return errors.New("app name is required")
	}
	if _, exists := c.Apps[app.Name]; exists {
		return fmt.Errorf("app %s already exists", app.Name)
	}
	c.fillDefaults()
	app.Branch = cmpOr(strings.TrimSpace(app.Branch), "main")
	app.Domain = NormalizeDomain(app.Domain)
	if len(app.Services) == 0 {
		app.Services = append([]string(nil), DefaultServices...)
	}
	app.Services = NormalizeServices(app.Services)
	if app.Env == nil {
		app.Env = map[string]string{}
	}
	if app.Port == 0 {
		app.Port = c.NextPort()
	}
	if app.HasService(ServiceSSR) && app.SSRPort == 0 {
		app.SSRPort = c.NextSSRPortFor(app.Name)
	}
	if err := app.Validate(app.Name); err != nil {
		return err
	}
	defaults, err := DefaultEnv(app)
	if err != nil {
		return err
	}
	for key, value := range defaults {
		if _, ok := app.Env[key]; !ok {
			app.Env[key] = value
		}
	}
	app.Env["APP_KEY"] = cmpOr(strings.TrimSpace(app.Env["APP_KEY"]), mustKey())
	c.Apps[app.Name] = app
	if err := c.Validate(); err != nil {
		delete(c.Apps, app.Name)
		return err
	}

	return Save(path, c)
}

// Update replaces an existing app's settings and saves the config.
func (c *Config) Update(path string, app *App) error {
	if _, exists := c.Apps[app.Name]; !exists {
		return fmt.Errorf("app %s not found", app.Name)
	}
	c.fillDefaults()
	app.Branch = cmpOr(strings.TrimSpace(app.Branch), "main")
	app.Domain = NormalizeDomain(app.Domain)
	app.Services = NormalizeServices(app.Services)
	if app.Env == nil {
		app.Env = map[string]string{}
	}
	if app.Port == 0 {
		app.Port = c.NextPortFor(app.Name)
	}
	if app.HasService(ServiceSSR) && app.SSRPort == 0 {
		app.SSRPort = c.NextSSRPortFor(app.Name)
	}
	if err := app.Validate(app.Name); err != nil {
		return err
	}
	defaults, err := DefaultEnv(app)
	if err != nil {
		return err
	}
	for key, value := range defaults {
		if _, ok := app.Env[key]; !ok && key != "APP_KEY" {
			app.Env[key] = value
		}
	}
	app.Env["APP_KEY"] = cmpOr(strings.TrimSpace(app.Env["APP_KEY"]), mustKey())
	old := c.Apps[app.Name]
	c.Apps[app.Name] = app
	if err := c.Validate(); err != nil {
		c.Apps[app.Name] = old
		return err
	}

	return Save(path, c)
}

// Remove deletes an app and saves the config.
func (c *Config) Remove(path, name string) error {
	if _, exists := c.Apps[name]; !exists {
		return fmt.Errorf("app %s not found", name)
	}
	delete(c.Apps, name)

	return Save(path, c)
}

func (a *App) HasService(service string) bool {
	return slices.Contains(a.Services, service)
}

// NormalizeServices returns the selected services in canonical order without duplicates.
func NormalizeServices(services []string) []string {
	out := make([]string, 0, len(services))
	for _, candidate := range AllServices {
		if slices.Contains(services, candidate) {
			out = append(out, candidate)
		}
	}

	return out
}

// NextPort returns the first free app port starting at FirstAppPort.
func (c *Config) NextPort() int {
	return c.NextPortFor("")
}

func (c *Config) NextPortFor(skip string) int {
	used := map[int]bool{}
	if _, port, err := net.SplitHostPort(c.Listen); err == nil {
		if p, err := strconv.Atoi(port); err == nil {
			used[p] = true
		}
	}
	for name, app := range c.Apps {
		if name == skip || app == nil {
			continue
		}
		if app.Port > 0 {
			used[app.Port] = true
		}
		if app.SSRPort > 0 {
			used[app.SSRPort] = true
		}
	}
	for port := FirstAppPort; port <= 65000; port++ {
		if !used[port] {
			return port
		}
	}

	return FirstAppPort
}

// NextSSRPortFor returns the first free SSR port starting at FirstSSRPort.
func (c *Config) NextSSRPortFor(skip string) int {
	used := map[int]bool{}
	if _, port, err := net.SplitHostPort(c.Listen); err == nil {
		if p, err := strconv.Atoi(port); err == nil {
			used[p] = true
		}
	}
	for name, app := range c.Apps {
		if name == skip || app == nil {
			continue
		}
		if app.Port > 0 {
			used[app.Port] = true
		}
		if app.SSRPort > 0 {
			used[app.SSRPort] = true
		}
	}
	for port := FirstSSRPort; port <= 65000; port++ {
		if !used[port] {
			return port
		}
	}

	return FirstSSRPort
}

// NormalizeDomain accepts a domain or URL and returns a bare lowercase host.
func NormalizeDomain(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return ""
	}
	if _, rest, ok := strings.Cut(value, "://"); ok {
		value = rest
	}
	value, _, _ = strings.Cut(value, "/")
	host, _, err := net.SplitHostPort(value)
	if err == nil {
		value = host
	}

	return strings.TrimSuffix(value, ".")
}

// DefaultEnv returns the production defaults every Goku app starts with.
func DefaultEnv(app *App) (map[string]string, error) {
	key, err := GenerateAPPKey()
	if err != nil {
		return nil, err
	}

	return defaultEnvValues(app, key), nil
}

func defaultEnvValues(app *App, appKey string) map[string]string {
	env := map[string]string{
		"APP_NAME":         app.Name,
		"APP_ENV":          "production",
		"APP_DEBUG":        "false",
		"INERTIA_SSR":      "false",
		"QUEUE_CONNECTION": "database",
		"CACHE_STORE":      "database",
		"SESSION_DRIVER":   "database",
		"DATABASE_URL":     "sqlite:storage/database.sqlite",
	}
	if app.HasService(ServiceSSR) {
		env["INERTIA_SSR"] = "true"
		if app.SSRPort > 0 {
			env["INERTIA_SSR_URL"] = "http://127.0.0.1:" + strconv.Itoa(app.SSRPort)
			env["GOKU_SSR_PORT"] = strconv.Itoa(app.SSRPort)
		}
	}
	if appKey != "" {
		env["APP_KEY"] = appKey
	}
	if app.Domain != "" {
		env["APP_URL"] = "https://" + app.Domain
	}

	return env
}

// EffectiveEnv merges defaults with the app's configured env and forces the local bind settings.
func (a *App) EffectiveEnv() map[string]string {
	defaults := defaultEnvValues(a, "")
	env := map[string]string{}
	for key, value := range defaults {
		if value != "" {
			env[key] = value
		}
	}
	for key, value := range a.Env {
		if value != "" {
			env[key] = value
		}
	}
	env["SERVER_HOST"] = "127.0.0.1"
	if a.Port > 0 {
		env["SERVER_PORT"] = strconv.Itoa(a.Port)
	}
	if a.Domain != "" && strings.TrimSpace(env["APP_URL"]) == "" {
		env["APP_URL"] = "https://" + a.Domain
	}
	if a.HasService(ServiceSSR) {
		env["INERTIA_SSR"] = "true"
		if a.SSRPort > 0 {
			env["INERTIA_SSR_URL"] = "http://127.0.0.1:" + strconv.Itoa(a.SSRPort)
			env["GOKU_SSR_PORT"] = strconv.Itoa(a.SSRPort)
		}
	}

	return env
}

// AppDir returns the repository checkout directory for an app.
func (c *Config) AppDir(name string) string {
	return filepath.Join(c.Root, "apps", name)
}

func (c *Config) ReleasesDir(name string) string {
	return filepath.Join(c.Root, "releases", name)
}

func (c *Config) CurrentLink(name string) string {
	return filepath.Join(c.Root, "current", name)
}

func (c *Config) SharedDir(name string) string {
	return filepath.Join(c.Root, "shared", name)
}

func (c *Config) StorageDir(name string) string {
	return filepath.Join(c.SharedDir(name), "storage")
}

func (c *Config) EnvFile(name string) string {
	return filepath.Join(c.SharedDir(name), ".env")
}

func (c *Config) CacheDir() string {
	return filepath.Join(c.Root, "cache")
}

func (c *Config) SSHDir() string {
	return filepath.Join(c.Root, "ssh")
}

func (c *Config) SSHKeyPath() string {
	return filepath.Join(c.SSHDir(), "id_ed25519")
}

func (c *Config) SSHKnownHostsPath() string {
	return filepath.Join(c.SSHDir(), "known_hosts")
}

// GenerateAPPKey returns a Laravel-style APP_KEY.
func GenerateAPPKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return "base64:" + base64.StdEncoding.EncodeToString(buf), nil
}

// RandomToken returns a URL-safe random token.
func RandomToken(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func mustKey() string {
	key, err := GenerateAPPKey()
	if err != nil {
		panic(err)
	}

	return key
}

func cmpOr(value, fallback string) string {
	if value != "" {
		return value
	}

	return fallback
}
