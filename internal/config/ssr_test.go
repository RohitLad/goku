package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestSSRServiceAssignsPortsAndForcesEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir

	app := &config.App{
		Name:     "demo",
		Repo:     "r",
		Domain:   "demo.example.com",
		Services: []string{"web", "ssr"},
		Env: map[string]string{
			"INERTIA_SSR":     "false",
			"INERTIA_SSR_URL": "http://127.0.0.1:9999",
		},
	}
	if err := cfg.Add(path, app); err != nil {
		t.Fatal(err)
	}
	if app.SSRPort != config.FirstSSRPort {
		t.Fatalf("ssr port = %d, want %d", app.SSRPort, config.FirstSSRPort)
	}
	env := app.EffectiveEnv()
	if env["INERTIA_SSR"] != "true" {
		t.Fatalf("INERTIA_SSR = %q", env["INERTIA_SSR"])
	}
	wantURL := "http://127.0.0.1:13714"
	if env["INERTIA_SSR_URL"] != wantURL {
		t.Fatalf("INERTIA_SSR_URL = %q, want %q", env["INERTIA_SSR_URL"], wantURL)
	}
	if env["GOKU_SSR_PORT"] != "13714" {
		t.Fatalf("GOKU_SSR_PORT = %q", env["GOKU_SSR_PORT"])
	}

	second := &config.App{
		Name:     "second",
		Repo:     "r",
		Domain:   "second.example.com",
		Services: []string{"web", "ssr"},
	}
	if err := cfg.Add(path, second); err != nil {
		t.Fatal(err)
	}
	if second.SSRPort != config.FirstSSRPort+1 {
		t.Fatalf("second ssr port = %d", second.SSRPort)
	}
	if second.Env["INERTIA_SSR"] != "true" || second.Env["INERTIA_SSR_URL"] != "http://127.0.0.1:13715" {
		t.Fatalf("second env = %v", second.Env)
	}

	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Apps["demo"].SSRPort != config.FirstSSRPort {
		t.Fatalf("reloaded ssr port = %d", reloaded.Apps["demo"].SSRPort)
	}
}

func TestSSRValidationRequiresWebAndUniquePort(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir

	noWeb := &config.App{Name: "nossrweb", Repo: "r", Domain: "a.example.com", Services: []string{"ssr"}}
	if err := cfg.Add(path, noWeb); err == nil || !strings.Contains(err.Error(), "requires the web service") {
		t.Fatalf("expected ssr/web error, got %v", err)
	}

	first := &config.App{Name: "first", Repo: "r", Domain: "first.example.com", Services: []string{"web", "ssr"}}
	if err := cfg.Add(path, first); err != nil {
		t.Fatal(err)
	}
	collide := &config.App{
		Name:     "collide",
		Repo:     "r",
		Domain:   "collide.example.com",
		Services: []string{"web", "ssr"},
		SSRPort:  first.SSRPort,
	}
	if err := cfg.Add(path, collide); err == nil || !strings.Contains(err.Error(), "port") {
		t.Fatalf("expected ssr port collision error, got %v", err)
	}
}

func TestAppPortSkipsSSRPorts(t *testing.T) {
	cfg := config.Default()
	cfg.Apps["demo"] = &config.App{
		Name:     "demo",
		Repo:     "r",
		Services: []string{"web", "ssr"},
		Port:     config.FirstAppPort,
		SSRPort:  config.FirstAppPort + 1,
	}
	if got := cfg.NextPortFor("other"); got == config.FirstAppPort+1 {
		t.Fatalf("NextPortFor returned used ssr port %d", got)
	}
}

func TestLoadAssignsMissingSSRPortDeterministically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	body := `root = "` + dir + `"

[apps.beta]
repo = "r"
domain = "beta.example.com"
services = ["web", "ssr"]

[apps.alpha]
repo = "r"
domain = "alpha.example.com"
services = ["web", "ssr"]
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Apps["alpha"].SSRPort != config.FirstSSRPort {
		t.Fatalf("alpha ssr port = %d", cfg.Apps["alpha"].SSRPort)
	}
	if cfg.Apps["beta"].SSRPort != config.FirstSSRPort+1 {
		t.Fatalf("beta ssr port = %d", cfg.Apps["beta"].SSRPort)
	}
}
