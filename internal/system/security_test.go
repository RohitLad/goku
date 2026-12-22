package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestRenderUnitsUseGokuAppAndHardening(t *testing.T) {
	cfg := config.Default()
	cfg.Root = "/srv/goku"
	appUnit := renderAppUnit(cfg)
	for _, want := range []string{
		"User=goku-app",
		"Group=goku-app",
		"NoNewPrivileges=true",
		"PrivateTmp=true",
		"ProtectSystem=full",
		"ProtectHome=true",
		"ProtectKernelTunables=true",
		"RestrictSUIDSGID=true",
	} {
		if !strings.Contains(appUnit, want) {
			t.Fatalf("app unit missing %q:\n%s", want, appUnit)
		}
	}
	if strings.Contains(appUnit, "GOKU_CONFIG") {
		t.Fatalf("app unit should not expose GOKU_CONFIG:\n%s", appUnit)
	}
	gokuUnit := renderGokuUnit(cfg, "/srv/goku/goku.toml")
	for _, want := range []string{
		"Environment=GOKU_CONFIG=/srv/goku/goku.toml",
		"Environment=GOKU_ROOT=/srv/goku",
	} {
		if !strings.Contains(gokuUnit, want) {
			t.Fatalf("goku unit missing %q:\n%s", want, gokuUnit)
		}
	}
	if strings.Contains(gokuUnit, "HOME=/root") {
		t.Fatalf("goku unit should not depend on root HOME:\n%s", gokuUnit)
	}
}

func TestRenderAppCaddyRoutesGitHubWebhooksToAdminServer(t *testing.T) {
	cfg := config.Default()
	cfg.Listen = "127.0.0.1:9090"
	app := &config.App{Name: "demo", Domain: "demo.example.com", Port: 8100}
	body, err := renderAppCaddy(cfg, app)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"demo.example.com {",
		"handle /hooks/github/* {",
		"reverse_proxy 127.0.0.1:9090",
		"reverse_proxy 127.0.0.1:8100",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("caddy fragment missing %q:\n%s", want, body)
		}
	}
}

func TestWriteAppCaddyCreatesAndRemovesFragment(t *testing.T) {
	cfg := config.Default()
	cfg.Listen = "127.0.0.1:9090"
	dir := t.TempDir()
	app := &config.App{Name: "demo", Domain: "demo.example.com", Port: 8100, Services: []string{"web"}}
	if err := writeAppCaddy(dir, cfg, app); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "demo.caddy"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "handle /hooks/github/*") || !strings.Contains(string(data), "reverse_proxy 127.0.0.1:9090") {
		t.Fatalf("fragment = %q", data)
	}
	app.Services = []string{"queue"}
	if err := writeAppCaddy(dir, cfg, app); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo.caddy")); !os.IsNotExist(err) {
		t.Fatalf("fragment should be removed: %v", err)
	}
}

func TestSealReleaseRemovesGroupAndOtherWrite(t *testing.T) {
	cfg := config.Default()
	cfg.Root = t.TempDir()
	release := filepath.Join(cfg.ReleasesDir("demo"), "v1")
	if err := os.MkdirAll(filepath.Join(release, "public"), 0o775); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(release, "public", "index.html")
	if err := os.WriteFile(file, []byte("hello"), 0o664); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cfg.SharedDir("demo"), filepath.Join(release, "storage")); err != nil {
		t.Fatal(err)
	}
	if err := SealRelease(cfg, release); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		filepath.Join(release, "public"): 0o755,
		file:                             0o644,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Fatalf("%s mode = %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	if _, err := os.Lstat(filepath.Join(release, "storage")); err != nil {
		t.Fatalf("symlink damaged: %v", err)
	}
}
