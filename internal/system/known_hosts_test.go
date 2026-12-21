package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendKnownHostsAddsMissingKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".ssh", "known_hosts")
	added, err := appendKnownHosts(path, []string{
		"github.com ssh-ed25519 AAAA",
		"github.com ssh-rsa BBBB",
	})
	if err != nil {
		t.Fatal(err)
	}
	if added != 2 {
		t.Fatalf("added = %d, want 2", added)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "github.com ssh-ed25519 AAAA\n") || !strings.Contains(text, "github.com ssh-rsa BBBB\n") {
		t.Fatalf("known_hosts = %q", text)
	}
	if !knownHostsHasHost(path, "github.com") {
		t.Fatal("known_hostsHasHost returned false")
	}
	if filepath.Base(filepath.Dir(path)) != ".ssh" {
		t.Fatalf("unexpected path %s", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	added, err = appendKnownHosts(path, []string{"github.com ssh-ed25519 AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if added != 0 {
		t.Fatalf("duplicate added = %d", added)
	}
}

func TestAppendKnownHostsPreservesExistingContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte("# keep\nexample.com ssh-ed25519 EXISTING"), 0o644); err != nil {
		t.Fatal(err)
	}
	added, err := appendKnownHosts(path, []string{"github.com ssh-ed25519 AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	if added != 1 {
		t.Fatalf("added = %d", added)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.HasPrefix(text, "# keep\nexample.com ssh-ed25519 EXISTING\n") {
		t.Fatalf("existing content not preserved: %q", text)
	}
	if !strings.HasSuffix(text, "github.com ssh-ed25519 AAAA\n") {
		t.Fatalf("new key missing: %q", text)
	}
}
