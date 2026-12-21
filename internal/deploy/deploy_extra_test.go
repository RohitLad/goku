package deploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestDetectPackageManager(t *testing.T) {
	all := func(name string) (string, error) { return "/usr/bin/" + name, nil }
	only := func(allowed ...string) func(string) (string, error) {
		set := map[string]bool{}
		for _, item := range allowed {
			set[item] = true
		}
		return func(name string) (string, error) {
			if set[name] {
				return "/usr/bin/" + name, nil
			}
			return "", os.ErrNotExist
		}
	}
	write := func(dir, file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name    string
		file    string
		look    func(string) (string, error)
		want    string
		binary  string
		prefix  []string
		install []string
		wantErr bool
	}{
		{name: "npm lock", file: "package-lock.json", look: only("npm"), want: "npm", binary: "npm", install: []string{"ci"}},
		{name: "no lock", file: "", look: only("npm"), want: "npm", binary: "npm", install: []string{"install"}},
		{name: "bun", file: "bun.lock", look: all, want: "bun", binary: "bun", install: []string{"install", "--frozen-lockfile"}},
		{name: "bun missing", file: "bun.lock", look: only("npm"), wantErr: true},
		{name: "pnpm direct", file: "pnpm-lock.yaml", look: all, want: "pnpm", binary: "pnpm", install: []string{"install", "--frozen-lockfile"}},
		{name: "pnpm corepack", file: "pnpm-lock.yaml", look: only("corepack"), want: "pnpm", binary: "corepack", prefix: []string{"pnpm"}, install: []string{"install", "--frozen-lockfile"}},
		{name: "yarn", file: "yarn.lock", look: only("yarn"), want: "yarn", binary: "yarn", install: []string{"install", "--frozen-lockfile"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				write(dir, tc.file)
			}
			pm, err := detectPackageManagerWith(dir, tc.look)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if pm.name != tc.want || pm.binary != tc.binary || !reflect.DeepEqual(pm.prefix, tc.prefix) || !reflect.DeepEqual(pm.install, tc.install) || !reflect.DeepEqual(pm.build, []string{"run", "build"}) {
				t.Fatalf("pm = %+v", pm)
			}
		})
	}
}

type noopOps struct{}

func (noopOps) WriteEnv(*config.Config, *config.App) error               { return nil }
func (noopOps) PrepareRelease(*config.Config, *config.App, string) error { return nil }
func (noopOps) Migrate(context.Context, *config.Config, *config.App, string, func(string)) error {
	return nil
}
func (noopOps) Activate(context.Context, *config.Config, *config.App, string, func(string)) error {
	return nil
}
func (noopOps) Prune(*config.Config, *config.App) error { return nil }

func TestDeployFailureRemovesIncompleteRelease(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "bad")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module bad\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc main( {\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"}, {"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cfg := config.Default()
	cfg.Root = filepath.Join(tmp, "root")
	cfg.Apps["bad"] = &config.App{Name: "bad", Repo: repo, Branch: "main", Domain: "bad.example.com", Port: 8100}
	var logs []string
	d := Deployer{Cfg: cfg, Ops: noopOps{}, Log: func(s string) { logs = append(logs, s) }}
	if _, err := d.Deploy(context.Background(), "bad"); err == nil {
		t.Fatal("expected build failure")
	}
	entries, err := os.ReadDir(cfg.ReleasesDir("bad"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("incomplete release left behind: %v", entries)
	}
	if strings.Contains(strings.Join(logs, "\n"), "Deployed") && !strings.Contains(strings.Join(logs, "\n"), "go build") {
		t.Fatalf("unexpected logs: %v", logs)
	}
}
