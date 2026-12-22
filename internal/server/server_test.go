package server_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/server"
)

func newTestServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg := config.Default()
	cfg.Root = dir
	cfg.AdminPassword = "secret"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(server.New(path).Handler())
	t.Cleanup(ts.Close)

	return ts, path
}

func request(t *testing.T, client *http.Client, method, url string, body any, cookie *http.Cookie) *http.Response {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
	} else {
		reader = strings.NewReader("")
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestAuthAddAndUpdateApp(t *testing.T) {
	ts, path := newTestServer(t)
	client := ts.Client()

	if resp := request(t, client, http.MethodGet, ts.URL+"/api/apps", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", resp.StatusCode)
	}

	login := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	cookie := login.Cookies()[0]

	add := request(t, client, http.MethodPost, ts.URL+"/api/apps", map[string]any{
		"name":     "demo",
		"repo":     "git@github.com:me/demo.git",
		"domain":   "demo.example.com",
		"services": []string{"web", "queue"},
		"env":      map[string]string{"APP_DEBUG": "false"},
	}, cookie)
	if add.StatusCode != http.StatusCreated {
		t.Fatalf("add status = %d", add.StatusCode)
	}
	var view map[string]any
	if err := json.NewDecoder(add.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view["name"] != "demo" || view["port"].(float64) != 8100 {
		t.Fatalf("view = %+v", view)
	}
	env := view["env"].(map[string]any)
	if key, _ := env["APP_KEY"].(string); !strings.HasPrefix(key, "base64:") {
		t.Fatalf("app key = %v", env["APP_KEY"])
	}

	update := request(t, client, http.MethodPut, ts.URL+"/api/apps/demo", map[string]any{
		"repo":     "git@github.com:me/demo.git",
		"branch":   "main",
		"domain":   "demo.example.com",
		"port":     8100,
		"services": []string{"web"},
		"env":      map[string]string{"APP_DEBUG": "true", "APP_KEY": "base64:test"},
	}, cookie)
	if update.StatusCode != http.StatusOK {
		t.Fatalf("update status = %d", update.StatusCode)
	}
	reloaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Apps["demo"].Env["APP_DEBUG"] != "true" || len(reloaded.Apps["demo"].Services) != 1 {
		t.Fatalf("reloaded app = %+v", reloaded.Apps["demo"])
	}
}

func TestWebhookVerifiesSignatureAndBranch(t *testing.T) {
	ts, path := newTestServer(t)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	app := &config.App{Name: "demo", Repo: "r", Domain: "demo.example.com", WebhookSecret: "hook-secret"}
	if err := cfg.Add(path, app); err != nil {
		t.Fatal(err)
	}
	client := ts.Client()

	body := []byte(`{"ref":"refs/heads/main"}`)
	mac := hmac.New(sha256.New, []byte("hook-secret"))
	mac.Write(body)
	signature := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/hooks/github/demo", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-GitHub-Event", "ping")
	req.Header.Set("X-Hub-Signature-256", signature)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ping status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/hooks/github/demo", strings.NewReader(string(body)))
	req.Header.Set("X-GitHub-Event", "ping")
	req.Header.Set("X-Hub-Signature-256", "sha256=bad")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d", resp.StatusCode)
	}
}

func TestIndexAndFaviconServe(t *testing.T) {
	ts, _ := newTestServer(t)
	resp, err := ts.Client().Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("index status = %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "<title>Goku</title>") {
		t.Fatalf("unexpected index body")
	}
	for _, link := range []string{`href="/favicon.ico"`, `href="/favicon-32x32.png"`, `href="/apple-touch-icon.png"`, `href="/site.webmanifest"`} {
		if !strings.Contains(string(body), link) {
			t.Fatalf("index missing %s", link)
		}
	}
	assets := []struct {
		path        string
		contentType string
		prefix      string
	}{
		{"/favicon.ico", "image/x-icon", "\x00\x00\x01\x00"},
		{"/favicon-16x16.png", "image/png", "\x89PNG"},
		{"/favicon-32x32.png", "image/png", "\x89PNG"},
		{"/apple-touch-icon.png", "image/png", "\x89PNG"},
		{"/android-chrome-192x192.png", "image/png", "\x89PNG"},
		{"/android-chrome-512x512.png", "image/png", "\x89PNG"},
		{"/site.webmanifest", "application/manifest+json", "{"},
	}
	for _, asset := range assets {
		resp, err := ts.Client().Get(ts.URL + asset.path)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("%s status = %d", asset.path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != asset.contentType {
			resp.Body.Close()
			t.Fatalf("%s content-type = %q", asset.path, ct)
		}
		assetBody, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(assetBody), asset.prefix) {
			t.Fatalf("%s has unexpected body", asset.path)
		}
	}
}
