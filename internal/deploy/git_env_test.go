package deploy

import (
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func gitSSHCommand(env []string) string {
	value := ""
	for _, item := range env {
		if strings.HasPrefix(item, "GIT_SSH_COMMAND=") {
			value = item
		}
	}

	return value
}

func TestGitEnvUsesGokuOwnedKeyAndKnownHosts(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "ssh -i /custom/key")
	cfg := config.Default()
	cfg.Root = t.TempDir()
	d := Deployer{Cfg: cfg}
	got := gitSSHCommand(d.gitEnv())
	for _, want := range []string{
		"ssh -i '" + cfg.SSHKeyPath() + "'",
		"IdentitiesOnly=yes",
		"UserKnownHostsFile='" + cfg.SSHKnownHostsPath() + "'",
		"StrictHostKeyChecking=accept-new",
		"BatchMode=yes",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("GIT_SSH_COMMAND = %q, missing %q", got, want)
		}
	}
	if strings.Contains(got, "/custom/key") {
		t.Fatalf("inherited GIT_SSH_COMMAND leaked into %q", got)
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("/tmp/a'b"); got != `'/tmp/a'\''b'` {
		t.Fatalf("shellQuote = %q", got)
	}
}
