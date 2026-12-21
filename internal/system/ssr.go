package system

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/RohitLad/goku/internal/config"
)

const ssrShim = `'use strict';

const net = require('node:net');
const port = Number(process.env.GOKU_SSR_PORT || 0);

if (port > 0) {
    const original = net.Server.prototype.listen;
    net.Server.prototype.listen = function (...args) {
        let callback;
        if (typeof args[args.length - 1] === 'function') {
            callback = args.pop();
        }

        let options = null;
        if (args.length === 0) {
            options = {};
        } else if (typeof args[0] === 'object' && args[0] !== null) {
            options = { ...args[0] };
        } else if (typeof args[0] === 'number' || /^\d+$/.test(String(args[0]))) {
            options = {};
        }

        if (!options) {
            return original.apply(this, args);
        }

        options.port = port;
        options.host = '127.0.0.1';
        delete options.path;
        delete options.handle;

        const next = [options];
        if (callback) {
            next.push(callback);
        }

        return original.apply(this, next);
    };
}
`

func runSSRInstance(root, appName, dir string) error {
	configPath := os.Getenv("GOKU_CONFIG")
	if configPath == "" {
		configPath = filepath.Join(root, "goku.toml")
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("loading config for ssr: %w", err)
	}
	app, ok := cfg.Apps[appName]
	if !ok {
		return fmt.Errorf("app %s not found in config", appName)
	}
	if app.SSRPort <= 0 {
		return fmt.Errorf("app %s has no ssr_port configured", appName)
	}
	entry := filepath.Join(dir, "bootstrap", "ssr", "app.js")
	if _, err := os.Stat(entry); err != nil {
		return fmt.Errorf("ssr bundle missing at %s: %w", entry, err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("node is required for the ssr service: %w", err)
	}
	shimPath := filepath.Join(os.TempDir(), "goku-ssr-shim.cjs")
	if err := writeSSRShim(shimPath); err != nil {
		return err
	}
	env := append(os.Environ(),
		"GOKU_SSR_PORT="+strconv.Itoa(app.SSRPort),
		"NODE_ENV=production",
	)
	args := []string{node, "--require", shimPath, "bootstrap/ssr/app.js"}

	return syscall.Exec(node, args, env)
}

func writeSSRShim(path string) error {
	if data, err := os.ReadFile(path); err == nil && string(data) == ssrShim {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".goku-ssr-shim-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(ssrShim); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	return os.Rename(tmpName, path)
}
