package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestPromptAdminUI(t *testing.T) {
	var out bytes.Buffer
	domain, password := promptAdminUI(bufio.NewReader(strings.NewReader("admin.example.com\nmy-secret\n")), &out, readVisibleLine)
	if domain != "admin.example.com" || password != "my-secret" {
		t.Fatalf("prompt = %q / %q", domain, password)
	}
	if !strings.Contains(out.String(), "Admin UI domain") || !strings.Contains(out.String(), "Admin password") {
		t.Fatalf("prompt output = %q", out.String())
	}
	domain, password = promptAdminUI(bufio.NewReader(strings.NewReader("\n\n")), &out, readVisibleLine)
	if domain != "" || password != "" {
		t.Fatalf("blank prompt = %q / %q", domain, password)
	}
	domain, password = promptAdminUI(bufio.NewReader(strings.NewReader("")), &out, readVisibleLine)
	if domain != "" || password != "" {
		t.Fatalf("empty prompt = %q / %q", domain, password)
	}
}

func TestCmdDomainShowSetClear(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "goku.toml")
	cfg, err := config.Create(configPath, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Domain != "" || cfg.AdminPassword == "" {
		t.Fatalf("created config = domain %q, password %q", cfg.Domain, cfg.AdminPassword)
	}
	if err := cmdDomain(configPath, nil); err != nil {
		t.Fatal(err)
	}
	if err := cmdDomain(configPath, []string{"https://admin.example.com/"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Domain != "admin.example.com" {
		t.Fatalf("domain = %q", loaded.Domain)
	}
	if err := cmdDomain(configPath, []string{"--clear"}); err != nil {
		t.Fatal(err)
	}
	loaded, err = config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Domain != "" {
		t.Fatalf("domain after clear = %q", loaded.Domain)
	}
	if err := cmdDomain(configPath, []string{"a.example.com", "b.example.com"}); err == nil {
		t.Fatal("expected usage error")
	}
	if err := cmdDomain(configPath, []string{"--clear", "a.example.com"}); err == nil {
		t.Fatal("expected usage error")
	}
}

func TestCmdDomainRequiresPassword(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	err := cmdDomain(configPath, []string{"admin.example.com"})
	if err == nil || !strings.Contains(err.Error(), "admin_password") {
		t.Fatalf("expected admin_password error, got %v", err)
	}
}

func TestLoadEnvInputsMergesFiles(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "one.env")
	second := filepath.Join(dir, "two.env")
	if err := os.WriteFile(first, []byte("A=1\nB=one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("export B=two\nC=\"three\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := loadEnvInputs([]string{first, second})
	if err != nil {
		t.Fatal(err)
	}
	if env["A"] != "1" || env["B"] != "two" || env["C"] != "three" {
		t.Fatalf("env = %v", env)
	}
	if _, err := loadEnvInputs([]string{filepath.Join(dir, "missing.env")}); err == nil {
		t.Fatal("expected missing file error")
	}
}

func TestCmdAddWithEnvFileAndSSR(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(dir, "app.env")
	if err := os.WriteFile(envPath, []byte("APP_KEY=base64:imported\nSOME_TOKEN=secret\nINERTIA_SSR=false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdAdd(configPath, []string{
		"demo",
		"--repo", "git@github.com:me/demo.git",
		"--domain", "demo.example.com",
		"--services", "web,queue,scheduler,ssr",
		"--env-file", envPath,
		"--env", "SOME_TOKEN=override",
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	app := loaded.Apps["demo"]
	if app.SSRPort != config.FirstSSRPort {
		t.Fatalf("ssr_port = %d", app.SSRPort)
	}
	if app.Env["APP_KEY"] != "base64:imported" || app.Env["SOME_TOKEN"] != "override" {
		t.Fatalf("env = %v", app.Env)
	}
	if !app.HasService(config.ServiceSSR) {
		t.Fatalf("services = %v", app.Services)
	}
}

func TestCommandRequiresRoot(t *testing.T) {
	for _, command := range []string{"install", "update", "add", "list", "deploy", "restart", "logs", "remove", "env", "exec", "password", "domain", "ssh-key", "serve", "my-app"} {
		if !commandRequiresRoot(command) {
			t.Fatalf("%s should require root", command)
		}
	}
	for _, command := range []string{"run", "schedule", "version", "help", "-h", "--help"} {
		if commandRequiresRoot(command) {
			t.Fatalf("%s should not require root", command)
		}
	}
}

func TestRunAppCommandRunsBinaryInCurrentRelease(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	if err := cfg.Add(configPath, &config.App{
		Name:     "demo",
		Repo:     "r",
		Domain:   "demo.example.com",
		Services: []string{"queue"},
	}); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(cfg.ReleasesDir("demo"), "v1")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s' \"$*\" > command.out\n"
	if err := os.WriteFile(filepath.Join(release, "app"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "current"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(release, cfg.CurrentLink("demo")); err != nil {
		t.Fatal(err)
	}
	if err := cmdExec(configPath, []string{"demo", "--", "app:create-admin-user", "you@example.com"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(release, "command.out"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "app:create-admin-user you@example.com" {
		t.Fatalf("command output = %q", data)
	}
	if err := runAppCommand(configPath, "missing", []string{"x"}); !errors.Is(err, errAppNotFound) {
		t.Fatalf("missing app error = %v", err)
	}
	if err := cmdExec(configPath, []string{"demo"}); err == nil {
		t.Fatal("expected usage error")
	}
}

func TestCmdSSHKeyUsesGokuSSHDir(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not available")
	}
	dir := t.TempDir()
	configPath := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfg.SSHDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.SSHKnownHostsPath(), []byte("github.com ssh-ed25519 AAAA\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdSSHKey(configPath, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cfg.SSHKeyPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %o", info.Mode().Perm())
	}
	if err := cmdSSHKey(configPath, []string{"extra"}); err == nil {
		t.Fatal("expected usage error")
	}
}

func TestCmdEnvImportSetShow(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	if err := cfg.Add(configPath, &config.App{Name: "demo", Repo: "r", Domain: "demo.example.com", Services: []string{"web"}}); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(dir, "app.env")
	if err := os.WriteFile(envPath, []byte("API_KEY=abc\nOTHER=one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdEnv(configPath, []string{"import", "demo", envPath}); err != nil {
		t.Fatal(err)
	}
	if err := cmdEnv(configPath, []string{"set", "demo", "OTHER=two"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Apps["demo"].Env["API_KEY"] != "abc" || loaded.Apps["demo"].Env["OTHER"] != "two" {
		t.Fatalf("env = %v", loaded.Apps["demo"].Env)
	}
	if err := cmdEnv(configPath, []string{"show", "demo"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdEnv(configPath, []string{"bogus", "demo"}); err == nil {
		t.Fatal("expected unknown action error")
	}
}
