package system

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const defaultSSHKeyPath = "/root/.ssh/id_ed25519"

// EnsureSSHKey returns an existing private/public key pair or generates a new ed25519 key.
func EnsureSSHKey(path string) (keyPath, publicKey string, created bool, err error) {
	path = strings.TrimSpace(path)
	if path == "" {
		path = findDefaultSSHKeyPath()
	}
	if data, readErr := os.ReadFile(path + ".pub"); readErr == nil {
		if pub := firstLine(string(data)); pub != "" {
			return path, pub, false, nil
		}
	}
	if _, statErr := os.Stat(path); statErr == nil {
		pub, pubErr := publicKeyFromPrivate(path)
		if pubErr != nil {
			return "", "", false, pubErr
		}

		return path, pub, false, nil
	}
	sshKeygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return "", "", false, errors.New("ssh-keygen is required to generate an SSH key")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", false, err
	}
	hostname, _ := os.Hostname()
	comment := "goku"
	if hostname != "" {
		comment += "@" + hostname
	}
	cmd := exec.Command(sshKeygen, "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", "", false, fmt.Errorf("ssh-keygen: %w: %s", err, strings.TrimSpace(string(out)))
	}
	_ = os.Chmod(path, 0o600)
	data, err := os.ReadFile(path + ".pub")
	if err != nil {
		return "", "", false, err
	}
	pub := firstLine(string(data))
	if pub == "" {
		return "", "", false, errors.New("ssh-keygen produced an empty public key")
	}

	return path, pub, true, nil
}

func findDefaultSSHKeyPath() string {
	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
		candidate := filepath.Join("/root/.ssh", name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}

	return defaultSSHKeyPath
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
