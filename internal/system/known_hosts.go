package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RohitLad/goku/internal/config"
)

const githubHost = "github.com"

var githubMetaURL = "https://api.github.com/meta"

// EnsureGitHubKnownHosts adds GitHub's published SSH host keys to Goku's known_hosts file.
func EnsureGitHubKnownHosts(ctx context.Context, cfg *config.Config) error {
	path := cfg.SSHKnownHostsPath()
	if knownHostsHasHost(path, githubHost) {
		return nil
	}
	keys, err := fetchGitHubHostKeys(ctx)
	if err != nil {
		return err
	}
	if len(keys) == 0 {
		return errors.New("GitHub returned no SSH host keys")
	}
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		lines = append(lines, githubHost+" "+key)
	}
	_, err = appendKnownHosts(path, lines)

	return err
}

func fetchGitHubHostKeys(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubMetaURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "goku")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching GitHub meta: HTTP %d", resp.StatusCode)
	}
	var meta struct {
		SSHKeys []string `json:"ssh_keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return nil, err
	}

	return meta.SSHKeys, nil
}

func knownHostsHasHost(path, host string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == host {
			return true
		}
	}

	return false
}

func appendKnownHosts(path string, lines []string) (int, error) {
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(existing, "\n") {
		seen[strings.TrimSpace(line)] = true
	}
	var additions []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		additions = append(additions, line)
	}
	if len(additions) == 0 {
		return 0, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return 0, err
	}
	content := existing
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += strings.Join(additions, "\n") + "\n"
	tmp, err := os.CreateTemp(dir, ".known_hosts-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return 0, err
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return 0, err
	}

	return len(additions), nil
}
