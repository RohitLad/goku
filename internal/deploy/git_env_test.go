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

func TestGitEnvAddsAcceptNewHostKeyByDefault(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	got := gitSSHCommand(gitEnv(nil))
	if got != "GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=accept-new" {
		t.Fatalf("GIT_SSH_COMMAND = %q", got)
	}
}

func TestGitEnvUsesAppSSHKey(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	app := &config.App{SSHKey: "/root/.ssh/ai presence"}
	got := gitSSHCommand(gitEnv(app))
	for _, want := range []string{"StrictHostKeyChecking=accept-new", "-i '/root/.ssh/ai presence'", "IdentitiesOnly=yes"} {
		if !strings.Contains(got, want) {
			t.Fatalf("GIT_SSH_COMMAND = %q, missing %q", got, want)
		}
	}
}

func TestGitEnvPreservesConfiguredSSHCommand(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "ssh -i /custom/key")
	t.Setenv("GIT_SSH", "")
	got := gitSSHCommand(gitEnv(&config.App{SSHKey: "/ignored"}))
	if got != "GIT_SSH_COMMAND=ssh -i /custom/key" {
		t.Fatalf("GIT_SSH_COMMAND = %q", got)
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("/tmp/a'b"); got != `'/tmp/a'\''b'` {
		t.Fatalf("shellQuote = %q", got)
	}
}
