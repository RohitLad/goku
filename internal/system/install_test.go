package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

type fakeFirewallRunner struct {
	paths   map[string]bool
	outputs map[string]string
	calls   []string
}

func (f *fakeFirewallRunner) lookPath(name string) (string, error) {
	if f.paths[name] {
		return "/usr/bin/" + name, nil
	}
	return "", errors.New("not found")
}

func (f *fakeFirewallRunner) combinedOutput(_ context.Context, name string, args ...string) ([]byte, error) {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if out, ok := f.outputs[key]; ok {
		return []byte(out), nil
	}
	return nil, errors.New("not available")
}

func (f *fakeFirewallRunner) run(_ context.Context, _ func(string), name string, args ...string) error {
	f.calls = append(f.calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
	return nil
}

func boolPtr(v bool) *bool { return &v }

func TestConfigureFirewallOnActiveUfwOnlyAddsWebPorts(t *testing.T) {
	cfg := config.Default()
	fake := &fakeFirewallRunner{
		paths:   map[string]bool{"ufw": true},
		outputs: map[string]string{"ufw status": "Status: active\n"},
	}
	configureFirewall(context.Background(), cfg, func(string) {}, fake)
	want := []string{"ufw allow 80/tcp", "ufw allow 443/tcp"}
	if !reflect.DeepEqual(fake.calls, want) {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

func TestConfigureFirewallOnActiveFirewalldAddsServices(t *testing.T) {
	cfg := config.Default()
	fake := &fakeFirewallRunner{
		paths: map[string]bool{"ufw": true, "firewall-cmd": true},
		outputs: map[string]string{
			"ufw status":           "Status: inactive\n",
			"firewall-cmd --state": "running\n",
		},
	}
	configureFirewall(context.Background(), cfg, func(string) {}, fake)
	want := []string{
		"firewall-cmd --permanent --add-service=http",
		"firewall-cmd --permanent --add-service=https",
		"firewall-cmd --reload",
	}
	if !reflect.DeepEqual(fake.calls, want) {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

func TestConfigureFirewallOnBareServerSetsUpUfw(t *testing.T) {
	cfg := config.Default()
	fake := &fakeFirewallRunner{
		paths:   map[string]bool{"ufw": true, "apt-get": true},
		outputs: map[string]string{"ufw status": "Status: inactive\n"},
	}
	configureFirewall(context.Background(), cfg, func(string) {}, fake)
	want := []string{
		"ufw default deny incoming",
		"ufw default allow outgoing",
		"ufw allow 22/tcp",
		"ufw allow 80/tcp",
		"ufw allow 443/tcp",
		"ufw --force enable",
	}
	if !reflect.DeepEqual(fake.calls, want) {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

func TestConfigureFirewallInstallsUfwWhenMissing(t *testing.T) {
	cfg := config.Default()
	fake := &fakeFirewallRunner{
		paths:   map[string]bool{"apt-get": true},
		outputs: map[string]string{},
	}
	configureFirewall(context.Background(), cfg, func(string) {}, fake)
	if len(fake.calls) == 0 || fake.calls[0] != "apt-get install -y ufw" {
		t.Fatalf("calls = %v", fake.calls)
	}
	if fake.calls[len(fake.calls)-1] != "ufw --force enable" {
		t.Fatalf("ufw was not enabled: %v", fake.calls)
	}
}

func TestConfigureFirewallCanBeDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.ManageFirewall = boolPtr(false)
	fake := &fakeFirewallRunner{paths: map[string]bool{"ufw": true}, outputs: map[string]string{"ufw status": "Status: active\n"}}
	configureFirewall(context.Background(), cfg, func(string) {}, fake)
	if len(fake.calls) != 0 {
		t.Fatalf("calls = %v, want none", fake.calls)
	}
}

func TestSSHPortsFromConfigFiles(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "sshd_config")
	second := filepath.Join(dir, "custom.conf")
	if err := os.WriteFile(first, []byte("# comment\nPort 2222\nport 2222\nPort bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("Port 2200\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := sshPortsFrom([]string{first, second})
	want := []int{22, 2222, 2200}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ports = %v, want %v", got, want)
	}
}
