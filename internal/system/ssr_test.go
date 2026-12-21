package system

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestWriteSSRShimWritesAndUpdatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssr-shim.cjs")
	if err := writeSSRShim(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != ssrShim {
		t.Fatal("shim content mismatch")
	}
	if !strings.Contains(ssrShim, "GOKU_SSR_PORT") || !strings.Contains(ssrShim, "127.0.0.1") {
		t.Fatal("shim does not override host/port")
	}
	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSSRShim(path); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != ssrShim {
		t.Fatal("stale shim was not replaced")
	}
}

func TestSSRShimOverridesListenHostAndPort(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	dir := t.TempDir()
	shimPath := filepath.Join(dir, "shim.cjs")
	if err := writeSSRShim(shimPath); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "probe.cjs")
	script := `const http = require('node:http');
const server = http.createServer((req, res) => res.end('ok'));
server.listen({ port: 13714, host: '0.0.0.0' }, () => {
  const addr = server.address();
  console.log(addr.address + ':' + addr.port);
  server.close();
});`
	if err := os.WriteFile(probe, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	port := freeTCPPort(t)
	cmd := exec.CommandContext(t.Context(), node, "--require", shimPath, probe)
	cmd.Env = append(os.Environ(), "GOKU_SSR_PORT="+strconv.Itoa(port))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node probe: %v\n%s", err, out)
	}
	want := "127.0.0.1:" + strconv.Itoa(port)
	if !strings.Contains(string(out), want) {
		t.Fatalf("probe output = %q, want %q", out, want)
	}
}

func TestSSRPortForAppReadsAppEnvFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "shared", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("GOKU_SSR_PORT=13714\nINERTIA_SSR_URL=http://127.0.0.1:13714\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	port, err := ssrPortForApp(root, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if port != 13714 {
		t.Fatalf("port = %d", port)
	}
	if err := os.WriteFile(path, []byte("INERTIA_SSR_URL=http://127.0.0.1:13715\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	port, err = ssrPortForApp(root, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if port != 13715 {
		t.Fatalf("fallback port = %d", port)
	}
	if _, err := ssrPortForApp(root, "missing"); err == nil {
		t.Fatal("expected missing env error")
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	return ln.Addr().(*net.TCPAddr).Port
}
