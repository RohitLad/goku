package system

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureSSHKeyGeneratesAndReusesKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not available")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, ".ssh", "id_ed25519")
	keyPath, pub, created, err := EnsureSSHKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if !created || keyPath != path {
		t.Fatalf("created=%v keyPath=%q", created, keyPath)
	}
	if !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Fatalf("public key = %q", pub)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %o", info.Mode().Perm())
	}
	keyPath2, pub2, created2, err := EnsureSSHKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if created2 || keyPath2 != keyPath || pub2 != pub {
		t.Fatalf("second call: created=%v keyPath=%q pub=%q", created2, keyPath2, pub2)
	}
	if err := os.Remove(path + ".pub"); err != nil {
		t.Fatal(err)
	}
	_, pub3, created3, err := EnsureSSHKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if created3 || pub3 != pub {
		t.Fatalf("derived public key: created=%v pub=%q want %q", created3, pub3, pub)
	}
}
