package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestLoadOrCreatePreservesExistingConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	cfg.AdminPassword = "keep-me"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	loaded, created, err := config.LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("existing config should not be recreated")
	}
	if loaded.AdminPassword != "keep-me" {
		t.Fatalf("password changed: %q", loaded.AdminPassword)
	}
}

func TestCreateUsesProvidedDomainAndPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg, err := config.Create(path, "https://Admin.Example.com/", "my-secret")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Domain != "admin.example.com" || cfg.AdminPassword != "my-secret" {
		t.Fatalf("created = domain %q, password %q", cfg.Domain, cfg.AdminPassword)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Domain != "admin.example.com" || loaded.AdminPassword != "my-secret" {
		t.Fatalf("loaded = domain %q, password %q", loaded.Domain, loaded.AdminPassword)
	}
}

func TestCreateDefaultsBlankValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg, err := config.Create(path, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Domain != "" {
		t.Fatalf("domain = %q, want empty", cfg.Domain)
	}
	if len(cfg.AdminPassword) < 16 {
		t.Fatalf("generated password too short: %q", cfg.AdminPassword)
	}
	if _, err := config.Create(filepath.Join(dir, "bad.toml"), "bad domain", ""); err == nil {
		t.Fatal("expected invalid domain error")
	}
}

func TestFirewallConfigDefaultsAndOverride(t *testing.T) {
	cfg := config.Default()
	if !cfg.FirewallEnabled() {
		t.Fatal("firewall should be managed by default")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	disabled := false
	cfg.Root = dir
	cfg.ManageFirewall = &disabled
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.FirewallEnabled() {
		t.Fatal("manage_firewall = false was not preserved")
	}
}

func TestUpdatePreservesExistingAppKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	app := &config.App{Name: "demo", Repo: "r", Domain: "demo.example.com", Services: []string{"web"}, Env: map[string]string{"APP_KEY": "base64:stable"}}
	if err := cfg.Add(path, app); err != nil {
		t.Fatal(err)
	}
	updated := &config.App{Name: "demo", Repo: "r2", Domain: "demo.example.com", Services: []string{"web"}, Env: map[string]string{"APP_KEY": "base64:stable"}}
	if err := cfg.Update(path, updated); err != nil {
		t.Fatal(err)
	}
	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Apps["demo"].Env["APP_KEY"]; got != "base64:stable" {
		t.Fatalf("APP_KEY = %q", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
