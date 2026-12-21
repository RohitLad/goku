package system

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const UpdateRepo = "RohitLad/goku"

var updateRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

// Update builds Goku from a GitHub ref, replaces the installed binary, and applies system units.
func Update(ctx context.Context, ref, configPath string, log func(string)) error {
	if log == nil {
		log = func(string) {}
	}
	if runtime.GOOS != "linux" {
		return errors.New("goku update only supports Linux servers")
	}
	if os.Geteuid() != 0 {
		return errors.New("run goku update as root (sudo)")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = "main"
	}
	if !updateRefPattern.MatchString(ref) || strings.Contains(ref, "..") || strings.HasPrefix(ref, "/") {
		return fmt.Errorf("invalid ref %q", ref)
	}

	tmp, err := os.MkdirTemp("", "goku-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	log("Downloading Goku source (" + ref + ")")
	tarPath, usedRef, err := downloadUpdateSource(ctx, ref)
	if err != nil {
		return err
	}
	defer os.Remove(tarPath)
	if usedRef != ref {
		log("Using branch " + usedRef)
	}
	extracted := filepath.Join(tmp, "src")
	if err := extractTarGz(tarPath, extracted); err != nil {
		return fmt.Errorf("extracting source: %w", err)
	}
	src := findSourceDir(extracted)
	goBin, err := exec.LookPath("go")
	if err != nil {
		if _, statErr := os.Stat("/usr/local/go/bin/go"); statErr == nil {
			goBin = "/usr/local/go/bin/go"
		} else {
			return fmt.Errorf("go is required to build Goku: %w", err)
		}
	}
	built := filepath.Join(tmp, "goku")
	log("Building Goku")
	if err := buildUpdateBinary(ctx, goBin, src, built, log); err != nil {
		return err
	}
	if err := replaceBinary(binPath, built); err != nil {
		return fmt.Errorf("replacing binary: %w", err)
	}
	log("Installing updated Goku")
	if err := runInstalledBinary(ctx, binPath, configPath, log); err != nil {
		return fmt.Errorf("goku install: %w", err)
	}
	log("Goku updated.")

	return nil
}

func downloadUpdateSource(ctx context.Context, ref string) (string, string, error) {
	type candidate struct {
		ref string
		url string
	}
	heads := candidate{ref, fmt.Sprintf("https://github.com/%s/archive/refs/heads/%s.tar.gz", UpdateRepo, ref)}
	tags := candidate{ref, fmt.Sprintf("https://github.com/%s/archive/refs/tags/%s.tar.gz", UpdateRepo, ref)}
	var urls []candidate
	if ref == "main" || !strings.HasPrefix(ref, "v") {
		urls = []candidate{heads, tags}
	} else {
		urls = []candidate{tags, heads}
	}
	var lastErr error
	for _, item := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, item.url, nil)
		if err != nil {
			return "", "", err
		}
		client := &http.Client{Timeout: 10 * time.Minute}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("GET %s: HTTP %d", item.url, resp.StatusCode)
			continue
		}
		tmp, err := os.CreateTemp("", "goku-update-*.tar.gz")
		if err != nil {
			resp.Body.Close()
			return "", "", err
		}
		name := tmp.Name()
		if _, err := io.Copy(tmp, resp.Body); err != nil {
			resp.Body.Close()
			tmp.Close()
			os.Remove(name)
			return "", "", err
		}
		resp.Body.Close()
		if err := tmp.Close(); err != nil {
			os.Remove(name)
			return "", "", err
		}

		return name, item.ref, nil
	}

	return "", "", lastErr
}

func extractTarGz(tarPath, dst string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	cleanDst := filepath.Clean(dst)
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(header.Name))
		if name == "." {
			continue
		}
		if filepath.IsAbs(name) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q in archive", header.Name)
		}
		target := filepath.Join(cleanDst, name)
		if target != cleanDst && !strings.HasPrefix(target, cleanDst+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q in archive", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, header.FileInfo().Mode().Perm()); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, header.FileInfo().Mode().Perm())
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}

	return nil
}

func findSourceDir(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return root
	}

	return filepath.Join(root, entries[0].Name())
}

func buildUpdateBinary(ctx context.Context, goBin, src, out string, log func(string)) error {
	cmd := exec.CommandContext(ctx, goBin, "build", "-trimpath", "-ldflags=-s -w", "-o", out, ".")
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	w := &lineWriter{fn: log}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return fmt.Errorf("go build: %w", err)
	}

	return nil
}

func replaceBinary(dest, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".goku-bin-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if existing, err := os.Open(dest); err == nil {
		prevTmp, tmpErr := os.CreateTemp(dir, ".goku-prev-*")
		if tmpErr == nil {
			prevName := prevTmp.Name()
			_, copyErr := io.Copy(prevTmp, existing)
			closeErr := prevTmp.Close()
			existing.Close()
			if copyErr != nil || closeErr != nil {
				os.Remove(prevName)
			} else if chmodErr := os.Chmod(prevName, 0o755); chmodErr == nil {
				_ = os.Rename(prevName, dest+".prev")
			} else {
				os.Remove(prevName)
			}
		} else {
			existing.Close()
		}
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}

	return nil
}

func runInstalledBinary(ctx context.Context, bin, configPath string, log func(string)) error {
	cmd := exec.CommandContext(ctx, bin, "-c", configPath, "install")
	cmd.Env = os.Environ()
	w := &lineWriter{fn: log}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	w.Flush()

	return err
}
