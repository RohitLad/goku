package system

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestEnsureSSHKeyGeneratesAndReusesGokuKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not available")
	}
	cfg := config.Default()
	cfg.Root = t.TempDir()
	keyPath, pub, created, err := EnsureSSHKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expected key to be created")
	}
	if keyPath != cfg.SSHKeyPath() {
		t.Fatalf("keyPath = %q, want %q", keyPath, cfg.SSHKeyPath())
	}
	if !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("public key = %q", pub)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %o", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(cfg.SSHDir())
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("ssh dir mode = %o", dirInfo.Mode().Perm())
	}
	keyPath2, pub2, created2, err := EnsureSSHKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if created2 || keyPath2 != keyPath || pub2 != pub {
		t.Fatalf("second call: created=%v keyPath=%q pub=%q", created2, keyPath2, pub2)
	}
	if err := os.Remove(filepath.Join(cfg.SSHDir(), "id_ed25519.pub")); err != nil {
		t.Fatal(err)
	}
	_, pub3, created3, err := EnsureSSHKey(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if created3 || pub3 != pub {
		t.Fatalf("derived public key: created=%v pub=%q want %q", created3, pub3, pub)
	}
}
