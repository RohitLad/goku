package deploy_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/deploy"
)

type fakeOps struct {
	events  []string
	record  *config.App
	release string
}

func (f *fakeOps) WriteEnv(cfg *config.Config, app *config.App) error {
	f.events = append(f.events, "env")
	f.record = app
	return nil
}

func (f *fakeOps) PrepareRelease(cfg *config.Config, app *config.App, release string) error {
	f.events = append(f.events, "prepare")
	return nil
}

func (f *fakeOps) Migrate(_ context.Context, _ *config.Config, _ *config.App, _ string, _ func(string)) error {
	f.events = append(f.events, "migrate")
	return nil
}

func (f *fakeOps) Activate(_ context.Context, _ *config.Config, _ *config.App, release string, _ func(string)) error {
	f.events = append(f.events, "activate")
	f.release = release
	return nil
}

func (f *fakeOps) Prune(_ *config.Config, _ *config.App) error {
	f.events = append(f.events, "prune")
	return nil
}

var _ deploy.Ops = (*fakeOps)(nil)

func TestDeployBuildsGoAppAndActivatesRelease(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "public"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module demo\n\ngo 1.22\n")
	write("main.go", "package main\nfunc main() {}\n")
	write("public/index.html", "<h1>hello</h1>")
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	root := filepath.Join(tmp, "root")
	cfg := config.Default()
	cfg.Root = root
	app := &config.App{
		Name:          "demo",
		Repo:          repo,
		Branch:        "main",
		Domain:        "demo.example.com",
		Port:          8100,
		Services:      []string{"web"},
		Env:           map[string]string{"APP_ENV": "production", "APP_KEY": "base64:test"},
		WebhookSecret: "",
	}
	cfg.Apps["demo"] = app
	ops := &fakeOps{}
	var logs []string
	deployer := deploy.Deployer{Cfg: cfg, Ops: ops, Log: func(line string) { logs = append(logs, line) }}
	release, err := deployer.Deploy(context.Background(), "demo")
	if err != nil {
		t.Fatalf("deploy: %v\nlogs:\n%s", err, strings.Join(logs, "\n"))
	}
	if ops.release != release {
		t.Fatalf("activated %q, release %q", ops.release, release)
	}
	if strings.Join(ops.events, ",") != "env,prepare,migrate,activate,prune" {
		t.Fatalf("events = %v", ops.events)
	}
	if _, err := os.Stat(filepath.Join(release, "app")); err != nil {
		t.Fatalf("missing app binary: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(release, "public", "index.html")); err != nil || string(data) != "<h1>hello</h1>" {
		t.Fatalf("public copy = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps", "demo", ".git")); err != nil {
		t.Fatalf("repo not cloned: %v", err)
	}
}
