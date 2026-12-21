package system_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/system"
)

func TestWriteEnvFileWritesEffectiveEnv(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Root = dir
	app := &config.App{
		Name:     "demo",
		Repo:     "r",
		Domain:   "demo.example.com",
		Port:     8123,
		Services: []string{"web"},
		Env:      map[string]string{"APP_DEBUG": "true", "NOTE": "hello world"},
	}
	cfg.Apps["demo"] = app
	if err := system.WriteEnvFile(cfg, app); err != nil {
		t.Fatal(err)
	}
	path := cfg.EnvFile("demo")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("env mode = %o", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"SERVER_HOST=127.0.0.1\n",
		"SERVER_PORT=8123\n",
		"APP_DEBUG=true\n",
		"APP_ENV=production\n",
		"NOTE=\"hello world\"\n",
		"APP_URL=https://demo.example.com\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("env missing %q:\n%s", want, text)
		}
	}
}

func TestPruneReleasesKeepsNewestAndCurrent(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Root = dir
	app := &config.App{Name: "demo"}
	releases := cfg.ReleasesDir("demo")
	for _, name := range []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7"} {
		if err := os.MkdirAll(filepath.Join(releases, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "current"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(releases, "r1"), cfg.CurrentLink("demo")); err != nil {
		t.Fatal(err)
	}
	if err := system.PruneReleases(cfg, app); err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	entries, err := os.ReadDir(releases)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		kept[entry.Name()] = true
	}
	for _, want := range []string{"r1", "r3", "r4", "r5", "r6", "r7"} {
		if !kept[want] {
			t.Fatalf("expected %s kept, got %v", want, kept)
		}
	}
	if kept["r2"] {
		t.Fatalf("expected r2 pruned, got %v", kept)
	}
}

func TestScheduleLogsFiltersByApp(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Root = dir
	log := "[alpha] one\n[beta] two\n[alpha] three\n"
	if err := os.WriteFile(filepath.Join(dir, "schedule.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := system.AppLogs(t.Context(), cfg, "alpha", "scheduler", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "[alpha] one") || !strings.Contains(got, "[alpha] three") || strings.Contains(got, "[beta]") {
		t.Fatalf("schedule logs = %q", got)
	}
}
