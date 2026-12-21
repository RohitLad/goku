package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestParseEnv(t *testing.T) {
	input := "\ufeff# comment\r\n" +
		"export TOKEN=abc\r\n" +
		"QUOTED=\"hello world\"\r\n" +
		"ESCAPED=\"line1\\nline2\"\r\n" +
		"SINGLE='keep # hash'\r\n" +
		"INLINE=value # trailing\r\n" +
		"URL=https://example.com/#frag\r\n" +
		"EMPTY=\r\n"
	got, err := config.ParseEnv([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"TOKEN":   "abc",
		"QUOTED":  "hello world",
		"ESCAPED": "line1\nline2",
		"SINGLE":  "keep # hash",
		"INLINE":  "value",
		"URL":     "https://example.com/#frag",
		"EMPTY":   "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %#v, want %#v", got, want)
	}
}

func TestParseEnvErrors(t *testing.T) {
	cases := []string{
		"NO_EQUALS",
		"1BAD=value",
		"BAD-NAME=value",
		"UNFINISHED=\"value",
		"TRAILING=\"value\" junk",
	}
	for _, input := range cases {
		if _, err := config.ParseEnv([]byte(input)); err == nil {
			t.Fatalf("expected error for %q", input)
		}
	}
}

func TestParseEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("APP_ENV=production\nAPP_KEY=base64:abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := config.ParseEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if env["APP_ENV"] != "production" || env["APP_KEY"] != "base64:abc" {
		t.Fatalf("env = %v", env)
	}
	if _, err := config.ParseEnvFile(filepath.Join(dir, "missing.env")); err == nil {
		t.Fatal("expected missing file error")
	}
}

func TestSSREnabledDefaultEnvFalseAndUserEnvRespectedWithoutService(t *testing.T) {
	app := &config.App{
		Name:     "demo",
		Services: []string{"web"},
		Env:      map[string]string{"INERTIA_SSR": "true"},
	}
	env := app.EffectiveEnv()
	if env["INERTIA_SSR"] != "true" {
		t.Fatalf("explicit INERTIA_SSR was overwritten: %q", env["INERTIA_SSR"])
	}
	if strings.Contains(env["INERTIA_SSR_URL"], "127.0.0.1") {
		t.Fatalf("unexpected ssr url without service: %q", env["INERTIA_SSR_URL"])
	}
	defaults := &config.App{Name: "plain", Services: []string{"web"}}
	if got := defaults.EffectiveEnv()["INERTIA_SSR"]; got != "false" {
		t.Fatalf("default INERTIA_SSR = %q", got)
	}
}
