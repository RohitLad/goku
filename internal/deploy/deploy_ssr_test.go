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

func initDeployRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	for name, body := range files {
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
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

	return repo
}

func writeFakeNPM(t *testing.T, createSSR bool) {
	t.Helper()
	dir := t.TempDir()
	ssr := "exit 0"
	if createSSR {
		ssr = "mkdir -p bootstrap/ssr && echo '// ssr' > bootstrap/ssr/app.js"
	}
	script := `#!/bin/sh
if [ "$1" = "ci" ]; then
  mkdir -p node_modules/fake
  echo "module.exports = 1;" > node_modules/fake/index.js
  exit 0
fi
if [ "$1" = "run" ] && [ "$2" = "build:ssr" ]; then
  ` + ssr + `
  exit 0
fi
echo "unexpected npm args: $*" >&2
exit 1
`
	path := filepath.Join(dir, "npm")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestDeploySSRBuildsBundleAndCopiesRuntimeArtifacts(t *testing.T) {
	writeFakeNPM(t, true)
	repo := initDeployRepo(t, map[string]string{
		"go.mod":            "module demo\n\ngo 1.22\n",
		"main.go":           "package main\nfunc main() {}\n",
		"package.json":      `{"scripts":{"build":"exit 1","build:ssr":"true"}}`,
		"package-lock.json": "{}",
		"public/index.html": "<h1>hello</h1>",
	})
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Root = filepath.Join(tmp, "root")
	app := &config.App{
		Name:     "demo",
		Repo:     repo,
		Branch:   "main",
		Domain:   "demo.example.com",
		Port:     8100,
		SSRPort:  config.FirstSSRPort,
		Services: []string{"web", "ssr"},
		Env:      map[string]string{"APP_KEY": "base64:test"},
	}
	cfg.Apps["demo"] = app
	ops := &fakeOps{}
	var logs []string
	deployer := deploy.Deployer{Cfg: cfg, Ops: ops, Log: func(line string) { logs = append(logs, line) }}
	release, err := deployer.Deploy(context.Background(), "demo")
	if err != nil {
		t.Fatalf("deploy: %v\nlogs:\n%s", err, strings.Join(logs, "\n"))
	}
	for _, path := range []string{
		"app",
		"public/index.html",
		"bootstrap/ssr/app.js",
		"node_modules/fake/index.js",
	} {
		if _, err := os.Stat(filepath.Join(release, filepath.FromSlash(path))); err != nil {
			t.Fatalf("missing release/%s: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.AppDir("demo"), "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("build wrote into apps checkout instead of build workspace: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(cfg.CacheDir(), "build")); err != nil || len(entries) != 0 {
		t.Fatalf("build workspace not cleaned up: entries=%v err=%v", entries, err)
	}
}

func TestDeploySSRFailsWhenBundleMissing(t *testing.T) {
	writeFakeNPM(t, false)
	repo := initDeployRepo(t, map[string]string{
		"go.mod":            "module demo\n\ngo 1.22\n",
		"main.go":           "package main\nfunc main() {}\n",
		"package.json":      `{"scripts":{"build:ssr":"true"}}`,
		"package-lock.json": "{}",
		"public/index.html": "<h1>hello</h1>",
	})
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Root = filepath.Join(tmp, "root")
	cfg.Apps["demo"] = &config.App{
		Name:     "demo",
		Repo:     repo,
		Branch:   "main",
		Domain:   "demo.example.com",
		Port:     8100,
		SSRPort:  config.FirstSSRPort,
		Services: []string{"web", "ssr"},
	}
	var logs []string
	deployer := deploy.Deployer{Cfg: cfg, Ops: &fakeOps{}, Log: func(line string) { logs = append(logs, line) }}
	_, err := deployer.Deploy(context.Background(), "demo")
	if err == nil || !strings.Contains(err.Error(), "bootstrap/ssr/app.js") {
		t.Fatalf("expected missing ssr bundle error, got %v\nlogs:\n%s", err, strings.Join(logs, "\n"))
	}
	entries, readErr := os.ReadDir(cfg.ReleasesDir("demo"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("incomplete release left behind: %v", entries)
	}
}
