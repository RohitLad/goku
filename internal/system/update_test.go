package system

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestTarGz(t *testing.T, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(body)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "source.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestExtractTarGz(t *testing.T) {
	archive := writeTestTarGz(t, map[string]string{
		"goku-main/go.mod":       "module goku\n",
		"goku-main/sub/file.txt": "hello",
	})
	dst := filepath.Join(t.TempDir(), "src")
	if err := extractTarGz(archive, dst); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "goku-main", "sub", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("extracted = %q", data)
	}
	srcDir := findSourceDir(dst)
	if filepath.Base(srcDir) != "goku-main" {
		t.Fatalf("source dir = %q", srcDir)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "go.mod")); err != nil {
		t.Fatalf("go.mod not found in source dir: %v", err)
	}
}

func TestExtractTarGzRejectsUnsafePath(t *testing.T) {
	archive := writeTestTarGz(t, map[string]string{"../evil.txt": "bad"})
	err := extractTarGz(archive, filepath.Join(t.TempDir(), "src"))
	if err == nil || !strings.Contains(err.Error(), "unsafe path") {
		t.Fatalf("expected unsafe path error, got %v", err)
	}
}

func TestReplaceBinaryKeepsPreviousBuild(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "goku")
	src := filepath.Join(dir, "new-goku")
	if err := os.WriteFile(dest, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := replaceBinary(dest, src); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("dest = %q", got)
	}
	prev, err := os.ReadFile(dest + ".prev")
	if err != nil {
		t.Fatal(err)
	}
	if string(prev) != "old" {
		t.Fatalf("prev = %q", prev)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}
