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
