package system

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/RohitLad/goku/internal/config"
)

// EnsureSSHKey returns Goku's existing SSH key or generates a new ed25519 key.
func EnsureSSHKey(cfg *config.Config) (keyPath, publicKey string, created bool, err error) {
	keyPath = cfg.SSHKeyPath()
	if data, readErr := os.ReadFile(keyPath + ".pub"); readErr == nil {
		if pub := firstLine(string(data)); pub != "" {
			return keyPath, pub, false, nil
		}
	}
	if _, statErr := os.Stat(keyPath); statErr == nil {
		pub, pubErr := publicKeyFromPrivate(keyPath)
		if pubErr != nil {
			return "", "", false, pubErr
		}

		return keyPath, pub, false, nil
	}
	sshKeygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return "", "", false, errors.New("ssh-keygen is required to generate an SSH key")
	}
	if err := os.MkdirAll(cfg.Root, 0o755); err != nil {
		return "", "", false, err
	}
	dir := cfg.SSHDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", false, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", "", false, err
	}
	hostname, _ := os.Hostname()
	comment := "goku"
	if hostname != "" {
		comment += "@" + hostname
	}
	cmd := exec.Command(sshKeygen, "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", keyPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", "", false, fmt.Errorf("ssh-keygen: %w: %s", err, strings.TrimSpace(string(out)))
	}
	_ = os.Chmod(keyPath, 0o600)
	data, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return "", "", false, err
	}
	pub := firstLine(string(data))
	if pub == "" {
		return "", "", false, errors.New("ssh-keygen produced an empty public key")
	}

	return keyPath, pub, true, nil
}

func publicKeyFromPrivate(path string) (string, error) {
	sshKeygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return "", errors.New("ssh-keygen is required to read the SSH public key")
	}
	out, err := exec.Command(sshKeygen, "-y", "-f", path).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("reading public key for %s: %w: %s", path, err, strings.TrimSpace(string(out)))
	}
	pub := firstLine(string(out))
	if pub == "" {
		return "", fmt.Errorf("empty public key for %s", path)
	}

	return pub, nil
}

func firstLine(value string) string {
	for _, line := range strings.Split(value, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}

	return ""
}
