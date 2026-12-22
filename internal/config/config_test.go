package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestAddAssignsDefaultsPortsAndKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir

	app := &config.App{Name: "first", Repo: "git@github.com:me/first.git", Domain: "https://First.Example.com/path"}
	if err := cfg.Add(path, app); err != nil {
		t.Fatal(err)
	}
	if app.Domain != "first.example.com" {
		t.Fatalf("domain = %q", app.Domain)
	}
	if app.Port != config.FirstAppPort {
		t.Fatalf("port = %d", app.Port)
	}
	if app.Branch != "main" {
		t.Fatalf("branch = %q", app.Branch)
	}
	if len(app.Services) != 3 {
		t.Fatalf("services = %v", app.Services)
	}
	if !strings.HasPrefix(app.Env["APP_KEY"], "base64:") {
		t.Fatalf("app key = %q", app.Env["APP_KEY"])
	}
	if app.Env["APP_URL"] != "https://first.example.com" {
		t.Fatalf("app url = %q", app.Env["APP_URL"])
	}

	second := &config.App{Name: "second", Repo: "git@github.com:me/second.git", Domain: "second.example.com"}
	if err := cfg.Add(path, second); err != nil {
		t.Fatal(err)
	}
	if second.Port != config.FirstAppPort+1 {
		t.Fatalf("second port = %d", second.Port)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o", info.Mode().Perm())
	}

	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Apps["first"] == nil || reloaded.Apps["first"].Name != "first" {
		t.Fatalf("reloaded apps = %+v", reloaded.Apps)
	}
}

func TestValidationRejectsBadAppsAndDomains(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir

	cases := []*config.App{
		{Name: "Bad Name", Repo: "r", Domain: "a.com"},
		{Name: "norepo", Domain: "a.com"},
		{Name: "nodomain", Repo: "r"},
		{Name: "badservice", Repo: "r", Domain: "a.com", Services: []string{"cron"}},
	}
	for _, app := range cases {
		if err := cfg.Add(path, app); err == nil {
			t.Fatalf("expected error for %+v", app)
		}
	}

	first := &config.App{Name: "first", Repo: "r", Domain: "shared.example.com"}
	if err := cfg.Add(path, first); err != nil {
		t.Fatal(err)
	}
	dupe := &config.App{Name: "second", Repo: "r", Domain: "shared.example.com"}
	if err := cfg.Add(path, dupe); err == nil {
		t.Fatal("expected duplicate domain error")
	}
	samePort := &config.App{Name: "third", Repo: "r", Domain: "third.example.com", Port: first.Port}
	if err := cfg.Add(path, samePort); err == nil {
		t.Fatal("expected duplicate port error")
	}
}

func TestEffectiveEnvForcesBindAddressAndMergesDefaults(t *testing.T) {
	app := &config.App{
		Name:     "demo",
		Repo:     "r",
		Domain:   "demo.example.com",
		Port:     8123,
		Services: []string{"queue"},
		Env: map[string]string{
			"APP_DEBUG":   "true",
			"SERVER_PORT": "9999",
			"APP_KEY":     "base64:test",
		},
	}
	env := app.EffectiveEnv()
	if env["SERVER_HOST"] != "127.0.0.1" {
		t.Fatalf("SERVER_HOST = %q", env["SERVER_HOST"])
	}
	if env["SERVER_PORT"] != "8123" {
		t.Fatalf("SERVER_PORT = %q", env["SERVER_PORT"])
	}
	if env["APP_DEBUG"] != "true" || env["APP_ENV"] != "production" {
		t.Fatalf("env = %+v", env)
	}
	if env["DATABASE_URL"] != "sqlite:storage/database.sqlite" {
		t.Fatalf("DATABASE_URL = %q", env["DATABASE_URL"])
	}
}

func TestAdminDomainRequiresPassword(t *testing.T) {
	cfg := config.Default()
	cfg.Domain = "admin.example.com"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "admin_password") {
		t.Fatalf("expected admin_password error, got %v", err)
	}
	cfg.AdminPassword = "secret"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	cfg.Domain = ""
	cfg.Listen = "0.0.0.0:9090"
	cfg.AdminPassword = ""
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "admin_password") {
		t.Fatalf("expected non-loopback admin_password error, got %v", err)
	}
	cfg.AdminPassword = "secret"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unexpected non-loopback validation error: %v", err)
	}
}

func TestAppUserFieldRemovedFromConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	body := "root = \"" + dir + "\"\napp_user = \"www-data\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("legacy app_user field should be ignored: %v", err)
	}
	if config.AppUser != "goku-app" {
		t.Fatalf("runtime user = %q", config.AppUser)
	}
}

func TestRemoveDeletesApp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	if err := cfg.Add(path, &config.App{Name: "one", Repo: "r", Domain: "one.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Remove(path, "one"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Apps) != 0 {
		t.Fatalf("apps = %+v", reloaded.Apps)
	}
}
