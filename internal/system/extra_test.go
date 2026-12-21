package system_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/system"
)

func TestPrepareReleaseLinksEnvAndStorage(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Root = dir
	app := &config.App{Name: "demo", Repo: "r", Domain: "demo.example.com", Port: 8100}
	cfg.Apps["demo"] = app
	release := filepath.Join(cfg.ReleasesDir("demo"), "v1")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := system.PrepareRelease(cfg, app, release); err != nil {
		t.Fatal(err)
	}
	envTarget, err := os.Readlink(filepath.Join(release, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if envTarget != cfg.EnvFile("demo") {
		t.Fatalf(".env -> %q", envTarget)
	}
	storageTarget, err := os.Readlink(filepath.Join(release, "storage"))
	if err != nil {
		t.Fatal(err)
	}
	if storageTarget != cfg.StorageDir("demo") {
		t.Fatalf("storage -> %q", storageTarget)
	}
	for _, sub := range []string{"app/public", "app/private", "framework/sessions", "framework/cache", "framework/views", "logs"} {
		if _, err := os.Stat(filepath.Join(cfg.StorageDir("demo"), sub)); err != nil {
			t.Fatalf("missing storage/%s: %v", sub, err)
		}
	}
}

func TestRunSchedulesRunsOnlyAppsWithSchedulerService(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Root = dir
	cfg.Apps["demo"] = &config.App{Name: "demo", Repo: "r", Services: []string{"web", "scheduler"}}
	cfg.Apps["worker"] = &config.App{Name: "worker", Repo: "r", Services: []string{"web"}}
	for _, name := range []string{"demo", "worker"} {
		release := filepath.Join(cfg.ReleasesDir(name), "v1")
		if err := os.MkdirAll(release, 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\necho \"ran $*\"\n"
		if err := os.WriteFile(filepath.Join(release, "app"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "current"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(release, cfg.CurrentLink(name)); err != nil {
			t.Fatal(err)
		}
	}

	var lines []string
	if err := system.RunSchedules(context.Background(), cfg, func(line string) { lines = append(lines, line) }); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "[demo] ran schedule:run") {
		t.Fatalf("scheduler output = %q", joined)
	}
	if strings.Contains(joined, "worker") {
		t.Fatalf("non-scheduler app ran: %q", joined)
	}
}
