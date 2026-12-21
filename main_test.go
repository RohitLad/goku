package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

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
	for _, command := range []string{"install", "update", "add", "list", "deploy", "restart", "logs", "remove", "env", "password", "ssh-key", "serve"} {
		if !commandRequiresRoot(command) {
			t.Fatalf("%s should require root", command)
		}
	}
	for _, command := range []string{"run", "schedule", "version", "help", "bogus"} {
		if commandRequiresRoot(command) {
			t.Fatalf("%s should not require root", command)
		}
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
