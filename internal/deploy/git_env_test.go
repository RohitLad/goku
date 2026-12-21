package deploy

import (
	"strings"
	"testing"
)

func TestGitEnvAddsAcceptNewHostKeyByDefault(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	found := false
	for _, item := range gitEnv() {
		if item == "GIT_SSH_COMMAND=ssh -o StrictHostKeyChecking=accept-new" {
			found = true
		}
	}
	if !found {
		t.Fatal("gitEnv did not add StrictHostKeyChecking=accept-new")
	}
}

func TestGitEnvPreservesConfiguredSSHCommand(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "ssh -i /custom/key")
	t.Setenv("GIT_SSH", "")
	for _, item := range gitEnv() {
		if strings.HasPrefix(item, "GIT_SSH_COMMAND=") && item != "GIT_SSH_COMMAND=ssh -i /custom/key" {
			t.Fatalf("gitEnv overwrote GIT_SSH_COMMAND: %q", item)
		}
	}
}
